package backup

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// StagedFile — файл, попадающий в архив: путь на диске и имя внутри архива.
type StagedFile struct {
	Name string
	Path string
}

// WriteArchive складывает манифест и подготовленные файлы в tar.gz.
// Манифест идёт первым: восстановление читает его, не разворачивая архив целиком.
func WriteArchive(w io.Writer, m Manifest, files []StagedFile) error {
	raw, err := m.Encode()
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	if err := writeEntry(tw, ManifestName, int64(len(raw)), 0o600, strings.NewReader(string(raw))); err != nil {
		return err
	}
	for _, f := range files {
		if err := addStaged(tw, f); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func addStaged(tw *tar.Writer, f StagedFile) error {
	src, err := os.Open(f.Path)
	if err != nil {
		return err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return err
	}
	return writeEntry(tw, f.Name, st.Size(), 0o600, src)
}

func writeEntry(tw *tar.Writer, name string, size int64, mode int64, r io.Reader) error {
	hdr := &tar.Header{
		Name:     name,
		Size:     size,
		Mode:     mode,
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := io.Copy(tw, r)
	return err
}

// ReadManifest достаёт манифест из архива, не читая архив дальше.
func ReadManifest(r io.Reader) (Manifest, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return Manifest{}, fmt.Errorf("архив не читается: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return Manifest{}, fmt.Errorf("в архиве нет %s — это не резервная копия Dockster", ManifestName)
		}
		if err != nil {
			return Manifest{}, err
		}
		if hdr.Name != ManifestName {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(tr, 8<<20))
		if err != nil {
			return Manifest{}, err
		}
		return ParseManifest(raw)
	}
}

// Walk перебирает записи архива по порядку. Читатель, переданный в fn,
// действителен только до возврата из неё.
func Walk(r io.Reader, fn func(name string, size int64, body io.Reader) error) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("архив не читается: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if err := fn(hdr.Name, hdr.Size, tr); err != nil {
			return err
		}
	}
}

// PackDir упаковывает каталог в tar.gz. Пустой каталог тоже даёт корректный архив.
func PackDir(w io.Writer, root string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// Файл мог исчезнуть между обходом и чтением — это не повод ронять копию.
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		name := filepath.ToSlash(rel)
		// Символические ссылки в копии только мешают: их цель может не существовать.
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if info.IsDir() {
			hdr, herr := tar.FileInfoHeader(info, "")
			if herr != nil {
				return herr
			}
			hdr.Name = name + "/"
			return tw.WriteHeader(hdr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return herr
		}
		hdr.Name = name
		if werr := tw.WriteHeader(hdr); werr != nil {
			return werr
		}
		_, cerr := io.Copy(tw, f)
		return cerr
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// UnpackDir разворачивает tar.gz в каталог, не выпуская записи за его пределы.
func UnpackDir(r io.Reader, root string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("архив не читается: %w", err)
	}
	defer gz.Close()

	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := SafeJoin(root, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o600
			}
			if err := writeFile(target, tr, mode); err != nil {
				return err
			}
		}
	}
}

// SafeJoin не даёт записи архива выбраться за пределы каталога назначения.
func SafeJoin(root, name string) (string, error) {
	clean := filepath.Clean("/" + filepath.ToSlash(name))
	target := filepath.Join(root, clean)
	if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("недопустимый путь в архиве: %s", name)
	}
	return target, nil
}

func writeFile(path string, r io.Reader, mode os.FileMode) error {
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

package backup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// localDir — копии складываются в каталог на машине мастера. Самый дешёвый способ:
// полезен, когда каталог сам по себе примонтирован с сетевого диска.
type localDir struct {
	dir string
}

func newLocalDir(spec Spec) *localDir {
	return &localDir{dir: strings.TrimSpace(spec.Dir)}
}

func (l *localDir) path(name string) (string, error) {
	// Имя приходит из списка или из запроса — за пределы каталога выпускать нельзя.
	clean := filepath.Base(strings.TrimSpace(name))
	if clean == "" || clean == "." || clean == string(os.PathSeparator) {
		return "", fmt.Errorf("некорректное имя файла")
	}
	return filepath.Join(l.dir, clean), nil
}

func (l *localDir) Check(ctx context.Context) error {
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return fmt.Errorf("каталог %s: %w", l.dir, err)
	}
	probe := filepath.Join(l.dir, ".dockster-write-test")
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return fmt.Errorf("в каталог %s нельзя писать: %w", l.dir, err)
	}
	return os.Remove(probe)
}

func (l *localDir) Put(ctx context.Context, name string, size int64, r io.Reader) error {
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	path, err := l.path(name)
	if err != nil {
		return err
	}
	// Пишем во временный файл: оборванная заливка не должна выглядеть готовой копией.
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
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

func (l *localDir) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	path, err := l.path(name)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func (l *localDir) List(ctx context.Context) ([]Artifact, error) {
	entries, err := os.ReadDir(l.dir)
	if os.IsNotExist(err) {
		return []Artifact{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Artifact, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !isArtifact(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		a := Artifact{Name: e.Name(), Size: info.Size(), CreatedAt: info.ModTime().UTC()}
		if t, ok := TimeFromName(e.Name()); ok {
			a.CreatedAt = t
		}
		out = append(out, a)
	}
	return out, nil
}

func (l *localDir) Delete(ctx context.Context, name string) error {
	path, err := l.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

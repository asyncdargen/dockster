package nodes

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/dockerx"
)

// Файлы и каталоги, которые составляют состояние мастера. Всё остальное в каталоге
// данных принадлежит конкретной машине и не переезжает.
//
// Каталоги cloudflared и wireguard сюда намеренно не входят: у каждого узла там свои
// учётные данные и ключи, а сами файлы целиком выводятся из базы. Новый мастер
// перегенерирует их на всех узлах сразу после повышения — привезти чужие означало бы
// на несколько минут сломать и туннель, и приватную сеть на целевой машине.
var masterStatePaths = []string{"dockster.db", "spaces"}

// SelfContainer возвращает контейнер, в котором работает сам процесс.
// Пусто — значит, Dockster запущен не в контейнере.
func (l *Local) SelfContainer(ctx context.Context) (*dockerx.InspectResult, error) {
	host, err := osHostname()
	if err != nil || host == "" {
		return nil, fmt.Errorf("не удалось определить имя хоста")
	}
	insp, err := l.docker.Inspect(ctx, host)
	if err != nil || insp == nil {
		return nil, fmt.Errorf("Dockster запущен не в контейнере — сменить роль автоматически нельзя")
	}
	return insp, nil
}

// ApplyRole записывает роль узла в каталог данных и перезапускает контейнер.
//
// Роль намеренно живёт файлом, а не переменной окружения: контейнер не приходится
// пересоздавать, а значит, не теряются проброшенные порты, тома и сети — всё то,
// что мастер о чужой машине не знает.
func (l *Local) ApplyRole(ctx context.Context, spec RoleSpec) error {
	role := strings.ToLower(strings.TrimSpace(spec.Role))
	if role != config.RoleMaster && role != config.RoleAgent {
		return fmt.Errorf("роль должна быть master или agent")
	}
	if role == config.RoleAgent && strings.TrimSpace(spec.AgentToken) == "" {
		return fmt.Errorf("для роли агента нужен токен")
	}
	if err := config.WriteRole(l.cfg.DataDir, config.RoleOverride{
		Role:       role,
		AgentToken: spec.AgentToken,
		MasterURL:  spec.MasterURL,
		Listen:     spec.Listen,
		Note:       spec.Note,
	}); err != nil {
		return fmt.Errorf("запись роли: %w", err)
	}
	if !spec.Restart {
		return nil
	}
	// Роль уже записана: даже если контейнер не найден, ручной перезапуск её применит.
	insp, err := l.SelfContainer(ctx)
	if err != nil {
		return err
	}
	// Перезапуск откладываем: сначала нужно ответить тому, кто эту команду прислал.
	id := insp.ID
	go func() {
		time.Sleep(2 * time.Second)
		c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = l.docker.RestartContainer(c, id, 15)
	}()
	return nil
}

// NodeRole сообщает, кем узел себя считает.
func (l *Local) NodeRole(ctx context.Context) (*RoleState, error) {
	st := &RoleState{Role: l.cfg.Role, DataDir: l.cfg.DataDir, FromFile: l.cfg.RoleFromFile}
	if insp, err := l.SelfContainer(ctx); err == nil {
		st.Container = insp.Name
		st.Image = insp.Config.Image
		st.CanSwitch = true
	}
	return st, nil
}

// ExportState собирает состояние мастера в tar.gz-поток.
// snapshot — путь к согласованной копии базы; она попадает в архив под именем dockster.db.
func (l *Local) ExportState(ctx context.Context, snapshot string, w io.Writer) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	if snapshot != "" {
		if err := addFile(tw, snapshot, "dockster.db"); err != nil {
			return err
		}
	}
	for _, name := range masterStatePaths {
		if name == "dockster.db" {
			continue
		}
		src := filepath.Join(l.cfg.DataDir, name)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := addTree(tw, src, name); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func addFile(tw *tar.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(st, "")
	if err != nil {
		return err
	}
	hdr.Name = name
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func addTree(tw *tar.Writer, root, prefix string) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		name := prefix
		if rel != "." {
			name = filepath.ToSlash(filepath.Join(prefix, rel))
		}
		// Символические ссылки в состоянии не нужны и только запутывают распаковку.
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
		return addFile(tw, path, name)
	})
}

// ImportState разворачивает состояние мастера в каталог данных узла.
// Распаковка идёт поверх существующих файлов: у узла могут быть свои стеки,
// и терять их при повышении до мастера нельзя.
func (l *Local) ImportState(ctx context.Context, r io.Reader) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("состояние повреждено: %w", err)
	}
	defer gz.Close()

	root := l.cfg.DataDir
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
		target, err := safeJoin(root, hdr.Name)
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
			if err := writeStream(target, tr, mode); err != nil {
				return err
			}
		}
	}
}

// safeJoin не даёт архиву выбраться за пределы каталога данных.
func safeJoin(root, name string) (string, error) {
	clean := filepath.Clean("/" + filepath.ToSlash(name))
	target := filepath.Join(root, clean)
	if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("недопустимый путь в архиве: %s", name)
	}
	return target, nil
}

func writeStream(path string, r io.Reader, mode os.FileMode) error {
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
	// База ходит с журналом WAL: старые -wal и -shm рядом с новым файлом
	// сделали бы её нечитаемой.
	if filepath.Base(path) == "dockster.db" {
		for _, suffix := range []string{"-wal", "-shm"} {
			_ = os.Remove(path + suffix)
		}
	}
	return os.Rename(tmp, path)
}

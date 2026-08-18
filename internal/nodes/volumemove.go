package nodes

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/dargen/dockster/internal/dockerx"
)

// Перенос данных тома делаем через docker CLI: он умеет прокачивать stdin/stdout
// контейнера потоком, тогда как Engine API потребовал бы возиться с attach-мультиплексом.

// ExportVolume отдаёт содержимое тома tar-потоком.
func (l *Local) ExportVolume(ctx context.Context, name string) (io.ReadCloser, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("не указано имя тома")
	}
	image := l.selfImage(ctx)
	if image == "" {
		return nil, fmt.Errorf("не удалось определить образ для служебного контейнера")
	}
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i",
		"-v", name+":/from:ro", "--entrypoint", "/bin/sh", image,
		"-c", "tar -cf - -C /from .")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var errBuf strings.Builder
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Поток закрывается вместе с ожиданием процесса, иначе останется зомби.
	return &cmdReader{ReadCloser: stdout, cmd: cmd, errBuf: &errBuf}, nil
}

type cmdReader struct {
	io.ReadCloser
	cmd    *exec.Cmd
	errBuf *strings.Builder
}

func (c *cmdReader) Close() error {
	_ = c.ReadCloser.Close()
	if err := c.cmd.Wait(); err != nil {
		msg := strings.TrimSpace(c.errBuf.String())
		if msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// ImportVolume создаёт том (если его нет) и распаковывает в него tar-поток.
func (l *Local) ImportVolume(ctx context.Context, name string, data io.Reader) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("не указано имя тома")
	}
	image := l.selfImage(ctx)
	if image == "" {
		return fmt.Errorf("не удалось определить образ для служебного контейнера")
	}
	if err := l.docker.CreateVolume(ctx, dockerx.VolumeSpec{Name: name}); err != nil &&
		!strings.Contains(err.Error(), "already exists") {
		return fmt.Errorf("создание тома %s: %w", name, err)
	}
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i",
		"-v", name+":/to", "--entrypoint", "/bin/sh", image,
		"-c", "tar -xf - -C /to")
	cmd.Stdin = data
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("распаковка тома %s: %s", name, msg)
	}
	return nil
}

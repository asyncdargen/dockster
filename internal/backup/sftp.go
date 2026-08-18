package backup

import (
	"context"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/dargen/dockster/internal/sshx"
)

// sftpDest — копии уезжают на другую машину по SSH. Соединение поднимается на
// каждую операцию: бэкапы редки, а держать живой сокет часами смысла нет.
type sftpDest struct {
	spec Spec
}

func newSFTP(spec Spec) *sftpDest { return &sftpDest{spec: spec} }

func (d *sftpDest) dial(ctx context.Context) (*sshx.Client, error) {
	port := d.spec.Port
	if port <= 0 {
		port = 22
	}
	return sshx.Dial(ctx, sshx.Target{
		Host:       d.spec.Host,
		Port:       port,
		User:       d.spec.User,
		Password:   d.spec.Password,
		PrivateKey: d.spec.PrivateKey,
	})
}

func (d *sftpDest) remotePath(name string) (string, error) {
	clean := path.Base(strings.TrimSpace(name))
	if clean == "" || clean == "." || clean == "/" {
		return "", fmt.Errorf("некорректное имя файла")
	}
	return path.Join(d.spec.Dir, clean), nil
}

func (d *sftpDest) Check(ctx context.Context) error {
	cli, err := d.dial(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()

	dir := sshx.Quote(d.spec.Dir)
	probe := sshx.Quote(path.Join(d.spec.Dir, ".dockster-write-test"))
	_, err = cli.Output(ctx, fmt.Sprintf("mkdir -p %s && : > %s && rm -f %s && echo ok", dir, probe, probe))
	if err != nil {
		return fmt.Errorf("каталог %s недоступен для записи: %w", d.spec.Dir, err)
	}
	return nil
}

func (d *sftpDest) Put(ctx context.Context, name string, size int64, r io.Reader) error {
	cli, err := d.dial(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()

	if _, err := cli.Output(ctx, "mkdir -p "+sshx.Quote(d.spec.Dir)); err != nil {
		return fmt.Errorf("каталог %s: %w", d.spec.Dir, err)
	}
	target, err := d.remotePath(name)
	if err != nil {
		return err
	}
	return cli.Upload(ctx, target, r)
}

// Get держит соединение открытым до закрытия потока: закрывать его раньше нельзя,
// данные ещё идут.
func (d *sftpDest) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	target, err := d.remotePath(name)
	if err != nil {
		return nil, err
	}
	cli, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	rc, err := cli.Download(ctx, target)
	if err != nil {
		cli.Close()
		return nil, err
	}
	return &closeBoth{ReadCloser: rc, also: cli}, nil
}

type closeBoth struct {
	io.ReadCloser
	also io.Closer
}

func (c *closeBoth) Close() error {
	err := c.ReadCloser.Close()
	_ = c.also.Close()
	return err
}

// List перечисляет копии. Размер берём через wc -c: он есть в любой оболочке,
// в отличие от разных диалектов stat и ls.
func (d *sftpDest) List(ctx context.Context) ([]Artifact, error) {
	cli, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	script := fmt.Sprintf(
		`cd %s 2>/dev/null || exit 0; for f in dockster-*.tar.gz; do [ -f "$f" ] || continue; printf '%%s\t' "$f"; wc -c < "$f"; done`,
		sshx.Quote(d.spec.Dir))
	out, err := cli.Output(ctx, "sh -c "+sshx.Quote(script))
	if err != nil {
		return nil, fmt.Errorf("не удалось получить список: %w", err)
	}
	return parseListing(out), nil
}

// parseListing разбирает строки вида «имя<TAB>размер».
func parseListing(out string) []Artifact {
	var list []Artifact
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		name := parts[0]
		if !isArtifact(name) {
			continue
		}
		size, _ := strconv.ParseInt(parts[len(parts)-1], 10, 64)
		a := Artifact{Name: name, Size: size}
		if t, ok := TimeFromName(name); ok {
			a.CreatedAt = t
		}
		list = append(list, a)
	}
	return list
}

func (d *sftpDest) Delete(ctx context.Context, name string) error {
	target, err := d.remotePath(name)
	if err != nil {
		return err
	}
	cli, err := d.dial(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	_, err = cli.Output(ctx, "rm -f "+sshx.Quote(target))
	return err
}

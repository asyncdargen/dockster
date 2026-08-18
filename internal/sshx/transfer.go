package sshx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Передача файлов сделана обычными командами оболочки, а не по SFTP: подсистема
// sftp на серверах включена не всегда, а `cat`, `ls` и `rm` есть везде. Заодно
// не нужна лишняя зависимость.
//
// В отличие от Run, эти методы не подставляют sudo: копии складываются в домашний
// каталог пользователя, и лишние права тут только мешают.

// Output выполняет команду и возвращает её stdout.
func (c *Client) Output(ctx context.Context, cmd string) (string, error) {
	sess, err := c.conn.NewSession()
	if err != nil {
		return "", fmt.Errorf("сессия: %w", err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		return "", ctx.Err()
	case err := <-done:
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return stdout.String(), fmt.Errorf("%s", msg)
			}
			return stdout.String(), err
		}
	}
	return stdout.String(), nil
}

// Upload заливает поток в файл на удалённой машине.
func (c *Client) Upload(ctx context.Context, path string, r io.Reader) error {
	sess, err := c.conn.NewSession()
	if err != nil {
		return fmt.Errorf("сессия: %w", err)
	}
	defer sess.Close()

	sess.Stdin = r
	var stderr bytes.Buffer
	sess.Stderr = &stderr

	// Пишем во временный файл и переименовываем: оборванная передача не должна
	// остаться в каталоге под видом готовой копии.
	tmp := path + ".part"
	cmd := fmt.Sprintf("cat > %s && mv %s %s", Quote(tmp), Quote(tmp), Quote(path))

	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		return ctx.Err()
	case err := <-done:
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return fmt.Errorf("%s", msg)
			}
			return err
		}
	}
	return nil
}

// Download отдаёт содержимое файла потоком. Закрытие возвращённого читателя
// дожидается завершения команды на той стороне.
func (c *Client) Download(ctx context.Context, path string) (io.ReadCloser, error) {
	sess, err := c.conn.NewSession()
	if err != nil {
		return nil, fmt.Errorf("сессия: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	var stderr bytes.Buffer
	sess.Stderr = &stderr
	if err := sess.Start("cat " + Quote(path)); err != nil {
		sess.Close()
		return nil, err
	}
	return &sessionReader{r: stdout, sess: sess, stderr: &stderr}, nil
}

type sessionReader struct {
	r      io.Reader
	sess   *ssh.Session
	stderr *bytes.Buffer
}

func (s *sessionReader) Read(p []byte) (int, error) { return s.r.Read(p) }

func (s *sessionReader) Close() error {
	err := s.sess.Wait()
	_ = s.sess.Close()
	if err != nil {
		if msg := strings.TrimSpace(s.stderr.String()); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// Quote заключает значение в одинарные кавычки для оболочки.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

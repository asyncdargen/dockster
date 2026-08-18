// Package sshx — минимальный SSH-клиент: подключиться к машине, выполнить скрипт
// и построчно отдать вывод. Больше от него ничего не требуется: Dockster ходит по SSH
// ровно один раз — чтобы поставить на сервер докер и агента.
package sshx

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Способы аутентификации.
const (
	AuthPassword = "password"
	AuthKey      = "key"
	// AuthManaged — приватный ключ самой панели: публичную часть пользователь
	// кладёт на сервер заранее (например, при заказе машины).
	AuthManaged = "managed"
)

// Target — куда и под кем подключаться.
type Target struct {
	Host       string
	Port       int
	User       string
	Password   string
	PrivateKey string
	Passphrase string
}

// Client — установленное соединение.
type Client struct {
	conn *ssh.Client
	// HostKey — отпечаток ключа сервера; показываем его в логе, чтобы подключение
	// можно было сверить глазами.
	HostKey string
	root    bool
	pass    string
}

// Dial подключается к машине.
func Dial(ctx context.Context, t Target) (*Client, error) {
	host := strings.TrimSpace(t.Host)
	if host == "" {
		return nil, fmt.Errorf("не указан адрес машины")
	}
	user := strings.TrimSpace(t.User)
	if user == "" {
		user = "root"
	}
	port := t.Port
	if port <= 0 {
		port = 22
	}

	var auth []ssh.AuthMethod
	if key := strings.TrimSpace(t.PrivateKey); key != "" {
		signer, err := parseKey(key, t.Passphrase)
		if err != nil {
			return nil, err
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if t.Password != "" {
		auth = append(auth, ssh.Password(t.Password))
		// Часть серверов спрашивает пароль через keyboard-interactive.
		auth = append(auth, ssh.KeyboardInteractive(
			func(name, instruction string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = t.Password
				}
				return answers, nil
			}))
	}
	if len(auth) == 0 {
		return nil, fmt.Errorf("укажите пароль или приватный ключ")
	}

	cli := &Client{root: user == "root", pass: t.Password}
	cfg := &ssh.ClientConfig{
		User: user,
		Auth: auth,
		// Ключ сервера не проверяем: машина, как правило, только что создана и
		// в известных ещё не значится. Отпечаток отдаём наружу — его видно в логе.
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			cli.HostKey = ssh.FingerprintSHA256(key)
			return nil
		},
		Timeout: 20 * time.Second,
	}

	dialer := net.Dialer{Timeout: 20 * time.Second}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("не удалось подключиться к %s: %w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("не удалось войти на %s: %w", addr, err)
	}
	cli.conn = ssh.NewClient(c, chans, reqs)
	return cli, nil
}

func parseKey(key, passphrase string) (ssh.Signer, error) {
	if passphrase != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("приватный ключ не читается: %w", err)
		}
		return signer, nil
	}
	signer, err := ssh.ParsePrivateKey([]byte(key))
	if err != nil {
		return nil, fmt.Errorf("приватный ключ не читается: %w", err)
	}
	return signer, nil
}

func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// Run выполняет скрипт на машине, отдавая вывод построчно.
// Не-root получает sudo: без прав root ни докер поставить, ни контейнер запустить.
func (c *Client) Run(ctx context.Context, script string, onLog func(string)) error {
	sess, err := c.conn.NewSession()
	if err != nil {
		return fmt.Errorf("сессия: %w", err)
	}
	defer sess.Close()

	stdin := script
	cmd := "sh -s"
	if !c.root {
		if c.pass != "" {
			// sudo прочитает пароль из stdin, скрипт идёт следом.
			cmd = "sudo -S -p '' sh -s"
			stdin = c.pass + "\n" + script
		} else {
			cmd = "sudo -n sh -s"
		}
	}
	sess.Stdin = strings.NewReader(stdin)

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return err
	}
	if err := sess.Start(cmd); err != nil {
		return fmt.Errorf("запуск команды: %w", err)
	}

	var wg sync.WaitGroup
	var tail bytes.Buffer
	var mu sync.Mutex
	pump := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			mu.Lock()
			if tail.Len() < 8<<10 {
				tail.WriteString(line + "\n")
			}
			mu.Unlock()
			if onLog != nil && line != "" {
				onLog(line)
			}
		}
	}
	wg.Add(2)
	go pump(stdout)
	go pump(stderr)

	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()

	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		return ctx.Err()
	case err := <-done:
		wg.Wait()
		if err != nil {
			mu.Lock()
			last := lastLine(tail.String())
			mu.Unlock()
			if last != "" {
				return fmt.Errorf("%v: %s", err, last)
			}
			return err
		}
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if v := strings.TrimSpace(lines[i]); v != "" {
			return v
		}
	}
	return ""
}

// GenerateKey создаёт ключевую пару ed25519: приватную в формате OpenSSH,
// публичную — строкой для authorized_keys.
func GenerateKey(comment string) (privateKey, publicKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	if comment != "" {
		authorized += " " + comment
	}
	return string(pem.EncodeToMemory(block)), authorized, nil
}

// Fingerprint возвращает отпечаток публичного ключа в формате SHA256:…
func Fingerprint(authorizedKey string) string {
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(pk)
}

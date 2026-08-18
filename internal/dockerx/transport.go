package dockerx

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Минимальный клиент Docker Engine API поверх unix-сокета или TCP.
// Сознательно не используем официальный SDK: он тянет десятки зависимостей (otel, protobuf, gogo),
// а нам нужен полтора десятка эндпоинтов.

// maxAPIVersion — самая новая версия API, с которой мы умеем работать.
// Реальная версия согласуется с демоном при подключении.
const maxAPIVersion = "1.48"

type Client struct {
	http    *http.Client
	base    string // например http://docker или http://127.0.0.1:2375
	host    string
	version string // согласованная версия API, например "1.44"
}

// New создаёт клиент. host — DOCKER_HOST (пусто → unix:///var/run/docker.sock).
func New(host string) (*Client, error) {
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	c := &Client{host: host}

	switch {
	case strings.HasPrefix(host, "unix://"):
		sock := strings.TrimPrefix(host, "unix://")
		c.http = &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", sock)
				},
				MaxIdleConns:    16,
				IdleConnTimeout: 60 * time.Second,
			},
		}
		c.base = "http://docker"
	case strings.HasPrefix(host, "tcp://"), strings.HasPrefix(host, "http://"):
		u := strings.TrimPrefix(strings.TrimPrefix(host, "tcp://"), "http://")
		c.http = &http.Client{Transport: &http.Transport{MaxIdleConns: 16}}
		c.base = "http://" + strings.TrimSuffix(u, "/")
	default:
		return nil, fmt.Errorf("неподдерживаемый DOCKER_HOST: %s", host)
	}
	c.version = maxAPIVersion
	c.negotiate()
	return c, nil
}

func (c *Client) Close() error { return nil }

// APIVersion возвращает согласованную версию Docker API.
func (c *Client) APIVersion() string { return c.version }

// negotiate подбирает версию API, которую понимают и клиент, и демон.
// Docker 29 отказывается обслуживать запросы старее MinAPIVersion (1.44).
func (c *Client) negotiate() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/version", nil)
	if err != nil {
		return
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var v struct {
		APIVersion    string `json:"ApiVersion"`
		MinAPIVersion string `json:"MinAPIVersion"`
	}
	if json.NewDecoder(resp.Body).Decode(&v) != nil {
		return
	}
	chosen := maxAPIVersion
	if v.APIVersion != "" && versionLess(v.APIVersion, chosen) {
		chosen = v.APIVersion
	}
	if v.MinAPIVersion != "" && versionLess(chosen, v.MinAPIVersion) {
		chosen = v.MinAPIVersion
	}
	c.version = chosen
}

// versionLess сравнивает версии вида "1.44".
func versionLess(a, b string) bool {
	pa, pb := strings.SplitN(a, ".", 2), strings.SplitN(b, ".", 2)
	for i := 0; i < 2; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func (c *Client) url(path string, q url.Values) string {
	u := c.base + "/v" + c.version + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

type apiError struct {
	Message string `json:"message"`
}

func (c *Client) request(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, q), rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var ae apiError
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &ae) == nil && ae.Message != "" {
			msg = ae.Message
		}
		return nil, &HTTPError{Code: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

type HTTPError struct {
	Code    int
	Message string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("docker: %d %s", e.Code, e.Message) }

// IsNotFound — удобная проверка отсутствия объекта.
func IsNotFound(err error) bool {
	var he *HTTPError
	if e, ok := err.(*HTTPError); ok {
		he = e
	}
	return he != nil && he.Code == http.StatusNotFound
}

// get выполняет запрос и разбирает JSON-ответ.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	resp, err := c.request(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// post выполняет POST; out может быть nil.
func (c *Client) post(ctx context.Context, path string, q url.Values, body, out any) error {
	resp, err := c.request(ctx, http.MethodPost, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) delete(ctx context.Context, path string, q url.Values) error {
	resp, err := c.request(ctx, http.MethodDelete, path, q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// stream возвращает «сырой» поток (логи, события, stats) — закрывать вызывающему.
func (c *Client) stream(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
	resp, err := c.request(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// ---------------------------------------------------------------- демультиплексор логов

// DemuxReader разбирает мультиплексированный поток docker (8-байтный заголовок кадра).
// Если контейнер запущен с TTY, поток сырой — это определяется автоматически по первому байту.
type DemuxReader struct {
	src    io.Reader
	buf    []byte
	raw    bool
	probed bool
}

func NewDemuxReader(r io.Reader) *DemuxReader { return &DemuxReader{src: r} }

// Frame — один кадр вывода.
type Frame struct {
	Stream string // stdout | stderr
	Data   []byte
}

// Next читает следующий кадр. При TTY-режиме возвращает произвольные куски как stdout.
func (d *DemuxReader) Next() (*Frame, error) {
	if d.raw {
		buf := make([]byte, 8192)
		n, err := d.src.Read(buf)
		if n > 0 {
			return &Frame{Stream: "stdout", Data: buf[:n]}, nil
		}
		return nil, err
	}

	var hdr [8]byte
	if _, err := io.ReadFull(d.src, hdr[:]); err != nil {
		return nil, err
	}
	// Валидный заголовок: первый байт 0..2, следующие три — нули.
	if hdr[0] > 2 || hdr[1] != 0 || hdr[2] != 0 || hdr[3] != 0 {
		// Похоже на TTY-поток: отдаём прочитанное как есть и переключаемся в raw.
		d.raw = true
		return &Frame{Stream: "stdout", Data: append([]byte{}, hdr[:]...)}, nil
	}
	size := binary.BigEndian.Uint32(hdr[4:])
	if size > 16<<20 {
		return nil, fmt.Errorf("некорректный размер кадра: %d", size)
	}
	if cap(d.buf) < int(size) {
		d.buf = make([]byte, size)
	}
	data := d.buf[:size]
	if _, err := io.ReadFull(d.src, data); err != nil {
		return nil, err
	}
	stream := "stdout"
	if hdr[0] == 2 {
		stream = "stderr"
	}
	return &Frame{Stream: stream, Data: append([]byte{}, data...)}, nil
}

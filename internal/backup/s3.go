package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// s3Dest — S3 и всё, что говорит на его языке (minio, R2, Backblaze).
type s3Dest struct {
	spec   Spec
	base   *url.URL
	region string
	client *http.Client
}

func newS3(spec Spec) (*s3Dest, error) {
	region := strings.TrimSpace(spec.Region)
	if region == "" {
		region = "us-east-1"
	}
	endpoint := strings.TrimSpace(spec.Endpoint)
	if endpoint == "" {
		endpoint = "https://s3." + region + ".amazonaws.com"
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(strings.TrimSuffix(endpoint, "/"))
	if err != nil {
		return nil, fmt.Errorf("некорректный endpoint: %w", err)
	}
	return &s3Dest{
		spec:   spec,
		base:   u,
		region: region,
		// Таймаута на весь запрос нет: копия может заливаться десятки минут,
		// а отменяется всё через контекст.
		client: &http.Client{},
	}, nil
}

// key возвращает полный ключ объекта с учётом префикса.
func (d *s3Dest) key(name string) string {
	prefix := strings.Trim(strings.TrimSpace(d.spec.Prefix), "/")
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
}

// objectURL строит адрес объекта. path-style (endpoint/bucket/key) нужен minio и
// подобным, virtual-hosted (bucket.endpoint/key) — самому S3.
func (d *s3Dest) objectURL(key string) *url.URL {
	u := *d.base
	if d.spec.PathStyle {
		u.Path = "/" + d.spec.Bucket
		if key != "" {
			u.Path += "/" + key
		}
		u.RawPath = "/" + uriEscape(d.spec.Bucket)
		if key != "" {
			u.RawPath += "/" + escapeKeyPath(key)
		}
		return &u
	}
	u.Host = d.spec.Bucket + "." + u.Host
	u.Path = "/" + key
	u.RawPath = "/" + escapeKeyPath(key)
	return &u
}

func (d *s3Dest) sign(req *http.Request, payloadHash string) {
	SignV4(req, d.spec.AccessKey, d.spec.SecretKey, d.region, "s3", payloadHash, time.Now())
}

// do отправляет подписанный запрос и разбирает ошибку S3, если она пришла.
func (d *s3Dest) do(req *http.Request, payloadHash string) (*http.Response, error) {
	d.sign(req, payloadHash)
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("хранилище недоступно: %w", err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return nil, fmt.Errorf("S3 ответил %d: %s", resp.StatusCode, s3ErrorText(body))
	}
	return resp, nil
}

// s3ErrorText вытаскивает человекочитаемое сообщение из XML-ошибки.
func s3ErrorText(body []byte) string {
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if err := xml.Unmarshal(body, &e); err == nil && e.Code != "" {
		if e.Message != "" {
			return e.Code + ": " + e.Message
		}
		return e.Code
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "пустой ответ"
	}
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return text
}

func (d *s3Dest) Check(ctx context.Context) error {
	// Одного объекта достаточно, чтобы понять: bucket есть и ключи подходят.
	_, err := d.listObjects(ctx, 1)
	return err
}

func (d *s3Dest) Put(ctx context.Context, name string, size int64, r io.Reader) error {
	hash := unsignedBody
	// Файл можно прочитать дважды: сначала посчитать хеш, потом отправить.
	// Подписанное тело надёжнее — часть совместимых хранилищ не принимает UNSIGNED.
	if seeker, ok := r.(io.ReadSeeker); ok {
		sum := sha256.New()
		if _, err := io.Copy(sum, seeker); err != nil {
			return err
		}
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			return err
		}
		hash = hex.EncodeToString(sum.Sum(nil))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, d.objectURL(d.key(name)).String(), r)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/gzip")

	resp, err := d.do(req, hash)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return nil
}

func (d *s3Dest) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.objectURL(d.key(name)).String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.do(req, hashHex(nil))
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (d *s3Dest) Delete(ctx context.Context, name string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, d.objectURL(d.key(name)).String(), nil)
	if err != nil {
		return err
	}
	resp, err := d.do(req, hashHex(nil))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return nil
}

func (d *s3Dest) List(ctx context.Context) ([]Artifact, error) {
	return d.listObjects(ctx, 0)
}

// listObjects обходит ListObjectsV2 постранично; max > 0 ограничивает выборку.
func (d *s3Dest) listObjects(ctx context.Context, max int) ([]Artifact, error) {
	var out []Artifact
	token := ""
	for {
		u := d.objectURL("")
		q := url.Values{}
		q.Set("list-type", "2")
		if prefix := strings.Trim(strings.TrimSpace(d.spec.Prefix), "/"); prefix != "" {
			q.Set("prefix", prefix+"/")
		}
		if max > 0 {
			q.Set("max-keys", fmt.Sprint(max))
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u.RawQuery = q.Encode()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		resp, err := d.do(req, hashHex(nil))
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}

		var page struct {
			IsTruncated bool   `xml:"IsTruncated"`
			NextToken   string `xml:"NextContinuationToken"`
			Contents    []struct {
				Key          string    `xml:"Key"`
				Size         int64     `xml:"Size"`
				LastModified time.Time `xml:"LastModified"`
			} `xml:"Contents"`
		}
		if err := xml.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("ответ хранилища не разобран: %w", err)
		}
		for _, c := range page.Contents {
			name := c.Key
			if i := strings.LastIndex(name, "/"); i >= 0 {
				name = name[i+1:]
			}
			if !isArtifact(name) {
				continue
			}
			a := Artifact{Name: name, Size: c.Size, CreatedAt: c.LastModified.UTC()}
			if t, ok := TimeFromName(name); ok {
				a.CreatedAt = t
			}
			out = append(out, a)
		}
		if !page.IsTruncated || page.NextToken == "" || max > 0 {
			return out, nil
		}
		token = page.NextToken
	}
}

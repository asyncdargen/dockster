package cloudflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// ConfigFileName — имя файла конфигурации cloudflared.
	ConfigFileName = "config.yml"
	// CredentialsFileName — имя файла с учётными данными туннеля.
	CredentialsFileName = "credentials.json"

	// DefaultCredentialsPath — путь к credentials.json внутри контейнера cloudflared.
	DefaultCredentialsPath = "/etc/cloudflared/credentials.json"
	// DefaultMetricsAddr — адрес metrics-эндпоинта cloudflared.
	DefaultMetricsAddr = "0.0.0.0:2000"
	// DefaultLogLevel — уровень логирования по умолчанию.
	DefaultLogLevel = "info"

	// CatchAllService — обязательное завершающее правило ingress.
	CatchAllService = "http_status:404"
)

// Route — одно правило маршрутизации туннеля.
type Route struct {
	Hostname string // app.example.com
	Path     string // "" или "/api"
	Service  string // итоговый URL: http://target:8080
}

// IngressOptions — параметры генерации config.yml.
type IngressOptions struct {
	TunnelID        string
	CredentialsFile string         // путь внутри контейнера cloudflared
	MetricsAddr     string         // "0.0.0.0:2000"
	LogLevel        string         // "info"
	OriginRequest   map[string]any // опционально: connectTimeout, noTLSVerify и пр.
}

// ingressRule — правило в порядке полей, ожидаемом cloudflared.
type ingressRule struct {
	Hostname string `yaml:"hostname,omitempty"`
	Path     string `yaml:"path,omitempty"`
	Service  string `yaml:"service"`
}

type tunnelConfig struct {
	Tunnel          string         `yaml:"tunnel"`
	CredentialsFile string         `yaml:"credentials-file"`
	Metrics         string         `yaml:"metrics,omitempty"`
	LogLevel        string         `yaml:"loglevel,omitempty"`
	NoAutoupdate    bool           `yaml:"no-autoupdate"`
	OriginRequest   map[string]any `yaml:"originRequest,omitempty"`
	Ingress         []ingressRule  `yaml:"ingress"`
}

// BuildConfig собирает config.yml для cloudflared. Последним правилом всегда
// добавляется catch-all http_status:404.
func BuildConfig(opts IngressOptions, routes []Route) ([]byte, error) {
	if strings.TrimSpace(opts.TunnelID) == "" {
		return nil, errors.New("cloudflare: не задан TunnelID")
	}

	cfg := tunnelConfig{
		Tunnel:          strings.TrimSpace(opts.TunnelID),
		CredentialsFile: firstNonEmpty(opts.CredentialsFile, DefaultCredentialsPath),
		Metrics:         firstNonEmpty(opts.MetricsAddr, DefaultMetricsAddr),
		LogLevel:        firstNonEmpty(opts.LogLevel, DefaultLogLevel),
		NoAutoupdate:    true,
		OriginRequest:   opts.OriginRequest,
	}

	for _, r := range sortRoutes(routes) {
		host := normalizeHost(r.Hostname)
		if err := ValidateHostname(host); err != nil {
			return nil, err
		}
		svc := strings.TrimSpace(r.Service)
		if svc == "" {
			return nil, fmt.Errorf("cloudflare: маршрут %s: пустой service", host)
		}
		cfg.Ingress = append(cfg.Ingress, ingressRule{
			Hostname: host,
			Path:     normalizePath(r.Path),
			Service:  svc,
		})
	}
	cfg.Ingress = append(cfg.Ingress, ingressRule{Service: CatchAllService})

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("cloudflare: сериализация config.yml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("cloudflare: сериализация config.yml: %w", err)
	}
	return buf.Bytes(), nil
}

// WriteFiles атомарно пишет config.yml и (если creds != nil) credentials.json
// в каталог dir с правами 0600.
func WriteFiles(dir string, opts IngressOptions, routes []Route, creds *Credentials) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("cloudflare: не задан каталог для конфигурации")
	}

	data, err := BuildConfig(opts, routes)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cloudflare: создание каталога %s: %w", dir, err)
	}
	if err := writeFileAtomic(filepath.Join(dir, ConfigFileName), data, 0o600); err != nil {
		return err
	}

	if creds != nil {
		raw, err := json.MarshalIndent(creds, "", "  ")
		if err != nil {
			return fmt.Errorf("cloudflare: сериализация credentials.json: %w", err)
		}
		if err := writeFileAtomic(filepath.Join(dir, CredentialsFileName), raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// writeFileAtomic пишет во временный файл в том же каталоге и переименовывает.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("cloudflare: временный файл в %s: %w", dir, err)
	}
	tmp := f.Name()

	cleanup := func(cause error) error {
		f.Close()
		os.Remove(tmp)
		return cause
	}

	if err := f.Chmod(perm); err != nil {
		return cleanup(fmt.Errorf("cloudflare: chmod %s: %w", tmp, err))
	}
	if _, err := f.Write(data); err != nil {
		return cleanup(fmt.Errorf("cloudflare: запись %s: %w", tmp, err))
	}
	if err := f.Sync(); err != nil {
		return cleanup(fmt.Errorf("cloudflare: sync %s: %w", tmp, err))
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cloudflare: закрытие %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cloudflare: переименование в %s: %w", path, err)
	}
	return nil
}

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidateHostname проверяет, что h — корректный FQDN (допускается ведущая
// метка "*" для wildcard-маршрутов).
func ValidateHostname(h string) error {
	s := normalizeHost(h)
	if s == "" {
		return errors.New("cloudflare: пустое имя хоста")
	}
	if len(s) > 253 {
		return fmt.Errorf("cloudflare: имя хоста длиннее 253 символов: %q", h)
	}
	if strings.ContainsAny(s, "/:?#@\\ \t") {
		return fmt.Errorf("cloudflare: недопустимые символы в имени хоста: %q", h)
	}

	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return fmt.Errorf("cloudflare: имя хоста должно быть FQDN: %q", h)
	}
	for i, l := range labels {
		if i == 0 && l == "*" {
			continue
		}
		if l == "" {
			return fmt.Errorf("cloudflare: пустая метка в имени хоста: %q", h)
		}
		if len(l) > 63 {
			return fmt.Errorf("cloudflare: метка %q длиннее 63 символов", l)
		}
		if !labelRe.MatchString(l) {
			return fmt.Errorf("cloudflare: некорректная метка %q в %q", l, h)
		}
	}
	if isAllDigits(labels[len(labels)-1]) {
		return fmt.Errorf("cloudflare: некорректный домен верхнего уровня в %q", h)
	}
	return nil
}

// sortRoutes стабильно упорядочивает маршруты: порядок хостов сохраняется,
// внутри одного хоста более специфичные (с path) идут раньше.
func sortRoutes(routes []Route) []Route {
	out := make([]Route, len(routes))
	copy(out, routes)

	order := make(map[string]int, len(out))
	for i, r := range out {
		h := normalizeHost(r.Hostname)
		if _, ok := order[h]; !ok {
			order[h] = i
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		hi, hj := normalizeHost(out[i].Hostname), normalizeHost(out[j].Hostname)
		if hi != hj {
			return order[hi] < order[hj]
		}
		pi, pj := normalizePath(out[i].Path), normalizePath(out[j].Path)
		if (pi == "") != (pj == "") {
			return pi != "" // маршрут без path — последний в группе
		}
		return len(pi) > len(pj)
	})
	return out
}

// normalizePath приводит path к виду "/api"; регулярные выражения (^...) не трогаем.
func normalizePath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" || s == "/" {
		return ""
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "^") {
		return s
	}
	return "/" + s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

package cloudflare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// parsedConfig — разбор сгенерированного config.yml для проверок.
type parsedConfig struct {
	Tunnel          string `yaml:"tunnel"`
	CredentialsFile string `yaml:"credentials-file"`
	Metrics         string `yaml:"metrics"`
	LogLevel        string `yaml:"loglevel"`
	NoAutoupdate    bool   `yaml:"no-autoupdate"`
	OriginRequest   map[string]any
	Ingress         []struct {
		Hostname string `yaml:"hostname"`
		Path     string `yaml:"path"`
		Service  string `yaml:"service"`
	} `yaml:"ingress"`
}

func parseConfig(t *testing.T, data []byte) parsedConfig {
	t.Helper()
	var cfg parsedConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("разбор config.yml: %v\n%s", err, data)
	}
	return cfg
}

func TestBuildConfigDefaults(t *testing.T) {
	data, err := BuildConfig(IngressOptions{TunnelID: "tun-1"}, nil)
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	cfg := parseConfig(t, data)

	if cfg.Tunnel != "tun-1" {
		t.Errorf("tunnel = %q", cfg.Tunnel)
	}
	if cfg.CredentialsFile != DefaultCredentialsPath {
		t.Errorf("credentials-file = %q", cfg.CredentialsFile)
	}
	if cfg.Metrics != DefaultMetricsAddr {
		t.Errorf("metrics = %q", cfg.Metrics)
	}
	if cfg.LogLevel != DefaultLogLevel {
		t.Errorf("loglevel = %q", cfg.LogLevel)
	}
	if !cfg.NoAutoupdate {
		t.Error("no-autoupdate должен быть true")
	}
	// Пустой список маршрутов → только catch-all.
	if len(cfg.Ingress) != 1 || cfg.Ingress[0].Service != CatchAllService || cfg.Ingress[0].Hostname != "" {
		t.Fatalf("ingress = %+v", cfg.Ingress)
	}
}

func TestBuildConfigOrderAndCatchAll(t *testing.T) {
	routes := []Route{
		{Hostname: "app.example.com", Service: "http://web:8080"},
		{Hostname: "api.example.com", Service: "http://api:3000"},
		{Hostname: "app.example.com", Path: "/api", Service: "http://backend:9000"},
		{Hostname: "APP.example.com.", Path: "/api/v2/long", Service: "http://v2:9001"},
	}

	data, err := BuildConfig(IngressOptions{TunnelID: "tun-1"}, routes)
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	cfg := parseConfig(t, data)

	if len(cfg.Ingress) != 5 {
		t.Fatalf("ожидалось 5 правил, получено %d: %+v", len(cfg.Ingress), cfg.Ingress)
	}

	type key struct{ host, path, svc string }
	got := make([]key, 0, len(cfg.Ingress))
	for _, r := range cfg.Ingress {
		got = append(got, key{r.Hostname, r.Path, r.Service})
	}
	want := []key{
		{"app.example.com", "/api/v2/long", "http://v2:9001"}, // более длинный path — раньше
		{"app.example.com", "/api", "http://backend:9000"},
		{"app.example.com", "", "http://web:8080"}, // без path — последний в группе хоста
		{"api.example.com", "", "http://api:3000"}, // порядок хостов сохранён
		{"", "", CatchAllService},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("правило %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// catch-all обязан быть последним и без hostname.
	if !strings.HasSuffix(strings.TrimSpace(string(data)), "- service: "+CatchAllService) {
		t.Errorf("config не заканчивается catch-all:\n%s", data)
	}
	// У правил без path ключ path вообще не выводится.
	if strings.Count(string(data), "path:") != 2 {
		t.Errorf("лишние ключи path:\n%s", data)
	}
}

func TestBuildConfigOptions(t *testing.T) {
	opts := IngressOptions{
		TunnelID:        "tun-2",
		CredentialsFile: "/data/creds.json",
		MetricsAddr:     "127.0.0.1:9999",
		LogLevel:        "debug",
		OriginRequest:   map[string]any{"connectTimeout": "30s", "noTLSVerify": true},
	}
	data, err := BuildConfig(opts, []Route{{Hostname: "a.example.com", Path: "api", Service: "http://x:1"}})
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	cfg := parseConfig(t, data)

	if cfg.CredentialsFile != "/data/creds.json" || cfg.Metrics != "127.0.0.1:9999" || cfg.LogLevel != "debug" {
		t.Fatalf("опции не применились: %+v", cfg)
	}
	if !strings.Contains(string(data), "originRequest:") || !strings.Contains(string(data), "noTLSVerify: true") {
		t.Fatalf("originRequest отсутствует:\n%s", data)
	}
	// path без ведущего слэша нормализуется.
	if cfg.Ingress[0].Path != "/api" {
		t.Fatalf("path = %q", cfg.Ingress[0].Path)
	}
}

func TestBuildConfigErrors(t *testing.T) {
	if _, err := BuildConfig(IngressOptions{}, nil); err == nil {
		t.Error("ожидалась ошибка при пустом TunnelID")
	}
	if _, err := BuildConfig(IngressOptions{TunnelID: "t"}, []Route{{Hostname: "bad host", Service: "http://x:1"}}); err == nil {
		t.Error("ожидалась ошибка при некорректном hostname")
	}
	if _, err := BuildConfig(IngressOptions{TunnelID: "t"}, []Route{{Hostname: "a.example.com"}}); err == nil {
		t.Error("ожидалась ошибка при пустом service")
	}
}

func TestValidateHostname(t *testing.T) {
	valid := []string{
		"example.com",
		"app.example.com",
		"a-b.sub.example.co.uk",
		"APP.Example.COM",
		"app.example.com.",
		"*.example.com",
		"x1.example.com",
	}
	for _, h := range valid {
		if err := ValidateHostname(h); err != nil {
			t.Errorf("ValidateHostname(%q) = %v, ожидался nil", h, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"localhost",              // не FQDN
		"app..example.com",       // пустая метка
		"-app.example.com",       // метка начинается с дефиса
		"app-.example.com",       // метка заканчивается дефисом
		"app.example.com/api",    // путь
		"http://app.example.com", // схема
		"app.example.com:8080",   // порт
		"app_1.example.com",      // подчёркивание
		"1.2.3.4",                // IP, а не имя
		strings.Repeat("a", 64) + ".example.com",
		strings.Repeat("a.", 130) + "com",
	}
	for _, h := range invalid {
		if err := ValidateHostname(h); err == nil {
			t.Errorf("ValidateHostname(%q) = nil, ожидалась ошибка", h)
		}
	}
}

func TestWriteFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cloudflared")
	opts := IngressOptions{TunnelID: "tun-3"}
	routes := []Route{{Hostname: "app.example.com", Service: "http://web:8080"}}
	creds := &Credentials{
		AccountTag:   "a1",
		TunnelID:     "tun-3",
		TunnelName:   "dockster",
		TunnelSecret: "c2VjcmV0",
	}

	if err := WriteFiles(dir, opts, routes, creds); err != nil {
		t.Fatalf("WriteFiles: %v", err)
	}

	for _, name := range []string{ConfigFileName, CredentialsFileName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s: права %o, want 600", name, perm)
		}
	}

	raw, err := os.ReadFile(filepath.Join(dir, ConfigFileName))
	if err != nil {
		t.Fatalf("чтение config.yml: %v", err)
	}
	cfg := parseConfig(t, raw)
	if cfg.Tunnel != "tun-3" || len(cfg.Ingress) != 2 {
		t.Fatalf("config.yml: %+v", cfg)
	}

	credRaw, err := os.ReadFile(filepath.Join(dir, CredentialsFileName))
	if err != nil {
		t.Fatalf("чтение credentials.json: %v", err)
	}
	var back Credentials
	if err := json.Unmarshal(credRaw, &back); err != nil {
		t.Fatalf("разбор credentials.json: %v", err)
	}
	if back != *creds {
		t.Fatalf("credentials = %+v, want %+v", back, *creds)
	}

	// Повторная запись перезаписывает файлы и не оставляет временных.
	if err := WriteFiles(dir, opts, nil, nil); err != nil {
		t.Fatalf("повторный WriteFiles: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 2 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("в каталоге остались лишние файлы: %v", names)
	}
}

func TestWriteFilesWithoutCredentials(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFiles(dir, IngressOptions{TunnelID: "tun-4"}, nil, nil); err != nil {
		t.Fatalf("WriteFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, CredentialsFileName)); !os.IsNotExist(err) {
		t.Fatalf("credentials.json не должен создаваться: %v", err)
	}
}

func TestSortRoutesDoesNotMutateInput(t *testing.T) {
	routes := []Route{
		{Hostname: "a.example.com", Service: "http://a:1"},
		{Hostname: "a.example.com", Path: "/x", Service: "http://b:2"},
	}
	orig := append([]Route(nil), routes...)

	if _, err := BuildConfig(IngressOptions{TunnelID: "t"}, routes); err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	for i := range orig {
		if routes[i] != orig[i] {
			t.Fatalf("входной срез изменён: %+v", routes)
		}
	}
}

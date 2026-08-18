package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Version — версия приложения, подставляется линкером.
var Version = "1.0.0"

// Роли узла. Отличие мастера от агента — только в этом значении: код один и тот же.
const (
	RoleMaster = "master"
	RoleAgent  = "agent"
)

type Config struct {
	// Listen — адрес HTTP-сервера.
	Listen string
	// DataDir — корень данных. ВАЖНО: путь должен совпадать с путём на хосте,
	// иначе compose-файлы с относительными bind-mount'ами не разрешатся докер-демоном.
	DataDir string
	// DockerHost — endpoint docker API.
	DockerHost string
	// SharedNetwork — имя общей сети для всех пространств.
	SharedNetwork string
	// CloudflaredImage — образ для туннеля.
	CloudflaredImage string
	// WireGuardImage — образ для приватной сети между узлами.
	WireGuardImage string
	// Role — master (веб-интерфейс и оркестрация) или agent (только исполнение команд).
	Role string
	// AgentToken — общий секрет, по которому мастер обращается к агенту.
	AgentToken string
	// MasterURL — адрес мастера, подсказка для агента (используется в логах и подсказках UI).
	MasterURL string
	// SessionTTLHours — время жизни сессии.
	SessionTTLHours int
	// TrustProxy — доверять X-Forwarded-* заголовкам.
	TrustProxy bool
	// RoleFromFile означает, что роль пришла из role.json, а не из окружения.
	RoleFromFile bool
}

func Load() Config {
	c := Config{
		Listen:           env("DOCKSTER_LISTEN", ":8080"),
		DataDir:          env("DOCKSTER_DATA", "/data"),
		DockerHost:       env("DOCKER_HOST", ""),
		SharedNetwork:    env("DOCKSTER_SHARED_NETWORK", "dockster_shared"),
		CloudflaredImage: env("DOCKSTER_CLOUDFLARED_IMAGE", "cloudflare/cloudflared:latest"),
		WireGuardImage:   env("DOCKSTER_WIREGUARD_IMAGE", "lscr.io/linuxserver/wireguard:latest"),
		Role:             strings.ToLower(env("DOCKSTER_ROLE", "master")),
		AgentToken:       env("DOCKSTER_AGENT_TOKEN", ""),
		MasterURL:        env("DOCKSTER_MASTER_URL", ""),
		SessionTTLHours:  envInt("DOCKSTER_SESSION_TTL_HOURS", 24*14),
		TrustProxy:       env("DOCKSTER_TRUST_PROXY", "") != "",
	}
	if c.Role != "agent" {
		c.Role = "master"
	}
	if abs, err := filepath.Abs(c.DataDir); err == nil {
		c.DataDir = abs
	}
	// Роль, записанная в каталог данных, важнее переменных окружения: так узел
	// переключается между мастером и агентом обычным перезапуском контейнера,
	// без пересоздания с другим env.
	if ov, ok := ReadRole(c.DataDir); ok {
		c.Role = ov.Role
		if ov.AgentToken != "" {
			c.AgentToken = ov.AgentToken
		}
		if ov.MasterURL != "" {
			c.MasterURL = ov.MasterURL
		}
		// Панель могла слушать не тот порт, что задан в окружении, — и именно он
		// проброшен наружу. Агент должен занять то же место, иначе мастер его не найдёт.
		if ov.Listen != "" {
			c.Listen = ov.Listen
		}
		c.RoleFromFile = true
	}
	return c
}

// RoleOverride — роль узла, записанная в каталог данных.
type RoleOverride struct {
	Role       string    `json:"role"`
	AgentToken string    `json:"agent_token"`
	MasterURL  string    `json:"master_url"`
	Listen     string    `json:"listen"`
	UpdatedAt  time.Time `json:"updated_at"`
	Note       string    `json:"note"`
}

// RolePath — файл с ролью узла.
func RolePath(dataDir string) string { return filepath.Join(dataDir, "role.json") }

// ReadRole читает роль из каталога данных.
func ReadRole(dataDir string) (RoleOverride, bool) {
	raw, err := os.ReadFile(RolePath(dataDir))
	if err != nil {
		return RoleOverride{}, false
	}
	var ov RoleOverride
	if json.Unmarshal(raw, &ov) != nil {
		return RoleOverride{}, false
	}
	ov.Role = strings.ToLower(strings.TrimSpace(ov.Role))
	if ov.Role != "master" && ov.Role != "agent" {
		return RoleOverride{}, false
	}
	return ov, true
}

// WriteRole сохраняет роль узла. Файл пишется атомарно: узел может перезапуститься
// в любой момент, и половинчатая запись оставила бы его без роли.
func WriteRole(dataDir string, ov RoleOverride) error {
	ov.UpdatedAt = time.Now()
	raw, err := json.MarshalIndent(ov, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	tmp := RolePath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, RolePath(dataDir))
}

func (c Config) SpacesDir() string    { return filepath.Join(c.DataDir, "spaces") }
func (c Config) DBPath() string       { return filepath.Join(c.DataDir, "dockster.db") }
func (c Config) TunnelDir() string    { return filepath.Join(c.DataDir, "cloudflared") }
func (c Config) WireGuardDir() string { return filepath.Join(c.DataDir, "wireguard") }

func (c Config) IsAgent() bool { return c.Role == "agent" }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

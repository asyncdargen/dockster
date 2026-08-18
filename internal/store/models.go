package store

import (
	"encoding/json"
	"time"
)

// EnvVar — переменная окружения. Secret означает, что значение маскируется в API-ответах списков.
// Выключенная переменная (Enabled=false) хранится, но никуда не передаётся — в редакторе
// списком она выглядит закомментированной строкой.
type EnvVar struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Secret  bool   `json:"secret"`
	Enabled bool   `json:"enabled"`
}

// UnmarshalJSON нужен из-за записей, сделанных до появления флага: там ключа нет,
// и молчаливый false выключил бы все переменные разом.
func (v *EnvVar) UnmarshalJSON(b []byte) error {
	var w struct {
		Key     string `json:"key"`
		Value   string `json:"value"`
		Secret  bool   `json:"secret"`
		Enabled *bool  `json:"enabled"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	v.Key, v.Value, v.Secret = w.Key, w.Value, w.Secret
	v.Enabled = w.Enabled == nil || *w.Enabled
	return nil
}

type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type Space struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Slug           string    `json:"slug"`
	Description    string    `json:"description"`
	Env            []EnvVar  `json:"env"`
	Networks       []string  `json:"networks"`
	AttachNetworks bool      `json:"attach_networks"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`

	// Вычисляемые поля (не хранятся)
	StacksCount int `json:"stacks_count,omitempty"`
	Running     int `json:"running"`
	Total       int `json:"total"`
}

type Stack struct {
	ID         int64      `json:"id"`
	SpaceID    int64      `json:"space_id"`
	Name       string     `json:"name"`
	Slug       string     `json:"slug"`
	Compose    string     `json:"compose"`
	Env        []EnvVar   `json:"env"`
	AutoUpdate bool       `json:"auto_update"`
	NodeID     int64      `json:"node_id"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	DeployedAt *time.Time `json:"last_deployed_at"`

	// Вычисляемые
	SpaceSlug string   `json:"space_slug,omitempty"`
	SpaceName string   `json:"space_name,omitempty"`
	NodeName  string   `json:"node_name,omitempty"`
	Project   string   `json:"project"`
	Status    string   `json:"status"`
	Services  []string `json:"services"`
	Running   int      `json:"running"`
	Total     int      `json:"total"`
}

const (
	StatusRunning = "running"
	StatusPartial = "partial"
	StatusStopped = "stopped"
	StatusError   = "error"
	StatusUnknown = "unknown"
)

type Deployment struct {
	ID         int64      `json:"id"`
	StackID    int64      `json:"stack_id"`
	StackName  string     `json:"stack_name,omitempty"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"` // running | success | failed
	Log        string     `json:"log"`
	Error      string     `json:"error"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	DurationMS int64      `json:"duration_ms"`
}

const (
	DeployRunning = "running"
	DeploySuccess = "success"
	DeployFailed  = "failed"
)

// CFConfig — настройки интеграции с Cloudflare.
type CFConfig struct {
	Mode        string `json:"mode"` // api | token | off
	APIToken    string `json:"-"`
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	TunnelToken string `json:"-"`
	TunnelID    string `json:"tunnel_id"`
	TunnelName  string `json:"tunnel_name"`
	Credentials string `json:"-"` // JSON credentials туннеля
}

type CFRoute struct {
	ID        int64     `json:"id"`
	Hostname  string    `json:"hostname"`
	ZoneID    string    `json:"zone_id"`
	ZoneName  string    `json:"zone_name"`
	StackID   int64     `json:"stack_id"`
	StackName string    `json:"stack_name,omitempty"`
	Service   string    `json:"service"`
	Port      int       `json:"port"`
	Scheme    string    `json:"scheme"`
	Path      string    `json:"path"`
	Target    string    `json:"target,omitempty"`
	DNSRecord string    `json:"dns_record_id,omitempty"`
	DNSOK     bool      `json:"dns_ok"`
	CreatedAt time.Time `json:"created_at"`
}

// Settings — глобальные настройки приложения.
type Settings struct {
	SharedNetwork  string `json:"shared_network"`
	LogTail        int    `json:"log_tail"`
	AutoUpdateCron string `json:"auto_update_cron"`
	RollingTimeout int    `json:"rolling_timeout"` // секунды ожидания healthy
	// NodeImage — образ Dockster, которым поднимаются новые узлы (скрипт и установка по SSH).
	NodeImage string `json:"node_image"`
	// AgentPort — порт, который по умолчанию слушает агент на новой машине.
	AgentPort int `json:"agent_port"`
	// Listen — адрес, который панель слушает после перезапуска. Пусто = значение из
	// DOCKSTER_LISTEN. Формат `host:port`; `127.0.0.1:8090` прячет панель с внешних интерфейсов.
	Listen string `json:"listen"`
	// PanelHostname — домен, по которому панель публикуется через cloudflared.
	PanelHostname string `json:"panel_hostname"`
	// PanelTarget переопределяет адрес панели для туннеля (по умолчанию Dockster
	// находит собственный контейнер сам). Пример: `http://dockster:8080`.
	PanelTarget string `json:"panel_target"`
}

// DefaultNodeImage — публичный образ, из которого поднимаются узлы кластера.
const DefaultNodeImage = "ghcr.io/asyncdargen/dockster:latest"

// DefaultAgentPort — порт агента на новой машине. 8080 часто занят, поэтому 8081.
const DefaultAgentPort = 8081

func DefaultSettings() Settings {
	return Settings{
		SharedNetwork:  "dockster_shared",
		LogTail:        200,
		AutoUpdateCron: "",
		RollingTimeout: 120,
		NodeImage:      DefaultNodeImage,
		AgentPort:      DefaultAgentPort,
	}
}

// FirewallRule — правило доступа. NodeID = 0 означает «применяется на всех узлах».
type FirewallRule struct {
	ID       int64  `json:"id"`
	NodeID   int64  `json:"node_id"`
	Action   string `json:"action"` // allow | deny
	Proto    string `json:"proto"`  // tcp | udp | any
	Port     string `json:"port"`
	Source   string `json:"source"`
	Comment  string `json:"comment"`
	Disabled bool   `json:"disabled"`
}

// FirewallPreset — именованный набор правил. Пресет заводится один раз и включается
// на любом числе узлов; на одном узле их может быть несколько.
type FirewallPreset struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// DefaultIncoming, если задан, перекрывает политику узла. Когда пресетов несколько
	// и они спорят, побеждает более строгий (deny).
	DefaultIncoming string `json:"default_incoming"`
	// Builtin помечает пресеты, которые Dockster завёл сам при первом запуске.
	Builtin bool           `json:"builtin"`
	Rules   []FirewallRule `json:"rules"`
}

// NodeFirewall — настройки фаервола конкретного узла: фаервол включается выборочно,
// а политика, бэкенд, пресеты и собственные правила могут отличаться от общих.
type NodeFirewall struct {
	NodeID  int64 `json:"node_id"`
	Enabled bool  `json:"enabled"`
	// Пусто — берётся общая политика.
	DefaultIncoming string `json:"default_incoming"`
	// iptables (по умолчанию) или ufw.
	Backend string `json:"backend"`
	// Presets — идентификаторы применяемых пресетов, в порядке применения.
	Presets []int64 `json:"presets"`
	// Rules — правила, которые касаются только этого узла.
	Rules []FirewallRule `json:"rules"`
}

// FirewallConfig — общие настройки фаервола кластера.
type FirewallConfig struct {
	Enabled bool `json:"enabled"`
	// DefaultIncoming = deny закрывает всё, что не разрешено правилами или байпасом.
	DefaultIncoming string `json:"default_incoming"`
	// AutoBypass разрешает узлам кластера ходить друг к другу без ручных правил.
	AutoBypass bool `json:"auto_bypass"`
	// SSHPort никогда не закрывается — страховка от потери доступа к машине.
	SSHPort int `json:"ssh_port"`
	// Rules — общие правила кластера: с NodeID = 0 применяются везде, с конкретным —
	// только на своём узле. Остались с тех времён, когда пресетов не было.
	Rules []FirewallRule `json:"rules"`
	// Presets — библиотека наборов правил.
	Presets []FirewallPreset `json:"presets"`
	// PresetsSeeded помнит, что встроенные пресеты уже заводились: удалённые
	// пользователем не должны появляться снова.
	PresetsSeeded bool `json:"presets_seeded"`
	// Nodes перечисляет узлы, на которых фаервол включён; узлов без записи он не касается.
	Nodes []NodeFirewall `json:"nodes"`
}

// NodeSettings возвращает настройки узла и признак того, что фаервол им управляется.
func (c FirewallConfig) NodeSettings(nodeID int64) (NodeFirewall, bool) {
	for _, n := range c.Nodes {
		if n.NodeID == nodeID {
			if n.Backend == "" {
				n.Backend = "iptables"
			}
			if n.DefaultIncoming == "" {
				n.DefaultIncoming = c.presetPolicy(n, c.DefaultIncoming)
			}
			return n, c.Enabled && n.Enabled
		}
	}
	return NodeFirewall{NodeID: nodeID, DefaultIncoming: c.DefaultIncoming, Backend: "iptables"}, false
}

// presetPolicy собирает политику из пресетов узла: строгая побеждает мягкую.
func (c FirewallConfig) presetPolicy(n NodeFirewall, fallback string) string {
	policy := ""
	for _, id := range n.Presets {
		p := c.Preset(id)
		if p == nil || p.DefaultIncoming == "" {
			continue
		}
		if p.DefaultIncoming == "deny" {
			return "deny"
		}
		policy = p.DefaultIncoming
	}
	if policy == "" {
		return fallback
	}
	return policy
}

// Preset ищет пресет по идентификатору.
func (c FirewallConfig) Preset(id int64) *FirewallPreset {
	for i := range c.Presets {
		if c.Presets[i].ID == id {
			return &c.Presets[i]
		}
	}
	return nil
}

// RulesFor собирает итоговый список правил узла: сначала общие, затем правила
// подключённых пресетов в порядке подключения, затем собственные правила узла.
func (c FirewallConfig) RulesFor(nodeID int64) []FirewallRule {
	out := []FirewallRule{}
	add := func(list []FirewallRule, filterByNode bool) {
		for _, r := range list {
			if r.Disabled {
				continue
			}
			if filterByNode && r.NodeID != 0 && r.NodeID != nodeID {
				continue
			}
			out = append(out, r)
		}
	}
	add(c.Rules, true)

	node, _ := c.NodeSettings(nodeID)
	for _, id := range node.Presets {
		if p := c.Preset(id); p != nil {
			add(p.Rules, false)
		}
	}
	add(node.Rules, false)
	return out
}

func DefaultFirewallConfig() FirewallConfig {
	return FirewallConfig{
		Enabled:         false,
		DefaultIncoming: "allow",
		AutoBypass:      true,
		SSHPort:         22,
		Rules:           []FirewallRule{},
		Presets:         []FirewallPreset{},
		Nodes:           []NodeFirewall{},
	}
}

// BuiltinFirewallPresets — заготовки, которые Dockster заводит при первом обращении
// к настройкам фаервола. Дальше они живут как обычные пресеты: их можно править и удалять.
func BuiltinFirewallPresets() []FirewallPreset {
	rule := func(action, proto, port, source, comment string) FirewallRule {
		return FirewallRule{Action: action, Proto: proto, Port: port, Source: source, Comment: comment}
	}
	// Приватная сеть кластера: в неё смотрят правила, открывающие служебные порты.
	const wgNet = "10.90.0.0/24"
	return []FirewallPreset{
		{
			Name:        "Веб-сервер",
			Description: "HTTP и HTTPS наружу — для сайтов, которые смотрят в интернет напрямую.",
			Rules: []FirewallRule{
				rule("allow", "tcp", "80", "", "http"),
				rule("allow", "tcp", "443", "", "https"),
			},
		},
		{
			Name:        "Панель Dockster",
			Description: "Веб-интерфейс и порт агента.",
			Rules: []FirewallRule{
				rule("allow", "tcp", "8080", "", "панель"),
				rule("allow", "tcp", "8081", "", "агент"),
				rule("allow", "tcp", "8090", "", "панель за прокси"),
			},
		},
		{
			Name:        "Приватная сеть",
			Description: "Порт WireGuard для меша между узлами.",
			Rules: []FirewallRule{
				rule("allow", "udp", "51820", "", "wireguard"),
			},
		},
		{
			Name:        "Базы данных внутри кластера",
			Description: "PostgreSQL, MySQL и Redis только из приватной сети — наружу порты закрыты.",
			Rules: []FirewallRule{
				rule("allow", "tcp", "5432", wgNet, "postgres"),
				rule("allow", "tcp", "3306", wgNet, "mysql"),
				rule("allow", "tcp", "6379", wgNet, "redis"),
				rule("deny", "tcp", "5432", "", "postgres наружу"),
				rule("deny", "tcp", "3306", "", "mysql наружу"),
				rule("deny", "tcp", "6379", "", "redis наружу"),
			},
		},
		{
			Name:        "Мониторинг",
			Description: "Prometheus, Grafana и node_exporter из приватной сети.",
			Rules: []FirewallRule{
				rule("allow", "tcp", "9090", wgNet, "prometheus"),
				rule("allow", "tcp", "3000", wgNet, "grafana"),
				rule("allow", "tcp", "9100", wgNet, "node_exporter"),
			},
		},
		{
			Name:        "Почта",
			Description: "SMTP, submission и IMAP.",
			Rules: []FirewallRule{
				rule("allow", "tcp", "25", "", "smtp"),
				rule("allow", "tcp", "465", "", "smtps"),
				rule("allow", "tcp", "587", "", "submission"),
				rule("allow", "tcp", "993", "", "imaps"),
			},
		},
		{
			Name:        "Игровые серверы",
			Description: "Minecraft Java и Bedrock.",
			Rules: []FirewallRule{
				rule("allow", "tcp", "25565", "", "minecraft java"),
				rule("allow", "udp", "19132", "", "minecraft bedrock"),
			},
		},
		{
			Name:            "Закрытый узел",
			Description:     "Всё входящее запрещено; остаются SSH, порт агента и адреса кластера.",
			DefaultIncoming: "deny",
			Rules:           []FirewallRule{},
		},
	}
}

// Registry — внешний docker-реестр, в котором узлы авторизуются перед pull.
type Registry struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Username string `json:"username"`
	// Password наружу не отдаётся: API подставляет пустую строку.
	Password  string    `json:"password,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// Состояние последней попытки авторизации.
	LoggedIn  bool   `json:"logged_in"`
	LastError string `json:"last_error,omitempty"`
}

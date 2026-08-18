// Package nodes описывает исполнение операций на узле кластера.
//
// Мастер работает с любым узлом через один интерфейс Executor: для собственной машины
// это прямой вызов docker и docker compose, для удалённой — HTTP к агенту.
package nodes

import (
	"context"
	"io"

	"github.com/dargen/dockster/internal/dockerx"
)

// DeployRequest — всё, что нужно узлу, чтобы материализовать стек и выполнить над ним действие.
// Compose-файл приходит уже отрендеренным: логика подмешивания сетей и переменных живёт
// на мастере, чтобы узлы оставались тупыми исполнителями.
type DeployRequest struct {
	SpaceSlug string   `json:"space_slug"`
	StackSlug string   `json:"stack_slug"`
	Project   string   `json:"project"`
	Compose   string   `json:"compose"`
	Env       string   `json:"env"`
	Action    string   `json:"action"`
	Services  []string `json:"services"`
	Volumes   bool     `json:"volumes"`
	// Networks — сети, которые должны существовать до запуска.
	Networks       []string `json:"networks"`
	RollingTimeout int      `json:"rolling_timeout"`
}

// TunnelSpec — состояние cloudflared, которое узел должен воспроизвести у себя.
type TunnelSpec struct {
	// Mode: off | token | config
	Mode        string   `json:"mode"`
	Image       string   `json:"image"`
	Token       string   `json:"token"`
	Config      string   `json:"config"`      // содержимое config.yml
	Credentials string   `json:"credentials"` // содержимое credentials.json
	Networks    []string `json:"networks"`
}

type TunnelState struct {
	Running     bool     `json:"running"`
	ContainerID string   `json:"container_id"`
	Image       string   `json:"image"`
	State       string   `json:"state"`
	Status      string   `json:"status"`
	Networks    []string `json:"networks"`
}

// WGSpec — конфигурация приватной сети узла.
type WGSpec struct {
	Enabled    bool     `json:"enabled"`
	Image      string   `json:"image"`
	PrivateKey string   `json:"private_key"`
	Address    string   `json:"address"` // 10.90.0.N/24
	ListenPort int      `json:"listen_port"`
	Peers      []WGPeer `json:"peers"`
}

type WGPeer struct {
	PublicKey  string   `json:"public_key"`
	Endpoint   string   `json:"endpoint"`    // host:port, может быть пустым для узла за NAT
	AllowedIPs []string `json:"allowed_ips"` // адрес пира + его docker-подсеть
	Keepalive  int      `json:"keepalive"`
}

type WGState struct {
	Running   bool     `json:"running"`
	Interface string   `json:"interface"`
	Address   string   `json:"address"`
	Peers     []string `json:"peers"`
	Handshake string   `json:"handshake"`
	Error     string   `json:"error"`
}

// RoleSpec — роль, которую узел должен принять. Restart = true просит узел
// перезапустить свой контейнер, чтобы роль вступила в силу.
type RoleSpec struct {
	Role       string `json:"role"` // master | agent
	AgentToken string `json:"agent_token"`
	MasterURL  string `json:"master_url"`
	// Listen — адрес, который узел должен слушать после смены роли. Пусто —
	// значение из окружения.
	Listen  string `json:"listen"`
	Note    string `json:"note"`
	Restart bool   `json:"restart"`
}

// RoleState — как узел видит себя сам.
type RoleState struct {
	Role      string `json:"role"`
	FromFile  bool   `json:"from_file"`
	Container string `json:"container"`
	Image     string `json:"image"`
	DataDir   string `json:"data_dir"`
	// CanSwitch — узел работает в контейнере и умеет перезапустить себя сам.
	CanSwitch bool `json:"can_switch"`
}

// Info — сводка о состоянии узла.
type Info struct {
	Version       string `json:"version"`
	DockerVersion string `json:"docker_version"`
	ComposeVer    string `json:"compose_version"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPU           int    `json:"cpu"`
	MemTotal      int64  `json:"mem_total"`
	Containers    int    `json:"containers"`
	Running       int    `json:"containers_running"`
	Images        int    `json:"images"`
	Hostname      string `json:"hostname"`
	DataDir       string `json:"data_dir"`
}

// HostStats — метрики машины узла.
type HostStats struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemUsed    int64   `json:"mem_used"`
	MemTotal   int64   `json:"mem_total"`
}

// RegistrySpec — учётные данные внешнего docker-реестра.
type RegistrySpec struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Executor — набор операций, которые Dockster умеет выполнять на узле.
type Executor interface {
	// Info возвращает сводку об узле; служит и проверкой доступности.
	Info(ctx context.Context) (*Info, error)
	HostStats(ctx context.Context) (*HostStats, error)

	// Deploy выполняет действие над стеком, отдавая лог построчно в onLog.
	Deploy(ctx context.Context, req DeployRequest, onLog func(string)) error
	// RemoveProject удаляет каталог проекта с диска узла.
	RemoveProject(ctx context.Context, spaceSlug, stackSlug string) error

	Containers(ctx context.Context, project string, all bool) ([]dockerx.Container, error)
	Inspect(ctx context.Context, id string) (*dockerx.InspectResult, error)
	ContainerAction(ctx context.Context, id, action string) error
	RemoveContainer(ctx context.Context, id string, volumes bool) error
	Logs(ctx context.Context, id string, tail int, follow bool) (io.ReadCloser, error)
	Stats(ctx context.Context, id string) (io.ReadCloser, error)

	Networks(ctx context.Context) ([]dockerx.Network, error)
	CreateNetwork(ctx context.Context, spec dockerx.NetworkSpec) error
	RemoveNetwork(ctx context.Context, name string) error
	EnsureNetworks(ctx context.Context, names []string) error

	// EnsureClusterNetworks заводит сети, растянутые на несколько узлов: у каждого
	// узла своя подсеть, и в каждой такой сети узел держит адрес резолвера.
	EnsureClusterNetworks(ctx context.Context, specs []ClusterNetSpec) ([]ClusterNetState, error)
	// ApplyDNS отдаёт узлу общую таблицу имён кластера, DNSEndpoints — его вклад в неё.
	ApplyDNS(ctx context.Context, spec DNSSpec) error
	DNSEndpoints(ctx context.Context) ([]DNSEndpoint, error)
	DNSState(ctx context.Context) (*DNSState, error)

	// RegistryLogin авторизует docker на узле во внешнем реестре.
	RegistryLogin(ctx context.Context, spec RegistrySpec) error

	// Usage — снимок потребления контейнеров (CPU, память, сеть, диск).
	Usage(ctx context.Context, project string) ([]dockerx.ContainerUsage, error)

	Volumes(ctx context.Context) ([]dockerx.Volume, error)
	CreateVolume(ctx context.Context, spec dockerx.VolumeSpec) error
	RemoveVolume(ctx context.Context, name string, force bool) error

	Images(ctx context.Context) ([]dockerx.Image, error)
	PruneImages(ctx context.Context, dangling bool) (int64, error)
	// InspectImage нужен конструктору сервисов: подсказывает порты и точки монтирования образа.
	InspectImage(ctx context.Context, ref string) (*dockerx.ImageInfo, error)

	ApplyTunnel(ctx context.Context, spec TunnelSpec) error
	TunnelState(ctx context.Context) (*TunnelState, error)
	TunnelLogs(ctx context.Context, tail int, follow bool) (io.ReadCloser, error)

	ApplyWireGuard(ctx context.Context, spec WGSpec) error
	WireGuardState(ctx context.Context) (*WGState, error)

	ApplyFirewall(ctx context.Context, spec FirewallSpec) error
	FirewallStatus(ctx context.Context, backend string) (*FirewallState, error)
	// InstallUFW ставит ufw на хост узла его пакетным менеджером.
	InstallUFW(ctx context.Context) (string, error)

	// ExportVolume отдаёт содержимое тома tar-потоком, ImportVolume принимает его обратно —
	// на этом построен перенос стека вместе с данными на другой узел.
	ExportVolume(ctx context.Context, name string) (io.ReadCloser, error)
	ImportVolume(ctx context.Context, name string, data io.Reader) error

	// ImportState принимает состояние мастера (база и каталоги данных), ApplyRole
	// переводит узел в мастера или агента. На этом построен перенос роли мастера.
	ImportState(ctx context.Context, data io.Reader) error
	ApplyRole(ctx context.Context, spec RoleSpec) error
	NodeRole(ctx context.Context) (*RoleState, error)

	// SelfUpdate тянет новый образ Dockster и пересоздаёт контейнер узла на нём.
	SelfUpdate(ctx context.Context, spec UpdateSpec) (*UpdateResult, error)
}

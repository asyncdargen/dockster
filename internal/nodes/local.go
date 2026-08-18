package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/dockerx"
)

// Имена служебных контейнеров, которыми управляет Dockster на каждом узле.
const (
	CloudflaredContainer = "dockster-cloudflared"
	WireGuardContainer   = "dockster-wireguard"
)

// Local выполняет операции на машине, где запущен сам процесс.
type Local struct {
	cfg     config.Config
	docker  *dockerx.Client
	compose *composer.Manager
	version string

	// dns — резолвер кластера. Поднимается, как только на узле появляется
	// кластерная сеть, и живёт в процессе Dockster.
	dnsMu sync.Mutex
	dns   *DNSServer
}

func NewLocal(cfg config.Config, docker *dockerx.Client) *Local {
	return &Local{
		cfg:     cfg,
		docker:  docker,
		compose: composer.NewManager(cfg.SpacesDir()),
		version: config.Version,
	}
}

func (l *Local) Compose() *composer.Manager { return l.compose }
func (l *Local) Docker() *dockerx.Client    { return l.docker }

func (l *Local) Info(ctx context.Context) (*Info, error) {
	info, err := l.docker.Info(ctx)
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	return &Info{
		Version: l.version, DockerVersion: info.DockerVersion,
		ComposeVer: l.compose.Version(ctx), OS: info.OS, Arch: runtime.GOARCH,
		CPU: info.CPU, MemTotal: info.MemTotal, Containers: info.Containers,
		Running: info.Running, Images: info.Images, Hostname: host,
		DataDir: l.cfg.DataDir,
	}, nil
}

func (l *Local) HostStats(ctx context.Context) (*HostStats, error) {
	cpu, used, total := hostUsage()
	return &HostStats{CPUPercent: cpu, MemUsed: used, MemTotal: total}, nil
}

// Deploy материализует стек на диске и выполняет над ним действие.
func (l *Local) Deploy(ctx context.Context, req DeployRequest, onLog func(string)) error {
	log := composer.LogFunc(func(s string) {
		if onLog != nil {
			onLog(s)
		}
	})

	for _, n := range req.Networks {
		if err := l.docker.EnsureNetwork(ctx, n); err != nil {
			log(fmt.Sprintf("предупреждение: сеть %s: %v", n, err))
		}
	}

	p, err := l.compose.Materialize(req.SpaceSlug, req.StackSlug, req.Project, req.Compose, req.Env)
	if err != nil {
		return err
	}

	unlock := l.compose.Lock(req.Project)
	defer unlock()

	switch req.Action {
	case "up":
		return l.compose.Up(ctx, p, log, req.Services, false)
	case "down":
		return l.compose.Down(ctx, p, log, req.Volumes)
	case "stop":
		return l.compose.Stop(ctx, p, log, req.Services)
	case "start":
		return l.compose.Start(ctx, p, log, req.Services)
	case "restart":
		return l.compose.Restart(ctx, p, log, req.Services)
	case "recreate":
		return l.compose.Up(ctx, p, log, req.Services, true)
	case "pull":
		return l.compose.Pull(ctx, p, log, req.Services)
	case "update":
		if err := l.compose.Pull(ctx, p, log, req.Services); err != nil {
			return err
		}
		return l.compose.Up(ctx, p, log, req.Services, false)
	case "rolling":
		return l.rolling(ctx, p, req, log)
	}
	return fmt.Errorf("неизвестное действие: %s", req.Action)
}

// rolling обновляет сервисы по одному; непригодные для схемы пересоздаёт обычным способом.
func (l *Local) rolling(ctx context.Context, p *composer.Project, req DeployRequest, log composer.LogFunc) error {
	targets := p.Services
	if len(req.Services) > 0 {
		want := map[string]bool{}
		for _, s := range req.Services {
			want[s] = true
		}
		targets = nil
		for _, s := range p.Services {
			if want[s.Name] {
				targets = append(targets, s)
			}
		}
		if len(targets) == 0 {
			return fmt.Errorf("сервисы не найдены в стеке")
		}
	}

	opts := composer.DefaultRollingOptions()
	if req.RollingTimeout > 0 {
		opts.Timeout = time.Duration(req.RollingTimeout) * time.Second
	}

	var failed []string
	for _, svc := range targets {
		log("")
		log(fmt.Sprintf("──── сервис %s ────", svc.Name))
		if !svc.RollingCapable {
			log("! Rolling недоступен: " + svc.RollingReason)
			log("→ Обновляем обычным пересозданием")
			if err := l.compose.Pull(ctx, p, log, []string{svc.Name}); err != nil && !svc.Build {
				log("предупреждение: " + err.Error())
			}
			if err := l.compose.Run(ctx, p, log, "up", "-d", "--no-deps",
				"--force-recreate", svc.Name); err != nil {
				failed = append(failed, svc.Name)
				log("✗ " + err.Error())
			}
			continue
		}
		if err := l.compose.Rolling(ctx, l.docker, p, svc, opts, log); err != nil {
			failed = append(failed, svc.Name)
			log("✗ " + err.Error())
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("не удалось обновить: %s", strings.Join(failed, ", "))
	}
	return nil
}

func (l *Local) RemoveProject(ctx context.Context, spaceSlug, stackSlug string) error {
	return l.compose.RemoveProjectDir(spaceSlug, stackSlug)
}

func (l *Local) Containers(ctx context.Context, project string, all bool) ([]dockerx.Container, error) {
	return l.docker.ListContainers(ctx, project, all)
}

func (l *Local) Inspect(ctx context.Context, id string) (*dockerx.InspectResult, error) {
	return l.docker.Inspect(ctx, id)
}

func (l *Local) ContainerAction(ctx context.Context, id, action string) error {
	switch action {
	case "start":
		return l.docker.StartContainer(ctx, id)
	case "stop":
		return l.docker.StopContainer(ctx, id, 15)
	case "restart":
		return l.docker.RestartContainer(ctx, id, 15)
	case "kill":
		return l.docker.KillContainer(ctx, id)
	}
	return fmt.Errorf("неизвестное действие: %s", action)
}

func (l *Local) RemoveContainer(ctx context.Context, id string, volumes bool) error {
	return l.docker.RemoveContainer(ctx, id, true, volumes)
}

func (l *Local) Logs(ctx context.Context, id string, tail int, follow bool) (io.ReadCloser, error) {
	return l.docker.Logs(ctx, id, tail, follow, false)
}

func (l *Local) Stats(ctx context.Context, id string) (io.ReadCloser, error) {
	return l.docker.Stats(ctx, id, true)
}

func (l *Local) Networks(ctx context.Context) ([]dockerx.Network, error) {
	return l.docker.ListNetworks(ctx)
}

func (l *Local) CreateNetwork(ctx context.Context, spec dockerx.NetworkSpec) error {
	_, err := l.docker.CreateNetwork(ctx, spec)
	return err
}

func (l *Local) RemoveNetwork(ctx context.Context, name string) error {
	return l.docker.RemoveNetwork(ctx, name)
}

func (l *Local) EnsureNetworks(ctx context.Context, names []string) error {
	for _, n := range names {
		if err := l.docker.EnsureNetwork(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

func (l *Local) Images(ctx context.Context) ([]dockerx.Image, error) {
	return l.docker.ListImages(ctx)
}

func (l *Local) PruneImages(ctx context.Context, dangling bool) (int64, error) {
	return l.docker.PruneImages(ctx, dangling)
}

func (l *Local) InspectImage(ctx context.Context, ref string) (*dockerx.ImageInfo, error) {
	return l.docker.InspectImage(ctx, ref)
}

// RegistryLogin выполняет `docker login`: образы стеков тянет CLI docker compose,
// поэтому авторизация должна лежать в конфиге клиента, а не передаваться в Engine API.
func (l *Local) RegistryLogin(ctx context.Context, spec RegistrySpec) error {
	if strings.TrimSpace(spec.URL) == "" {
		return errors.New("не указан адрес реестра")
	}
	cmd := exec.CommandContext(ctx, "docker", "login", spec.URL,
		"--username", spec.Username, "--password-stdin")
	cmd.Stdin = strings.NewReader(spec.Password)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

// Usage собирает потребление контейнеров узла.
func (l *Local) Usage(ctx context.Context, project string) ([]dockerx.ContainerUsage, error) {
	return l.docker.Usage(ctx, project)
}

// ---------------------------------------------------------------- тома

func (l *Local) Volumes(ctx context.Context) ([]dockerx.Volume, error) {
	return l.docker.ListVolumes(ctx)
}

func (l *Local) CreateVolume(ctx context.Context, spec dockerx.VolumeSpec) error {
	return l.docker.CreateVolume(ctx, spec)
}

func (l *Local) RemoveVolume(ctx context.Context, name string, force bool) error {
	return l.docker.RemoveVolume(ctx, name, force)
}

// ---------------------------------------------------------------- cloudflared

// ApplyTunnel приводит контейнер cloudflared на этом узле к заданному состоянию.
func (l *Local) ApplyTunnel(ctx context.Context, spec TunnelSpec) error {
	if spec.Mode == "" || spec.Mode == "off" {
		return l.removeContainerByName(ctx, CloudflaredContainer)
	}
	image := spec.Image
	if image == "" {
		image = l.cfg.CloudflaredImage
	}

	dir := l.cfg.TunnelDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if spec.Mode == "config" {
		if spec.Config == "" {
			return fmt.Errorf("не передана конфигурация туннеля")
		}
		if err := writeFile(filepath.Join(dir, "config.yml"), spec.Config, 0o600); err != nil {
			return err
		}
		if spec.Credentials != "" {
			if err := writeFile(filepath.Join(dir, "credentials.json"), spec.Credentials, 0o600); err != nil {
				return err
			}
		}
	}

	if _, err := l.docker.ImageDigest(ctx, image); err != nil {
		if err := l.docker.PullImageWait(ctx, image, nil); err != nil {
			return fmt.Errorf("не удалось загрузить %s: %w", image, err)
		}
	}
	if err := l.EnsureNetworks(ctx, spec.Networks); err != nil {
		return err
	}
	if err := l.removeContainerByName(ctx, CloudflaredContainer); err != nil {
		return err
	}

	cspec := dockerx.ContainerSpec{
		Name:     CloudflaredContainer,
		Image:    image,
		Networks: spec.Networks,
		Restart:  "unless-stopped",
		Labels:   map[string]string{"dockster.component": "cloudflared"},
	}
	switch spec.Mode {
	case "token":
		cspec.Cmd = []string{"tunnel", "--no-autoupdate", "run", "--token", spec.Token}
	case "config":
		cspec.Binds = []string{dir + ":/etc/cloudflared:ro"}
		cspec.Cmd = []string{"tunnel", "--no-autoupdate", "--config", "/etc/cloudflared/config.yml", "run"}
	default:
		return fmt.Errorf("неизвестный режим туннеля: %s", spec.Mode)
	}

	id, err := l.docker.CreateContainer(ctx, cspec)
	if err != nil {
		return fmt.Errorf("создание контейнера cloudflared: %w", err)
	}
	if err := l.docker.StartContainer(ctx, id); err != nil {
		return fmt.Errorf("запуск cloudflared: %w", err)
	}
	return nil
}

func (l *Local) TunnelState(ctx context.Context) (*TunnelState, error) {
	st := &TunnelState{Image: l.cfg.CloudflaredImage, Networks: []string{}}
	c, err := l.docker.FindContainerByName(ctx, CloudflaredContainer)
	if err != nil || c == nil {
		return st, nil
	}
	st.Running = c.State == "running"
	st.ContainerID = c.ID
	st.Image = c.Image
	st.State = c.State
	st.Status = c.Status
	st.Networks = c.Networks
	return st, nil
}

func (l *Local) TunnelLogs(ctx context.Context, tail int, follow bool) (io.ReadCloser, error) {
	c, err := l.docker.FindContainerByName(ctx, CloudflaredContainer)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("контейнер cloudflared не запущен")
	}
	return l.docker.Logs(ctx, c.ID, tail, follow, false)
}

// ---------------------------------------------------------------- wireguard

// ApplyWireGuard поднимает приватную сеть узла в отдельном контейнере.
// Контейнер работает в сети хоста с NET_ADMIN: только так интерфейс wg0 и маршруты
// к docker-подсетям соседей появляются на самой машине, а не внутри контейнера.
func (l *Local) ApplyWireGuard(ctx context.Context, spec WGSpec) error {
	if !spec.Enabled {
		return l.removeContainerByName(ctx, WireGuardContainer)
	}
	image := spec.Image
	if image == "" {
		image = l.cfg.WireGuardImage
	}

	dir := l.cfg.WireGuardDir()
	confDir := filepath.Join(dir, "wg_confs")
	if err := os.MkdirAll(confDir, 0o700); err != nil {
		return err
	}
	conf, err := BuildWGConfig(spec)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(confDir, "wg0.conf"), conf, 0o600); err != nil {
		return err
	}

	if _, err := l.docker.ImageDigest(ctx, image); err != nil {
		if err := l.docker.PullImageWait(ctx, image, nil); err != nil {
			return fmt.Errorf("не удалось загрузить %s: %w", image, err)
		}
	}
	if err := l.removeContainerByName(ctx, WireGuardContainer); err != nil {
		return err
	}

	id, err := l.docker.CreateContainer(ctx, dockerx.ContainerSpec{
		Name:        WireGuardContainer,
		Image:       image,
		NetworkMode: "host",
		Restart:     "unless-stopped",
		Binds:       []string{dir + ":/config"},
		Env: []string{
			"PUID=0", "PGID=0",
			"TZ=UTC",
		},
		CapAdd:     []string{"NET_ADMIN", "SYS_MODULE"},
		Sysctls:    map[string]string{"net.ipv4.ip_forward": "1", "net.ipv4.conf.all.src_valid_mark": "1"},
		Labels:     map[string]string{"dockster.component": "wireguard"},
		Privileged: false,
	})
	if err != nil {
		return fmt.Errorf("создание контейнера wireguard: %w", err)
	}
	if err := l.docker.StartContainer(ctx, id); err != nil {
		return fmt.Errorf("запуск wireguard: %w", err)
	}
	return nil
}

func (l *Local) WireGuardState(ctx context.Context) (*WGState, error) {
	st := &WGState{Interface: "wg0", Peers: []string{}}
	c, err := l.docker.FindContainerByName(ctx, WireGuardContainer)
	if err != nil || c == nil {
		return st, nil
	}
	st.Running = c.State == "running"
	return st, nil
}

// ---------------------------------------------------------------- вспомогательное

func (l *Local) removeContainerByName(ctx context.Context, name string) error {
	c, err := l.docker.FindContainerByName(ctx, name)
	if err != nil || c == nil {
		return nil
	}
	if c.State == "running" {
		_ = l.docker.StopContainer(ctx, c.ID, 10)
	}
	return l.docker.RemoveContainer(ctx, c.ID, true, false)
}

func writeFile(path, content string, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

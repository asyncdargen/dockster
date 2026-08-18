package dockerx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Метки, которые docker compose проставляет контейнерам.
const (
	LabelProject = "com.docker.compose.project"
	LabelService = "com.docker.compose.service"
	LabelNumber  = "com.docker.compose.container-number"
	LabelWorkDir = "com.docker.compose.project.working_dir"
	// LabelManaged помечает объекты, созданные самим Dockster.
	LabelManaged = "dockster.managed"
)

func (c *Client) Ping(ctx context.Context) error {
	var v struct{ Version string }
	return c.get(ctx, "/version", nil, &v)
}

// ---------------------------------------------------------------- контейнеры

type Port struct {
	Host      int    `json:"host"`
	Container int    `json:"container"`
	Proto     string `json:"proto"`
}

type Container struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Image    string            `json:"image"`
	ImageID  string            `json:"image_id"`
	Service  string            `json:"service"`
	Project  string            `json:"project"`
	Number   string            `json:"number"`
	State    string            `json:"state"`
	Status   string            `json:"status"`
	Health   string            `json:"health"`
	Created  time.Time         `json:"created"`
	Ports    []Port            `json:"ports"`
	Networks []string          `json:"networks"`
	Managed  bool              `json:"managed"`
	Labels   map[string]string `json:"labels,omitempty"`
	// UpdateAvailable заполняется только после явной проверки образа в реестре.
	UpdateAvailable bool `json:"update_available"`
}

type rawContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	Created int64             `json:"Created"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
	NetworkSettings struct {
		Networks map[string]struct {
			Aliases []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (rc rawContainer) convert() Container {
	cc := Container{
		ID:      rc.ID,
		Name:    strings.TrimPrefix(firstOf(rc.Names), "/"),
		Image:   rc.Image,
		ImageID: rc.ImageID,
		Service: rc.Labels[LabelService],
		Project: rc.Labels[LabelProject],
		Number:  rc.Labels[LabelNumber],
		State:   rc.State,
		Status:  rc.Status,
		Health:  healthFromStatus(rc.Status),
		Created: time.Unix(rc.Created, 0),
		Labels:  rc.Labels,
		Ports:   []Port{},
	}
	if _, ok := rc.Labels[LabelManaged]; ok {
		cc.Managed = true
	}
	seen := map[string]bool{}
	for _, p := range rc.Ports {
		if p.PublicPort == 0 {
			continue
		}
		key := fmt.Sprintf("%d/%d/%s", p.PublicPort, p.PrivatePort, p.Type)
		if seen[key] {
			continue
		}
		seen[key] = true
		cc.Ports = append(cc.Ports, Port{Host: p.PublicPort, Container: p.PrivatePort, Proto: p.Type})
	}
	for n := range rc.NetworkSettings.Networks {
		cc.Networks = append(cc.Networks, n)
	}
	sort.Strings(cc.Networks)
	return cc
}

func labelFilter(pairs ...string) url.Values {
	q := url.Values{}
	f := map[string][]string{"label": pairs}
	b, _ := json.Marshal(f)
	q.Set("filters", string(b))
	return q
}

// ListContainers возвращает контейнеры; project != "" фильтрует по compose-проекту.
func (c *Client) ListContainers(ctx context.Context, project string, all bool) ([]Container, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	if project != "" {
		for k, v := range labelFilter(LabelProject + "=" + project) {
			q[k] = v
		}
	}
	var raw []rawContainer
	if err := c.get(ctx, "/containers/json", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, rc := range raw {
		out = append(out, rc.convert())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ServiceContainers возвращает контейнеры конкретного сервиса, старые первыми.
func (c *Client) ServiceContainers(ctx context.Context, project, service string, all bool) ([]Container, error) {
	q := labelFilter(LabelProject+"="+project, LabelService+"="+service)
	if all {
		q.Set("all", "1")
	}
	var raw []rawContainer
	if err := c.get(ctx, "/containers/json", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, rc := range raw {
		out = append(out, rc.convert())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

type InspectResult struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Status     string `json:"Status"`
		Running    bool   `json:"Running"`
		ExitCode   int    `json:"ExitCode"`
		StartedAt  string `json:"StartedAt"`
		FinishedAt string `json:"FinishedAt"`
		Health     *struct {
			Status        string `json:"Status"`
			FailingStreak int    `json:"FailingStreak"`
			Log           []struct {
				ExitCode int    `json:"ExitCode"`
				Output   string `json:"Output"`
			} `json:"Log"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Image       string            `json:"Image"`
		Env         []string          `json:"Env"`
		Labels      map[string]string `json:"Labels"`
		Cmd         []string          `json:"Cmd"`
		Entrypoint  []string          `json:"Entrypoint"`
		Healthcheck *struct {
			Test []string `json:"Test"`
		} `json:"Healthcheck"`
		Tty bool `json:"Tty"`
	} `json:"Config"`
	Image        string `json:"Image"`
	Created      string `json:"Created"`
	RestartCount int    `json:"RestartCount"`
	HostConfig   struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string   `json:"IPAddress"`
			Aliases   []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (c *Client) Inspect(ctx context.Context, id string) (*InspectResult, error) {
	var r InspectResult
	if err := c.get(ctx, "/containers/"+id+"/json", nil, &r); err != nil {
		return nil, err
	}
	r.Name = strings.TrimPrefix(r.Name, "/")
	return &r, nil
}

// InspectRaw отдаёт inspect как есть. Нужен пересозданию контейнера: типизированная
// структура описывает лишь часть полей, а при пересоздании важно не потерять ни одного.
func (c *Client) InspectRaw(ctx context.Context, id string) (map[string]any, error) {
	var raw map[string]any
	if err := c.get(ctx, "/containers/"+id+"/json", nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// CreateRaw создаёт контейнер из готового тела запроса — пары к InspectRaw.
func (c *Client) CreateRaw(ctx context.Context, name string, body map[string]any) (string, error) {
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	var res struct {
		ID string `json:"Id"`
	}
	if err := c.post(ctx, "/containers/create", q, body, &res); err != nil {
		return "", err
	}
	return res.ID, nil
}

// ImageID возвращает локальный идентификатор образа: по нему видно, изменился ли
// образ после pull.
func (c *Client) ImageID(ctx context.Context, ref string) (string, error) {
	var insp struct {
		ID string `json:"Id"`
	}
	if err := c.get(ctx, "/images/"+url.PathEscape(ref)+"/json", nil, &insp); err != nil {
		return "", err
	}
	return insp.ID, nil
}

// HealthState возвращает (health, state): healthy/unhealthy/starting/none и running/exited/...
func (c *Client) HealthState(ctx context.Context, id string) (string, string, error) {
	r, err := c.Inspect(ctx, id)
	if err != nil {
		return "", "", err
	}
	health := "none"
	if r.State.Health != nil && r.State.Health.Status != "" {
		health = strings.ToLower(r.State.Health.Status)
	}
	return health, r.State.Status, nil
}

// HasHealthcheck сообщает, объявлен ли у контейнера healthcheck.
func (c *Client) HasHealthcheck(ctx context.Context, id string) bool {
	r, err := c.Inspect(ctx, id)
	if err != nil {
		return false
	}
	if r.Config.Healthcheck == nil || len(r.Config.Healthcheck.Test) == 0 {
		return false
	}
	return strings.ToUpper(r.Config.Healthcheck.Test[0]) != "NONE"
}

func (c *Client) StartContainer(ctx context.Context, id string) error {
	return c.post(ctx, "/containers/"+id+"/start", nil, nil, nil)
}

func (c *Client) StopContainer(ctx context.Context, id string, timeoutSec int) error {
	q := url.Values{"t": {fmt.Sprint(timeoutSec)}}
	return c.post(ctx, "/containers/"+id+"/stop", q, nil, nil)
}

func (c *Client) RestartContainer(ctx context.Context, id string, timeoutSec int) error {
	q := url.Values{"t": {fmt.Sprint(timeoutSec)}}
	return c.post(ctx, "/containers/"+id+"/restart", q, nil, nil)
}

func (c *Client) KillContainer(ctx context.Context, id string) error {
	return c.post(ctx, "/containers/"+id+"/kill", nil, nil, nil)
}

// WaitContainer дожидается остановки контейнера и возвращает код выхода.
func (c *Client) WaitContainer(ctx context.Context, id string) (int, error) {
	var res struct {
		StatusCode int `json:"StatusCode"`
	}
	if err := c.post(ctx, "/containers/"+id+"/wait", nil, nil, &res); err != nil {
		return 0, err
	}
	return res.StatusCode, nil
}

func (c *Client) RemoveContainer(ctx context.Context, id string, force, volumes bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	if volumes {
		q.Set("v", "1")
	}
	return c.delete(ctx, "/containers/"+id, q)
}

// Logs возвращает поток логов (мультиплексированный, разбирать через NewDemuxReader).
func (c *Client) Logs(ctx context.Context, id string, tail int, follow, timestamps bool) (io.ReadCloser, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}}
	if tail > 0 {
		q.Set("tail", fmt.Sprint(tail))
	} else {
		q.Set("tail", "all")
	}
	if follow {
		q.Set("follow", "1")
	}
	if timestamps {
		q.Set("timestamps", "1")
	}
	return c.stream(ctx, "/containers/"+id+"/logs", q)
}

// Stats — поток статистики контейнера.
func (c *Client) Stats(ctx context.Context, id string, stream bool) (io.ReadCloser, error) {
	q := url.Values{}
	if stream {
		q.Set("stream", "1")
	} else {
		q.Set("stream", "0")
		q.Set("one-shot", "1")
	}
	return c.stream(ctx, "/containers/"+id+"/stats", q)
}

// StatSample — распарсенная выжимка из docker stats.
type StatSample struct {
	CPU      float64 `json:"cpu"`
	Mem      int64   `json:"mem"`
	MemLimit int64   `json:"mem_limit"`
	NetRx    int64   `json:"net_rx"`
	NetTx    int64   `json:"net_tx"`
	BlkRead  int64   `json:"blk_read"`
	BlkWrite int64   `json:"blk_write"`
	PIDs     int64   `json:"pids"`
}

type rawStats struct {
	CPUStats struct {
		CPUUsage struct {
			Total  int64   `json:"total_usage"`
			PerCPU []int64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemUsage int64 `json:"system_cpu_usage"`
		OnlineCPUs  int   `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			Total int64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage int64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage int64            `json:"usage"`
		Limit int64            `json:"limit"`
		Stats map[string]int64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes int64 `json:"rx_bytes"`
		TxBytes int64 `json:"tx_bytes"`
	} `json:"networks"`
	BlkioStats struct {
		IoServiceBytesRecursive []struct {
			Op    string `json:"op"`
			Value int64  `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
	PidsStats struct {
		Current int64 `json:"current"`
	} `json:"pids_stats"`
}

// ParseStats переводит сырую статистику в проценты и байты.
func ParseStats(raw []byte) (*StatSample, error) {
	var rs rawStats
	if err := json.Unmarshal(raw, &rs); err != nil {
		return nil, err
	}
	s := &StatSample{}
	cpuDelta := float64(rs.CPUStats.CPUUsage.Total - rs.PreCPUStats.CPUUsage.Total)
	sysDelta := float64(rs.CPUStats.SystemUsage - rs.PreCPUStats.SystemUsage)
	cpus := rs.CPUStats.OnlineCPUs
	if cpus == 0 {
		cpus = len(rs.CPUStats.CPUUsage.PerCPU)
	}
	if cpus == 0 {
		cpus = 1
	}
	if cpuDelta > 0 && sysDelta > 0 {
		s.CPU = cpuDelta / sysDelta * float64(cpus) * 100.0
	}
	// Из потребления вычитаем page cache — так же считает docker stats.
	s.Mem = rs.MemoryStats.Usage - rs.MemoryStats.Stats["inactive_file"]
	if s.Mem < 0 {
		s.Mem = rs.MemoryStats.Usage
	}
	s.MemLimit = rs.MemoryStats.Limit
	for _, n := range rs.Networks {
		s.NetRx += n.RxBytes
		s.NetTx += n.TxBytes
	}
	for _, b := range rs.BlkioStats.IoServiceBytesRecursive {
		switch strings.ToLower(b.Op) {
		case "read":
			s.BlkRead += b.Value
		case "write":
			s.BlkWrite += b.Value
		}
	}
	s.PIDs = rs.PidsStats.Current
	return s, nil
}

// ContainerUsage — контейнер вместе со снимком его потребления.
type ContainerUsage struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Project string      `json:"project"`
	Service string      `json:"service"`
	State   string      `json:"state"`
	Health  string      `json:"health"`
	Stats   *StatSample `json:"stats"`
	Error   string      `json:"error,omitempty"`
}

// StatsSnapshot берёт одноразовый замер без потока.
func (c *Client) StatsSnapshot(ctx context.Context, id string) (*StatSample, error) {
	rc, err := c.Stats(ctx, id, false)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	if err != nil {
		return nil, err
	}
	return ParseStats(raw)
}

// Usage собирает потребление всех запущенных контейнеров (или одного проекта).
// Замеры идут параллельно: docker считает дельту около секунды на контейнер,
// последовательный обход занял бы недопустимо много времени.
func (c *Client) Usage(ctx context.Context, project string) ([]ContainerUsage, error) {
	conts, err := c.ListContainers(ctx, project, false)
	if err != nil {
		return nil, err
	}
	out := make([]ContainerUsage, len(conts))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, cc := range conts {
		out[i] = ContainerUsage{
			ID: cc.ID, Name: cc.Name, Project: cc.Project,
			Service: cc.Service, State: cc.State, Health: cc.Health,
		}
		if cc.State != "running" {
			continue
		}
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			st, err := c.StatsSnapshot(ctx, id)
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			out[i].Stats = st
		}(i, cc.ID)
	}
	wg.Wait()
	return out, nil
}

// ---------------------------------------------------------------- сети

type Network struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Driver     string   `json:"driver"`
	Scope      string   `json:"scope"`
	Subnet     string   `json:"subnet"`
	Internal   bool     `json:"internal"`
	Attachable bool     `json:"attachable"`
	Managed    bool     `json:"managed"`
	Containers int      `json:"containers"`
	InUseBy    []string `json:"in_use_by"`
}

type rawNetwork struct {
	ID         string            `json:"Id"`
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Scope      string            `json:"Scope"`
	Internal   bool              `json:"Internal"`
	Attachable bool              `json:"Attachable"`
	Labels     map[string]string `json:"Labels"`
	IPAM       struct {
		Config []struct {
			Subnet  string `json:"Subnet"`
			Gateway string `json:"Gateway"`
		} `json:"Config"`
	} `json:"IPAM"`
}

func (c *Client) ListNetworks(ctx context.Context) ([]Network, error) {
	var raw []rawNetwork
	if err := c.get(ctx, "/networks", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Network, 0, len(raw))
	for _, n := range raw {
		nn := Network{
			ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope,
			Internal: n.Internal, Attachable: n.Attachable, InUseBy: []string{},
		}
		if _, ok := n.Labels[LabelManaged]; ok {
			nn.Managed = true
		}
		if len(n.IPAM.Config) > 0 {
			nn.Subnet = n.IPAM.Config[0].Subnet
		}
		out = append(out, nn)
	}
	// Считаем пользователей сетей одним проходом по контейнерам.
	if conts, err := c.ListContainers(ctx, "", true); err == nil {
		users := map[string]map[string]bool{}
		for _, cc := range conts {
			for _, net := range cc.Networks {
				if users[net] == nil {
					users[net] = map[string]bool{}
				}
				key := cc.Project
				if key == "" {
					key = cc.Name
				}
				users[net][key] = true
			}
		}
		for i := range out {
			if m, ok := users[out[i].Name]; ok {
				out[i].Containers = len(m)
				for k := range m {
					out[i].InUseBy = append(out[i].InUseBy, k)
				}
				sort.Strings(out[i].InUseBy)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type NetworkSpec struct {
	Name    string
	Driver  string
	Subnet  string
	Gateway string
	// IPRange сужает диапазон, из которого docker раздаёт адреса контейнерам.
	// Остаток подсети остаётся под адреса, которые Dockster назначает сам.
	IPRange    string
	Internal   bool
	Attachable bool
}

func (c *Client) CreateNetwork(ctx context.Context, spec NetworkSpec) (string, error) {
	if spec.Driver == "" {
		spec.Driver = "bridge"
	}
	body := map[string]any{
		"Name":           spec.Name,
		"Driver":         spec.Driver,
		"Internal":       spec.Internal,
		"Attachable":     spec.Attachable,
		"Labels":         map[string]string{LabelManaged: "true"},
		"CheckDuplicate": true,
	}
	if spec.Subnet != "" {
		cfg := map[string]any{"Subnet": spec.Subnet}
		if spec.Gateway != "" {
			cfg["Gateway"] = spec.Gateway
		}
		if spec.IPRange != "" {
			cfg["IPRange"] = spec.IPRange
		}
		body["IPAM"] = map[string]any{"Driver": "default", "Config": []any{cfg}}
	}
	var res struct {
		ID      string `json:"Id"`
		Warning string `json:"Warning"`
	}
	if err := c.post(ctx, "/networks/create", nil, body, &res); err != nil {
		return "", err
	}
	return res.ID, nil
}

// EnsureNetwork создаёт сеть, если её ещё нет.
func (c *Client) EnsureNetwork(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	nets, err := c.ListNetworks(ctx)
	if err != nil {
		return err
	}
	for _, n := range nets {
		if n.Name == name {
			return nil
		}
	}
	_, err = c.CreateNetwork(ctx, NetworkSpec{Name: name, Driver: "bridge", Attachable: true})
	if err != nil && strings.Contains(err.Error(), "already exists") {
		return nil
	}
	return err
}

func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	return c.delete(ctx, "/networks/"+name, nil)
}

func (c *Client) ConnectNetwork(ctx context.Context, network, containerID string, aliases []string) error {
	return c.ConnectNetworkIP(ctx, network, containerID, "", aliases)
}

// ConnectNetworkIP подключает контейнер к сети с заранее известным адресом.
// Пустой ip означает «пусть выберет docker».
func (c *Client) ConnectNetworkIP(ctx context.Context, network, containerID, ip string, aliases []string) error {
	endpoint := map[string]any{"Aliases": aliases}
	if ip != "" {
		endpoint["IPAMConfig"] = map[string]any{"IPv4Address": ip}
	}
	body := map[string]any{
		"Container":      containerID,
		"EndpointConfig": endpoint,
	}
	err := c.post(ctx, "/networks/"+network+"/connect", nil, body, nil)
	if err != nil && strings.Contains(err.Error(), "already exists in network") {
		return nil
	}
	return err
}

func (c *Client) DisconnectNetwork(ctx context.Context, network, containerID string) error {
	body := map[string]any{"Container": containerID, "Force": true}
	return c.post(ctx, "/networks/"+network+"/disconnect", nil, body, nil)
}

// ---------------------------------------------------------------- тома

type Volume struct {
	Name       string    `json:"name"`
	Driver     string    `json:"driver"`
	Mountpoint string    `json:"mountpoint"`
	Created    time.Time `json:"created"`
	// Size = -1, когда демон не отдал usage-данные.
	Size    int64    `json:"size"`
	Managed bool     `json:"managed"`
	InUseBy []string `json:"in_use_by"`
	// Project — compose-проект, которому принадлежит том (по метке docker compose).
	Project string `json:"project"`
}

type VolumeSpec struct {
	Name   string
	Driver string
}

func (c *Client) ListVolumes(ctx context.Context) ([]Volume, error) {
	var raw struct {
		Volumes []struct {
			Name       string            `json:"Name"`
			Driver     string            `json:"Driver"`
			Mountpoint string            `json:"Mountpoint"`
			CreatedAt  string            `json:"CreatedAt"`
			Labels     map[string]string `json:"Labels"`
			UsageData  *struct {
				Size int64 `json:"Size"`
			} `json:"UsageData"`
		} `json:"Volumes"`
	}
	if err := c.get(ctx, "/volumes", nil, &raw); err != nil {
		return nil, err
	}
	users := c.volumeUsers(ctx)
	out := make([]Volume, 0, len(raw.Volumes))
	for _, v := range raw.Volumes {
		vv := Volume{
			Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint,
			Size: -1, InUseBy: []string{},
		}
		if t, err := time.Parse(time.RFC3339, v.CreatedAt); err == nil {
			vv.Created = t
		}
		if v.UsageData != nil {
			vv.Size = v.UsageData.Size
		}
		if _, ok := v.Labels[LabelManaged]; ok {
			vv.Managed = true
		}
		vv.Project = v.Labels[LabelProject]
		if u := users[v.Name]; len(u) > 0 {
			vv.InUseBy = u
		}
		out = append(out, vv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// volumeUsers сопоставляет каждому тому проекты (или имена контейнеров), которые его смонтировали.
func (c *Client) volumeUsers(ctx context.Context) map[string][]string {
	var raw []struct {
		Names  []string          `json:"Names"`
		Labels map[string]string `json:"Labels"`
		Mounts []struct {
			Type string `json:"Type"`
			Name string `json:"Name"`
		} `json:"Mounts"`
	}
	if err := c.get(ctx, "/containers/json", url.Values{"all": {"1"}}, &raw); err != nil {
		return nil
	}
	seen := map[string]map[string]bool{}
	for _, cc := range raw {
		key := cc.Labels[LabelProject]
		if key == "" && len(cc.Names) > 0 {
			key = strings.TrimPrefix(cc.Names[0], "/")
		}
		if key == "" {
			continue
		}
		for _, m := range cc.Mounts {
			if m.Type != "volume" || m.Name == "" {
				continue
			}
			if seen[m.Name] == nil {
				seen[m.Name] = map[string]bool{}
			}
			seen[m.Name][key] = true
		}
	}
	out := make(map[string][]string, len(seen))
	for name, set := range seen {
		list := make([]string, 0, len(set))
		for k := range set {
			list = append(list, k)
		}
		sort.Strings(list)
		out[name] = list
	}
	return out
}

func (c *Client) CreateVolume(ctx context.Context, spec VolumeSpec) error {
	body := map[string]any{
		"Name":   spec.Name,
		"Labels": map[string]string{LabelManaged: "true"},
	}
	if spec.Driver != "" {
		body["Driver"] = spec.Driver
	}
	return c.post(ctx, "/volumes/create", nil, body, nil)
}

func (c *Client) RemoveVolume(ctx context.Context, name string, force bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	return c.delete(ctx, "/volumes/"+name, q)
}

// ---------------------------------------------------------------- образы

// ImageInfo — то, что конструктор сервисов подсказывает по образу:
// какие порты образ объявляет и какие точки монтирования ожидает.
type ImageInfo struct {
	Ref          string   `json:"ref"`
	ExposedPorts []string `json:"exposed_ports"`
	Volumes      []string `json:"volumes"`
}

func (c *Client) InspectImage(ctx context.Context, ref string) (*ImageInfo, error) {
	var raw struct {
		Config struct {
			ExposedPorts map[string]json.RawMessage `json:"ExposedPorts"`
			Volumes      map[string]json.RawMessage `json:"Volumes"`
		} `json:"Config"`
	}
	if err := c.get(ctx, "/images/"+ref+"/json", nil, &raw); err != nil {
		return nil, err
	}
	info := &ImageInfo{Ref: ref, ExposedPorts: []string{}, Volumes: []string{}}
	for p := range raw.Config.ExposedPorts {
		info.ExposedPorts = append(info.ExposedPorts, p)
	}
	for v := range raw.Config.Volumes {
		info.Volumes = append(info.Volumes, v)
	}
	sort.Strings(info.ExposedPorts)
	sort.Strings(info.Volumes)
	return info, nil
}

type Image struct {
	ID      string    `json:"id"`
	Tags    []string  `json:"tags"`
	Size    int64     `json:"size"`
	Created time.Time `json:"created"`
	Used    bool      `json:"used"`
}

func (c *Client) ListImages(ctx context.Context) ([]Image, error) {
	var raw []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if err := c.get(ctx, "/images/json", nil, &raw); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	if conts, err := c.ListContainers(ctx, "", true); err == nil {
		for _, cc := range conts {
			used[cc.ImageID] = true
		}
	}
	out := make([]Image, 0, len(raw))
	for _, im := range raw {
		tags := im.RepoTags
		if tags == nil {
			tags = []string{}
		}
		out = append(out, Image{
			ID: im.ID, Tags: tags, Size: im.Size,
			Created: time.Unix(im.Created, 0), Used: used[im.ID],
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

func (c *Client) PruneImages(ctx context.Context, danglingOnly bool) (int64, error) {
	q := url.Values{}
	f, _ := json.Marshal(map[string][]string{"dangling": {fmt.Sprint(danglingOnly)}})
	q.Set("filters", string(f))
	var res struct {
		SpaceReclaimed int64 `json:"SpaceReclaimed"`
	}
	if err := c.post(ctx, "/images/prune", q, nil, &res); err != nil {
		return 0, err
	}
	return res.SpaceReclaimed, nil
}

// PullImage тянет образ; возвращает поток прогресса (JSON-строки).
func (c *Client) PullImage(ctx context.Context, ref string) (io.ReadCloser, error) {
	name, tag := splitRef(ref)
	q := url.Values{"fromImage": {name}, "tag": {tag}}
	resp, err := c.request(ctx, "POST", "/images/create", q, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// PullImageWait тянет образ и дожидается завершения, отдавая прогресс построчно.
func (c *Client) PullImageWait(ctx context.Context, ref string, onLine func(string)) error {
	rc, err := c.PullImage(ctx, ref)
	if err != nil {
		return err
	}
	defer rc.Close()
	dec := json.NewDecoder(rc)
	for {
		var msg struct {
			Status   string `json:"status"`
			Progress string `json:"progress"`
			Error    string `json:"error"`
			ID       string `json:"id"`
		}
		if err := dec.Decode(&msg); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if msg.Error != "" {
			return fmt.Errorf("%s", msg.Error)
		}
		if onLine != nil && msg.Status != "" {
			line := msg.Status
			if msg.ID != "" {
				line = msg.ID + ": " + line
			}
			onLine(line)
		}
	}
}

func splitRef(ref string) (string, string) {
	// Отделяем тег, аккуратно с портом в реестре (registry:5000/img).
	if i := strings.LastIndex(ref, ":"); i > 0 && !strings.Contains(ref[i:], "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, "latest"
}

// ImageDigest возвращает digest локального образа.
func (c *Client) ImageDigest(ctx context.Context, ref string) (string, error) {
	var insp struct {
		ID          string   `json:"Id"`
		RepoDigests []string `json:"RepoDigests"`
	}
	if err := c.get(ctx, "/images/"+url.PathEscape(ref)+"/json", nil, &insp); err != nil {
		return "", err
	}
	if len(insp.RepoDigests) > 0 {
		return insp.RepoDigests[0], nil
	}
	return insp.ID, nil
}

// ---------------------------------------------------------------- создание контейнера

type ContainerSpec struct {
	Name  string
	Image string
	Cmd   []string
	// Entrypoint переопределяет точку входа образа — нужно, чтобы запустить служебный
	// скрипт в образе, у которого ENTRYPOINT уже задан.
	Entrypoint  []string
	Env         []string
	Labels      map[string]string
	Binds       []string
	Networks    []string
	Restart     string
	NetworkMode string
	// PidMode = "host" нужен, чтобы через nsenter выполнить команду в контексте хоста.
	PidMode    string
	Privileged bool
	CapAdd     []string
	Sysctls    map[string]string
}

func (c *Client) CreateContainer(ctx context.Context, spec ContainerSpec) (string, error) {
	if spec.Restart == "" {
		spec.Restart = "unless-stopped"
	}
	if spec.Labels == nil {
		spec.Labels = map[string]string{}
	}
	spec.Labels[LabelManaged] = "true"

	body := map[string]any{
		"Image":  spec.Image,
		"Labels": spec.Labels,
		"Env":    spec.Env,
		"HostConfig": map[string]any{
			"Binds":         spec.Binds,
			"RestartPolicy": map[string]any{"Name": spec.Restart},
			"Privileged":    spec.Privileged,
		},
	}
	if len(spec.CapAdd) > 0 {
		body["HostConfig"].(map[string]any)["CapAdd"] = spec.CapAdd
	}
	if len(spec.Sysctls) > 0 {
		body["HostConfig"].(map[string]any)["Sysctls"] = spec.Sysctls
	}
	if len(spec.Cmd) > 0 {
		body["Cmd"] = spec.Cmd
	}
	if len(spec.Entrypoint) > 0 {
		body["Entrypoint"] = spec.Entrypoint
	}
	if spec.NetworkMode != "" {
		body["HostConfig"].(map[string]any)["NetworkMode"] = spec.NetworkMode
	}
	if spec.PidMode != "" {
		body["HostConfig"].(map[string]any)["PidMode"] = spec.PidMode
	}
	if len(spec.Networks) > 0 {
		endpoints := map[string]any{}
		// При создании можно подключить только одну сеть, остальные — после.
		endpoints[spec.Networks[0]] = map[string]any{}
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": endpoints}
	}

	q := url.Values{}
	if spec.Name != "" {
		q.Set("name", spec.Name)
	}
	var res struct {
		ID       string   `json:"Id"`
		Warnings []string `json:"Warnings"`
	}
	if err := c.post(ctx, "/containers/create", q, body, &res); err != nil {
		return "", err
	}
	// Подключаем оставшиеся сети.
	for _, n := range spec.Networks[min(1, len(spec.Networks)):] {
		if err := c.ConnectNetwork(ctx, n, res.ID, nil); err != nil {
			return res.ID, fmt.Errorf("подключение к сети %s: %w", n, err)
		}
	}
	return res.ID, nil
}

// FindContainerByName ищет контейнер по точному имени (в т.ч. остановленный).
func (c *Client) FindContainerByName(ctx context.Context, name string) (*Container, error) {
	all, err := c.ListContainers(ctx, "", true)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, nil
}

// ---------------------------------------------------------------- система

type Info struct {
	DockerVersion string `json:"docker_version"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPU           int    `json:"cpu"`
	MemTotal      int64  `json:"mem_total"`
	Containers    int    `json:"containers"`
	Running       int    `json:"containers_running"`
	Images        int    `json:"images"`
	Name          string `json:"name"`
	Kernel        string `json:"kernel"`
}

func (c *Client) Info(ctx context.Context) (*Info, error) {
	var raw struct {
		OperatingSystem   string `json:"OperatingSystem"`
		Architecture      string `json:"Architecture"`
		NCPU              int    `json:"NCPU"`
		MemTotal          int64  `json:"MemTotal"`
		Containers        int    `json:"Containers"`
		ContainersRunning int    `json:"ContainersRunning"`
		Images            int    `json:"Images"`
		Name              string `json:"Name"`
		KernelVersion     string `json:"KernelVersion"`
		ServerVersion     string `json:"ServerVersion"`
	}
	if err := c.get(ctx, "/info", nil, &raw); err != nil {
		return nil, err
	}
	return &Info{
		DockerVersion: raw.ServerVersion, OS: raw.OperatingSystem, Arch: raw.Architecture,
		CPU: raw.NCPU, MemTotal: raw.MemTotal, Containers: raw.Containers,
		Running: raw.ContainersRunning, Images: raw.Images, Name: raw.Name,
		Kernel: raw.KernelVersion,
	}, nil
}

// Events — поток событий docker (JSON-строки).
func (c *Client) Events(ctx context.Context) (io.ReadCloser, error) {
	q := url.Values{}
	f, _ := json.Marshal(map[string][]string{"type": {"container", "network", "image"}})
	q.Set("filters", string(f))
	return c.stream(ctx, "/events", q)
}

func firstOf(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// healthFromStatus вытаскивает состояние healthcheck из строки вида "Up 2 hours (healthy)".
func healthFromStatus(status string) string {
	switch {
	case strings.Contains(status, "(healthy)"):
		return "healthy"
	case strings.Contains(status, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(status, "(health: starting)"):
		return "starting"
	}
	return "none"
}

package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Cluster держит исполнителей по узлам: локальный — прямой, остальные — через HTTP-агента.
type Cluster struct {
	e     *Engine
	local *nodes.Local

	mu     sync.RWMutex
	remote map[int64]*nodes.Remote // ключ — id узла
	seen   map[int64]string        // endpoint+token, по которому создан клиент
}

func NewCluster(e *Engine, local *nodes.Local) *Cluster {
	return &Cluster{e: e, local: local, remote: map[int64]*nodes.Remote{}, seen: map[int64]string{}}
}

func (c *Cluster) Local() *nodes.Local { return c.local }

// Executor возвращает исполнителя для узла. nodeID == 0 — локальный узел мастера.
func (c *Cluster) Executor(nodeID int64) (nodes.Executor, error) {
	if nodeID == 0 {
		return c.local, nil
	}
	n, err := c.e.db.GetNode(nodeID)
	if err != nil {
		return nil, err
	}
	return c.executorForNode(n)
}

func (c *Cluster) executorForNode(n *store.Node) (nodes.Executor, error) {
	if n.Local {
		return c.local, nil
	}
	if strings.TrimSpace(n.Endpoint) == "" {
		return nil, ErrBadRequest(fmt.Sprintf("у узла «%s» не задан адрес", n.Name))
	}
	key := n.Endpoint + "|" + n.Token

	c.mu.RLock()
	if cli, ok := c.remote[n.ID]; ok && c.seen[n.ID] == key {
		c.mu.RUnlock()
		return cli, nil
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	cli := nodes.NewRemote(n.Endpoint, n.Token)
	c.remote[n.ID] = cli
	c.seen[n.ID] = key
	return cli, nil
}

// ExecutorForStack выбирает исполнителя по привязке стека к узлу.
func (c *Cluster) ExecutorForStack(stackID int64) (nodes.Executor, int64, error) {
	nodeID, err := c.e.db.StackNodeID(stackID)
	if err != nil {
		return nil, 0, err
	}
	ex, err := c.Executor(nodeID)
	return ex, nodeID, err
}

// Forget сбрасывает кеш клиента узла (после смены адреса или токена).
func (c *Cluster) Forget(nodeID int64) {
	c.mu.Lock()
	delete(c.remote, nodeID)
	delete(c.seen, nodeID)
	c.mu.Unlock()
}

// Nodes возвращает узлы с актуальным состоянием и счётчиками.
func (c *Cluster) Nodes(ctx context.Context) ([]*store.Node, error) {
	list, err := c.e.db.ListNodes()
	if err != nil {
		return nil, err
	}
	counts, _ := c.e.db.StackCountByNode()
	// Последнюю версию берём из кэша: список узлов не должен ждать сети, а если
	// узнать её не удалось, узлы просто не помечаются устаревшими.
	latest := c.e.VersionInfo(ctx, false).Latest
	for _, n := range list {
		if n.Local {
			n.Stacks = counts[0] + counts[n.ID]
		} else {
			n.Stacks = counts[n.ID]
		}
		n.LatestVersion = latest
		n.Outdated = versionNewer(latest, n.Version)
	}
	if list == nil {
		list = []*store.Node{}
	}
	return list, nil
}

// Probe опрашивает узел и сохраняет результат.
func (c *Cluster) Probe(ctx context.Context, n *store.Node) {
	ex, err := c.executorForNode(n)
	if err != nil {
		_ = c.e.db.MarkNodeSeen(n.ID, store.NodeError, "", "", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	info, err := ex.Info(ctx)
	if err != nil {
		_ = c.e.db.MarkNodeSeen(n.ID, store.NodeOffline, n.Version, n.DockerVersion, err.Error())
		return
	}
	_ = c.e.db.MarkNodeSeen(n.ID, store.NodeOnline, info.Version, info.DockerVersion, "")
}

// StartProbing периодически проверяет доступность узлов.
func (c *Cluster) StartProbing(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			c.probeAll(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (c *Cluster) probeAll(ctx context.Context) {
	list, err := c.e.db.ListNodes()
	if err != nil {
		return
	}
	for _, n := range list {
		if n.Local {
			if info, err := c.local.Info(ctx); err == nil {
				_ = c.e.db.MarkNodeSeen(n.ID, store.NodeOnline, info.Version, info.DockerVersion, "")
			}
			continue
		}
		c.Probe(ctx, n)
	}
}

// ---------------------------------------------------------------- узлы: изменение

type NodeInput struct {
	Name         string `json:"name"`
	Endpoint     string `json:"endpoint"`
	Token        string `json:"token"`
	Description  string `json:"description"`
	WGEnabled    *bool  `json:"wg_enabled"`
	WGEndpoint   string `json:"wg_endpoint"`
	WGPort       int    `json:"wg_port"`
	WGAddress    string `json:"wg_address"`
	DockerSubnet string `json:"docker_subnet"`

	// Доступ по SSH к самой машине. Пустой пароль или ключ при изменении означает
	// «оставить прежний»; ssh_auth = "" стирает сохранённый доступ.
	SSHHost     string  `json:"ssh_host"`
	SSHPort     int     `json:"ssh_port"`
	SSHUser     string  `json:"ssh_user"`
	SSHAuth     *string `json:"ssh_auth"`
	SSHPassword string  `json:"ssh_password"`
	SSHKey      string  `json:"ssh_key"`
	// ManageSSH включает управление входом на машину: ключи из настроек и запрет пароля.
	ManageSSH *bool `json:"manage_ssh"`
}

// applySSH переносит данные доступа из формы в узел.
func applySSH(n *store.Node, in NodeInput) {
	if in.SSHAuth == nil {
		return
	}
	n.SSHAuth = strings.TrimSpace(*in.SSHAuth)
	n.SSHHost = strings.TrimSpace(in.SSHHost)
	n.SSHUser = strings.TrimSpace(in.SSHUser)
	if in.SSHPort > 0 {
		n.SSHPort = in.SSHPort
	}
	switch n.SSHAuth {
	case "":
		n.SSHPassword, n.SSHKey = "", ""
	case "password":
		n.SSHKey = ""
		if in.SSHPassword != "" {
			n.SSHPassword = in.SSHPassword
		}
	case "key":
		n.SSHPassword = ""
		if strings.TrimSpace(in.SSHKey) != "" {
			n.SSHKey = in.SSHKey
		}
	case "managed":
		n.SSHPassword, n.SSHKey = "", ""
	}
}

func (c *Cluster) CreateNode(ctx context.Context, in NodeInput) (*store.Node, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, ErrBadRequest("укажите название узла")
	}
	endpoint := strings.TrimSpace(in.Endpoint)
	if endpoint == "" {
		return nil, ErrBadRequest("укажите адрес узла, например http://10.0.0.5:8080")
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "http://" + endpoint
	}
	if strings.TrimSpace(in.Token) == "" {
		return nil, ErrBadRequest("укажите токен узла (DOCKSTER_AGENT_TOKEN на той машине)")
	}
	slug, err := c.uniqueNodeSlug(Slugify(name))
	if err != nil {
		return nil, err
	}

	n := &store.Node{
		Name: name, Slug: slug, Endpoint: endpoint, Token: strings.TrimSpace(in.Token),
		Description: strings.TrimSpace(in.Description),
		WGEndpoint:  strings.TrimSpace(in.WGEndpoint), WGPort: in.WGPort,
		WGAddress: strings.TrimSpace(in.WGAddress), DockerSubnet: strings.TrimSpace(in.DockerSubnet),
		Status: store.NodeOffline,
	}
	if in.WGEnabled != nil {
		n.WGEnabled = *in.WGEnabled
	}
	if n.WGPort == 0 {
		n.WGPort = 51820
	}
	if err := nodes.ValidateSubnet(n.DockerSubnet); err != nil {
		return nil, ErrBadRequest(err.Error())
	}

	// Адрес в приватной сети и docker-подсеть должны быть уникальными в кластере.
	if n.WGAddress == "" {
		used, _ := c.e.db.UsedWGAddresses()
		if n.WGAddress, err = nodes.NextWGAddress(used); err != nil {
			return nil, ErrBadRequest(err.Error())
		}
	}
	if n.DockerSubnet == "" {
		used, _ := c.e.db.UsedDockerSubnets()
		if n.DockerSubnet, err = nodes.NextDockerSubnet(used); err != nil {
			return nil, ErrBadRequest(err.Error())
		}
	}
	priv, pub, err := nodes.GenerateWGKeys()
	if err != nil {
		return nil, err
	}
	n.WGPrivateKey, n.WGPublicKey = priv, pub
	applySSH(n, in)
	if in.ManageSSH != nil {
		n.ManageSSH = *in.ManageSSH
	}

	if err := c.e.db.CreateNode(n); err != nil {
		return nil, err
	}
	if n.ManageSSH {
		c.e.ApplyNodeSSHAsync(n.ID)
	}
	c.Probe(ctx, n)
	return c.e.db.GetNode(n.ID)
}

func (c *Cluster) UpdateNode(ctx context.Context, id int64, in NodeInput) (*store.Node, error) {
	n, err := c.e.db.GetNode(id)
	if err != nil {
		return nil, err
	}
	if v := strings.TrimSpace(in.Name); v != "" {
		n.Name = v
	}
	n.Description = strings.TrimSpace(in.Description)
	if v := strings.TrimSpace(in.Endpoint); v != "" && !n.Local {
		if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
			v = "http://" + v
		}
		n.Endpoint = v
	}
	if v := strings.TrimSpace(in.Token); v != "" {
		n.Token = v
	}
	if in.WGEnabled != nil {
		n.WGEnabled = *in.WGEnabled
	}
	// Адрес и порт для пиров задаются вручную: узел может быть за NAT или пробросом.
	n.WGEndpoint = strings.TrimSpace(in.WGEndpoint)
	if in.WGPort > 0 {
		n.WGPort = in.WGPort
	}
	if v := strings.TrimSpace(in.WGAddress); v != "" {
		n.WGAddress = v
	}
	if v := strings.TrimSpace(in.DockerSubnet); v != "" {
		if err := nodes.ValidateSubnet(v); err != nil {
			return nil, ErrBadRequest(err.Error())
		}
		n.DockerSubnet = v
	}
	if n.WGPrivateKey == "" {
		priv, pub, err := nodes.GenerateWGKeys()
		if err != nil {
			return nil, err
		}
		n.WGPrivateKey, n.WGPublicKey = priv, pub
	}
	applySSH(n, in)
	// Флаг применяем к машине сразу, но в фоне: раскладка ключей и перезапуск sshd
	// занимают десятки секунд, а форма узла столько ждать не должна.
	sshChanged := in.ManageSSH != nil && *in.ManageSSH != n.ManageSSH
	if in.ManageSSH != nil {
		n.ManageSSH = *in.ManageSSH
	}
	if err := c.e.db.UpdateNode(n); err != nil {
		return nil, err
	}
	if sshChanged {
		c.e.ApplyNodeSSHAsync(n.ID)
	}
	c.Forget(id)
	c.Probe(ctx, n)
	return c.e.db.GetNode(id)
}

func (c *Cluster) DeleteNode(ctx context.Context, id int64) error {
	n, err := c.e.db.GetNode(id)
	if err != nil {
		return err
	}
	if n.Local {
		return ErrBadRequest("локальный узел удалить нельзя")
	}
	counts, _ := c.e.db.StackCountByNode()
	if counts[id] > 0 {
		return ErrBadRequest(fmt.Sprintf("на узле остались стеки (%d); перенесите или удалите их", counts[id]))
	}
	c.Forget(id)
	return c.e.db.DeleteNode(id)
}

// UpdateNodeVersion тянет свежий образ на узле и пересоздаёт его контейнер.
// Пустой образ означает «тот же, что у узла сейчас», — обычно это тег latest.
func (c *Cluster) UpdateNodeVersion(ctx context.Context, id int64, image string) (*nodes.UpdateResult, error) {
	n, err := c.e.db.GetNode(id)
	if err != nil {
		return nil, err
	}
	ex, err := c.executorForNode(n)
	if err != nil {
		return nil, err
	}
	// Загрузка образа идёт минутами, а на медленном канале и дольше.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()

	res, err := ex.SelfUpdate(ctx, nodes.UpdateSpec{Image: strings.TrimSpace(image)})
	if err != nil {
		return nil, ErrBadRequest(fmt.Sprintf("узел «%s»: %v", n.Name, err))
	}
	if res.Started {
		// Пока узел перезапускается, он не отвечает: пусть в списке это будет видно.
		_ = c.e.db.MarkNodeSeen(n.ID, store.NodeOffline, n.Version, n.DockerVersion,
			"идёт обновление до нового образа")
		c.Forget(n.ID)
	}
	return res, nil
}

func (c *Cluster) uniqueNodeSlug(base string) (string, error) {
	slug := base
	for i := 2; i < 100; i++ {
		taken, err := c.e.db.NodeSlugTaken(slug, 0)
		if err != nil {
			return "", err
		}
		if !taken {
			return slug, nil
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return "", ErrBadRequest("не удалось подобрать идентификатор узла")
}

// ---------------------------------------------------------------- приватная сеть

// ApplyMesh раздаёт всем узлам конфигурацию WireGuard: каждый получает свой ключ
// и список остальных узлов как пиров.
func (c *Cluster) ApplyMesh(ctx context.Context, log func(string)) error {
	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	list, err := c.e.db.ListNodes()
	if err != nil {
		return err
	}

	var active []*store.Node
	for _, n := range list {
		if n.WGEnabled {
			active = append(active, n)
		}
	}
	if len(active) < 2 {
		logf("Приватная сеть включена меньше чем на двух узлах — связывать нечего")
		// Всё равно применяем, чтобы выключить сеть там, где она больше не нужна.
	}

	var failed []string
	for _, n := range list {
		spec := nodes.WGSpec{
			Enabled:    n.WGEnabled,
			Image:      c.e.cfg.WireGuardImage,
			PrivateKey: n.WGPrivateKey,
			Address:    n.WGAddress,
			ListenPort: n.WGPort,
		}
		if n.WGEnabled {
			for _, peer := range active {
				if peer.ID == n.ID {
					continue
				}
				allowed := []string{peer.WGAddress + "/32"}
				if peer.DockerSubnet != "" {
					allowed = append(allowed, peer.DockerSubnet)
				}
				spec.Peers = append(spec.Peers, nodes.WGPeer{
					PublicKey:  peer.WGPublicKey,
					Endpoint:   peer.WGEndpoint,
					AllowedIPs: allowed,
				})
			}
		}

		ex, err := c.executorForNode(n)
		if err != nil {
			logf("! Узел %s: %v", n.Name, err)
			failed = append(failed, n.Name)
			continue
		}
		if err := ex.ApplyWireGuard(ctx, spec); err != nil {
			logf("! Узел %s: %v", n.Name, err)
			failed = append(failed, n.Name)
			continue
		}
		if n.WGEnabled {
			logf("✓ Узел %s: %s, пиров %d", n.Name, n.WGAddress, len(spec.Peers))
		} else {
			logf("• Узел %s: приватная сеть выключена", n.Name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("не удалось настроить: %s", strings.Join(failed, ", "))
	}
	return nil
}

// NodeUsage — потребление контейнеров одного узла.
type NodeUsage struct {
	NodeID     int64                    `json:"node_id"`
	NodeName   string                   `json:"node_name"`
	Containers []dockerx.ContainerUsage `json:"containers"`
	Error      string                   `json:"error,omitempty"`
}

// Usage собирает потребление контейнеров со всех узлов кластера.
func (c *Cluster) Usage(ctx context.Context) []NodeUsage {
	list, err := c.e.db.ListNodes()
	if err != nil {
		return nil
	}
	out := make([]NodeUsage, len(list))
	var wg sync.WaitGroup
	for i, n := range list {
		out[i] = NodeUsage{NodeID: nodeKey(n), NodeName: n.Name, Containers: []dockerx.ContainerUsage{}}
		ex, err := c.executorForNode(n)
		if err != nil {
			out[i].Error = err.Error()
			continue
		}
		wg.Add(1)
		go func(i int, ex nodes.Executor) {
			defer wg.Done()
			list, err := ex.Usage(ctx, "")
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			out[i].Containers = list
		}(i, ex)
	}
	wg.Wait()
	return out
}

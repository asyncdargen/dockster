package core

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// FirewallManager раскладывает настройки фаервола по узлам кластера.
type FirewallManager struct{ e *Engine }

func (e *Engine) Firewall() *FirewallManager { return &FirewallManager{e: e} }

// hostOf вытаскивает адрес из endpoint узла (`https://1.2.3.4:8091` → `1.2.3.4`).
func hostOf(endpoint string) string {
	s := strings.TrimSpace(endpoint)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	if i := strings.IndexAny(s, "/"); i >= 0 {
		s = s[:i]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	return strings.Trim(s, "[]")
}

// portOf возвращает порт агента из endpoint; 0 — если порт не указан.
func portOf(endpoint string) int {
	s := strings.TrimSpace(endpoint)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	if i := strings.IndexAny(s, "/"); i >= 0 {
		s = s[:i]
	}
	_, p, err := net.SplitHostPort(s)
	if err != nil {
		return 0
	}
	n := 0
	for _, c := range p {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// bypassFor собирает адреса, которым узел должен доверять: остальные узлы кластера
// (их внешние адреса, приватная сеть WireGuard и docker-подсети) плюс он сам.
func bypassFor(self *store.Node, all []*store.Node) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, n := range all {
		if n.ID == self.ID {
			// Свои же подсети тоже нужны: контейнеры ходят на хост по docker-мосту.
			add(n.DockerSubnet)
			continue
		}
		if h := hostOf(n.Endpoint); h != "" {
			add(h)
		}
		if n.WGAddress != "" {
			add(n.WGAddress + "/32")
		}
		add(n.DockerSubnet)
	}
	sort.Strings(out)
	return out
}

// specFor готовит задание для конкретного узла: общие правила плюс адресованные ему.
// clusterNets — подсети кластерных сетей узла: ради них открывается форвардинг.
func specFor(cfg store.FirewallConfig, self *store.Node, all []*store.Node, clusterNets []string) nodes.FirewallSpec {
	nodeCfg, managed := cfg.NodeSettings(self.ID)
	spec := nodes.FirewallSpec{
		Enabled:         managed,
		DefaultIncoming: nodeCfg.DefaultIncoming,
		Backend:         nodeCfg.Backend,
		KeepPorts:       []int{},
	}
	if cfg.SSHPort > 0 {
		spec.KeepPorts = append(spec.KeepPorts, cfg.SSHPort)
	}
	// Порт агента: закрыть его означало бы отрезать узел от мастера.
	if p := portOf(self.Endpoint); p > 0 {
		spec.KeepPorts = append(spec.KeepPorts, p)
	}
	// Кластерная сеть без транзита между wg0 и docker-мостом бессмысленна: маршрут
	// до соседа есть, а пакеты в FORWARD теряются.
	if self.WGEnabled {
		spec.ForwardWG = true
		spec.WGInterface = nodes.DefaultWGInterface
		spec.ClusterNets = clusterNets
	}
	if cfg.AutoBypass {
		spec.Bypass = bypassFor(self, all)
		// WireGuard должен принимать хендшейки, иначе приватная сеть не поднимется.
		if self.WGEnabled && self.WGPort > 0 {
			spec.Rules = append(spec.Rules, nodes.FirewallRuleSpec{
				Action: "allow", Proto: "udp", Port: fmt.Sprint(self.WGPort),
				Comment: "wireguard",
			})
		}
	}
	// Общие правила, затем правила подключённых пресетов, затем собственные правила узла.
	for _, r := range cfg.RulesFor(self.ID) {
		spec.Rules = append(spec.Rules, nodes.FirewallRuleSpec{
			Action: r.Action, Proto: r.Proto, Port: r.Port, Source: r.Source, Comment: r.Comment,
		})
	}
	return spec
}

// Preview показывает, что именно будет применено на узле, не трогая сам узел.
func (f *FirewallManager) Preview(nodeID int64) (string, error) {
	all, err := f.e.db.ListNodes()
	if err != nil {
		return "", err
	}
	for _, n := range all {
		if nodeKey(n) == nodeID || n.ID == nodeID {
			spec := specFor(f.e.db.FirewallConfig(), n, all, f.e.clusterSubnetsOn(n))
			if strings.EqualFold(spec.Backend, "ufw") {
				return nodes.BuildUFWScript(spec), nil
			}
			return nodes.BuildFirewallScript(spec), nil
		}
	}
	return "", ErrBadRequest("узел не найден")
}

// Apply раскладывает правила по всем узлам кластера.
func (f *FirewallManager) Apply(ctx context.Context, log func(string)) error {
	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	cfg := f.e.db.FirewallConfig()
	all, err := f.e.db.ListNodes()
	if err != nil {
		return err
	}
	var failed []string
	for _, n := range all {
		ex, err := f.e.cluster.executorForNode(n)
		if err != nil {
			logf("! Узел %s: %v", n.Name, err)
			failed = append(failed, n.Name)
			continue
		}
		spec := specFor(cfg, n, all, f.e.clusterSubnetsOn(n))
		if err := ex.ApplyFirewall(ctx, spec); err != nil {
			logf("! Узел %s: %v", n.Name, err)
			failed = append(failed, n.Name)
			continue
		}
		if spec.Enabled {
			nodeCfg, _ := cfg.NodeSettings(n.ID)
			logf("✓ Узел %s (%s): правил %d, пресетов %d, доверенных адресов %d",
				n.Name, spec.Backend, len(spec.Rules), len(nodeCfg.Presets), len(spec.Bypass))
		} else {
			logf("• Узел %s: под управлением Dockster не находится", n.Name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("не удалось применить: %s", strings.Join(failed, ", "))
	}
	return nil
}

// NodeFirewallStatus — состояние фаервола одного узла для интерфейса.
type NodeFirewallStatus struct {
	NodeID int64                `json:"node_id"`
	Name   string               `json:"name"`
	State  *nodes.FirewallState `json:"state"`
	Error  string               `json:"error,omitempty"`
}

// InstallUFW ставит ufw на конкретный узел.
func (f *FirewallManager) InstallUFW(ctx context.Context, nodeID int64) (string, error) {
	all, err := f.e.db.ListNodes()
	if err != nil {
		return "", err
	}
	for _, n := range all {
		if nodeKey(n) == nodeID || n.ID == nodeID {
			ex, err := f.e.cluster.executorForNode(n)
			if err != nil {
				return "", err
			}
			return ex.InstallUFW(ctx)
		}
	}
	return "", ErrBadRequest("узел не найден")
}

func (f *FirewallManager) Status(ctx context.Context) []NodeFirewallStatus {
	all, err := f.e.db.ListNodes()
	if err != nil {
		return nil
	}
	cfg := f.e.db.FirewallConfig()
	out := make([]NodeFirewallStatus, 0, len(all))
	for _, n := range all {
		item := NodeFirewallStatus{NodeID: n.ID, Name: n.Name}
		ex, err := f.e.cluster.executorForNode(n)
		if err != nil {
			item.Error = err.Error()
			out = append(out, item)
			continue
		}
		nodeCfg, _ := cfg.NodeSettings(n.ID)
		st, err := ex.FirewallStatus(ctx, nodeCfg.Backend)
		if err != nil {
			item.Error = err.Error()
		} else {
			item.State = st
		}
		out = append(out, item)
	}
	return out
}

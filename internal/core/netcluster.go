package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Кластерные сети. Сеть пространства, задействованная на одном узле, остаётся
// обычным bridge. Как только её просит второй узел, Dockster включает кластерный
// режим сам: на каждом узле сеть заводится своей подсетью из пула этого узла,
// маршруты между подсетями даёт меш WireGuard, а общие имена — резолвер Dockster.
//
// Ручное объявление (SetCluster) нужно только для того, чтобы растянуть сеть заранее
// или закрепить её за конкретными узлами.

// predefinedNetworks — сети самого docker: их не создать, не удалить и не растянуть.
var predefinedNetworks = map[string]bool{"bridge": true, "host": true, "none": true}

// NetworkManager собирает всё, что Dockster знает о сетях кластера.
type NetworkManager struct{ e *Engine }

func (e *Engine) Networks() *NetworkManager { return &NetworkManager{e: e} }

// subnetPool — из чего узлу нарезаются подсети кластерных сетей.
type subnetPool struct {
	Name   string
	Subnet string
}

// netPlan — согласованная картина: кто где нужен и какие подсети выделены.
type netPlan struct {
	cfg     store.NetworkConfig
	usage   map[string]map[int64]bool // сеть → узлы, которым она нужна
	cluster map[string]bool           // сеть работает в кластерном режиме
	nodes   []*store.Node
	pools   map[int64]subnetPool
	warns   []string
}

// usage считает, на каких узлах задействована каждая сеть: сеть нужна там, где
// работают стеки её пространства.
func (m *NetworkManager) usage(cfg store.NetworkConfig) (map[string]map[int64]bool, error) {
	spaces, err := m.e.db.ListSpaces()
	if err != nil {
		return nil, err
	}
	stacks, err := m.e.db.ListStacks(0)
	if err != nil {
		return nil, err
	}
	bySpace := map[int64][]*store.Stack{}
	for _, st := range stacks {
		bySpace[st.SpaceID] = append(bySpace[st.SpaceID], st)
	}

	out := map[string]map[int64]bool{}
	touch := func(name string) map[int64]bool {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil
		}
		if out[name] == nil {
			out[name] = map[int64]bool{}
		}
		return out[name]
	}
	for _, sp := range spaces {
		if !sp.AttachNetworks {
			continue
		}
		for _, name := range sp.Networks {
			set := touch(name)
			if set == nil {
				continue
			}
			for _, st := range bySpace[sp.ID] {
				set[st.NodeID] = true
			}
		}
	}
	// Объявленные вручную узлы считаются задействованными, даже если стеков там ещё нет.
	for _, n := range cfg.Networks {
		set := touch(n.Name)
		if set == nil {
			continue
		}
		for _, id := range n.Nodes {
			set[id] = true
		}
	}
	return out, nil
}

// Reconcile пересчитывает кластерный режим и выданные подсети и сохраняет результат.
func (m *NetworkManager) Reconcile() (*netPlan, error) {
	cfg := m.e.db.NetworkConfig()
	usage, err := m.usage(cfg)
	if err != nil {
		return nil, err
	}
	list, err := m.e.db.ListNodes()
	if err != nil {
		return nil, err
	}
	pools := map[int64]subnetPool{}
	for _, n := range list {
		pools[nodeKey(n)] = subnetPool{Name: n.Name, Subnet: n.DockerSubnet}
	}

	cluster := map[string]bool{}
	want := map[string][]int64{}
	for name, set := range usage {
		if predefinedNetworks[name] {
			continue
		}
		declared := cfg.Declared(name)
		if declared != nil && !declared.Cluster {
			continue // от кластерного режима отказались вручную
		}
		on := sortedNodeKeys(set)
		// Кластерный режим включается сам, как только сеть нужна второму узлу.
		if !(len(on) > 1 || (declared != nil && declared.Cluster)) {
			continue
		}
		cluster[name] = true
		want[name] = on
	}

	allocs, warns := planAllocations(cfg.Allocs, want, pools)
	if !sameAllocs(cfg.Allocs, allocs) {
		cfg.Allocs = allocs
		if err := m.e.db.SaveNetworkConfig(cfg); err != nil {
			return nil, err
		}
	}
	return &netPlan{cfg: cfg, usage: usage, cluster: cluster, nodes: list, pools: pools, warns: warns}, nil
}

// planAllocations раздаёт подсети парам «сеть + узел». Уже выданные сохраняются
// (пересоздавать работающую сеть незачем), а освободившиеся возвращаются в пул узла
// и достаются следующей сети.
func planAllocations(cur []store.SubnetAlloc, want map[string][]int64,
	pools map[int64]subnetPool) ([]store.SubnetAlloc, []string) {

	needed := map[string]bool{}
	for name, keys := range want {
		for _, k := range keys {
			needed[allocKey(name, k)] = true
		}
	}
	kept := map[string]string{}
	for _, a := range cur {
		if needed[allocKey(a.Network, a.NodeID)] && a.Subnet != "" {
			kept[allocKey(a.Network, a.NodeID)] = a.Subnet
		}
	}

	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)

	out := []store.SubnetAlloc{}
	used := map[int64][]string{}
	// Сначала закрепляем уже выданное, иначе новая сеть могла бы занять чужую подсеть.
	for _, name := range names {
		for _, key := range want[name] {
			if subnet, ok := kept[allocKey(name, key)]; ok {
				out = append(out, store.SubnetAlloc{Network: name, NodeID: key, Subnet: subnet})
				used[key] = append(used[key], subnet)
			}
		}
	}

	var warns []string
	for _, name := range names {
		for _, key := range want[name] {
			if _, ok := kept[allocKey(name, key)]; ok {
				continue
			}
			pool := pools[key]
			if strings.TrimSpace(pool.Subnet) == "" {
				warns = append(warns, fmt.Sprintf("узлу «%s» не задана docker-подсеть — "+
					"сеть %s останется на нём локальной", poolName(pool, key), name))
				continue
			}
			subnet, err := nodes.CarveSubnet(pool.Subnet, used[key], nodes.ClusterSubnetBits)
			if err != nil {
				warns = append(warns, fmt.Sprintf("узел «%s», сеть %s: %v", poolName(pool, key), name, err))
				continue
			}
			out = append(out, store.SubnetAlloc{Network: name, NodeID: key, Subnet: subnet})
			used[key] = append(used[key], subnet)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Network != out[j].Network {
			return out[i].Network < out[j].Network
		}
		return out[i].NodeID < out[j].NodeID
	})
	return out, warns
}

func poolName(p subnetPool, key int64) string {
	if p.Name != "" {
		return p.Name
	}
	return fmt.Sprintf("%d", key)
}

func allocKey(name string, nodeID int64) string { return fmt.Sprintf("%s|%d", name, nodeID) }

func sameAllocs(a, b []store.SubnetAlloc) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sortedNodeKeys(set map[int64]bool) []int64 {
	out := make([]int64, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// specsFor собирает задание для узла по выделенным подсетям.
func (m *NetworkManager) specsFor(plan *netPlan, key int64, names []string) []nodes.ClusterNetSpec {
	var out []nodes.ClusterNetSpec
	for _, name := range names {
		if !plan.cluster[name] {
			continue
		}
		subnet := plan.cfg.Alloc(name, key)
		if subnet == "" {
			continue
		}
		spec := nodes.ClusterNetSpec{Name: name, Subnet: subnet}
		if gw, err := nodes.SubnetHost(subnet, 1); err == nil {
			spec.Gateway = gw
		}
		if resolver, err := nodes.SubnetHost(subnet, 2); err == nil {
			spec.Resolver = resolver
		}
		if r, err := nodes.SubnetAutoRange(subnet); err == nil {
			spec.IPRange = r
		}
		out = append(out, spec)
	}
	return out
}

// networksOn перечисляет кластерные сети, нужные узлу.
func (m *NetworkManager) networksOn(plan *netPlan, key int64) []string {
	out := []string{}
	for name := range plan.cluster {
		if plan.usage[name][key] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// PrepareForDeploy заводит на узле кластерные сети стека и возвращает адреса
// резолвера — их сервисы получат в `dns:`.
func (m *NetworkManager) PrepareForDeploy(ctx context.Context, key int64, names []string,
	log func(string)) []string {

	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	if len(names) == 0 {
		return nil
	}
	plan, err := m.Reconcile()
	if err != nil {
		logf("предупреждение: кластерные сети: %v", err)
		return nil
	}
	specs := m.specsFor(plan, key, names)
	if len(specs) == 0 {
		return nil
	}
	for _, w := range plan.warns {
		logf("предупреждение: %s", w)
	}

	ex, err := m.e.cluster.Executor(key)
	if err != nil {
		logf("предупреждение: кластерные сети: %v", err)
		return nil
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	state, err := ex.EnsureClusterNetworks(c, specs)
	if err != nil {
		logf("предупреждение: не удалось подготовить кластерные сети: %v", err)
		return nil
	}

	var dns []string
	for _, st := range state {
		if st.Warning != "" {
			logf("предупреждение: сеть %s: %s", st.Name, st.Warning)
		}
		if st.Created || st.Recreated {
			logf("→ Сеть %s: подсеть %s", st.Name, st.Subnet)
		}
		if st.Resolver != "" {
			dns = append(dns, st.Resolver)
		}
	}
	if len(dns) > 0 {
		logf("→ Резолвер кластера: %s", strings.Join(dns, ", "))
	}
	return dns
}

// renderStackDNS повторяет RenderStack, но добавляет сервисам резолвер кластера.
func (e *Engine) renderStackDNS(st *store.Stack, dns []string) (string, string, error) {
	sp, err := e.db.GetSpace(st.SpaceID)
	if err != nil {
		return "", "", err
	}
	env := mergeEnv(sp.Env, st.Env)
	rendered, _, err := composer.RenderPreview(composer.PrepareInput{
		SpaceSlug: sp.Slug, StackSlug: st.Slug, Project: st.Project,
		Compose: st.Compose, Env: env, Networks: sp.Networks,
		AttachNetworks: sp.AttachNetworks, DNS: dns,
	})
	if err != nil {
		return "", "", err
	}
	return rendered, composer.RenderEnv(env), nil
}

// ---------------------------------------------------------------- обзор для интерфейса

// NetworkNodeView — состояние сети на одном узле.
type NetworkNodeView struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name"`
	// Present — сеть существует в docker этого узла.
	Present bool `json:"present"`
	// Subnet — фактическая подсеть, Planned — выделенная Dockster.
	Subnet     string `json:"subnet"`
	Planned    string `json:"planned"`
	Resolver   string `json:"resolver"`
	Containers int    `json:"containers"`
	// InUse — на узле есть стеки, которым сеть нужна.
	InUse   bool   `json:"in_use"`
	Driver  string `json:"driver"`
	Managed bool   `json:"managed"`
	Error   string `json:"error,omitempty"`
}

// NetworkView — сеть кластера целиком.
type NetworkView struct {
	Name string `json:"name"`
	// Cluster — сеть растянута на несколько узлов.
	Cluster bool `json:"cluster"`
	// Declared — кластерный режим включён вручную, а не автоматикой.
	Declared bool              `json:"declared"`
	Nodes    []NetworkNodeView `json:"nodes"`
	Warning  string            `json:"warning,omitempty"`
}

// Overview собирает сети всех узлов кластера.
func (m *NetworkManager) Overview(ctx context.Context) ([]NetworkView, error) {
	plan, err := m.Reconcile()
	if err != nil {
		return nil, err
	}
	perNode, errs := m.collectNetworks(ctx, plan.nodes)

	names := map[string]bool{}
	for name := range plan.usage {
		names[name] = true
	}
	for _, list := range perNode {
		for _, n := range list {
			names[n.Name] = true
		}
	}

	out := make([]NetworkView, 0, len(names))
	for name := range names {
		view := NetworkView{Name: name, Cluster: plan.cluster[name], Nodes: []NetworkNodeView{}}
		if d := plan.cfg.Declared(name); d != nil && d.Cluster {
			view.Declared = true
		}
		for _, n := range plan.nodes {
			key := nodeKey(n)
			item := NetworkNodeView{
				NodeID: key, NodeName: n.Name,
				Planned: plan.cfg.Alloc(name, key), InUse: plan.usage[name][key],
				Error: errs[key],
			}
			if item.Planned != "" {
				if r, err := nodes.SubnetHost(item.Planned, 2); err == nil {
					item.Resolver = r
				}
			}
			for _, dn := range perNode[key] {
				if dn.Name != name {
					continue
				}
				item.Present, item.Subnet = true, dn.Subnet
				item.Containers, item.Driver, item.Managed = dn.Containers, dn.Driver, dn.Managed
				break
			}
			if !item.Present && !item.InUse && item.Planned == "" && item.Error == "" {
				continue // на этом узле сети нет и не предвидится
			}
			view.Nodes = append(view.Nodes, item)
		}
		view.Warning = overlapWarning(view)
		out = append(out, view)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// overlapWarning ловит главную беду сети на нескольких машинах: одинаковые подсети,
// в которых маршрут до соседа никогда не заработает.
func overlapWarning(v NetworkView) string {
	var live []NetworkNodeView
	for _, n := range v.Nodes {
		if n.Present && n.Subnet != "" {
			live = append(live, n)
		}
	}
	if len(live) < 2 {
		return ""
	}
	for i := 0; i < len(live); i++ {
		for j := i + 1; j < len(live); j++ {
			if !nodes.SubnetsOverlap(live[i].Subnet, live[j].Subnet) {
				continue
			}
			return fmt.Sprintf("подсети пересекаются: %s на «%s» и %s на «%s» — "+
				"пока они одинаковые, контейнеры разных узлов друг друга не увидят",
				live[i].Subnet, live[i].NodeName, live[j].Subnet, live[j].NodeName)
		}
	}
	return ""
}

// collectNetworks опрашивает узлы параллельно: недоступный узел не должен задерживать список.
func (m *NetworkManager) collectNetworks(ctx context.Context, list []*store.Node) (map[int64][]dockerx.Network, map[int64]string) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[int64][]dockerx.Network{}
	errs := map[int64]string{}

	for _, n := range list {
		key := nodeKey(n)
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			errs[key] = err.Error()
			continue
		}
		wg.Add(1)
		go func(key int64, ex nodes.Executor) {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			nets, err := ex.Networks(c)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[key] = err.Error()
				return
			}
			out[key] = nets
		}(key, ex)
	}
	wg.Wait()
	return out, errs
}

// ListOnNode отдаёт сети конкретного узла.
func (m *NetworkManager) ListOnNode(ctx context.Context, key int64) ([]dockerx.Network, error) {
	ex, err := m.e.cluster.Executor(key)
	if err != nil {
		return nil, err
	}
	list, err := ex.Networks(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []dockerx.Network{}
	}
	return list, nil
}

// ---------------------------------------------------------------- изменения

// NetworkInput — создание сети сразу на нескольких узлах.
type NetworkInput struct {
	Name     string  `json:"name"`
	Driver   string  `json:"driver"`
	Subnet   string  `json:"subnet"`
	Gateway  string  `json:"gateway"`
	Internal bool    `json:"internal"`
	Nodes    []int64 `json:"nodes"`
	// Cluster объявляет сеть кластерной сразу, не дожидаясь второго узла.
	Cluster bool `json:"cluster"`
}

// Create заводит сеть на выбранных узлах. Для кластерной подсети выдаёт Dockster,
// поэтому явная подсеть в этом случае игнорируется.
func (m *NetworkManager) Create(ctx context.Context, in NetworkInput) error {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return ErrBadRequest("укажите имя сети")
	}
	keys := in.Nodes
	if len(keys) == 0 {
		keys = []int64{0}
	}
	cluster := in.Cluster || len(keys) > 1

	if cluster {
		cfg := m.e.db.NetworkConfig()
		cfg.SetDeclared(store.ClusterNetwork{Name: name, Cluster: true, Nodes: keys})
		if err := m.e.db.SaveNetworkConfig(cfg); err != nil {
			return err
		}
		_, err := m.Apply(ctx, nil)
		return err
	}

	// Обычная сеть на одном узле — как и раньше, без учёта подсетей.
	ex, err := m.e.cluster.Executor(keys[0])
	if err != nil {
		return err
	}
	return ex.CreateNetwork(ctx, dockerx.NetworkSpec{
		Name: name, Driver: in.Driver, Subnet: in.Subnet, Gateway: in.Gateway,
		Internal: in.Internal, Attachable: true,
	})
}

// SetCluster включает или выключает кластерный режим вручную.
func (m *NetworkManager) SetCluster(ctx context.Context, name string, cluster bool, keys []int64) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrBadRequest("укажите имя сети")
	}
	if predefinedNetworks[name] {
		return ErrBadRequest(fmt.Sprintf("сеть «%s» встроена в docker — растянуть её нельзя", name))
	}
	cfg := m.e.db.NetworkConfig()
	cfg.SetDeclared(store.ClusterNetwork{Name: name, Cluster: cluster, Nodes: keys})
	if !cluster {
		// Выключили режим — подсети возвращаем в пул: держать их занятыми незачем.
		allocs := cfg.Allocs[:0]
		for _, a := range cfg.Allocs {
			if a.Network != name {
				allocs = append(allocs, a)
			}
		}
		cfg.Allocs = allocs
	}
	if err := m.e.db.SaveNetworkConfig(cfg); err != nil {
		return err
	}
	_, err := m.Apply(ctx, nil)
	return err
}

// Remove убирает сеть с указанных узлов (пустой список — со всех, где она есть).
func (m *NetworkManager) Remove(ctx context.Context, name string, keys []int64) error {
	plan, err := m.Reconcile()
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		for _, n := range plan.nodes {
			keys = append(keys, nodeKey(n))
		}
	}
	target := map[int64]bool{}
	for _, k := range keys {
		target[k] = true
	}

	var failed []string
	for _, n := range plan.nodes {
		key := nodeKey(n)
		if !target[key] {
			continue
		}
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			continue
		}
		if err := ex.RemoveNetwork(ctx, name); err != nil {
			// Сети на узле могло и не быть — это не повод считать удаление неудачным.
			if !strings.Contains(strings.ToLower(err.Error()), "not found") {
				failed = append(failed, fmt.Sprintf("%s: %v", n.Name, err))
			}
		}
	}

	cfg := m.e.db.NetworkConfig()
	allocs := cfg.Allocs[:0]
	for _, a := range cfg.Allocs {
		if a.Network == name && target[a.NodeID] {
			continue
		}
		allocs = append(allocs, a)
	}
	cfg.Allocs = allocs
	if d := cfg.Declared(name); d != nil {
		left := []int64{}
		for _, id := range d.Nodes {
			if !target[id] {
				left = append(left, id)
			}
		}
		if len(left) == 0 {
			// Сети больше нигде нет — забываем и решение о ней.
			cfg.Undeclare(name)
		} else {
			cfg.SetDeclared(store.ClusterNetwork{Name: name, Cluster: d.Cluster, Nodes: left})
		}
	}
	if err := m.e.db.SaveNetworkConfig(cfg); err != nil {
		return err
	}
	if len(failed) > 0 {
		return ErrBadRequest("не удалось удалить: " + strings.Join(failed, "; "))
	}
	return nil
}

// ApplyResult — итог раскладки сетей по узлам.
type ApplyResult struct {
	Log      []string `json:"log"`
	Networks int      `json:"networks"`
	Records  int      `json:"records"`
}

// Apply приводит кластерные сети всех узлов к выданным подсетям и обновляет таблицу имён.
func (m *NetworkManager) Apply(ctx context.Context, log func(string)) (*ApplyResult, error) {
	res := &ApplyResult{Log: []string{}}
	logf := func(format string, a ...any) {
		line := fmt.Sprintf(format, a...)
		res.Log = append(res.Log, line)
		if log != nil {
			log(line)
		}
	}

	plan, err := m.Reconcile()
	if err != nil {
		return nil, err
	}
	for _, w := range plan.warns {
		logf("! %s", w)
	}
	if len(plan.cluster) == 0 {
		logf("Кластерных сетей нет: каждая сеть живёт на своём узле")
	}

	for _, n := range plan.nodes {
		key := nodeKey(n)
		names := m.networksOn(plan, key)
		if len(names) == 0 {
			continue
		}
		specs := m.specsFor(plan, key, names)
		if len(specs) == 0 {
			continue
		}
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			logf("! Узел %s: %v", n.Name, err)
			continue
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		state, err := ex.EnsureClusterNetworks(c, specs)
		cancel()
		if err != nil {
			logf("! Узел %s: %v", n.Name, err)
			continue
		}
		for _, st := range state {
			res.Networks++
			switch {
			case st.Warning != "":
				logf("! Узел %s, сеть %s: %s", n.Name, st.Name, st.Warning)
			default:
				logf("✓ Узел %s: %s → %s, резолвер %s", n.Name, st.Name, st.Subnet, st.Resolver)
			}
		}
	}

	records, err := m.syncDNS(ctx, plan)
	if err != nil {
		logf("! Таблица имён: %v", err)
	} else {
		res.Records = records
		logf("Таблица имён кластера: записей %d", records)
	}
	return res, nil
}

package core

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Общий DNS кластера. Мастер собирает с узлов имена их контейнеров в кластерных
// сетях и раздаёт всем узлам единую таблицу; резолвер узла отвечает по ней, а всё
// незнакомое отправляет дальше — в докеровский DNS, где живут короткие имена стека.

// dnsTTL — короткий срок жизни ответа: контейнер после пересоздания меняет адрес,
// и запись не должна залипать в кеше клиента дольше одного цикла синхронизации.
const dnsTTL = 20

// dnsSyncInterval — как часто мастер обходит узлы. Деплой обновляет таблицу сам,
// цикл нужен для всего, что произошло мимо Dockster.
const dnsSyncInterval = 60 * time.Second

// SyncDNS пересобирает таблицу имён и раздаёт её узлам.
func (m *NetworkManager) SyncDNS(ctx context.Context) (int, error) {
	plan, err := m.Reconcile()
	if err != nil {
		return 0, err
	}
	return m.syncDNS(ctx, plan)
}

func (m *NetworkManager) syncDNS(ctx context.Context, plan *netPlan) (int, error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	endpoints := []nodes.DNSEndpoint{}

	for _, n := range plan.nodes {
		if len(m.networksOn(plan, nodeKey(n))) == 0 {
			continue // на узле кластерных сетей нет — и рассказывать о нём нечего
		}
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(ex nodes.Executor) {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			eps, err := ex.DNSEndpoints(c)
			if err != nil {
				return
			}
			mu.Lock()
			endpoints = append(endpoints, eps...)
			mu.Unlock()
		}(ex)
	}
	wg.Wait()

	records := buildDNSRecords(endpoints, plan.cluster)
	for _, n := range plan.nodes {
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			continue
		}
		// Узлу без кластерных сетей резолвер не нужен — гасим, если он там остался.
		spec := nodes.DNSSpec{Enabled: len(m.networksOn(plan, nodeKey(n))) > 0, TTL: dnsTTL}
		if spec.Enabled {
			spec.Records = records
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		if err := ex.ApplyDNS(c, spec); err != nil {
			m.e.log.Printf("таблица имён на узле %s: %v", n.Name, err)
		}
		cancel()
	}
	return len(records), nil
}

// buildDNSRecords оставляет только имена из кластерных сетей: остальные и так
// резолвятся докеровским DNS своего узла.
func buildDNSRecords(endpoints []nodes.DNSEndpoint, cluster map[string]bool) []nodes.DNSRecord {
	seen := map[string]bool{}
	out := []nodes.DNSRecord{}
	for _, ep := range endpoints {
		if !cluster[ep.Network] || ep.IP == "" {
			continue
		}
		for _, alias := range ep.Aliases {
			key := alias + "|" + ep.IP
			if alias == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, nodes.DNSRecord{Name: alias, IP: ep.IP})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].IP < out[j].IP
	})
	return out
}

// DNSTable отдаёт текущую таблицу имён — она же ответ на вопрос «почему не резолвится».
func (m *NetworkManager) DNSTable(ctx context.Context) ([]nodes.DNSRecord, error) {
	plan, err := m.Reconcile()
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	all := []nodes.DNSEndpoint{}
	for _, n := range plan.nodes {
		if len(m.networksOn(plan, nodeKey(n))) == 0 {
			continue
		}
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(ex nodes.Executor) {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			eps, err := ex.DNSEndpoints(c)
			if err != nil {
				return
			}
			mu.Lock()
			all = append(all, eps...)
			mu.Unlock()
		}(ex)
	}
	wg.Wait()
	return buildDNSRecords(all, plan.cluster), nil
}

// DNSNodeState — состояние резолвера на узле.
type DNSNodeState struct {
	NodeID   int64           `json:"node_id"`
	NodeName string          `json:"node_name"`
	State    *nodes.DNSState `json:"state"`
	Error    string          `json:"error,omitempty"`
}

// DNSStatus опрашивает резолверы узлов.
func (m *NetworkManager) DNSStatus(ctx context.Context) []DNSNodeState {
	list, err := m.e.db.ListNodes()
	if err != nil {
		return nil
	}
	out := make([]DNSNodeState, 0, len(list))
	for _, n := range list {
		item := DNSNodeState{NodeID: nodeKey(n), NodeName: n.Name}
		ex, err := m.e.cluster.executorForNode(n)
		if err != nil {
			item.Error = err.Error()
			out = append(out, item)
			continue
		}
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		st, err := ex.DNSState(c)
		cancel()
		if err != nil {
			item.Error = err.Error()
		} else {
			item.State = st
		}
		out = append(out, item)
	}
	return out
}

// StartNetworkSync держит таблицу имён свежей: контейнеры перезапускаются и меняют
// адреса без участия Dockster.
func (e *Engine) StartNetworkSync(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(dnsSyncInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if _, err := e.Networks().SyncDNS(ctx); err != nil {
				e.log.Printf("синхронизация имён кластера: %v", err)
			}
		}
	}()
}

// refreshDNSSoon обновляет таблицу вскоре после деплоя: контейнерам нужно время,
// чтобы подняться и получить адреса.
func (e *Engine) refreshDNSSoon() {
	time.AfterFunc(5*time.Second, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := e.Networks().SyncDNS(ctx); err != nil {
			e.log.Printf("обновление имён кластера: %v", err)
		}
	})
}

// clusterSubnetsOn возвращает подсети кластерных сетей узла — их открывает фаервол.
func (e *Engine) clusterSubnetsOn(n *store.Node) []string {
	cfg := e.db.NetworkConfig()
	out := []string{}
	for _, a := range cfg.Allocs {
		if a.NodeID == nodeKey(n) && a.Subnet != "" {
			out = append(out, a.Subnet)
		}
	}
	sort.Strings(out)
	return out
}

package nodes

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/dargen/dockster/internal/dockerx"
)

// ClusterNetSpec — кластерная сеть глазами узла: имя одно на весь кластер,
// подсеть у каждого узла своя.
type ClusterNetSpec struct {
	Name    string `json:"name"`
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway"`
	// IPRange — часть подсети, из которой docker раздаёт адреса контейнерам.
	IPRange string `json:"ip_range"`
	// Resolver — адрес, который в этой сети занимает сам Dockster: на нём отвечает
	// резолвер кластера, его же compose получает в `dns:`.
	Resolver string `json:"resolver"`
}

// ClusterNetState — что из задуманного получилось на узле.
type ClusterNetState struct {
	Name   string `json:"name"`
	Subnet string `json:"subnet"`
	// Resolver — фактический адрес резолвера в этой сети; пусто — подключиться не вышло.
	Resolver string `json:"resolver"`
	// Created и Recreated показывают, что сеть заводилась заново.
	Created   bool   `json:"created"`
	Recreated bool   `json:"recreated"`
	Warning   string `json:"warning,omitempty"`
}

// EnsureClusterNetworks приводит кластерные сети узла к выданным подсетям и
// подключает к ним сам Dockster: без адреса внутри сети резолвер контейнерам не виден.
func (l *Local) EnsureClusterNetworks(ctx context.Context, specs []ClusterNetSpec) ([]ClusterNetState, error) {
	out := make([]ClusterNetState, 0, len(specs))
	for _, spec := range specs {
		st := l.ensureClusterNetwork(ctx, spec)
		out = append(out, st)
	}
	if len(out) > 0 {
		// Резолвер нужен ровно тогда, когда на узле появилась кластерная сеть.
		if err := l.startDNS(); err != nil && len(out) > 0 {
			out[0].Warning = strings.TrimSpace(out[0].Warning + " " + err.Error())
		}
	}
	return out, nil
}

func (l *Local) ensureClusterNetwork(ctx context.Context, spec ClusterNetSpec) ClusterNetState {
	st := ClusterNetState{Name: spec.Name, Subnet: spec.Subnet}
	if strings.TrimSpace(spec.Name) == "" {
		st.Warning = "не задано имя сети"
		return st
	}

	list, err := l.docker.ListNetworks(ctx)
	if err != nil {
		st.Warning = err.Error()
		return st
	}
	var cur *dockerx.Network
	for i := range list {
		if list[i].Name == spec.Name {
			cur = &list[i]
			break
		}
	}

	switch {
	case cur == nil:
		if err := l.createClusterNetwork(ctx, spec); err != nil {
			st.Warning = err.Error()
			st.Subnet = ""
			return st
		}
		st.Created = true
	case cur.Subnet == spec.Subnet:
		// Уже в нужном виде.
	case cur.Containers > 0:
		// Пересоздать сеть с контейнерами внутри docker не даст, да и незачем:
		// стек продолжит работать, просто без связности с соседними узлами.
		st.Subnet = cur.Subnet
		st.Warning = fmt.Sprintf("сеть уже существует с подсетью %s; чтобы включить кластерный режим, "+
			"остановите использующие её стеки и примените сети заново", cur.Subnet)
	default:
		if err := l.docker.RemoveNetwork(ctx, spec.Name); err != nil {
			st.Subnet = cur.Subnet
			st.Warning = fmt.Sprintf("не удалось пересоздать сеть с подсетью %s: %v", spec.Subnet, err)
			break
		}
		if err := l.createClusterNetwork(ctx, spec); err != nil {
			st.Warning = err.Error()
			st.Subnet = ""
			break
		}
		st.Recreated = true
	}

	if st.Subnet == "" {
		return st
	}
	addr, err := l.attachSelf(ctx, spec, st.Subnet)
	if err != nil {
		st.Warning = strings.TrimSpace(st.Warning + " резолвер не подключён к сети: " + err.Error())
		return st
	}
	st.Resolver = addr
	return st
}

func (l *Local) createClusterNetwork(ctx context.Context, spec ClusterNetSpec) error {
	_, err := l.docker.CreateNetwork(ctx, dockerx.NetworkSpec{
		Name: spec.Name, Driver: "bridge", Subnet: spec.Subnet,
		Gateway: spec.Gateway, IPRange: spec.IPRange, Attachable: true,
	})
	if err != nil {
		return fmt.Errorf("создание сети %s (%s): %w", spec.Name, spec.Subnet, err)
	}
	return nil
}

// attachSelf подключает контейнер Dockster к сети и возвращает его адрес в ней.
func (l *Local) attachSelf(ctx context.Context, spec ClusterNetSpec, subnet string) (string, error) {
	self, err := l.selfContainer(ctx)
	if err != nil {
		return "", err
	}
	if ep, ok := self.NetworkSettings.Networks[spec.Name]; ok && ep.IPAddress != "" {
		return ep.IPAddress, nil
	}

	want := spec.Resolver
	if subnet != spec.Subnet {
		// Подсеть оказалась чужой — адрес резолвера считаем по ней же.
		if addr, err := SubnetHost(subnet, 2); err == nil {
			want = addr
		} else {
			want = ""
		}
	}
	if err := l.docker.ConnectNetworkIP(ctx, spec.Name, self.ID, want, nil); err != nil {
		// Желаемый адрес мог оказаться занят — тогда берём любой свободный:
		// мастер узнает фактический из ответа.
		if err2 := l.docker.ConnectNetworkIP(ctx, spec.Name, self.ID, "", nil); err2 != nil {
			return "", err
		}
	}
	self, err = l.selfContainer(ctx)
	if err != nil {
		return "", err
	}
	ep, ok := self.NetworkSettings.Networks[spec.Name]
	if !ok || ep.IPAddress == "" {
		return "", fmt.Errorf("контейнер Dockster не получил адрес в сети %s", spec.Name)
	}
	return ep.IPAddress, nil
}

// selfContainer находит контейнер, в котором работает сам Dockster.
func (l *Local) selfContainer(ctx context.Context) (*dockerx.InspectResult, error) {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return nil, fmt.Errorf("не удалось определить свой контейнер")
	}
	insp, err := l.docker.Inspect(ctx, host)
	if err != nil || insp == nil || insp.ID == "" {
		return nil, fmt.Errorf("Dockster запущен не в контейнере — резолвер кластера недоступен")
	}
	return insp, nil
}

// ---------------------------------------------------------------- резолвер

// startDNS поднимает резолвер узла, если он ещё не работает.
func (l *Local) startDNS() error {
	l.dnsMu.Lock()
	defer l.dnsMu.Unlock()
	if l.dns != nil {
		return nil
	}
	srv := NewDNSServer()
	srv.SetUpstream(resolvConfServers("/etc/resolv.conf"))
	if err := srv.Start(fmt.Sprintf(":%d", DNSPort)); err != nil {
		return err
	}
	l.dns = srv
	return nil
}

// ApplyDNS принимает общую таблицу имён кластера.
func (l *Local) ApplyDNS(ctx context.Context, spec DNSSpec) error {
	if !spec.Enabled {
		l.dnsMu.Lock()
		srv := l.dns
		l.dns = nil
		l.dnsMu.Unlock()
		if srv != nil {
			srv.Stop()
		}
		return nil
	}
	if err := l.startDNS(); err != nil {
		return err
	}
	l.dnsMu.Lock()
	srv := l.dns
	l.dnsMu.Unlock()
	if srv == nil {
		return fmt.Errorf("резолвер не запущен")
	}
	if len(spec.Upstream) > 0 {
		srv.SetUpstream(spec.Upstream)
	}
	srv.SetTTL(spec.TTL)
	srv.SetRecords(spec.Records)
	return nil
}

func (l *Local) DNSState(ctx context.Context) (*DNSState, error) {
	l.dnsMu.Lock()
	srv := l.dns
	l.dnsMu.Unlock()
	if srv == nil {
		return &DNSState{Upstream: []string{}}, nil
	}
	return &DNSState{
		Running: true, Addr: srv.Addr(), Records: srv.Records(), Upstream: srv.Upstream(),
	}, nil
}

// DNSEndpoints перечисляет имена контейнеров узла с их адресами: из этих кусочков
// мастер собирает общую таблицу кластера.
func (l *Local) DNSEndpoints(ctx context.Context) ([]DNSEndpoint, error) {
	list, err := l.docker.ListContainers(ctx, "", false)
	if err != nil {
		return nil, err
	}
	out := []DNSEndpoint{}
	for _, c := range list {
		if c.State != "running" {
			continue
		}
		insp, err := l.docker.Inspect(ctx, c.ID)
		if err != nil || insp == nil {
			continue
		}
		for name, ep := range insp.NetworkSettings.Networks {
			if ep.IPAddress == "" {
				continue
			}
			aliases := clusterAliases(ep.Aliases, c.ID, c.Name, c.Service)
			if len(aliases) == 0 {
				continue
			}
			out = append(out, DNSEndpoint{
				Project: c.Project, Service: c.Service, Network: name,
				IP: ep.IPAddress, Aliases: aliases,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Network != out[j].Network {
			return out[i].Network < out[j].Network
		}
		return out[i].IP < out[j].IP
	})
	return out, nil
}

// clusterAliases отбирает имена, которые имеет смысл раздавать по всему кластеру.
// Короткое имя сервиса и идентификатор контейнера отбрасываем: одинаковые «web»
// из разных стеков превратили бы резолвинг в лотерею, а по идентификатору никто не ходит.
func clusterAliases(aliases []string, id, name, service string) []string {
	out := []string{}
	for _, a := range aliases {
		a = strings.TrimSpace(strings.ToLower(a))
		switch {
		case a == "", a == service, a == name:
			continue
		case len(a) >= 8 && strings.HasPrefix(id, a):
			continue
		}
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

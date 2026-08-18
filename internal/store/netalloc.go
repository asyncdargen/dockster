package store

import (
	"encoding/json"
	"sort"
)

// Учёт кластерных сетей. Хранится там же, где настройки фаервола и реестры, —
// одним JSON-документом в settings: записей десятки, отдельная таблица им не нужна.

// ClusterNetwork — сеть, объявленная кластерной вручную. Автоматика включает
// кластерный режим и без записи, как только сеть оказывается нужна второму узлу;
// запись нужна, чтобы растянуть сеть заранее или закрепить её за конкретными узлами.
type ClusterNetwork struct {
	Name string `json:"name"`
	// Cluster = false с непустым Nodes означает «сеть заведена на этих узлах,
	// но растягивать её не надо».
	Cluster bool `json:"cluster"`
	// Nodes — узлы, на которых сеть должна существовать (0 — узел мастера).
	Nodes []int64 `json:"nodes"`
}

// SubnetAlloc — подсеть, выданная сети на конкретном узле. Пока запись жива,
// подсеть не достанется никому другому.
type SubnetAlloc struct {
	Network string `json:"network"`
	NodeID  int64  `json:"node_id"`
	Subnet  string `json:"subnet"`
}

// NetworkConfig — всё, что Dockster помнит о кластерных сетях.
type NetworkConfig struct {
	Networks []ClusterNetwork `json:"networks"`
	Allocs   []SubnetAlloc    `json:"allocs"`
}

func (s *Store) NetworkConfig() NetworkConfig {
	var c NetworkConfig
	raw, _ := s.GetSetting("cluster_networks")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &c)
	}
	if c.Networks == nil {
		c.Networks = []ClusterNetwork{}
	}
	if c.Allocs == nil {
		c.Allocs = []SubnetAlloc{}
	}
	return c
}

func (s *Store) SaveNetworkConfig(c NetworkConfig) error {
	sort.Slice(c.Networks, func(i, j int) bool { return c.Networks[i].Name < c.Networks[j].Name })
	sort.Slice(c.Allocs, func(i, j int) bool {
		if c.Allocs[i].Network != c.Allocs[j].Network {
			return c.Allocs[i].Network < c.Allocs[j].Network
		}
		return c.Allocs[i].NodeID < c.Allocs[j].NodeID
	})
	return s.SetSetting("cluster_networks", encodeJSON(c))
}

// Declared ищет объявление сети.
func (c NetworkConfig) Declared(name string) *ClusterNetwork {
	for i := range c.Networks {
		if c.Networks[i].Name == name {
			return &c.Networks[i]
		}
	}
	return nil
}

// Alloc возвращает подсеть сети на узле; пусто — не выделялась.
func (c NetworkConfig) Alloc(network string, nodeID int64) string {
	for _, a := range c.Allocs {
		if a.Network == network && a.NodeID == nodeID {
			return a.Subnet
		}
	}
	return ""
}

// NodeAllocs перечисляет подсети, занятые на узле.
func (c NetworkConfig) NodeAllocs(nodeID int64) []string {
	out := []string{}
	for _, a := range c.Allocs {
		if a.NodeID == nodeID {
			out = append(out, a.Subnet)
		}
	}
	return out
}

// SetDeclared запоминает решение пользователя о сети. Запись живёт и с Cluster = false:
// это явный отказ от кластерного режима, иначе автоматика включила бы его обратно,
// как только сеть окажется нужна второму узлу.
func (c *NetworkConfig) SetDeclared(n ClusterNetwork) {
	if n.Nodes == nil {
		n.Nodes = []int64{}
	}
	for i := range c.Networks {
		if c.Networks[i].Name == n.Name {
			c.Networks[i] = n
			return
		}
	}
	c.Networks = append(c.Networks, n)
}

// Undeclare забывает решение о сети — например, когда сеть удалена отовсюду.
func (c *NetworkConfig) Undeclare(name string) {
	out := c.Networks[:0]
	for _, n := range c.Networks {
		if n.Name != name {
			out = append(out, n)
		}
	}
	c.Networks = out
}

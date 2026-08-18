package core

import (
	"testing"

	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

func testPools() map[int64]subnetPool {
	return map[int64]subnetPool{
		0: {Name: "мастер", Subnet: "172.28.0.0/16"},
		2: {Name: "vps", Subnet: "172.29.0.0/16"},
	}
}

func allocOf(list []store.SubnetAlloc, network string, node int64) string {
	for _, a := range list {
		if a.Network == network && a.NodeID == node {
			return a.Subnet
		}
	}
	return ""
}

func TestAllocationsDoNotOverlapOnOneNode(t *testing.T) {
	want := map[string][]int64{
		"shared": {0, 2},
		"data":   {0, 2},
	}
	got, warns := planAllocations(nil, want, testPools())
	if len(warns) != 0 {
		t.Fatalf("неожиданные предупреждения: %v", warns)
	}
	if len(got) != 4 {
		t.Fatalf("выдано %d подсетей, ожидалось 4: %v", len(got), got)
	}
	for _, node := range []int64{0, 2} {
		a := allocOf(got, "shared", node)
		b := allocOf(got, "data", node)
		if a == "" || b == "" {
			t.Fatalf("узел %d остался без подсети: %v", node, got)
		}
		if nodes.SubnetsOverlap(a, b) {
			t.Fatalf("на узле %d подсети пересекаются: %s и %s", node, a, b)
		}
	}
	// Разным узлам одна и та же сеть достаётся разными подсетями — иначе маршрут
	// через приватную сеть указывал бы сам на себя.
	if nodes.SubnetsOverlap(allocOf(got, "shared", 0), allocOf(got, "shared", 2)) {
		t.Fatal("подсети одной сети на разных узлах пересекаются")
	}
}

func TestAllocationsAreStable(t *testing.T) {
	want := map[string][]int64{"shared": {0, 2}}
	first, _ := planAllocations(nil, want, testPools())

	want["data"] = []int64{0}
	second, _ := planAllocations(first, want, testPools())

	if allocOf(second, "shared", 0) != allocOf(first, "shared", 0) {
		t.Fatalf("подсеть работающей сети сменилась: %s → %s",
			allocOf(first, "shared", 0), allocOf(second, "shared", 0))
	}
	if nodes.SubnetsOverlap(allocOf(second, "data", 0), allocOf(second, "shared", 0)) {
		t.Fatal("новая сеть заняла подсеть уже существующей")
	}
}

func TestFreedSubnetIsReused(t *testing.T) {
	want := map[string][]int64{"shared": {0}, "data": {0}}
	first, _ := planAllocations(nil, want, testPools())
	freed := allocOf(first, "shared", 0)

	// Сеть перестала быть кластерной — её подсеть обязана вернуться в пул узла.
	delete(want, "shared")
	second, _ := planAllocations(first, want, testPools())
	if allocOf(second, "shared", 0) != "" {
		t.Fatal("подсеть удалённой сети осталась занятой")
	}

	want["logs"] = []int64{0}
	third, _ := planAllocations(second, want, testPools())
	if got := allocOf(third, "logs", 0); got != freed {
		t.Fatalf("освободившаяся подсеть %s не переиспользована, выдана %s", freed, got)
	}
}

func TestNodeWithoutPoolIsReported(t *testing.T) {
	pools := testPools()
	pools[3] = subnetPool{Name: "домашний"}
	got, warns := planAllocations(nil, map[string][]int64{"shared": {0, 3}}, pools)
	if allocOf(got, "shared", 3) != "" {
		t.Fatal("узлу без docker-подсети выдана подсеть")
	}
	if len(warns) != 1 {
		t.Fatalf("предупреждений %d, ожидалось одно: %v", len(warns), warns)
	}
}

func TestOverlapWarningCatchesEqualSubnets(t *testing.T) {
	view := NetworkView{Name: "shared", Cluster: true, Nodes: []NetworkNodeView{
		{NodeName: "мастер", Present: true, Subnet: "172.18.0.0/16"},
		{NodeName: "vps", Present: true, Subnet: "172.18.0.0/16"},
	}}
	if overlapWarning(view) == "" {
		t.Fatal("одинаковые подсети на двух узлах должны вызывать предупреждение")
	}

	view.Nodes[1].Subnet = "172.29.1.0/24"
	if w := overlapWarning(view); w != "" {
		t.Fatalf("непересекающиеся подсети вызвали предупреждение: %s", w)
	}
}

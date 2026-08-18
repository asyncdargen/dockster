package nodes

import "testing"

func TestCarveSubnetSkipsUsed(t *testing.T) {
	first, err := CarveSubnet("172.28.0.0/16", nil, ClusterSubnetBits)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CarveSubnet("172.28.0.0/16", []string{first}, ClusterSubnetBits)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || SubnetsOverlap(first, second) {
		t.Fatalf("второй блок %s пересекается с первым %s", second, first)
	}
}

// Занятой считается и подсеть, которая просто накрывает кандидата: docker не даст
// создать сеть, перекрывающую уже существующую.
func TestCarveSubnetRespectsWiderRanges(t *testing.T) {
	got, err := CarveSubnet("10.200.0.0/16", []string{"10.200.0.0/18"}, ClusterSubnetBits)
	if err != nil {
		t.Fatal(err)
	}
	if SubnetsOverlap(got, "10.200.0.0/18") {
		t.Fatalf("выдан блок %s внутри занятого диапазона", got)
	}
}

func TestCarveSubnetRejectsTooSmallPool(t *testing.T) {
	if _, err := CarveSubnet("192.168.5.0/24", nil, ClusterSubnetBits); err == nil {
		t.Fatal("из /24 нельзя нарезать /24, но ошибки нет")
	}
}

func TestSubnetHostAndAutoRange(t *testing.T) {
	gw, err := SubnetHost("172.28.7.0/24", 1)
	if err != nil || gw != "172.28.7.1" {
		t.Fatalf("шлюз %q (%v), ожидался 172.28.7.1", gw, err)
	}
	resolver, err := SubnetHost("172.28.7.0/24", 2)
	if err != nil || resolver != "172.28.7.2" {
		t.Fatalf("адрес резолвера %q (%v), ожидался 172.28.7.2", resolver, err)
	}
	// Автоматический диапазон docker не должен захватывать адрес резолвера.
	rng, err := SubnetAutoRange("172.28.7.0/24")
	if err != nil || rng != "172.28.7.128/25" {
		t.Fatalf("диапазон %q (%v), ожидался 172.28.7.128/25", rng, err)
	}
	if !SubnetsOverlap(rng, "172.28.7.128/25") || SubnetsOverlap(rng, "172.28.7.2/32") {
		t.Fatalf("диапазон %s накрывает адрес резолвера", rng)
	}
}

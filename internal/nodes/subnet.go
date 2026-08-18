package nodes

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
)

// Кластерная сеть живёт на каждом узле своей подсетью: одинаковые подсети на разных
// машинах сделали бы маршрутизацию через WireGuard невозможной — пакет к 172.18.0.5
// уходил бы в собственный мост, а не к соседу. Подсети режутся из пула узла
// (Node.DockerSubnet), потому что именно он попадает в AllowedIPs меша.

// ClusterSubnetBits — размер блока, который выделяется сети на узле.
const ClusterSubnetBits = 24

// CarveSubnet выбирает свободный блок /bits внутри пула узла, обходя занятые.
func CarveSubnet(pool string, used []string, bits int) (string, error) {
	_, ipnet, err := net.ParseCIDR(strings.TrimSpace(pool))
	if err != nil {
		return "", fmt.Errorf("некорректная подсеть узла %q: %w", pool, err)
	}
	base := ipnet.IP.To4()
	if base == nil {
		return "", fmt.Errorf("поддерживается только IPv4, а не %s", pool)
	}
	ones, _ := ipnet.Mask.Size()
	if bits <= ones || bits > 30 {
		return "", fmt.Errorf("из подсети %s нельзя нарезать блок /%d", pool, bits)
	}

	start := binary.BigEndian.Uint32(base)
	step := uint32(1) << uint(32-bits)
	count := uint32(1) << uint(bits-ones)
	// Больше нескольких тысяч блоков перебирать бессмысленно: столько сетей на узле
	// не бывает, а цикл на /8 растянулся бы на миллионы шагов.
	if count > 4096 {
		count = 4096
	}
	// Нулевой блок пропускаем: на него чаще всего попадают сети, заведённые руками.
	for i := uint32(1); i < count; i++ {
		candidate := fmt.Sprintf("%s/%d", uint32IP(start+i*step), bits)
		if !OverlapsAny(candidate, used) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("в подсети %s не осталось свободных блоков /%d", pool, bits)
}

// SubnetHost возвращает n-й адрес подсети: первый обычно занимает шлюз docker,
// второй мы оставляем себе под резолвер.
func SubnetHost(cidr string, n int) (string, error) {
	_, ipnet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return "", fmt.Errorf("некорректная подсеть %q: %w", cidr, err)
	}
	base := ipnet.IP.To4()
	if base == nil {
		return "", fmt.Errorf("поддерживается только IPv4, а не %s", cidr)
	}
	ones, _ := ipnet.Mask.Size()
	size := uint32(1) << uint(32-ones)
	if uint32(n) >= size {
		return "", fmt.Errorf("адрес %d не помещается в %s", n, cidr)
	}
	return uint32IP(binary.BigEndian.Uint32(base) + uint32(n)), nil
}

// SubnetAutoRange отдаёт верхнюю половину подсети — из неё docker раздаёт адреса
// контейнерам. Нижняя половина остаётся свободной, чтобы резолвер гарантированно
// получил заранее известный адрес, а не то, что успел занять чужой контейнер.
func SubnetAutoRange(cidr string) (string, error) {
	_, ipnet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return "", fmt.Errorf("некорректная подсеть %q: %w", cidr, err)
	}
	base := ipnet.IP.To4()
	if base == nil {
		return "", fmt.Errorf("поддерживается только IPv4, а не %s", cidr)
	}
	ones, _ := ipnet.Mask.Size()
	if ones >= 30 {
		return cidr, nil
	}
	half := uint32(1) << uint(32-ones-1)
	return fmt.Sprintf("%s/%d", uint32IP(binary.BigEndian.Uint32(base)+half), ones+1), nil
}

// SubnetsOverlap отвечает, пересекаются ли две подсети.
func SubnetsOverlap(a, b string) bool {
	_, na, err := net.ParseCIDR(strings.TrimSpace(a))
	if err != nil {
		return false
	}
	_, nb, err := net.ParseCIDR(strings.TrimSpace(b))
	if err != nil {
		return false
	}
	return na.Contains(nb.IP) || nb.Contains(na.IP)
}

// OverlapsAny проверяет подсеть на пересечение со списком занятых.
func OverlapsAny(candidate string, used []string) bool {
	for _, u := range used {
		if strings.TrimSpace(u) == "" {
			continue
		}
		if SubnetsOverlap(candidate, u) {
			return true
		}
	}
	return false
}

func uint32IP(v uint32) string {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], v)
	return net.IP(buf[:]).String()
}

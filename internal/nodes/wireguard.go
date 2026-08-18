package nodes

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"strings"

	"golang.org/x/crypto/curve25519"
)

// GenerateWGKeys создаёт пару ключей WireGuard (X25519) без внешних утилит.
func GenerateWGKeys() (privateKey, publicKey string, err error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return "", "", err
	}
	// Обязательный clamping приватного ключа X25519.
	priv[0] &= 248
	priv[31] &= 127
	priv[31] |= 64

	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(priv[:]),
		base64.StdEncoding.EncodeToString(pub), nil
}

// PublicKeyFor восстанавливает публичный ключ по приватному.
func PublicKeyFor(privateKey string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(privateKey))
	if err != nil || len(raw) != 32 {
		return "", fmt.Errorf("некорректный приватный ключ")
	}
	pub, err := curve25519.X25519(raw, curve25519.Basepoint)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pub), nil
}

// BuildWGConfig собирает wg0.conf для узла.
//
// PostUp разрешает форвардинг через туннель: docker по умолчанию держит цепочку FORWARD
// в DROP, из-за чего пакеты из контейнеров в туннель молча терялись бы. MASQUERADE
// подменяет адрес источника на адрес узла — так ответная сторона гарантированно знает
// обратный маршрут, даже если её docker-подсеть о нашей не осведомлена.
func BuildWGConfig(spec WGSpec) (string, error) {
	if spec.PrivateKey == "" {
		return "", fmt.Errorf("не задан приватный ключ узла")
	}
	if spec.Address == "" {
		return "", fmt.Errorf("не задан адрес узла в приватной сети")
	}
	port := spec.ListenPort
	if port == 0 {
		port = 51820
	}

	var sb strings.Builder
	sb.WriteString("# Файл сгенерирован Dockster\n")
	sb.WriteString("[Interface]\n")
	fmt.Fprintf(&sb, "PrivateKey = %s\n", spec.PrivateKey)
	fmt.Fprintf(&sb, "Address = %s\n", withMask(spec.Address, 24))
	fmt.Fprintf(&sb, "ListenPort = %d\n", port)
	sb.WriteString("PostUp = iptables -I FORWARD -i wg0 -j ACCEPT; " +
		"iptables -I FORWARD -o wg0 -j ACCEPT; " +
		"iptables -t nat -A POSTROUTING -o wg0 -j MASQUERADE\n")
	sb.WriteString("PostDown = iptables -D FORWARD -i wg0 -j ACCEPT; " +
		"iptables -D FORWARD -o wg0 -j ACCEPT; " +
		"iptables -t nat -D POSTROUTING -o wg0 -j MASQUERADE\n")

	for _, p := range spec.Peers {
		if p.PublicKey == "" {
			continue
		}
		sb.WriteString("\n[Peer]\n")
		fmt.Fprintf(&sb, "PublicKey = %s\n", p.PublicKey)
		allowed := p.AllowedIPs
		if len(allowed) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "AllowedIPs = %s\n", strings.Join(allowed, ", "))
		if p.Endpoint != "" {
			fmt.Fprintf(&sb, "Endpoint = %s\n", p.Endpoint)
		}
		ka := p.Keepalive
		if ka == 0 {
			ka = 25
		}
		fmt.Fprintf(&sb, "PersistentKeepalive = %d\n", ka)
	}
	return sb.String(), nil
}

// withMask дописывает префикс, если его нет.
func withMask(addr string, bits int) string {
	if strings.Contains(addr, "/") {
		return addr
	}
	return fmt.Sprintf("%s/%d", addr, bits)
}

// NextWGAddress подбирает свободный адрес в сети 10.90.0.0/24.
func NextWGAddress(used []string) (string, error) {
	taken := map[string]bool{}
	for _, u := range used {
		taken[strings.SplitN(strings.TrimSpace(u), "/", 2)[0]] = true
	}
	for i := 1; i < 255; i++ {
		candidate := fmt.Sprintf("10.90.0.%d", i)
		if !taken[candidate] {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("свободные адреса в приватной сети закончились")
}

// NextDockerSubnet подбирает свободную /16 для docker-сетей узла.
// Диапазоны идут подряд от 172.28, чтобы не пересекаться с типовыми 172.17–172.27,
// которые docker раздаёт сам.
func NextDockerSubnet(used []string) (string, error) {
	taken := map[string]bool{}
	for _, u := range used {
		taken[strings.TrimSpace(u)] = true
	}
	for i := 28; i <= 31; i++ {
		candidate := fmt.Sprintf("172.%d.0.0/16", i)
		if !taken[candidate] {
			return candidate, nil
		}
	}
	for i := 16; i <= 31; i++ {
		candidate := fmt.Sprintf("10.%d.0.0/16", 200+i-16)
		if !taken[candidate] {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("свободные подсети закончились")
}

// ValidateSubnet проверяет корректность CIDR.
func ValidateSubnet(s string) error {
	if s == "" {
		return nil
	}
	_, _, err := net.ParseCIDR(s)
	if err != nil {
		return fmt.Errorf("некорректная подсеть %q: %w", s, err)
	}
	return nil
}

package nodes

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"
)

// dnsQuery собирает запрос типа qtype к имени name.
func dnsQuery(name string, qtype uint16) []byte {
	msg := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	for _, label := range strings.Split(name, ".") {
		msg = append(msg, byte(len(label)))
		msg = append(msg, label...)
	}
	msg = append(msg, 0x00)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[0:2], qtype)
	binary.BigEndian.PutUint16(tail[2:4], dnsClassIN)
	return append(msg, tail[:]...)
}

// answerIPs вытаскивает адреса из ответа, пропуская секцию вопроса.
func answerIPs(t *testing.T, resp []byte) []string {
	t.Helper()
	if len(resp) < 12 {
		t.Fatalf("ответ короче заголовка: %d байт", len(resp))
	}
	_, _, end, ok := dnsQuestion(resp)
	if !ok {
		t.Fatal("вопрос в ответе не разбирается")
	}
	count := int(binary.BigEndian.Uint16(resp[6:8]))
	out := []string{}
	pos := end
	for i := 0; i < count; i++ {
		// имя (ссылка) 2 + тип 2 + класс 2 + ttl 4 + длина 2
		if pos+12 > len(resp) {
			t.Fatal("ответ обрывается посреди записи")
		}
		size := int(binary.BigEndian.Uint16(resp[pos+10 : pos+12]))
		data := resp[pos+12 : pos+12+size]
		if size == 4 {
			out = append(out, net.IP(data).String())
		}
		pos += 12 + size
	}
	return out
}

func testResolver(t *testing.T, records []DNSRecord, upstream string) *DNSServer {
	t.Helper()
	srv := NewDNSServer()
	srv.SetRecords(records)
	if upstream != "" {
		srv.SetUpstream([]string{upstream})
	}
	return srv
}

func TestResolverAnswersFromTable(t *testing.T) {
	srv := testResolver(t, []DNSRecord{
		{Name: "blog-web", IP: "172.29.1.10"},
		{Name: "blog-web", IP: "172.29.1.11"},
		{Name: "shop-db", IP: "172.28.2.5"},
	}, "")

	got := answerIPs(t, srv.Answer(dnsQuery("blog-web", dnsTypeA)))
	if len(got) != 2 || got[0] != "172.29.1.10" || got[1] != "172.29.1.11" {
		t.Fatalf("в ответе %v, ожидались оба адреса сервиса", got)
	}
	if got := answerIPs(t, srv.Answer(dnsQuery("shop-db", dnsTypeA))); len(got) != 1 {
		t.Fatalf("в ответе %v, ожидался один адрес", got)
	}
}

// Имя из таблицы без IPv6 отдаём пустым ответом: форвардинг вернул бы NXDOMAIN,
// и клиент решил бы, что имени нет вовсе.
func TestResolverAnswersEmptyForAAAA(t *testing.T) {
	srv := testResolver(t, []DNSRecord{{Name: "blog-web", IP: "172.29.1.10"}}, "")
	resp := srv.Answer(dnsQuery("blog-web", dnsTypeAAAA))
	if n := binary.BigEndian.Uint16(resp[6:8]); n != 0 {
		t.Fatalf("записей в ответе %d, ожидался пустой ответ", n)
	}
	if resp[3]&0x0F != 0 {
		t.Fatalf("код ответа %d, ожидался успех", resp[3]&0x0F)
	}
}

func TestResolverForwardsUnknownName(t *testing.T) {
	// Апстрим-заглушка: отвечает на что угодно одним адресом.
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("сеть недоступна: %v", err)
	}
	defer conn.Close()

	asked := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		name, _, end, ok := dnsQuestion(buf[:n])
		if !ok {
			return
		}
		asked <- name
		_, _ = conn.WriteTo(dnsReply(buf[:n], end, []net.IP{net.ParseIP("93.184.216.34").To4()}, 60), addr)
	}()

	srv := testResolver(t, []DNSRecord{{Name: "blog-web", IP: "172.29.1.10"}}, conn.LocalAddr().String())
	resp := srv.Answer(dnsQuery("example.com", dnsTypeA))

	select {
	case name := <-asked:
		if name != "example.com" {
			t.Fatalf("апстриму ушло имя %q", name)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("запрос до апстрима не дошёл")
	}
	if got := answerIPs(t, resp); len(got) != 1 || got[0] != "93.184.216.34" {
		t.Fatalf("ответ апстрима не проброшен клиенту: %v", got)
	}
}

// Недоступный апстрим не повод молчать: клиент должен получить ошибку сразу,
// а не ждать своего таймаута.
func TestResolverFailsWhenUpstreamIsDown(t *testing.T) {
	srv := testResolver(t, nil, "127.0.0.1:1")
	resp := srv.Answer(dnsQuery("example.com", dnsTypeA))
	if len(resp) < 12 {
		t.Fatal("ответа нет")
	}
	if resp[3]&0x0F != 2 {
		t.Fatalf("код ответа %d, ожидался SERVFAIL", resp[3]&0x0F)
	}
}

func TestResolverServesOverUDP(t *testing.T) {
	srv := NewDNSServer()
	srv.SetRecords([]DNSRecord{{Name: "blog-web", IP: "172.29.1.10"}})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Skipf("резолвер не поднялся: %v", err)
	}
	defer srv.Stop()

	conn, err := net.Dial("udp4", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(dnsQuery("blog-web", dnsTypeA)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got := answerIPs(t, buf[:n]); len(got) != 1 || got[0] != "172.29.1.10" {
		t.Fatalf("по сети пришло %v", got)
	}
}

func TestClusterAliasesDropServiceAndID(t *testing.T) {
	got := clusterAliases([]string{"web", "blog-web", "a1b2c3d4e5f6", "blog-web-1"},
		"a1b2c3d4e5f60000", "blog-web-1", "web")
	want := []string{"blog-web"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("оставлены имена %v, ожидались %v", got, want)
	}
}

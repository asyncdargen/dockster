package nodes

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// Резолвер кластера. Контейнер видит только docker DNS своего узла, а тот про
// контейнеры соседних машин не знает. Поэтому на каждом узле Dockster поднимает
// собственный резолвер: он знает таблицу «имя → адрес» по всему кластеру, а всё
// незнакомое (короткие имена внутри стека, внешние домены) отдаёт дальше — в
// докеровский резолвер своего контейнера, который умеет и то, и другое.
//
// Слушаем на 53 внутри контейнера Dockster: он подключён к каждой кластерной сети,
// поэтому у резолвера есть адрес прямо в этой сети — тот, который compose получает
// в `dns:`. К 127.0.0.11 чужого контейнера обратиться нельзя, а адрес хоста из
// контейнера доступен не всегда, поэтому именно так.

// DNSPort — порт резолвера. Указать порт в resolv.conf контейнера нельзя, так что он один.
const DNSPort = 53

// DNSRecord — строка общей таблицы имён кластера.
type DNSRecord struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
}

// DNSSpec — состояние резолвера, которое узел должен воспроизвести.
type DNSSpec struct {
	Enabled bool        `json:"enabled"`
	Records []DNSRecord `json:"records"`
	// TTL ответов в секундах; 0 — значение по умолчанию.
	TTL int `json:"ttl"`
	// Upstream — куда уходят незнакомые запросы. Пусто — резолверы из /etc/resolv.conf
	// самого Dockster, то есть докеровский 127.0.0.11 его контейнера.
	Upstream []string `json:"upstream"`
}

// DNSState — фактическое состояние резолвера на узле.
type DNSState struct {
	Running  bool     `json:"running"`
	Addr     string   `json:"addr"`
	Records  int      `json:"records"`
	Upstream []string `json:"upstream"`
	Error    string   `json:"error,omitempty"`
}

// DNSEndpoint — контейнер узла глазами резолвера: по этим записям мастер собирает
// общую таблицу имён кластера.
type DNSEndpoint struct {
	Project string   `json:"project"`
	Service string   `json:"service"`
	Network string   `json:"network"`
	IP      string   `json:"ip"`
	Aliases []string `json:"aliases"`
}

const (
	dnsTypeA    = 1
	dnsTypeAAAA = 28
	dnsClassIN  = 1
)

// DNSServer — минимальный резолвер: таблица имён плюс форвардинг всего остального.
type DNSServer struct {
	mu       sync.RWMutex
	table    map[string][]net.IP
	upstream []string
	ttl      uint32

	udp  *net.UDPConn
	tcp  net.Listener
	stop chan struct{}
	wg   sync.WaitGroup
}

func NewDNSServer() *DNSServer {
	return &DNSServer{table: map[string][]net.IP{}, ttl: 30}
}

// Start поднимает резолвер на адресе addr (например, ":53").
func (s *DNSServer) Start(addr string) error {
	uaddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp4", uaddr)
	if err != nil {
		return fmt.Errorf("резолвер не занял %s: %w", addr, err)
	}
	// TCP нужен для ответов, не влезающих в датаграмму: докеровский резолвер
	// переспрашивает по TCP, увидев флаг обрезки.
	ln, err := net.Listen("tcp4", conn.LocalAddr().String())
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("резолвер не занял %s по tcp: %w", addr, err)
	}

	s.udp, s.tcp, s.stop = conn, ln, make(chan struct{})
	s.wg.Add(2)
	go s.serveUDP()
	go s.serveTCP()
	return nil
}

// Addr возвращает фактический адрес прослушивания.
func (s *DNSServer) Addr() string {
	if s.udp == nil {
		return ""
	}
	return s.udp.LocalAddr().String()
}

func (s *DNSServer) Stop() {
	if s.stop == nil {
		return
	}
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	if s.udp != nil {
		_ = s.udp.Close()
	}
	if s.tcp != nil {
		_ = s.tcp.Close()
	}
	s.wg.Wait()
	s.udp, s.tcp, s.stop = nil, nil, nil
}

// SetRecords заменяет таблицу целиком: частичные обновления нам не нужны,
// мастер всегда присылает полный снимок кластера.
func (s *DNSServer) SetRecords(recs []DNSRecord) {
	table := map[string][]net.IP{}
	for _, r := range recs {
		name := dnsKey(r.Name)
		ip := net.ParseIP(strings.TrimSpace(r.IP))
		if name == "" || ip == nil || ip.To4() == nil {
			continue
		}
		table[name] = append(table[name], ip.To4())
	}
	s.mu.Lock()
	s.table = table
	s.mu.Unlock()
}

func (s *DNSServer) SetUpstream(list []string) {
	out := make([]string, 0, len(list))
	for _, v := range list {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(v); err != nil {
			v = net.JoinHostPort(v, "53")
		}
		out = append(out, v)
	}
	s.mu.Lock()
	s.upstream = out
	s.mu.Unlock()
}

func (s *DNSServer) SetTTL(ttl int) {
	if ttl <= 0 {
		ttl = 30
	}
	s.mu.Lock()
	s.ttl = uint32(ttl)
	s.mu.Unlock()
}

// Records возвращает число имён в таблице.
func (s *DNSServer) Records() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.table)
}

// Upstream возвращает текущий список апстримов.
func (s *DNSServer) Upstream() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string{}, s.upstream...)
}

func (s *DNSServer) serveUDP() {
	defer s.wg.Done()
	buf := make([]byte, 4096)
	for {
		n, addr, err := s.udp.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
			}
			return
		}
		query := make([]byte, n)
		copy(query, buf[:n])
		go func() {
			resp := s.Answer(query)
			if len(resp) == 0 {
				return
			}
			_ = s.udp.SetWriteDeadline(time.Now().Add(3 * time.Second))
			_, _ = s.udp.WriteToUDP(resp, addr)
		}()
	}
}

func (s *DNSServer) serveTCP() {
	defer s.wg.Done()
	for {
		conn, err := s.tcp.Accept()
		if err != nil {
			return
		}
		go s.handleTCP(conn)
	}
}

func (s *DNSServer) handleTCP(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	var length [2]byte
	if _, err := readFull(conn, length[:]); err != nil {
		return
	}
	size := int(binary.BigEndian.Uint16(length[:]))
	if size == 0 || size > 65535 {
		return
	}
	query := make([]byte, size)
	if _, err := readFull(conn, query); err != nil {
		return
	}
	resp := s.Answer(query)
	if len(resp) == 0 {
		return
	}
	var out [2]byte
	binary.BigEndian.PutUint16(out[:], uint16(len(resp)))
	_, _ = conn.Write(append(out[:], resp...))
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	read := 0
	for read < len(buf) {
		n, err := conn.Read(buf[read:])
		read += n
		if err != nil {
			return read, err
		}
	}
	return read, nil
}

// Answer формирует ответ на запрос: известное имя берётся из таблицы, всё
// остальное уходит апстриму.
func (s *DNSServer) Answer(query []byte) []byte {
	name, qtype, end, ok := dnsQuestion(query)
	if !ok {
		return s.forward(query)
	}

	s.mu.RLock()
	ips := s.table[name]
	ttl := s.ttl
	s.mu.RUnlock()

	if len(ips) == 0 {
		return s.forward(query)
	}
	if qtype == dnsTypeAAAA {
		// Имя наше, адреса IPv6 у него нет — пустой ответ честнее форвардинга:
		// иначе апстрим вернул бы NXDOMAIN и клиент решил бы, что имени нет вовсе.
		return dnsReply(query, end, nil, ttl)
	}
	if qtype != dnsTypeA {
		return dnsReply(query, end, nil, ttl)
	}
	return dnsReply(query, end, ips, ttl)
}

// forward отдаёт запрос апстриму как есть и возвращает его ответ.
func (s *DNSServer) forward(query []byte) []byte {
	s.mu.RLock()
	upstream := append([]string{}, s.upstream...)
	s.mu.RUnlock()

	for _, addr := range upstream {
		conn, err := net.DialTimeout("udp", addr, 2*time.Second)
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := conn.Write(query); err != nil {
			_ = conn.Close()
			continue
		}
		buf := make([]byte, 4096)
		n, err := conn.Read(buf)
		_ = conn.Close()
		if err != nil || n < 12 {
			continue
		}
		return buf[:n]
	}
	return dnsFailure(query)
}

// dnsKey приводит имя к виду, в котором оно лежит в таблице.
func dnsKey(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// dnsQuestion разбирает вопрос запроса: имя, тип и смещение конца секции.
func dnsQuestion(msg []byte) (name string, qtype uint16, end int, ok bool) {
	if len(msg) < 12 || binary.BigEndian.Uint16(msg[4:6]) != 1 {
		return "", 0, 0, false
	}
	var sb strings.Builder
	i := 12
	for i < len(msg) {
		n := int(msg[i])
		if n == 0 {
			i++
			break
		}
		if n >= 0xC0 || i+1+n > len(msg) {
			// Сжатие в вопросе не встречается; разбирать такое не берёмся.
			return "", 0, 0, false
		}
		if sb.Len() > 0 {
			sb.WriteByte('.')
		}
		sb.Write(msg[i+1 : i+1+n])
		i += 1 + n
	}
	if i+4 > len(msg) {
		return "", 0, 0, false
	}
	qtype = binary.BigEndian.Uint16(msg[i : i+2])
	return dnsKey(sb.String()), qtype, i + 4, true
}

// dnsReply собирает ответ: заголовок запроса, его вопрос и наши A-записи.
func dnsReply(query []byte, end int, ips []net.IP, ttl uint32) []byte {
	out := make([]byte, end, end+len(ips)*16)
	copy(out, query[:end])

	// QR=1, RD копируем из запроса, RA=1: клиенту важно видеть, что рекурсия доступна.
	rd := query[2] & 0x01
	out[2] = 0x80 | rd
	out[3] = 0x80
	binary.BigEndian.PutUint16(out[6:8], uint16(len(ips)))
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], 0)

	for _, ip := range ips {
		v4 := ip.To4()
		if v4 == nil {
			continue
		}
		// Имя в ответе — ссылка на вопрос (смещение 12), так короче и так принято.
		out = append(out, 0xC0, 0x0C)
		out = append(out, 0x00, dnsTypeA, 0x00, dnsClassIN)
		var ttlBuf [4]byte
		binary.BigEndian.PutUint32(ttlBuf[:], ttl)
		out = append(out, ttlBuf[:]...)
		out = append(out, 0x00, 0x04)
		out = append(out, v4...)
	}
	return out
}

// dnsFailure отвечает SERVFAIL: апстрим недоступен, а молчать хуже — клиент
// будет ждать таймаута.
func dnsFailure(query []byte) []byte {
	if len(query) < 12 {
		return nil
	}
	out := make([]byte, 12)
	copy(out, query[:12])
	out[2] = 0x80 | (query[2] & 0x01)
	out[3] = 0x82 // RA + SERVFAIL
	binary.BigEndian.PutUint16(out[4:6], 0)
	binary.BigEndian.PutUint16(out[6:8], 0)
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], 0)
	return out
}

// resolvConfServers читает резолверы, которыми пользуется сам Dockster. Внутри
// контейнера это докеровский 127.0.0.11: он и имена соседних контейнеров знает,
// и внешние домены умеет.
func resolvConfServers(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "nameserver") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ip := net.ParseIP(fields[1])
		if ip == nil || ip.To4() == nil {
			continue
		}
		out = append(out, net.JoinHostPort(fields[1], "53"))
	}
	return out
}

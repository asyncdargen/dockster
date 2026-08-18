package nodes

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/dargen/dockster/internal/dockerx"
)

// FirewallChain — цепочка, которой владеет Dockster. Всё, что вне её, не трогается:
// правила пользователя и ufw остаются на месте, а наша часть переписывается целиком.
const FirewallChain = "DOCKSTER"

// FirewallForwardChain — вторая цепочка, в FORWARD. Через неё ходит трафик между
// приватной сетью и docker-мостами: сам docker держит FORWARD закрытым, поэтому
// без явного разрешения пакеты из wg0 в контейнеры соседнего узла молча теряются.
const FirewallForwardChain = "DOCKSTER-FWD"

// DefaultWGInterface — интерфейс приватной сети узла.
const DefaultWGInterface = "wg0"

// FirewallRuleSpec — одно правило доступа на узле.
type FirewallRuleSpec struct {
	Action  string `json:"action"` // allow | deny
	Proto   string `json:"proto"`  // tcp | udp | any
	Port    string `json:"port"`   // 8080 либо диапазон 8000:8010; пусто — любой
	Source  string `json:"source"` // CIDR или адрес; пусто — любой
	Comment string `json:"comment"`
}

// FirewallSpec — желаемое состояние фаервола узла.
type FirewallSpec struct {
	Enabled bool `json:"enabled"`
	// DefaultIncoming = "deny" добавляет DROP в конец цепочки: всё, что не разрешено выше,
	// отбрасывается. "allow" оставляет цепочку фильтрующей только явные запреты.
	DefaultIncoming string             `json:"default_incoming"`
	Rules           []FirewallRuleSpec `json:"rules"`
	// Bypass — адреса и подсети, которым разрешено всё: узлы кластера между собой.
	Bypass []string `json:"bypass"`
	// KeepPorts всегда открыты, даже при deny по умолчанию: SSH и порт агента,
	// потерять которые означало бы потерять узел.
	KeepPorts []int `json:"keep_ports"`
	// Backend: "iptables" (по умолчанию) или "ufw" — тогда правила ставятся через ufw хоста.
	Backend string `json:"backend"`
	// ForwardWG открывает форвардинг между приватной сетью и docker-мостами: без него
	// кластерные сети видны только на своём узле.
	ForwardWG bool `json:"forward_wg"`
	// WGInterface — имя интерфейса приватной сети; пусто — wg0.
	WGInterface string `json:"wg_interface"`
	// ClusterNets — docker-подсети кластера. Разрешение по ним страхует случай,
	// когда трафик приходит не через wg0, а маршрутом хоста.
	ClusterNets []string `json:"cluster_nets"`
	// Image — образ, в котором выполняются команды iptables (по умолчанию образ самого Dockster).
	Image string `json:"image"`
}

// FirewallState — фактическое состояние на узле.
type FirewallState struct {
	Available bool   `json:"available"`
	Applied   bool   `json:"applied"`
	Backend   string `json:"backend"`
	Chain     string `json:"chain"`
	Rules     int    `json:"rules"`
	Dump      string `json:"dump"`
	UFW       string `json:"ufw,omitempty"`
	Error     string `json:"error,omitempty"`
}

// iptSelect выбирает бэкенд iptables. На части машин правила живут в legacy-таблицах
// (старый ufw, ядро без nft), и правило, записанное не в ту подсистему, просто не сработает:
// идём туда, где уже есть правила.
const iptSelect = `IPT=iptables
if command -v iptables-legacy >/dev/null 2>&1; then
  NFT_N=$(iptables -S 2>/dev/null | grep -c '^-A' || true)
  LEG_N=$(iptables-legacy -S 2>/dev/null | grep -c '^-A' || true)
  [ "${LEG_N:-0}" -gt "${NFT_N:-0}" ] && IPT=iptables-legacy
fi
echo "backend: $IPT"
`

// shellQuote заворачивает значение в одинарные кавычки для безопасной подстановки в скрипт.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ruleArgs собирает аргументы iptables для одного правила.
func ruleArgs(r FirewallRuleSpec) (string, bool) {
	var b strings.Builder
	proto := strings.ToLower(strings.TrimSpace(r.Proto))
	port := strings.TrimSpace(r.Port)
	src := strings.TrimSpace(r.Source)

	if src != "" {
		b.WriteString(" -s " + shellQuote(src))
	}
	if proto != "" && proto != "any" {
		if proto != "tcp" && proto != "udp" {
			return "", false
		}
		b.WriteString(" -p " + proto)
		if port != "" {
			// Диапазон в iptables записывается через дефис, в вводе привычнее двоеточие.
			b.WriteString(" --dport " + shellQuote(strings.ReplaceAll(port, ":", "-")))
		}
	} else if port != "" {
		// Порт без протокола разворачиваем в пару правил tcp+udp — см. вызывающий код.
		return "", false
	}

	target := "ACCEPT"
	if strings.EqualFold(r.Action, "deny") {
		target = "DROP"
	}
	b.WriteString(" -j " + target)
	return b.String(), true
}

// BuildFirewallScript собирает shell-скрипт применения правил.
// Скрипт идемпотентен: цепочка каждый раз создаётся заново и наполняется с нуля.
func BuildFirewallScript(spec FirewallSpec) string {
	var b strings.Builder
	b.WriteString("set -e\n")
	b.WriteString("command -v iptables >/dev/null 2>&1 || { echo 'iptables недоступен'; exit 3; }\n")
	b.WriteString(iptSelect)
	b.WriteString(fmt.Sprintf("$IPT -N %s 2>/dev/null || true\n", FirewallChain))
	b.WriteString(fmt.Sprintf("$IPT -F %s\n", FirewallChain))

	if !spec.Enabled {
		// Выключение: убираем переход из INPUT, цепочку оставляем пустой.
		b.WriteString(fmt.Sprintf("while $IPT -C INPUT -j %s 2>/dev/null; do $IPT -D INPUT -j %s; done\n",
			FirewallChain, FirewallChain))
		b.WriteString(forwardScript(spec))
		b.WriteString("echo 'firewall: выключен'\n")
		return b.String()
	}

	// Уже установленные соединения и локальный интерфейс — всегда.
	b.WriteString(fmt.Sprintf("$IPT -A %s -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT\n", FirewallChain))
	b.WriteString(fmt.Sprintf("$IPT -A %s -i lo -j ACCEPT\n", FirewallChain))

	// Байпас для узлов кластера: адреса агентов, приватная сеть и docker-подсети пиров.
	for _, src := range spec.Bypass {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		b.WriteString(fmt.Sprintf("$IPT -A %s -s %s -j ACCEPT\n", FirewallChain, shellQuote(src)))
	}

	// Порты, которые нельзя терять ни при каких настройках.
	for _, p := range spec.KeepPorts {
		if p <= 0 || p > 65535 {
			continue
		}
		b.WriteString(fmt.Sprintf("$IPT -A %s -p tcp --dport %d -j ACCEPT\n", FirewallChain, p))
	}

	for _, r := range spec.Rules {
		proto := strings.ToLower(strings.TrimSpace(r.Proto))
		if (proto == "" || proto == "any") && strings.TrimSpace(r.Port) != "" {
			// Порт без протокола — раскрываем в tcp и udp.
			for _, p := range []string{"tcp", "udp"} {
				cp := r
				cp.Proto = p
				if args, ok := ruleArgs(cp); ok {
					b.WriteString(fmt.Sprintf("$IPT -A %s%s\n", FirewallChain, args))
				}
			}
			continue
		}
		if args, ok := ruleArgs(r); ok {
			b.WriteString(fmt.Sprintf("$IPT -A %s%s\n", FirewallChain, args))
		}
	}

	if strings.EqualFold(spec.DefaultIncoming, "deny") {
		b.WriteString(fmt.Sprintf("$IPT -A %s -j DROP\n", FirewallChain))
	}

	// Переход из INPUT ставим первым и ровно один раз.
	b.WriteString(fmt.Sprintf("while $IPT -C INPUT -j %s 2>/dev/null; do $IPT -D INPUT -j %s; done\n",
		FirewallChain, FirewallChain))
	b.WriteString(fmt.Sprintf("$IPT -I INPUT 1 -j %s\n", FirewallChain))
	b.WriteString(forwardScript(spec))
	b.WriteString("echo 'firewall: применено'\n")
	return b.String()
}

// forwardScript держит цепочку в FORWARD: разрешает трафик приватной сети в
// docker-мосты и обратно. Без ForwardWG цепочка просто отцепляется — свои правила
// мы всегда снимаем сами, а чужие не трогаем.
func forwardScript(spec FirewallSpec) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("$IPT -N %s 2>/dev/null || true\n", FirewallForwardChain))
	b.WriteString(fmt.Sprintf("$IPT -F %s\n", FirewallForwardChain))
	b.WriteString(fmt.Sprintf("while $IPT -C FORWARD -j %s 2>/dev/null; do $IPT -D FORWARD -j %s; done\n",
		FirewallForwardChain, FirewallForwardChain))
	if !spec.ForwardWG {
		return b.String()
	}

	iface := strings.TrimSpace(spec.WGInterface)
	if iface == "" {
		iface = DefaultWGInterface
	}
	b.WriteString(fmt.Sprintf("$IPT -A %s -i %s -j ACCEPT\n", FirewallForwardChain, shellQuote(iface)))
	b.WriteString(fmt.Sprintf("$IPT -A %s -o %s -j ACCEPT\n", FirewallForwardChain, shellQuote(iface)))
	for _, net := range spec.ClusterNets {
		net = strings.TrimSpace(net)
		if net == "" {
			continue
		}
		b.WriteString(fmt.Sprintf("$IPT -A %s -s %s -j ACCEPT\n", FirewallForwardChain, shellQuote(net)))
		b.WriteString(fmt.Sprintf("$IPT -A %s -d %s -j ACCEPT\n", FirewallForwardChain, shellQuote(net)))
	}
	b.WriteString(fmt.Sprintf("$IPT -I FORWARD 1 -j %s\n", FirewallForwardChain))
	return b.String()
}

// firewallStatusScript печатает текущее состояние цепочки и ufw, если тот установлен.
func firewallStatusScript() string {
	return fmt.Sprintf(`command -v iptables >/dev/null 2>&1 || { echo '__NOIPT__'; exit 0; }
%s
echo '__CHAIN__'
$IPT -S %s 2>/dev/null || echo '(цепочки нет)'
echo '__HOOK__'
$IPT -C INPUT -j %s 2>/dev/null && echo yes || echo no
echo '__UFW__'
command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | head -3 || echo '(ufw не установлен)'
`, iptSelect, FirewallChain, FirewallChain)
}

// runNetAdmin выполняет скрипт в одноразовом контейнере с сетью хоста и правом NET_ADMIN:
// сам Dockster живёт в обычном контейнере и до iptables хоста не дотягивается.
func (l *Local) runNetAdmin(ctx context.Context, image, script string) (string, error) {
	if image == "" {
		image = l.selfImage(ctx)
	}
	if image == "" {
		return "", fmt.Errorf("не удалось определить образ для служебного контейнера")
	}
	id, err := l.docker.CreateContainer(ctx, dockerx.ContainerSpec{
		Image:       image,
		Entrypoint:  []string{"/bin/sh", "-c"},
		Cmd:         []string{script},
		NetworkMode: "host",
		Restart:     "no",
		CapAdd:      []string{"NET_ADMIN", "NET_RAW"},
		Labels:      map[string]string{"dockster.component": "firewall"},
	})
	if err != nil {
		return "", fmt.Errorf("создание служебного контейнера: %w", err)
	}
	defer func() {
		_ = l.docker.RemoveContainer(context.WithoutCancel(ctx), id, true, false)
	}()

	if err := l.docker.StartContainer(ctx, id); err != nil {
		return "", fmt.Errorf("запуск служебного контейнера: %w", err)
	}
	code, err := l.docker.WaitContainer(ctx, id)
	if err != nil {
		return "", err
	}
	out := readLogs(ctx, l, id)
	if code != 0 {
		return out, fmt.Errorf("iptables завершился с кодом %d: %s", code, strings.TrimSpace(out))
	}
	return out, nil
}

// readLogs забирает вывод завершившегося служебного контейнера.
func readLogs(ctx context.Context, l *Local, id string) string {
	rc, err := l.docker.Logs(ctx, id, 200, false, false)
	if err != nil {
		return ""
	}
	defer rc.Close()
	data, _ := io.ReadAll(rc)
	return stripDockerLog(string(data))
}

// selfImage определяет образ, из которого запущен сам Dockster.
func (l *Local) selfImage(ctx context.Context) string {
	host, err := osHostname()
	if err != nil || host == "" {
		return ""
	}
	insp, err := l.docker.Inspect(ctx, host)
	if err != nil || insp == nil {
		return ""
	}
	return insp.Config.Image
}

// stripDockerLog убирает 8-байтовые заголовки мультиплексированного потока логов.
func stripDockerLog(s string) string {
	var out strings.Builder
	data := []byte(s)
	for len(data) >= 8 {
		if data[0] > 2 || data[1] != 0 || data[2] != 0 || data[3] != 0 {
			break // поток без заголовков (tty)
		}
		n := int(data[4])<<24 | int(data[5])<<16 | int(data[6])<<8 | int(data[7])
		if n < 0 || 8+n > len(data) {
			break
		}
		out.Write(data[8 : 8+n])
		data = data[8+n:]
	}
	if out.Len() == 0 {
		return s
	}
	out.Write(data)
	return out.String()
}

// ApplyFirewall приводит фаервол узла к заданному состоянию.
func (l *Local) ApplyFirewall(ctx context.Context, spec FirewallSpec) error {
	if strings.EqualFold(spec.Backend, "ufw") {
		_, err := l.runHost(ctx, BuildUFWScript(spec))
		return err
	}
	_, err := l.runNetAdmin(ctx, spec.Image, BuildFirewallScript(spec))
	return err
}

// FirewallStatus читает фактическое состояние на узле.
// backend выбирает, куда смотреть: в собственную цепочку iptables или в ufw хоста.
func (l *Local) FirewallStatus(ctx context.Context, backend string) (*FirewallState, error) {
	if strings.EqualFold(backend, "ufw") {
		st := &FirewallState{Backend: "ufw", Chain: "ufw"}
		out, err := l.runHost(ctx, ufwStatusScript())
		if err != nil {
			st.Error = err.Error()
			return st, nil
		}
		if strings.Contains(out, "__NOUFW__") {
			st.Error = "ufw не установлен на узле"
			return st, nil
		}
		st.Available = true
		st.Dump = strings.TrimSpace(section(out, "__CHAIN__", "__HOOK__"))
		st.Applied = strings.TrimSpace(section(out, "__HOOK__", "__UFW__")) == "yes"
		st.UFW = strings.TrimSpace(sectionTail(out, "__UFW__"))
		st.Rules = strings.Count(st.Dump, "# "+ufwTag)
		return st, nil
	}

	out, err := l.runNetAdmin(ctx, "", firewallStatusScript())
	st := &FirewallState{Backend: "iptables", Chain: FirewallChain}
	if err != nil {
		st.Error = err.Error()
		return st, nil
	}
	if strings.Contains(out, "__NOIPT__") {
		st.Error = "в образе Dockster нет iptables — обновите образ"
		return st, nil
	}
	st.Available = true
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "backend: "); ok && v != "" {
			st.Backend = v
			break
		}
	}
	chain := section(out, "__CHAIN__", "__HOOK__")
	hook := strings.TrimSpace(section(out, "__HOOK__", "__UFW__"))
	st.Dump = strings.TrimSpace(chain)
	st.UFW = strings.TrimSpace(sectionTail(out, "__UFW__"))
	st.Applied = hook == "yes"
	for _, line := range strings.Split(st.Dump, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "-A ") {
			st.Rules++
		}
	}
	return st, nil
}

func section(s, from, to string) string {
	i := strings.Index(s, from)
	if i < 0 {
		return ""
	}
	rest := s[i+len(from):]
	j := strings.Index(rest, to)
	if j < 0 {
		return rest
	}
	return rest[:j]
}

func sectionTail(s, from string) string {
	i := strings.Index(s, from)
	if i < 0 {
		return ""
	}
	return s[i+len(from):]
}

// ParsePort проверяет корректность порта или диапазона.
func ParsePort(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return true
	}
	parts := strings.SplitN(strings.ReplaceAll(v, "-", ":"), ":", 2)
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n <= 0 || n > 65535 {
			return false
		}
	}
	return true
}

// osHostname вынесен отдельно, чтобы файл не тянул os в остальные функции.
func osHostname() (string, error) { return os.Hostname() }

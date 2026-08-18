package nodes

import (
	"strings"
	"testing"
)

func TestBuildFirewallScriptDisabled(t *testing.T) {
	s := BuildFirewallScript(FirewallSpec{Enabled: false})
	if !strings.Contains(s, "-D INPUT -j "+FirewallChain) {
		t.Error("выключение должно снимать переход из INPUT")
	}
	if strings.Contains(s, "-I INPUT 1") {
		t.Error("выключенный фаервол не должен вешать переход обратно")
	}
	if strings.Contains(s, "-j DROP") {
		t.Error("выключенный фаервол не должен ничего отбрасывать")
	}
}

func TestBuildFirewallScriptKeepsAccess(t *testing.T) {
	s := BuildFirewallScript(FirewallSpec{
		Enabled:         true,
		DefaultIncoming: "deny",
		KeepPorts:       []int{22, 8091},
		Bypass:          []string{"10.90.0.2/32", "172.28.0.0/16"},
	})
	for _, want := range []string{
		"-p tcp --dport 22 -j ACCEPT",
		"-p tcp --dport 8091 -j ACCEPT",
		"-s '10.90.0.2/32' -j ACCEPT",
		"-s '172.28.0.0/16' -j ACCEPT",
		"--ctstate ESTABLISHED,RELATED -j ACCEPT",
		"-i lo -j ACCEPT",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("в скрипте нет %q", want)
		}
	}
	// DROP обязан быть последним правилом цепочки, иначе он перекроет разрешения.
	drop := strings.Index(s, "-A "+FirewallChain+" -j DROP")
	if drop < 0 {
		t.Fatal("политика deny должна добавлять DROP")
	}
	if ssh := strings.Index(s, "--dport 22"); ssh > drop {
		t.Error("SSH разрешён после DROP — доступ будет потерян")
	}
	if hook := strings.Index(s, "-I INPUT 1"); hook < drop {
		t.Error("переход из INPUT должен ставиться после наполнения цепочки")
	}
}

func TestBuildFirewallScriptRules(t *testing.T) {
	s := BuildFirewallScript(FirewallSpec{
		Enabled:         true,
		DefaultIncoming: "allow",
		Rules: []FirewallRuleSpec{
			{Action: "allow", Proto: "tcp", Port: "443"},
			{Action: "deny", Proto: "tcp", Port: "8000:8010", Source: "1.2.3.4"},
			{Action: "allow", Proto: "any", Port: "53"},
			{Action: "allow", Proto: "icmp", Port: "1"},
		},
	})
	if !strings.Contains(s, "-p tcp --dport '443' -j ACCEPT") {
		t.Error("простое разрешение не собралось")
	}
	if !strings.Contains(s, "-s '1.2.3.4' -p tcp --dport '8000-8010' -j DROP") {
		t.Error("диапазон портов должен переводиться в форму iptables")
	}
	if !strings.Contains(s, "-p tcp --dport '53' -j ACCEPT") ||
		!strings.Contains(s, "-p udp --dport '53' -j ACCEPT") {
		t.Error("протокол «оба» должен раскрываться в tcp и udp")
	}
	if strings.Contains(s, "icmp") {
		t.Error("неподдерживаемый протокол не должен попадать в скрипт")
	}
	if strings.Contains(s, "-A "+FirewallChain+" -j DROP") {
		t.Error("при политике allow общего DROP быть не должно")
	}
}

// Значения приходят из формы, поэтому проверяем, что кавычки не ломают скрипт.
func TestFirewallShellQuoting(t *testing.T) {
	s := BuildFirewallScript(FirewallSpec{
		Enabled: true,
		Rules:   []FirewallRuleSpec{{Action: "allow", Proto: "tcp", Port: "80", Source: "1.1.1.1'; rm -rf /"}},
	})
	if strings.Contains(s, "; rm -rf /\n") {
		t.Error("значение источника не экранировано")
	}
}

func TestParsePort(t *testing.T) {
	for _, v := range []string{"", "80", "8000:8010", "8000-8010"} {
		if !ParsePort(v) {
			t.Errorf("%q должен считаться корректным", v)
		}
	}
	for _, v := range []string{"abc", "0", "70000", "80:abc"} {
		if ParsePort(v) {
			t.Errorf("%q должен считаться некорректным", v)
		}
	}
}

func TestBuildUFWScript(t *testing.T) {
	s := BuildUFWScript(FirewallSpec{
		Enabled:         true,
		DefaultIncoming: "deny",
		KeepPorts:       []int{22},
		Bypass:          []string{"10.90.0.2/32"},
		Rules: []FirewallRuleSpec{
			{Action: "allow", Proto: "tcp", Port: "443"},
			{Action: "deny", Proto: "udp", Port: "5353", Source: "1.2.3.4"},
			{Action: "allow", Proto: "tcp", Port: "8000:8010"},
		},
	})
	for _, want := range []string{
		"ufw allow 22/tcp comment 'dockster'",
		"ufw allow from '10.90.0.2/32' comment 'dockster'",
		"ufw allow '443/tcp' comment 'dockster'",
		"ufw deny from '1.2.3.4' to any port '5353' proto udp comment 'dockster'",
		"ufw allow '8000-8010/tcp' comment 'dockster'",
		"ufw default deny incoming",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("в ufw-скрипте нет %q", want)
		}
	}
	// Прежние правила Dockster снимаются, чужие — нет.
	if !strings.Contains(s, `grep -q "# dockster"`) {
		t.Error("нет снятия прежних правил Dockster")
	}
	if strings.Contains(s, "ufw --force reset") || strings.Contains(s, "ufw reset") {
		t.Error("сброс ufw снёс бы правила пользователя")
	}
}

func TestBuildUFWScriptDisabled(t *testing.T) {
	s := BuildUFWScript(FirewallSpec{Enabled: false})
	if strings.Contains(s, "ufw enable") || strings.Contains(s, "default deny") {
		t.Error("выключенный фаервол не должен включать ufw и менять политику")
	}
	if !strings.Contains(s, `grep -q "# dockster"`) {
		t.Error("выключение должно снимать свои правила")
	}
}

func TestBuildFirewallScriptOpensClusterForwarding(t *testing.T) {
	s := BuildFirewallScript(FirewallSpec{
		Enabled: true, ForwardWG: true, ClusterNets: []string{"172.28.1.0/24"},
	})
	for _, want := range []string{
		"-N " + FirewallForwardChain,
		"-A " + FirewallForwardChain + " -i 'wg0' -j ACCEPT",
		"-A " + FirewallForwardChain + " -o 'wg0' -j ACCEPT",
		"-A " + FirewallForwardChain + " -s '172.28.1.0/24' -j ACCEPT",
		"-I FORWARD 1 -j " + FirewallForwardChain,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("в скрипте нет %q", want)
		}
	}
}

// Без приватной сети форвардинг не нужен, и цепочка обязана отцепиться от FORWARD.
func TestBuildFirewallScriptDetachesForwardChain(t *testing.T) {
	s := BuildFirewallScript(FirewallSpec{Enabled: true})
	if !strings.Contains(s, "-D FORWARD -j "+FirewallForwardChain) {
		t.Error("цепочка форвардинга должна сниматься")
	}
	if strings.Contains(s, "-I FORWARD 1 -j "+FirewallForwardChain) {
		t.Error("цепочка форвардинга не должна вешаться без приватной сети")
	}
}

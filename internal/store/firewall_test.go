package store

import "testing"

func cfgWithPresets() FirewallConfig {
	return FirewallConfig{
		Enabled:         true,
		DefaultIncoming: "allow",
		Presets: []FirewallPreset{
			{ID: 1, Name: "Веб", Rules: []FirewallRule{
				{ID: 10, Action: "allow", Proto: "tcp", Port: "80"},
				{ID: 11, Action: "allow", Proto: "tcp", Port: "443"},
			}},
			{ID: 2, Name: "Закрытый", DefaultIncoming: "deny"},
			{ID: 3, Name: "Выключенное правило", Rules: []FirewallRule{
				{ID: 12, Action: "allow", Proto: "tcp", Port: "25", Disabled: true},
			}},
		},
		Rules: []FirewallRule{
			{ID: 1, Action: "allow", Proto: "tcp", Port: "22"},              // всем узлам
			{ID: 2, NodeID: 7, Action: "allow", Proto: "tcp", Port: "9000"}, // только узлу 7
		},
		Nodes: []NodeFirewall{
			{NodeID: 7, Enabled: true, Presets: []int64{1, 3}, Rules: []FirewallRule{
				{ID: 20, Action: "deny", Proto: "tcp", Port: "8080"},
			}},
			{NodeID: 8, Enabled: true, Presets: []int64{2}},
		},
	}
}

func ports(list []FirewallRule) []string {
	out := make([]string, 0, len(list))
	for _, r := range list {
		out = append(out, r.Port)
	}
	return out
}

func TestRulesForCombinesGlobalPresetsAndNodeRules(t *testing.T) {
	cfg := cfgWithPresets()
	got := ports(cfg.RulesFor(7))
	want := []string{"22", "9000", "80", "443", "8080"}
	if len(got) != len(want) {
		t.Fatalf("правил %d (%v), ожидалось %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("порядок правил %v, ожидался %v", got, want)
		}
	}
}

func TestRulesForSkipsForeignNodeRules(t *testing.T) {
	cfg := cfgWithPresets()
	for _, r := range cfg.RulesFor(8) {
		if r.Port == "9000" {
			t.Fatal("правило чужого узла попало в набор")
		}
	}
}

func TestPresetCanTightenPolicy(t *testing.T) {
	cfg := cfgWithPresets()
	node, managed := cfg.NodeSettings(8)
	if !managed {
		t.Fatal("узел должен управляться")
	}
	if node.DefaultIncoming != "deny" {
		t.Fatalf("политика узла = %q, пресет требует deny", node.DefaultIncoming)
	}
}

func TestNodeWithoutRecordIsNotManaged(t *testing.T) {
	cfg := cfgWithPresets()
	if _, managed := cfg.NodeSettings(99); managed {
		t.Fatal("узла без записи фаервол касаться не должен")
	}
}

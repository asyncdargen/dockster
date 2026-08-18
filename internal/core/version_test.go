package core

import (
	"strings"
	"testing"
)

func TestVersionNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.2.0", "1.1.9", true},
		{"v1.2.0", "1.2.0", false},
		{"1.2.0", "1.2", false}, // недостающие разряды — нули
		{"1.2.1", "1.2", true},
		{"1.10.0", "1.9.0", true},
		{"1.2.0", "1.2.0-rc1", true},
		{"1.2.0-rc1", "1.2.0", false},
		// Неразобранная версия не повод показывать «устарел».
		{"latest", "1.0.0", false},
		{"1.0.0", "", false},
		{"", "1.0.0", false},
	}
	for _, c := range cases {
		if got := versionNewer(c.a, c.b); got != c.want {
			t.Errorf("versionNewer(%q, %q) = %v, ожидалось %v", c.a, c.b, got, c.want)
		}
	}
}

func TestIsVersionTag(t *testing.T) {
	good := []string{"1.0.0", "0.9", "2", "1.2.3-rc1"}
	bad := []string{"latest", "main", "git-509d2a6", "sha-abc123", ""}
	for _, v := range good {
		if !isVersionTag(normalizeVersion(v)) {
			t.Errorf("тег %q должен считаться версией", v)
		}
	}
	for _, v := range bad {
		if isVersionTag(normalizeVersion(v)) {
			t.Errorf("тег %q версией не является", v)
		}
	}
}

// Порядок в скрипте — единственная защита от потери доступа к машине: проверка
// authorized_keys обязана стоять раньше правки конфигурации sshd.
func TestEnableSSHScriptChecksKeysBeforeDisablingPassword(t *testing.T) {
	script := enableSSHScript("root", []string{"ssh-ed25519 AAAA test # dockster:1"})

	check := strings.Index(script, "пароль не выключаем")
	config := strings.Index(script, "PasswordAuthentication no")
	if check < 0 || config < 0 {
		t.Fatalf("в скрипте нет проверки ключей или запрета пароля")
	}
	if check > config {
		t.Errorf("пароль выключается раньше проверки ключей в authorized_keys")
	}
	if !strings.Contains(script, "base64 -d") {
		t.Errorf("ключи должны передаваться закодированными, чтобы не ломаться о кавычки")
	}
}

func TestDisableSSHScriptKeepsForeignKeys(t *testing.T) {
	script := disableSSHScript("deploy")
	if !strings.Contains(script, `grep -v "$MARK"`) {
		t.Errorf("при отключении должны убираться только строки Dockster")
	}
	if !strings.Contains(script, "restore_main") {
		t.Errorf("основной конфиг sshd должен возвращаться в прежнее состояние")
	}
}

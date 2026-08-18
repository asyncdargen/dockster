package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testOptions() BootstrapOptions {
	return BootstrapOptions{
		Token: "secret-token", Image: "ghcr.io/asyncdargen/dockster:latest", Port: 8081,
		DataDir: "/opt/dockster/data", Network: "dockster_shared",
		Container: "dockster-agent", MasterURL: "https://panel.example.com",
	}
}

func TestBootstrapScriptCarriesSettings(t *testing.T) {
	script := bootstrapScript(testOptions())
	for _, want := range []string{
		"TOKEN='secret-token'",
		"IMAGE='ghcr.io/asyncdargen/dockster:latest'",
		"PORT='8081'",
		"DOCKSTER_ROLE=agent",
		"/var/run/docker.sock:/var/run/docker.sock",
		"docker network create",
		"Токен:  $TOKEN",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("в скрипте нет %q", want)
		}
	}
}

// Скрипт уезжает на чужую машину и запускается там от root — синтаксис обязан
// быть валидным, причём для обычного sh, а не bash.
func TestBootstrapScriptIsValidShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh недоступен")
	}
	path := filepath.Join(t.TempDir(), "bootstrap.sh")
	if err := os.WriteFile(path, []byte(bootstrapScript(testOptions())), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(sh, "-n", path).CombinedOutput()
	if err != nil {
		t.Fatalf("скрипт не разбирается: %v\n%s", err, out)
	}
}

func TestAgentRunCommandMountsDataDirInPlace(t *testing.T) {
	// Путь внутри контейнера обязан совпадать с путём на хосте.
	cmd := agentRunCommand(testOptions())
	if !strings.Contains(cmd, "-v /opt/dockster/data:/opt/dockster/data") {
		t.Fatalf("каталог данных смонтирован не сам в себя:\n%s", cmd)
	}
	if !strings.Contains(cmd, "-p 8081:8080") {
		t.Fatalf("порт агента не проброшен:\n%s", cmd)
	}
}

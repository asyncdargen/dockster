package core

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/dargen/dockster/internal/backup"
	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/store"
)

// testEngine поднимает движок на временном каталоге данных. Докер здесь не нужен:
// проверяется только часть копии с конфигурацией.
func testEngine(t *testing.T) *Engine {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, Listen: ":0", Role: config.RoleMaster}

	if err := os.MkdirAll(cfg.SpacesDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.MigrateNodes(); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateBackups(); err != nil {
		t.Fatal(err)
	}
	docker, err := dockerx.New("tcp://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	return NewEngine(cfg, db, docker, log.New(io.Discard, "", 0))
}

// seedProject кладёт на диск каталог стека — то, что попадает в config/projects.tar.gz.
func seedProject(t *testing.T, e *Engine, space, stack, body string) string {
	t.Helper()
	dir := filepath.Join(e.cfg.SpacesDir(), space, stack)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuildArchiveConfigOnly(t *testing.T) {
	e := testEngine(t)
	seedProject(t, e, "prod", "web", "services:\n  app:\n    image: nginx\n")

	res, err := e.buildArchive(context.Background(),
		archiveOptions{Destination: "тест", Config: true}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(res.Path)

	if !res.Manifest.HasConfig || res.Manifest.HasVolumes {
		t.Errorf("состав копии: %+v", res.Manifest)
	}
	if res.Manifest.Config == nil || res.Manifest.Config.DatabaseSize == 0 {
		t.Errorf("снимок базы не попал в манифест: %+v", res.Manifest.Config)
	}
	if res.Size == 0 {
		t.Error("архив пуст")
	}

	f, err := os.Open(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	seen := map[string]bool{}
	if err := backup.Walk(f, func(name string, size int64, body io.Reader) error {
		seen[name] = true
		_, err := io.Copy(io.Discard, body)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{backup.ManifestName, backup.PathDatabase, backup.PathProjects} {
		if !seen[want] {
			t.Errorf("в архиве нет %s (есть: %v)", want, seen)
		}
	}
}

// Полный круг: снять копию, испортить файлы, раскатать копию обратно.
func TestRestoreConfigFromArchive(t *testing.T) {
	e := testEngine(t)
	original := "services:\n  app:\n    image: nginx:1.27\n"
	compose := seedProject(t, e, "prod", "web", original)

	res, err := e.buildArchive(context.Background(),
		archiveOptions{Destination: "тест", Config: true}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(res.Path)

	// Файл стека испорчен, база «потеряна».
	if err := os.WriteFile(compose, []byte("сломано"), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := readManifestFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := e.applyArchive(context.Background(), res.Path, m, true, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if restored != 0 {
		t.Errorf("томов в копии не было, а восстановлено %d", restored)
	}

	body, err := os.ReadFile(compose)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != original {
		t.Errorf("файл стека не восстановлен: %q", body)
	}
	// База кладётся рядом и подменяется отдельным шагом — на живой её трогать нельзя.
	if _, err := os.Stat(e.cfg.DBPath() + ".restored"); err != nil {
		t.Errorf("восстановленная база не подготовлена: %v", err)
	}
}

func TestReadManifestRejectsAlienFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-backup.tar.gz")
	if err := os.WriteFile(path, []byte("случайные байты"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifestFile(path); err == nil {
		t.Error("посторонний файл принят за резервную копию")
	}
}

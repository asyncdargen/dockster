package nodes

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dargen/dockster/internal/config"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("файл %s не прочитался: %v", path, err)
	}
	return string(raw)
}

func TestExportImportStateRoundTrip(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string]string{
		"spaces/prod/web/docker-compose.yml": "services:\n  web:\n    image: nginx\n",
		"spaces/prod/web/.env":               "TZ=UTC\n",
		// Ключи туннеля и приватной сети принадлежат машине и переезжать не должны.
		"cloudflared/credentials.json": `{"AccountTag":"источник"}`,
		"wireguard/wg_confs/wg0.conf":  "[Interface]\n",
	})
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	if err := os.WriteFile(snapshot, []byte("SQLite format 3\x00состояние"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	from := &Local{cfg: config.Config{DataDir: src}}
	if err := from.ExportState(context.Background(), snapshot, &buf); err != nil {
		t.Fatalf("экспорт: %v", err)
	}

	dst := t.TempDir()
	writeTree(t, dst, map[string]string{
		// Своё у узла остаётся: стек этой машины и её собственные ключи.
		"spaces/staging/api/docker-compose.yml": "services:\n  api:\n    image: nginx\n",
		"cloudflared/credentials.json":          `{"AccountTag":"цель"}`,
		"dockster.db-wal":                       "мусор от прошлой жизни",
	})
	to := &Local{cfg: config.Config{DataDir: dst}}
	if err := to.ImportState(context.Background(), &buf); err != nil {
		t.Fatalf("импорт: %v", err)
	}

	if got := read(t, filepath.Join(dst, "dockster.db")); got != "SQLite format 3\x00состояние" {
		t.Fatalf("база доехала не целиком: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "dockster.db-wal")); !os.IsNotExist(err) {
		t.Fatal("старый журнал WAL не убран — база не откроется")
	}
	if read(t, filepath.Join(dst, "spaces/prod/web/.env")) != "TZ=UTC\n" {
		t.Fatal("файлы стека не переехали")
	}
	if read(t, filepath.Join(dst, "spaces/staging/api/docker-compose.yml")) == "" {
		t.Fatal("собственный стек узла потерян: распаковка должна быть слиянием")
	}
	if got := read(t, filepath.Join(dst, "cloudflared/credentials.json")); got != `{"AccountTag":"цель"}` {
		t.Fatalf("учётные данные туннеля перезаписаны чужими: %s", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "wireguard/wg_confs/wg0.conf")); err == nil {
		t.Fatal("конфигурация WireGuard не должна переезжать между узлами")
	}
}

func TestImportStateRejectsPathTraversal(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("не должно записаться")
	if err := tw.WriteHeader(&tar.Header{
		Name: "../../etc/passwd", Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()

	dst := t.TempDir()
	to := &Local{cfg: config.Config{DataDir: dst}}
	// filepath.Clean("/../../etc/passwd") оставляет путь внутри каталога данных,
	// поэтому важно, что запись не уходит выше корня, а не то, что вернётся ошибка.
	if err := to.ImportState(context.Background(), &buf); err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(dst, "etc", "passwd")); err != nil {
		t.Fatal("файл должен был остаться внутри каталога данных")
	}
}

func TestApplyRoleRejectsUnknownRole(t *testing.T) {
	l := &Local{cfg: config.Config{DataDir: t.TempDir()}}
	if err := l.ApplyRole(context.Background(), RoleSpec{Role: "boss"}); err == nil {
		t.Fatal("неизвестная роль должна отвергаться")
	}
	if err := l.ApplyRole(context.Background(), RoleSpec{Role: "agent"}); err == nil {
		t.Fatal("роль агента без токена должна отвергаться")
	}
}

func TestApplyRoleWritesRoleFile(t *testing.T) {
	dir := t.TempDir()
	l := &Local{cfg: config.Config{DataDir: dir}}
	// Restart = false: перезапускать в тесте нечего, файл роли важнее.
	if err := l.ApplyRole(context.Background(), RoleSpec{
		Role: "agent", AgentToken: "секрет", Listen: ":9000",
	}); err != nil {
		t.Fatalf("смена роли: %v", err)
	}
	ov, ok := config.ReadRole(dir)
	if !ok {
		t.Fatal("файл роли не прочитался")
	}
	if ov.Role != "agent" || ov.AgentToken != "секрет" || ov.Listen != ":9000" {
		t.Fatalf("роль записана неверно: %+v", ov)
	}
}

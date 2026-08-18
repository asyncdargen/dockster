package backup

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testManifest() Manifest {
	return Manifest{
		Version:     FormatVersion,
		CreatedAt:   time.Date(2026, 3, 10, 4, 5, 6, 0, time.UTC),
		Dockster:    "1.2.3",
		Destination: "хранилище",
		HasConfig:   true,
		HasVolumes:  true,
		Config: &ConfigEntry{
			Database: PathDatabase, DatabaseSize: 4096,
			Projects: PathProjects, ProjectsSize: 128,
		},
		Volumes: []VolumeEntry{
			{Node: "local", NodeID: 1, Name: "app_pgdata", Project: "space-app",
				Path: VolumePath("local", "app_pgdata"), Size: 512},
		},
		Stacks:    []StackEntry{{Space: "space", Stack: "app", Project: "space-app", Node: "мастер"}},
		TotalSize: 4736,
	}
}

func TestManifestRoundTrip(t *testing.T) {
	want := testManifest()
	raw, err := want.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) || got.Dockster != want.Dockster {
		t.Errorf("шапка манифеста разошлась: %+v", got)
	}
	if len(got.Volumes) != 1 || got.Volumes[0].Name != "app_pgdata" ||
		got.Volumes[0].Path != "volumes/local/app_pgdata.tar.gz" {
		t.Errorf("тома разобраны неверно: %+v", got.Volumes)
	}
	if got.Config == nil || got.Config.Database != PathDatabase {
		t.Errorf("часть с конфигурацией потерялась: %+v", got.Config)
	}
}

func TestParseManifestRejectsBroken(t *testing.T) {
	if _, err := ParseManifest([]byte("не json")); err == nil {
		t.Error("мусор принят за манифест")
	}

	noVersion, _ := json.Marshal(map[string]any{"has_config": true})
	if _, err := ParseManifest(noVersion); err == nil {
		t.Error("манифест без версии принят")
	}

	future := testManifest()
	future.Version = FormatVersion + 1
	raw, _ := future.Encode()
	if _, err := ParseManifest(raw); err == nil {
		t.Error("копия из будущего формата принята")
	}

	empty := testManifest()
	empty.HasConfig, empty.HasVolumes = false, false
	raw, _ = empty.Encode()
	if _, err := ParseManifest(raw); err == nil {
		t.Error("пустая копия принята")
	}
}

func TestWriteArchiveManifestFirst(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "db")
	if err := os.WriteFile(payload, []byte("sqlite-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := WriteArchive(&buf, testManifest(), []StagedFile{{Name: PathDatabase, Path: payload}}); err != nil {
		t.Fatal(err)
	}

	// Манифест должен читаться, не разворачивая архив целиком.
	m, err := ReadManifest(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if m.Destination != "хранилище" {
		t.Errorf("манифест прочитан неверно: %+v", m)
	}

	var order []string
	contents := map[string]string{}
	err = Walk(bytes.NewReader(buf.Bytes()), func(name string, size int64, body io.Reader) error {
		order = append(order, name)
		data, rerr := io.ReadAll(body)
		contents[name] = string(data)
		return rerr
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != ManifestName || order[1] != PathDatabase {
		t.Fatalf("порядок записей: %v", order)
	}
	if contents[PathDatabase] != "sqlite-data" {
		t.Errorf("содержимое файла: %q", contents[PathDatabase])
	}
}

func TestReadManifestRejectsForeignArchive(t *testing.T) {
	var buf bytes.Buffer
	dir := t.TempDir()
	f := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(f, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PackDir(&buf, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifest(bytes.NewReader(buf.Bytes())); err == nil {
		t.Error("чужой архив принят за резервную копию")
	}
}

func TestPackUnpackDir(t *testing.T) {
	src := t.TempDir()
	nested := filepath.Join(src, "space", "app")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, ".env"), []byte("KEY=value\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := PackDir(&buf, src); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := UnpackDir(bytes.NewReader(buf.Bytes()), dst); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dst, "space", "app", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "KEY=value\n" {
		t.Errorf("файл распаковался как %q", body)
	}
}

func TestSafeJoinKeepsEverythingInsideRoot(t *testing.T) {
	root := t.TempDir()
	// Попытки уйти вверх обрезаются: запись остаётся внутри каталога назначения.
	for _, name := range []string{"../evil", "../../etc/passwd", "config/../../out", "/etc/shadow"} {
		got, err := SafeJoin(root, name)
		if err != nil {
			continue
		}
		if !strings.HasPrefix(got, root+string(filepath.Separator)) {
			t.Errorf("путь %q выпустили за пределы каталога: %s", name, got)
		}
	}
	got, err := SafeJoin(root, "config/dockster.db")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(root, "config", "dockster.db") {
		t.Errorf("нормальный путь искажён: %s", got)
	}
}

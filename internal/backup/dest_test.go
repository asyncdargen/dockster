package backup

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalDirRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "backups")
	dest, err := New(Spec{Type: TypeLocal, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := dest.Check(ctx); err != nil {
		t.Fatalf("проверка каталога: %v", err)
	}

	name := ArtifactName(time.Date(2026, 3, 10, 4, 5, 6, 0, time.UTC))
	body := "содержимое копии"
	if err := dest.Put(ctx, name, int64(len(body)), strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}

	list, err := dest.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != name {
		t.Fatalf("список копий: %+v", list)
	}
	if list[0].Size != int64(len(body)) {
		t.Errorf("размер копии %d, ожидался %d", list[0].Size, len(body))
	}
	// Время берётся из имени файла, а не из времени изменения.
	if !list[0].CreatedAt.Equal(time.Date(2026, 3, 10, 4, 5, 6, 0, time.UTC)) {
		t.Errorf("дата копии: %v", list[0].CreatedAt)
	}

	rc, err := dest.Get(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Errorf("прочитано %q", got)
	}

	if err := dest.Delete(ctx, name); err != nil {
		t.Fatal(err)
	}
	if list, _ := dest.List(ctx); len(list) != 0 {
		t.Errorf("после удаления осталось %d копий", len(list))
	}
	// Повторное удаление не должно быть ошибкой: очистка идёт по списку,
	// который мог устареть.
	if err := dest.Delete(ctx, name); err != nil {
		t.Errorf("повторное удаление: %v", err)
	}
}

// Посторонние файлы в каталоге назначения политика очистки трогать не должна.
func TestLocalDirIgnoresForeignFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest, err := New(Spec{Type: TypeLocal, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	list, err := dest.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Errorf("посторонний файл попал в список копий: %+v", list)
	}
}

// Имя копии приходит снаружи — за пределы каталога назначения оно вести не должно.
func TestLocalDirKeepsNamesInside(t *testing.T) {
	dir := t.TempDir()
	dest, err := New(Spec{Type: TypeLocal, Dir: filepath.Join(dir, "store")})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	name := "../escape.tar.gz"
	if err := dest.Put(ctx, name, 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.tar.gz")); err == nil {
		t.Error("файл записан за пределами каталога назначения")
	}
	if _, err := os.Stat(filepath.Join(dir, "store", "escape.tar.gz")); err != nil {
		t.Errorf("файл не оказался внутри каталога: %v", err)
	}
}

func TestSpecValidate(t *testing.T) {
	bad := []Spec{
		{Type: "неизвестно"},
		{Type: TypeSFTP, User: "u", Password: "p", Dir: "/tmp"},     // без хоста
		{Type: TypeSFTP, Host: "h", User: "u", Dir: "/tmp"},         // без пароля и ключа
		{Type: TypeSFTP, Host: "h", User: "u", Password: "p"},       // без каталога
		{Type: TypeS3, AccessKey: "a", SecretKey: "s", Region: "r"}, // без bucket
		{Type: TypeS3, Bucket: "b", Region: "r"},                    // без ключей
		{Type: TypeS3, Bucket: "b", AccessKey: "a", SecretKey: "s"}, // без региона и endpoint
		{Type: TypeLocal}, // без каталога
	}
	for i, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("настройки #%d приняты, хотя не должны: %+v", i, s)
		}
	}

	good := []Spec{
		{Type: TypeSFTP, Host: "h", User: "u", PrivateKey: "k", Dir: "/srv"},
		{Type: TypeS3, Bucket: "b", AccessKey: "a", SecretKey: "s", Endpoint: "https://minio:9000"},
		{Type: TypeLocal, Dir: "/data/backups"},
	}
	for i, s := range good {
		if err := s.Validate(); err != nil {
			t.Errorf("настройки #%d отклонены: %v", i, err)
		}
	}
}

// Секреты не должны утекать в JSON: наружу едут только флаги наличия.
func TestSpecHidesSecrets(t *testing.T) {
	s := Spec{Type: TypeSFTP, Host: "h", User: "u", Password: "тайна", PrivateKey: "ключ",
		Dir: "/srv", SecretKey: "s3-тайна"}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"тайна", "ключ", "s3-тайна"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("секрет %q попал в JSON: %s", secret, raw)
		}
	}
	if !s.HasPassword() || !s.HasPrivateKey() || !s.HasSecretKey() {
		t.Error("флаги наличия секретов не выставлены")
	}
}

// Список файлов на удалённой машине разбирается из вывода оболочки.
func TestParseListing(t *testing.T) {
	out := "dockster-20260310-040506.tar.gz\t1048576\n" +
		"dockster-20260311-040506.tar.gz\t 2097152\n" +
		"notes.txt\t10\n" +
		"\n"
	list := parseListing(out)
	if len(list) != 2 {
		t.Fatalf("разобрано %d записей: %+v", len(list), list)
	}
	if list[0].Size != 1048576 || list[1].Size != 2097152 {
		t.Errorf("размеры разобраны неверно: %+v", list)
	}
	if !list[1].CreatedAt.Equal(time.Date(2026, 3, 11, 4, 5, 6, 0, time.UTC)) {
		t.Errorf("дата разобрана неверно: %v", list[1].CreatedAt)
	}
}

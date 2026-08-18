package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dargen/dockster/internal/backup"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("база: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.MigrateBackups(); err != nil {
		t.Fatalf("миграция: %v", err)
	}
	return db
}

func sampleDest() *BackupDest {
	return &BackupDest{
		Name: "Домашний сервер", Type: backup.TypeSFTP, Enabled: true,
		IncludeConfig: true, IncludeVolumes: true,
		Schedule: "1d", KeepDays: 30, KeepCount: 10,
		Spec: backup.Spec{
			Type: backup.TypeSFTP, Host: "backup.local", Port: 2222, User: "dockster",
			Password: "секрет", Dir: "/srv/backups",
		},
	}
}

func TestBackupDestCRUD(t *testing.T) {
	db := openTestStore(t)

	d := sampleDest()
	if err := db.CreateBackupDest(d); err != nil {
		t.Fatal(err)
	}
	if d.ID == 0 {
		t.Fatal("назначению не выдан идентификатор")
	}

	got, err := db.GetBackupDest(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Секрет обязан пережить запись в базу: без него бэкап по расписанию не уедет.
	if got.Spec.Password != "секрет" {
		t.Errorf("пароль не сохранился: %q", got.Spec.Password)
	}
	if got.Spec.Port != 2222 || got.Spec.Dir != "/srv/backups" {
		t.Errorf("настройки прочитаны неверно: %+v", got.Spec)
	}
	if !got.HasPassword || got.HasSecretKey {
		t.Errorf("флаги секретов: has_password=%v has_secret_key=%v", got.HasPassword, got.HasSecretKey)
	}
	if got.ScheduleHuman != "каждые 1 сут" {
		t.Errorf("описание расписания: %q", got.ScheduleHuman)
	}

	got.Enabled = false
	got.KeepCount = 5
	if err := db.UpdateBackupDest(got); err != nil {
		t.Fatal(err)
	}
	again, err := db.GetBackupDest(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Enabled || again.KeepCount != 5 || again.Spec.Password != "секрет" {
		t.Errorf("после обновления: %+v", again)
	}

	list, err := db.ListBackupDests()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("в списке %d назначений", len(list))
	}

	if err := db.DeleteBackupDest(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetBackupDest(d.ID); err == nil {
		t.Error("удалённое назначение всё ещё читается")
	}
}

// Наружу назначение уезжает без секретов: в API попадает только факт их наличия.
func TestBackupDestJSONHasNoSecrets(t *testing.T) {
	db := openTestStore(t)
	d := sampleDest()
	d.Spec.SecretKey = "s3-секрет"
	if err := db.CreateBackupDest(d); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetBackupDest(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"секрет", "s3-секрет"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("секрет %q попал в ответ API: %s", secret, raw)
		}
	}
	if !strings.Contains(string(raw), `"has_password":true`) {
		t.Errorf("флаг наличия пароля не отдан: %s", raw)
	}
}

func TestBackupRunsHistory(t *testing.T) {
	db := openTestStore(t)
	d := sampleDest()
	if err := db.CreateBackupDest(d); err != nil {
		t.Fatal(err)
	}

	run, err := db.CreateBackupRun(d.ID, BackupKindManual)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != BackupRunning {
		t.Fatalf("новый прогон в состоянии %q", run.Status)
	}

	run.Artifact = "dockster-20260310-040506.tar.gz"
	run.Size = 4096
	run.Volumes = 2
	run.Config = true
	run.Log = "строка лога\n"
	if err := db.FinishBackupRun(run, BackupSuccess, ""); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetBackupRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != BackupSuccess || got.Artifact != run.Artifact || got.Volumes != 2 || !got.Config {
		t.Errorf("прогон сохранён неверно: %+v", got)
	}
	if got.DestName != d.Name {
		t.Errorf("имя назначения не подтянулось: %q", got.DestName)
	}
	if got.FinishedAt == nil {
		t.Error("не проставлено время завершения")
	}

	list, err := db.ListBackupRuns(d.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("в истории %d прогонов", len(list))
	}
	// В списке лог не нужен: он тяжёлый и запрашивается отдельно.
	if list[0].Log != "" {
		t.Error("лог попал в список прогонов")
	}

	// Удаление назначения уносит и его историю.
	if err := db.DeleteBackupDest(d.ID); err != nil {
		t.Fatal(err)
	}
	if rest, _ := db.ListBackupRuns(d.ID, 10); len(rest) != 0 {
		t.Errorf("после удаления назначения осталось %d прогонов", len(rest))
	}
}

func TestTrimBackupRuns(t *testing.T) {
	db := openTestStore(t)
	d := sampleDest()
	if err := db.CreateBackupDest(d); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := db.CreateBackupRun(d.ID, BackupKindScheduled); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.TrimBackupRuns(d.ID, 3); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListBackupRuns(d.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Errorf("после подрезки осталось %d прогонов, ожидалось 3", len(list))
	}
}

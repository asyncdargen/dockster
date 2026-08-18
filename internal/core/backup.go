package core

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/backup"
	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/store"
)

// Резервное копирование устроено как деплой: прогон идёт в фоне, лог течёт в шину
// и одновременно копится в записи истории. Разница только в том, что «стеком»
// здесь выступает назначение.

// BackupTopic — топик шины с логом прогона.
func BackupTopic(runID int64) string { return fmt.Sprintf("backup:%d", runID) }

// running помнит назначения, по которым прогон уже идёт: два бэкапа одного
// назначения одновременно перетёрли бы друг другу временные файлы.
// Движок в процессе один, поэтому отдельного места в нём под этот счётчик не нужно.
var running = struct {
	mu   sync.Mutex
	dest map[int64]bool
}{dest: map[int64]bool{}}

func acquireDest(id int64) bool {
	running.mu.Lock()
	defer running.mu.Unlock()
	if running.dest[id] {
		return false
	}
	running.dest[id] = true
	return true
}

func releaseDest(id int64) {
	running.mu.Lock()
	delete(running.dest, id)
	running.mu.Unlock()
}

func destBusy(id int64) bool {
	running.mu.Lock()
	defer running.mu.Unlock()
	return running.dest[id]
}

// BackupDestInput — назначение, каким его задаёт пользователь.
type BackupDestInput struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Enabled        *bool  `json:"enabled"`
	IncludeConfig  *bool  `json:"include_config"`
	IncludeVolumes *bool  `json:"include_volumes"`
	Schedule       string `json:"schedule"`
	KeepDays       int    `json:"keep_days"`
	KeepCount      int    `json:"keep_count"`

	// SFTP
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Password   string `json:"password"`
	PrivateKey string `json:"private_key"`
	Dir        string `json:"dir"`

	// S3
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	Prefix    string `json:"prefix"`
	PathStyle *bool  `json:"path_style"`
}

// ListBackupDests отдаёт назначения вместе с расчётным временем следующего прогона.
func (e *Engine) ListBackupDests() ([]*store.BackupDest, error) {
	list, err := e.db.ListBackupDests()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, d := range list {
		e.fillBackupDest(d, now)
	}
	return list, nil
}

func (e *Engine) fillBackupDest(d *store.BackupDest, now time.Time) {
	d.Running = destBusy(d.ID)
	if !d.Enabled {
		return
	}
	sched, err := backup.ParseSchedule(d.Schedule)
	if err != nil || sched.Empty() {
		return
	}
	var last time.Time
	if d.LastRunAt != nil {
		last = *d.LastRunAt
	}
	if next := sched.Next(last, now); !next.IsZero() {
		d.NextRunAt = &next
	}
}

func (e *Engine) GetBackupDest(id int64) (*store.BackupDest, error) {
	d, err := e.db.GetBackupDest(id)
	if err != nil {
		return nil, err
	}
	e.fillBackupDest(d, time.Now())
	return d, nil
}

// CreateBackupDest заводит назначение, проверив настройки и расписание.
func (e *Engine) CreateBackupDest(in BackupDestInput) (*store.BackupDest, error) {
	d := &store.BackupDest{
		Enabled: true, IncludeConfig: true, IncludeVolumes: true,
		Type: strings.TrimSpace(in.Type),
	}
	if err := applyDestInput(d, in); err != nil {
		return nil, err
	}
	if err := e.db.CreateBackupDest(d); err != nil {
		return nil, err
	}
	e.fillBackupDest(d, time.Now())
	return d, nil
}

// UpdateBackupDest меняет назначение; пустой секрет означает «оставить прежний».
func (e *Engine) UpdateBackupDest(id int64, in BackupDestInput) (*store.BackupDest, error) {
	d, err := e.db.GetBackupDest(id)
	if err != nil {
		return nil, err
	}
	if err := applyDestInput(d, in); err != nil {
		return nil, err
	}
	if err := e.db.UpdateBackupDest(d); err != nil {
		return nil, err
	}
	e.fillBackupDest(d, time.Now())
	return d, nil
}

// applyDestInput накладывает пользовательский ввод на назначение.
func applyDestInput(d *store.BackupDest, in BackupDestInput) error {
	if name := strings.TrimSpace(in.Name); name != "" {
		d.Name = name
	}
	if d.Name == "" {
		return ErrBadRequest("укажите название назначения")
	}
	if t := strings.TrimSpace(in.Type); t != "" {
		d.Type = t
	}
	if in.Enabled != nil {
		d.Enabled = *in.Enabled
	}
	if in.IncludeConfig != nil {
		d.IncludeConfig = *in.IncludeConfig
	}
	if in.IncludeVolumes != nil {
		d.IncludeVolumes = *in.IncludeVolumes
	}
	if !d.IncludeConfig && !d.IncludeVolumes {
		return ErrBadRequest("выберите, что копировать: конфигурацию, тома или и то и другое")
	}
	d.Schedule = strings.TrimSpace(in.Schedule)
	if _, err := backup.ParseSchedule(d.Schedule); err != nil {
		return ErrBadRequest(err.Error())
	}
	if in.KeepDays < 0 || in.KeepCount < 0 {
		return ErrBadRequest("правила очистки не могут быть отрицательными")
	}
	d.KeepDays, d.KeepCount = in.KeepDays, in.KeepCount

	spec := d.Spec
	spec.Type = d.Type
	spec.Host = strings.TrimSpace(in.Host)
	spec.Port = in.Port
	spec.User = strings.TrimSpace(in.User)
	spec.Dir = strings.TrimSpace(in.Dir)
	spec.Endpoint = strings.TrimSpace(in.Endpoint)
	spec.Bucket = strings.TrimSpace(in.Bucket)
	spec.Region = strings.TrimSpace(in.Region)
	spec.AccessKey = strings.TrimSpace(in.AccessKey)
	spec.Prefix = strings.TrimSpace(in.Prefix)
	if in.PathStyle != nil {
		spec.PathStyle = *in.PathStyle
	}
	// Секреты обновляем, только когда их прислали: интерфейс их не показывает
	// и при обычном сохранении присылает пустыми.
	if in.Password != "" {
		spec.Password = in.Password
	}
	if in.PrivateKey != "" {
		spec.PrivateKey = in.PrivateKey
	}
	if in.SecretKey != "" {
		spec.SecretKey = in.SecretKey
	}
	// Способ входа по SSH ровно один: заданный ключ вытесняет сохранённый пароль.
	if in.PrivateKey != "" && in.Password == "" {
		spec.Password = ""
	}
	if err := spec.Validate(); err != nil {
		return ErrBadRequest(err.Error())
	}
	d.Spec = spec
	return nil
}

func (e *Engine) DeleteBackupDest(id int64) error {
	if destBusy(id) {
		return ErrBadRequest("по этому назначению сейчас идёт прогон")
	}
	if _, err := e.db.GetBackupDest(id); err != nil {
		return err
	}
	return e.db.DeleteBackupDest(id)
}

// CheckBackupDest проверяет доступность хранилища.
func (e *Engine) CheckBackupDest(ctx context.Context, id int64) error {
	d, err := e.db.GetBackupDest(id)
	if err != nil {
		return err
	}
	dest, err := backup.New(d.Spec)
	if err != nil {
		return ErrBadRequest(err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := dest.Check(ctx); err != nil {
		return ErrBadRequest(err.Error())
	}
	return nil
}

// BackupArtifacts — копии, лежащие в назначении.
type BackupArtifacts struct {
	DestID   int64             `json:"dest_id"`
	DestName string            `json:"dest_name"`
	Target   string            `json:"target"`
	Error    string            `json:"error,omitempty"`
	Items    []backup.Artifact `json:"items"`
}

// ListBackupArtifacts перечисляет копии по назначениям. destID = 0 — по всем.
// Недоступное хранилище не роняет список: его ошибка едет вместе с ним.
func (e *Engine) ListBackupArtifacts(ctx context.Context, destID int64) ([]BackupArtifacts, error) {
	var dests []*store.BackupDest
	if destID > 0 {
		d, err := e.db.GetBackupDest(destID)
		if err != nil {
			return nil, err
		}
		dests = []*store.BackupDest{d}
	} else {
		list, err := e.db.ListBackupDests()
		if err != nil {
			return nil, err
		}
		dests = list
	}

	out := make([]BackupArtifacts, 0, len(dests))
	for _, d := range dests {
		res := BackupArtifacts{DestID: d.ID, DestName: d.Name, Target: d.Spec.Title(), Items: []backup.Artifact{}}
		dest, err := backup.New(d.Spec)
		if err != nil {
			res.Error = err.Error()
			out = append(out, res)
			continue
		}
		c, cancel := context.WithTimeout(ctx, 90*time.Second)
		items, err := dest.List(c)
		cancel()
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Items = sortArtifacts(items)
		}
		out = append(out, res)
	}
	return out, nil
}

// sortArtifacts кладёт свежие копии наверх.
func sortArtifacts(list []backup.Artifact) []backup.Artifact {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].CreatedAt.After(list[j-1].CreatedAt); j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
	if list == nil {
		return []backup.Artifact{}
	}
	return list
}

// DeleteBackupArtifact убирает копию из хранилища.
func (e *Engine) DeleteBackupArtifact(ctx context.Context, destID int64, name string) error {
	d, err := e.db.GetBackupDest(destID)
	if err != nil {
		return err
	}
	dest, err := backup.New(d.Spec)
	if err != nil {
		return ErrBadRequest(err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return dest.Delete(ctx, name)
}

// ---------------------------------------------------------------- прогон копии

// RunBackup запускает снятие копии в фоне и возвращает id записи истории.
func (e *Engine) RunBackup(destID int64, kind string) (int64, error) {
	d, err := e.db.GetBackupDest(destID)
	if err != nil {
		return 0, err
	}
	if _, err := backup.New(d.Spec); err != nil {
		return 0, ErrBadRequest(err.Error())
	}
	if !acquireDest(destID) {
		return 0, ErrBadRequest("по этому назначению уже идёт прогон")
	}
	run, err := e.db.CreateBackupRun(destID, kind)
	if err != nil {
		releaseDest(destID)
		return 0, err
	}
	go func() {
		defer releaseDest(destID)
		e.executeBackup(run, d, func(ctx context.Context, logLine composer.LogFunc) error {
			return e.runBackup(ctx, run, d, logLine)
		})
	}()
	return run.ID, nil
}

// executeBackup ведёт прогон: лог в шину, итог — в историю и в карточку назначения.
func (e *Engine) executeBackup(run *store.BackupRun, d *store.BackupDest,
	fn func(context.Context, composer.LogFunc) error) {

	topic := BackupTopic(run.ID)
	var (
		mu  sync.Mutex
		buf strings.Builder
	)
	logLine := func(line string) {
		mu.Lock()
		buf.WriteString(line)
		buf.WriteByte('\n')
		mu.Unlock()
		e.bus.Publish(topic, Event{Type: "log", Data: map[string]string{"line": line}})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()

	started := time.Now()
	logLine(fmt.Sprintf("=== %s: назначение «%s» (%s) ===", backupTitle(run.Kind), d.Name, d.Spec.Title()))

	err := fn(ctx, logLine)

	status := store.BackupSuccess
	errMsg := ""
	if err != nil {
		status, errMsg = store.BackupFailed, err.Error()
		logLine("✗ Ошибка: " + errMsg)
	} else {
		logLine(fmt.Sprintf("✓ Готово за %s", time.Since(started).Round(time.Second)))
	}

	mu.Lock()
	run.Log = buf.String()
	mu.Unlock()

	if err := e.db.FinishBackupRun(run, status, errMsg); err != nil {
		e.log.Printf("история резервных копий: %v", err)
	}
	if run.Kind != store.BackupKindRestore {
		if err := e.db.MarkBackupDestRun(d.ID, started, status, errMsg); err != nil {
			e.log.Printf("состояние назначения: %v", err)
		}
	}
	_ = e.db.TrimBackupRuns(d.ID, 50)

	e.bus.Publish(topic, Event{Type: "done", Data: map[string]any{
		"status": status, "error": errMsg, "duration_ms": time.Since(started).Milliseconds(),
	}})
	time.AfterFunc(time.Minute, func() { e.bus.DropHistory(topic) })
}

func backupTitle(kind string) string {
	switch kind {
	case store.BackupKindRestore:
		return "Восстановление"
	case store.BackupKindScheduled:
		return "Копия по расписанию"
	}
	return "Резервная копия"
}

// runBackup собирает архив, отправляет его в хранилище и подчищает старые копии.
func (e *Engine) runBackup(ctx context.Context, run *store.BackupRun, d *store.BackupDest,
	logLine composer.LogFunc) error {

	dest, err := backup.New(d.Spec)
	if err != nil {
		return err
	}
	res, err := e.buildArchive(ctx, archiveOptions{
		Destination: d.Name, Config: d.IncludeConfig, Volumes: d.IncludeVolumes,
	}, logLine)
	if err != nil {
		return err
	}
	defer os.Remove(res.Path)

	name := backup.ArtifactName(res.Manifest.CreatedAt)
	run.Artifact = name
	run.Size = res.Size
	run.Config = res.Manifest.HasConfig
	run.Volumes = len(res.Manifest.Volumes)

	f, err := os.Open(res.Path)
	if err != nil {
		return err
	}
	defer f.Close()

	logLine("Отправляем копию: " + d.Spec.Title())
	if err := dest.Put(ctx, name, res.Size, f); err != nil {
		return fmt.Errorf("отправка копии: %w", err)
	}
	logLine("✓ Копия на месте: " + name)

	e.purgeDest(ctx, dest, d, logLine)
	return nil
}

// purgeDest применяет политику очистки. Её ошибки не валят прогон: копия уже уехала.
func (e *Engine) purgeDest(ctx context.Context, dest backup.Destination, d *store.BackupDest,
	logLine composer.LogFunc) {

	policy := d.Retention()
	if policy.Empty() {
		return
	}
	list, err := dest.List(ctx)
	if err != nil {
		logLine("! Очистка пропущена: " + err.Error())
		return
	}
	victims := policy.Plan(list, time.Now())
	if len(victims) == 0 {
		return
	}
	for _, a := range victims {
		if err := dest.Delete(ctx, a.Name); err != nil {
			logLine(fmt.Sprintf("! Не удалось удалить %s: %v", a.Name, err))
			continue
		}
		logLine("Удалена старая копия " + a.Name)
	}
}

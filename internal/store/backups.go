package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dargen/dockster/internal/backup"
)

// Состояния прогона копирования.
const (
	BackupRunning = "running"
	BackupSuccess = "success"
	BackupFailed  = "failed"
)

// Виды прогонов: обычная копия и восстановление из неё.
const (
	BackupKindManual    = "manual"
	BackupKindScheduled = "scheduled"
	BackupKindRestore   = "restore"
)

// BackupDest — назначение резервного копирования: куда складывать, что класть,
// как часто и сколько хранить. Секреты живут в Spec и наружу не отдаются.
type BackupDest struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`

	// Что кладём в копию.
	IncludeConfig  bool `json:"include_config"`
	IncludeVolumes bool `json:"include_volumes"`

	// Schedule — интервал («6h») или cron из пяти полей. Пусто — только вручную.
	Schedule  string `json:"schedule"`
	KeepDays  int    `json:"keep_days"`
	KeepCount int    `json:"keep_count"`

	Spec backup.Spec `json:"spec"`

	LastRunAt  *time.Time `json:"last_run_at"`
	LastStatus string     `json:"last_status"`
	LastError  string     `json:"last_error"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Вычисляемые поля.
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
	ScheduleHuman string     `json:"schedule_human,omitempty"`
	Target        string     `json:"target,omitempty"`
	HasPassword   bool       `json:"has_password"`
	HasPrivateKey bool       `json:"has_private_key"`
	HasSecretKey  bool       `json:"has_secret_key"`
	Running       bool       `json:"running"`
}

// Retention возвращает политику очистки назначения.
func (d BackupDest) Retention() backup.Retention {
	return backup.Retention{KeepDays: d.KeepDays, KeepCount: d.KeepCount}
}

// BackupRun — запись о прогоне: снятие копии либо восстановление из неё.
type BackupRun struct {
	ID       int64  `json:"id"`
	DestID   int64  `json:"dest_id"`
	DestName string `json:"dest_name,omitempty"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	// Artifact — имя файла копии, с которой работал прогон.
	Artifact string `json:"artifact"`
	Size     int64  `json:"size"`
	Volumes  int    `json:"volumes"`
	Config   bool   `json:"config"`
	Log      string `json:"log"`
	Error    string `json:"error"`

	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	DurationMS int64      `json:"duration_ms"`
}

// backupSpecWire — представление настроек с секретами. Наружу Spec отдаётся
// без них (json:"-"), а в базу нужно записать всё.
type backupSpecWire struct {
	Type       string `json:"type"`
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	User       string `json:"user,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Dir        string `json:"dir,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	Region     string `json:"region,omitempty"`
	AccessKey  string `json:"access_key,omitempty"`
	SecretKey  string `json:"secret_key,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
	PathStyle  bool   `json:"path_style,omitempty"`
}

func encodeSpec(s backup.Spec) string {
	w := backupSpecWire{
		Type: s.Type, Host: s.Host, Port: s.Port, User: s.User,
		Password: s.Password, PrivateKey: s.PrivateKey, Dir: s.Dir,
		Endpoint: s.Endpoint, Bucket: s.Bucket, Region: s.Region,
		AccessKey: s.AccessKey, SecretKey: s.SecretKey, Prefix: s.Prefix,
		PathStyle: s.PathStyle,
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func decodeSpec(raw string) backup.Spec {
	var w backupSpecWire
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &w)
	}
	return backup.Spec{
		Type: w.Type, Host: w.Host, Port: w.Port, User: w.User,
		Password: w.Password, PrivateKey: w.PrivateKey, Dir: w.Dir,
		Endpoint: w.Endpoint, Bucket: w.Bucket, Region: w.Region,
		AccessKey: w.AccessKey, SecretKey: w.SecretKey, Prefix: w.Prefix,
		PathStyle: w.PathStyle,
	}
}

const backupsSchema = `
CREATE TABLE IF NOT EXISTS backup_dests (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	include_config INTEGER NOT NULL DEFAULT 1,
	include_volumes INTEGER NOT NULL DEFAULT 1,
	schedule TEXT NOT NULL DEFAULT '',
	keep_days INTEGER NOT NULL DEFAULT 0,
	keep_count INTEGER NOT NULL DEFAULT 0,
	spec TEXT NOT NULL DEFAULT '{}',
	last_run_at TEXT,
	last_status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS backup_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	dest_id INTEGER NOT NULL,
	kind TEXT NOT NULL,
	status TEXT NOT NULL,
	artifact TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	volumes INTEGER NOT NULL DEFAULT 0,
	config INTEGER NOT NULL DEFAULT 0,
	log TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	finished_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_backup_runs_dest ON backup_runs(dest_id, id DESC);
`

// MigrateBackups создаёт таблицы резервного копирования.
func (s *Store) MigrateBackups() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(backupsSchema)
	return err
}

const backupDestCols = `id,name,type,enabled,include_config,include_volumes,schedule,
	keep_days,keep_count,spec,last_run_at,last_status,last_error,created_at,updated_at`

func scanBackupDest(sc interface{ Scan(...any) error }) (*BackupDest, error) {
	var d BackupDest
	var enabled, cfg, vols int
	var spec, created, updated string
	var lastRun sql.NullString
	if err := sc.Scan(&d.ID, &d.Name, &d.Type, &enabled, &cfg, &vols, &d.Schedule,
		&d.KeepDays, &d.KeepCount, &spec, &lastRun, &d.LastStatus, &d.LastError,
		&created, &updated); err != nil {
		return nil, err
	}
	d.Enabled = enabled == 1
	d.IncludeConfig = cfg == 1
	d.IncludeVolumes = vols == 1
	d.Spec = decodeSpec(spec)
	d.Spec.Type = d.Type
	d.CreatedAt = tsParse(created)
	d.UpdatedAt = tsParse(updated)
	if lastRun.Valid && lastRun.String != "" {
		t := tsParse(lastRun.String)
		d.LastRunAt = &t
	}
	d.HasPassword = d.Spec.HasPassword()
	d.HasPrivateKey = d.Spec.HasPrivateKey()
	d.HasSecretKey = d.Spec.HasSecretKey()
	d.Target = d.Spec.Title()
	d.ScheduleHuman = backup.Describe(d.Schedule)
	return &d, nil
}

func (s *Store) ListBackupDests() ([]*BackupDest, error) {
	rows, err := s.db.Query(`SELECT ` + backupDestCols + ` FROM backup_dests ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BackupDest{}
	for rows.Next() {
		d, err := scanBackupDest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetBackupDest(id int64) (*BackupDest, error) {
	row := s.db.QueryRow(`SELECT `+backupDestCols+` FROM backup_dests WHERE id = ?`, id)
	d, err := scanBackupDest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) CreateBackupDest(d *BackupDest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	d.CreatedAt, d.UpdatedAt = now, now
	res, err := s.db.Exec(`INSERT INTO backup_dests(name,type,enabled,include_config,include_volumes,
		schedule,keep_days,keep_count,spec,last_status,last_error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,'','',?,?)`,
		d.Name, d.Type, boolInt(d.Enabled), boolInt(d.IncludeConfig), boolInt(d.IncludeVolumes),
		d.Schedule, d.KeepDays, d.KeepCount, encodeSpec(d.Spec), tsFmt(now), tsFmt(now))
	if err != nil {
		return err
	}
	d.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateBackupDest(d *BackupDest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d.UpdatedAt = time.Now()
	_, err := s.db.Exec(`UPDATE backup_dests SET name=?,type=?,enabled=?,include_config=?,
		include_volumes=?,schedule=?,keep_days=?,keep_count=?,spec=?,updated_at=? WHERE id=?`,
		d.Name, d.Type, boolInt(d.Enabled), boolInt(d.IncludeConfig), boolInt(d.IncludeVolumes),
		d.Schedule, d.KeepDays, d.KeepCount, encodeSpec(d.Spec), tsFmt(d.UpdatedAt), d.ID)
	return err
}

// MarkBackupDestRun запоминает итог последнего прогона — он виден в карточке назначения.
func (s *Store) MarkBackupDestRun(id int64, at time.Time, status, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE backup_dests SET last_run_at=?,last_status=?,last_error=? WHERE id=?`,
		tsFmt(at), status, errMsg, id)
	return err
}

func (s *Store) DeleteBackupDest(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM backup_runs WHERE dest_id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM backup_dests WHERE id = ?`, id)
	return err
}

// ---------------------------------------------------------------- прогоны

func (s *Store) CreateBackupRun(destID int64, kind string) (*BackupRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	res, err := s.db.Exec(`INSERT INTO backup_runs(dest_id,kind,status,started_at) VALUES(?,?,?,?)`,
		destID, kind, BackupRunning, tsFmt(now))
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &BackupRun{ID: id, DestID: destID, Kind: kind, Status: BackupRunning, StartedAt: now}, nil
}

// FinishBackupRun закрывает запись прогона вместе с накопленным логом.
func (s *Store) FinishBackupRun(r *BackupRun, status, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE backup_runs SET status=?,artifact=?,size=?,volumes=?,config=?,
		log=?,error=?,finished_at=? WHERE id=?`,
		status, r.Artifact, r.Size, r.Volumes, boolInt(r.Config), r.Log, errMsg,
		tsFmt(time.Now()), r.ID)
	return err
}

const backupRunCols = `r.id,r.dest_id,r.kind,r.status,r.artifact,r.size,r.volumes,r.config,
	r.log,r.error,r.started_at,r.finished_at,d.name`

func scanBackupRun(sc interface{ Scan(...any) error }) (*BackupRun, error) {
	var r BackupRun
	var cfg int
	var started string
	var finished, name sql.NullString
	if err := sc.Scan(&r.ID, &r.DestID, &r.Kind, &r.Status, &r.Artifact, &r.Size, &r.Volumes,
		&cfg, &r.Log, &r.Error, &started, &finished, &name); err != nil {
		return nil, err
	}
	r.Config = cfg == 1
	r.DestName = name.String
	r.StartedAt = tsParse(started)
	if finished.Valid && finished.String != "" {
		t := tsParse(finished.String)
		r.FinishedAt = &t
		r.DurationMS = t.Sub(r.StartedAt).Milliseconds()
	} else {
		r.DurationMS = time.Since(r.StartedAt).Milliseconds()
	}
	return &r, nil
}

func (s *Store) ListBackupRuns(destID int64, limit int) ([]*BackupRun, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT ` + backupRunCols + ` FROM backup_runs r
		LEFT JOIN backup_dests d ON d.id = r.dest_id`
	args := []any{}
	if destID > 0 {
		q += ` WHERE r.dest_id = ?`
		args = append(args, destID)
	}
	q += ` ORDER BY r.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BackupRun{}
	for rows.Next() {
		r, err := scanBackupRun(rows)
		if err != nil {
			return nil, err
		}
		r.Log = "" // в списке лог не нужен
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetBackupRun(id int64) (*BackupRun, error) {
	row := s.db.QueryRow(`SELECT `+backupRunCols+` FROM backup_runs r
		LEFT JOIN backup_dests d ON d.id = r.dest_id WHERE r.id = ?`, id)
	r, err := scanBackupRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// TrimBackupRuns оставляет последние keep записей на назначение.
func (s *Store) TrimBackupRuns(destID int64, keep int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM backup_runs WHERE dest_id = ? AND id NOT IN (
		SELECT id FROM backup_runs WHERE dest_id = ? ORDER BY id DESC LIMIT ?)`, destID, destID, keep)
	return err
}

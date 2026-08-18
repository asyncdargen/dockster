package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("не найдено")

type Store struct {
	db *sql.DB
	mu sync.Mutex // sqlite не любит параллельную запись
}

func Open(path string) (*Store, error) {
	dsn := path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // сериализуем доступ, БД крошечная
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("миграции: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// SnapshotTo делает согласованную копию базы в отдельный файл — на ней строится
// перенос мастера на другой узел.
func (s *Store) SnapshotTo(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`VACUUM INTO ?`, path)
	return err
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS spaces (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	slug TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	env TEXT NOT NULL DEFAULT '[]',
	networks TEXT NOT NULL DEFAULT '[]',
	attach_networks INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS stacks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	slug TEXT NOT NULL,
	compose TEXT NOT NULL DEFAULT '',
	env TEXT NOT NULL DEFAULT '[]',
	auto_update INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	deployed_at TEXT,
	UNIQUE(space_id, slug)
);

CREATE TABLE IF NOT EXISTS deployments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	stack_id INTEGER NOT NULL REFERENCES stacks(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	status TEXT NOT NULL,
	log TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	finished_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_deployments_stack ON deployments(stack_id, id DESC);

CREATE TABLE IF NOT EXISTS cf_routes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	hostname TEXT NOT NULL UNIQUE,
	zone_id TEXT NOT NULL DEFAULT '',
	zone_name TEXT NOT NULL DEFAULT '',
	stack_id INTEGER NOT NULL REFERENCES stacks(id) ON DELETE CASCADE,
	service TEXT NOT NULL,
	port INTEGER NOT NULL,
	scheme TEXT NOT NULL DEFAULT 'http',
	path TEXT NOT NULL DEFAULT '',
	dns_record TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
`

func (s *Store) migrate() error {
	_, err := s.db.Exec(schema)
	return err
}

func tsFmt(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func tsParse(v string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, v)
	return t
}

func encodeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeEnv(s string) []EnvVar {
	var out []EnvVar
	if s == "" {
		return []EnvVar{}
	}
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil {
		return []EnvVar{}
	}
	return out
}

func decodeStrings(s string) []string {
	var out []string
	if s == "" {
		return []string{}
	}
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

// ---------------------------------------------------------------- settings

func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSetting(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) Settings() Settings {
	res := DefaultSettings()
	raw, _ := s.GetSetting("app")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &res)
	}
	// Пустое имя общей сети — это осознанное «выключено», а не отсутствие настройки:
	// значение по умолчанию проставляется один раз при первом запуске.
	if res.LogTail <= 0 {
		res.LogTail = 200
	}
	if res.RollingTimeout <= 0 {
		res.RollingTimeout = 120
	}
	return res
}

func (s *Store) SaveSettings(v Settings) error { return s.SetSetting("app", encodeJSON(v)) }

// ---------------------------------------------------------------- фаервол

func (s *Store) FirewallConfig() FirewallConfig {
	res := DefaultFirewallConfig()
	raw, _ := s.GetSetting("firewall")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &res)
	}
	if res.DefaultIncoming == "" {
		res.DefaultIncoming = "allow"
	}
	if res.SSHPort <= 0 {
		res.SSHPort = 22
	}
	if res.Rules == nil {
		res.Rules = []FirewallRule{}
	}
	if res.Nodes == nil {
		res.Nodes = []NodeFirewall{}
	}
	if res.Presets == nil {
		res.Presets = []FirewallPreset{}
	}
	for i := range res.Nodes {
		if res.Nodes[i].Presets == nil {
			res.Nodes[i].Presets = []int64{}
		}
		if res.Nodes[i].Rules == nil {
			res.Nodes[i].Rules = []FirewallRule{}
		}
	}
	// Встроенные пресеты заводим один раз: удалённые пользователем не возвращаются.
	if !res.PresetsSeeded && len(res.Presets) == 0 {
		for _, p := range BuiltinFirewallPresets() {
			p.Builtin = true
			res.Presets = append(res.Presets, p)
		}
		res.PresetsSeeded = true
		_ = s.SaveFirewallConfig(res)
		return s.FirewallConfig()
	}
	return res
}

func (s *Store) SaveFirewallConfig(v FirewallConfig) error {
	// Идентификаторы правил и пресетов выдаём здесь: всё живёт одним JSON-документом.
	var maxRule int64
	walk := func(list []FirewallRule) {
		for _, r := range list {
			if r.ID > maxRule {
				maxRule = r.ID
			}
		}
	}
	walk(v.Rules)
	for _, p := range v.Presets {
		walk(p.Rules)
	}
	for _, n := range v.Nodes {
		walk(n.Rules)
	}
	assign := func(list []FirewallRule) {
		for i := range list {
			if list[i].ID == 0 {
				maxRule++
				list[i].ID = maxRule
			}
		}
	}
	assign(v.Rules)
	for i := range v.Presets {
		assign(v.Presets[i].Rules)
	}
	for i := range v.Nodes {
		assign(v.Nodes[i].Rules)
	}

	var maxPreset int64
	for _, p := range v.Presets {
		if p.ID > maxPreset {
			maxPreset = p.ID
		}
	}
	for i := range v.Presets {
		if v.Presets[i].ID == 0 {
			maxPreset++
			v.Presets[i].ID = maxPreset
		}
	}
	return s.SetSetting("firewall", encodeJSON(v))
}

// ---------------------------------------------------------------- ключ SSH

// SSHIdentity — ключевая пара, которой Dockster ходит на новые машины.
// Публичную часть пользователь кладёт в authorized_keys (или указывает при заказе
// сервера), приватная остаётся здесь.
type SSHIdentity struct {
	PublicKey  string    `json:"public_key"`
	PrivateKey string    `json:"-"`
	Comment    string    `json:"comment"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Store) SSHIdentity() SSHIdentity {
	var out SSHIdentity
	raw, _ := s.GetSetting("ssh_identity")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (s *Store) SaveSSHIdentity(v SSHIdentity) error {
	// Приватный ключ помечен json:"-", поэтому сериализуем через промежуточную структуру.
	payload := struct {
		PublicKey  string    `json:"public_key"`
		PrivateKey string    `json:"private_key"`
		Comment    string    `json:"comment"`
		CreatedAt  time.Time `json:"created_at"`
	}{v.PublicKey, v.PrivateKey, v.Comment, v.CreatedAt}
	return s.SetSetting("ssh_identity", encodeJSON(payload))
}

// UnmarshalJSON нужен, чтобы приватный ключ читался из хранилища, но не уезжал в API.
func (i *SSHIdentity) UnmarshalJSON(b []byte) error {
	var w struct {
		PublicKey  string    `json:"public_key"`
		PrivateKey string    `json:"private_key"`
		Comment    string    `json:"comment"`
		CreatedAt  time.Time `json:"created_at"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	i.PublicKey, i.PrivateKey, i.Comment, i.CreatedAt = w.PublicKey, w.PrivateKey, w.Comment, w.CreatedAt
	return nil
}

// ---------------------------------------------------------------- ключи доступа

// SSHPubKey — публичный ключ пользователя, который Dockster раскладывает по машинам
// узлов с включённым управлением SSH. Хранится там же, где реестры, — JSON в settings.
type SSHPubKey struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
	// Fingerprint вычисляется на лету при выдаче наружу.
	Fingerprint string    `json:"fingerprint,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Marker — комментарий, которым помечается строка ключа в authorized_keys.
// По нему Dockster отличает свои ключи от чужих и не трогает последние.
func (k SSHPubKey) Marker() string { return fmt.Sprintf("# dockster:%d", k.ID) }

func (s *Store) SSHKeys() []SSHPubKey {
	var out []SSHPubKey
	raw, _ := s.GetSetting("ssh_keys")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = []SSHPubKey{}
	}
	return out
}

func (s *Store) SaveSSHKeys(list []SSHPubKey) error {
	return s.SetSetting("ssh_keys", encodeJSON(list))
}

func (s *Store) AddSSHKey(k SSHPubKey) (SSHPubKey, error) {
	list := s.SSHKeys()
	var maxID int64
	for _, x := range list {
		if x.ID > maxID {
			maxID = x.ID
		}
	}
	k.ID = maxID + 1
	k.CreatedAt = time.Now()
	list = append(list, k)
	return k, s.SaveSSHKeys(list)
}

func (s *Store) UpdateSSHKey(k SSHPubKey) error {
	list := s.SSHKeys()
	for i := range list {
		if list[i].ID != k.ID {
			continue
		}
		// Пустой ключ в запросе означает «менять только название».
		if strings.TrimSpace(k.Key) == "" {
			k.Key = list[i].Key
		}
		k.CreatedAt = list[i].CreatedAt
		list[i] = k
		return s.SaveSSHKeys(list)
	}
	return errors.New("ключ не найден")
}

func (s *Store) DeleteSSHKey(id int64) error {
	list := s.SSHKeys()
	out := make([]SSHPubKey, 0, len(list))
	for _, x := range list {
		if x.ID != id {
			out = append(out, x)
		}
	}
	return s.SaveSSHKeys(out)
}

// ---------------------------------------------------------------- реестры

// Registries хранятся тем же способом, что и конфигурация Cloudflare, — JSON в settings.
func (s *Store) Registries() []Registry {
	var out []Registry
	raw, _ := s.GetSetting("registries")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = []Registry{}
	}
	return out
}

func (s *Store) SaveRegistries(list []Registry) error {
	return s.SetSetting("registries", encodeJSON(list))
}

// AddRegistry добавляет реестр, выдавая ему следующий свободный идентификатор.
func (s *Store) AddRegistry(r Registry) (Registry, error) {
	list := s.Registries()
	var maxID int64
	for _, x := range list {
		if x.ID > maxID {
			maxID = x.ID
		}
	}
	r.ID = maxID + 1
	r.CreatedAt = time.Now()
	list = append(list, r)
	return r, s.SaveRegistries(list)
}

func (s *Store) UpdateRegistry(r Registry) error {
	list := s.Registries()
	for i := range list {
		if list[i].ID == r.ID {
			// Пустой пароль в запросе означает «оставить прежний».
			if r.Password == "" {
				r.Password = list[i].Password
			}
			r.CreatedAt = list[i].CreatedAt
			list[i] = r
			return s.SaveRegistries(list)
		}
	}
	return errors.New("реестр не найден")
}

func (s *Store) DeleteRegistry(id int64) error {
	list := s.Registries()
	out := make([]Registry, 0, len(list))
	for _, x := range list {
		if x.ID != id {
			out = append(out, x)
		}
	}
	return s.SaveRegistries(out)
}

// ---------------------------------------------------------------- users

func (s *Store) UserCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(username, hash string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	res, err := s.db.Exec(`INSERT INTO users(username,password_hash,created_at) VALUES(?,?,?)`,
		username, hash, tsFmt(now))
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, Username: username, PasswordHash: hash, CreatedAt: now}, nil
}

func (s *Store) UserByName(username string) (*User, error) {
	var u User
	var created string
	err := s.db.QueryRow(`SELECT id,username,password_hash,created_at FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = tsParse(created)
	return &u, nil
}

func (s *Store) UserByID(id int64) (*User, error) {
	var u User
	var created string
	err := s.db.QueryRow(`SELECT id,username,password_hash,created_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = tsParse(created)
	return &u, nil
}

func (s *Store) UpdatePassword(id int64, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
	return err
}

// ---------------------------------------------------------------- sessions

func (s *Store) CreateSession(token string, userID int64, expires time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO sessions(token,user_id,expires_at) VALUES(?,?,?)`,
		token, userID, tsFmt(expires))
	return err
}

func (s *Store) SessionUser(token string) (*User, error) {
	var userID int64
	var exp string
	err := s.db.QueryRow(`SELECT user_id,expires_at FROM sessions WHERE token = ?`, token).Scan(&userID, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if tsParse(exp).Before(time.Now()) {
		_ = s.DeleteSession(token)
		return nil, ErrNotFound
	}
	return s.UserByID(userID)
}

func (s *Store) DeleteSession(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token = ?`, token)
	return err
}

func (s *Store) PurgeSessions(userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// ---------------------------------------------------------------- spaces

func scanSpace(sc interface{ Scan(...any) error }) (*Space, error) {
	var sp Space
	var env, nets, created, updated string
	var attach int
	if err := sc.Scan(&sp.ID, &sp.Name, &sp.Slug, &sp.Description, &env, &nets, &attach, &created, &updated); err != nil {
		return nil, err
	}
	sp.Env = decodeEnv(env)
	sp.Networks = decodeStrings(nets)
	sp.AttachNetworks = attach == 1
	sp.CreatedAt = tsParse(created)
	sp.UpdatedAt = tsParse(updated)
	return &sp, nil
}

const spaceCols = `id,name,slug,description,env,networks,attach_networks,created_at,updated_at`

func (s *Store) ListSpaces() ([]*Space, error) {
	rows, err := s.db.Query(`SELECT ` + spaceCols + ` FROM spaces ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Space
	for rows.Next() {
		sp, err := scanSpace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (s *Store) GetSpace(id int64) (*Space, error) {
	row := s.db.QueryRow(`SELECT `+spaceCols+` FROM spaces WHERE id = ?`, id)
	sp, err := scanSpace(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sp, err
}

func (s *Store) CreateSpace(sp *Space) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	sp.CreatedAt, sp.UpdatedAt = now, now
	res, err := s.db.Exec(`INSERT INTO spaces(name,slug,description,env,networks,attach_networks,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		sp.Name, sp.Slug, sp.Description, encodeJSON(sp.Env), encodeJSON(sp.Networks),
		boolInt(sp.AttachNetworks), tsFmt(now), tsFmt(now))
	if err != nil {
		return err
	}
	sp.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateSpace(sp *Space) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp.UpdatedAt = time.Now()
	_, err := s.db.Exec(`UPDATE spaces SET name=?,slug=?,description=?,env=?,networks=?,attach_networks=?,updated_at=?
		WHERE id=?`,
		sp.Name, sp.Slug, sp.Description, encodeJSON(sp.Env), encodeJSON(sp.Networks),
		boolInt(sp.AttachNetworks), tsFmt(sp.UpdatedAt), sp.ID)
	return err
}

func (s *Store) DeleteSpace(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM spaces WHERE id = ?`, id)
	return err
}

func (s *Store) SlugTaken(table, slug string, excludeID int64) (bool, error) {
	var n int
	q := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE slug = ? AND id <> ?`, table)
	err := s.db.QueryRow(q, slug, excludeID).Scan(&n)
	return n > 0, err
}

// ---------------------------------------------------------------- stacks

const stackCols = `s.id,s.space_id,s.name,s.slug,s.compose,s.env,s.auto_update,s.created_at,s.updated_at,s.deployed_at,s.node_id`

func scanStack(sc interface{ Scan(...any) error }) (*Stack, error) {
	var st Stack
	var env, created, updated string
	var deployed sql.NullString
	var auto int
	var spaceSlug, spaceName, nodeName sql.NullString
	if err := sc.Scan(&st.ID, &st.SpaceID, &st.Name, &st.Slug, &st.Compose, &env, &auto,
		&created, &updated, &deployed, &st.NodeID, &spaceSlug, &spaceName, &nodeName); err != nil {
		return nil, err
	}
	st.NodeName = nodeName.String
	st.Env = decodeEnv(env)
	st.AutoUpdate = auto == 1
	st.CreatedAt = tsParse(created)
	st.UpdatedAt = tsParse(updated)
	if deployed.Valid && deployed.String != "" {
		t := tsParse(deployed.String)
		st.DeployedAt = &t
	}
	st.SpaceSlug = spaceSlug.String
	st.SpaceName = spaceName.String
	st.Project = ProjectName(st.SpaceSlug, st.Slug)
	st.Status = StatusUnknown
	st.Services = []string{}
	return &st, nil
}

// ProjectName формирует имя compose-проекта. Docker требует [a-z0-9][a-z0-9_-]*.
func ProjectName(spaceSlug, stackSlug string) string {
	name := spaceSlug + "-" + stackSlug
	name = strings.Trim(strings.ToLower(name), "-_")
	if name == "" || name == "-" {
		return "dockster"
	}
	return name
}

func (s *Store) ListStacks(spaceID int64) ([]*Stack, error) {
	q := `SELECT ` + stackCols + `, sp.slug, sp.name, n.name FROM stacks s
		JOIN spaces sp ON sp.id = s.space_id LEFT JOIN nodes n ON n.id = s.node_id`
	args := []any{}
	if spaceID > 0 {
		q += ` WHERE s.space_id = ?`
		args = append(args, spaceID)
	}
	q += ` ORDER BY s.name`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Stack
	for rows.Next() {
		st, err := scanStack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) GetStack(id int64) (*Stack, error) {
	row := s.db.QueryRow(`SELECT `+stackCols+`, sp.slug, sp.name, n.name FROM stacks s
		JOIN spaces sp ON sp.id = s.space_id LEFT JOIN nodes n ON n.id = s.node_id WHERE s.id = ?`, id)
	st, err := scanStack(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return st, err
}

func (s *Store) CreateStack(st *Stack) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	st.CreatedAt, st.UpdatedAt = now, now
	res, err := s.db.Exec(`INSERT INTO stacks(space_id,name,slug,compose,env,auto_update,node_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		st.SpaceID, st.Name, st.Slug, st.Compose, encodeJSON(st.Env), boolInt(st.AutoUpdate),
		st.NodeID, tsFmt(now), tsFmt(now))
	if err != nil {
		return err
	}
	st.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateStack(st *Stack) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.UpdatedAt = time.Now()
	_, err := s.db.Exec(`UPDATE stacks SET name=?,slug=?,compose=?,env=?,auto_update=?,node_id=?,updated_at=?
		WHERE id=?`,
		st.Name, st.Slug, st.Compose, encodeJSON(st.Env), boolInt(st.AutoUpdate), st.NodeID,
		tsFmt(st.UpdatedAt), st.ID)
	return err
}

func (s *Store) MarkDeployed(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE stacks SET deployed_at = ? WHERE id = ?`, tsFmt(time.Now()), id)
	return err
}

func (s *Store) DeleteStack(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM stacks WHERE id = ?`, id)
	return err
}

func (s *Store) StackSlugTaken(spaceID int64, slug string, excludeID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM stacks WHERE space_id = ? AND slug = ? AND id <> ?`,
		spaceID, slug, excludeID).Scan(&n)
	return n > 0, err
}

func (s *Store) AutoUpdateStacks() ([]*Stack, error) {
	rows, err := s.db.Query(`SELECT ` + stackCols + `, sp.slug, sp.name, n.name FROM stacks s
		JOIN spaces sp ON sp.id = s.space_id LEFT JOIN nodes n ON n.id = s.node_id
		WHERE s.auto_update = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Stack
	for rows.Next() {
		st, err := scanStack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- deployments

func (s *Store) CreateDeployment(stackID int64, kind string) (*Deployment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	res, err := s.db.Exec(`INSERT INTO deployments(stack_id,kind,status,started_at) VALUES(?,?,?,?)`,
		stackID, kind, DeployRunning, tsFmt(now))
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Deployment{ID: id, StackID: stackID, Kind: kind, Status: DeployRunning, StartedAt: now}, nil
}

func (s *Store) FinishDeployment(id int64, status, log, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE deployments SET status=?,log=?,error=?,finished_at=? WHERE id=?`,
		status, log, errMsg, tsFmt(time.Now()), id)
	return err
}

func (s *Store) AppendDeploymentLog(id int64, chunk string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE deployments SET log = log || ? WHERE id = ?`, chunk, id)
	return err
}

func scanDeployment(sc interface{ Scan(...any) error }) (*Deployment, error) {
	var d Deployment
	var started string
	var finished sql.NullString
	var name sql.NullString
	if err := sc.Scan(&d.ID, &d.StackID, &d.Kind, &d.Status, &d.Log, &d.Error, &started, &finished, &name); err != nil {
		return nil, err
	}
	d.StartedAt = tsParse(started)
	d.StackName = name.String
	if finished.Valid && finished.String != "" {
		t := tsParse(finished.String)
		d.FinishedAt = &t
		d.DurationMS = t.Sub(d.StartedAt).Milliseconds()
	} else {
		d.DurationMS = time.Since(d.StartedAt).Milliseconds()
	}
	return &d, nil
}

const deployCols = `d.id,d.stack_id,d.kind,d.status,d.log,d.error,d.started_at,d.finished_at,s.name`

func (s *Store) ListDeployments(stackID int64, limit int) ([]*Deployment, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT ` + deployCols + ` FROM deployments d LEFT JOIN stacks s ON s.id = d.stack_id`
	args := []any{}
	if stackID > 0 {
		q += ` WHERE d.stack_id = ?`
		args = append(args, stackID)
	}
	q += ` ORDER BY d.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Deployment
	for rows.Next() {
		d, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		// в списке лог не нужен
		d.Log = ""
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDeployment(id int64) (*Deployment, error) {
	row := s.db.QueryRow(`SELECT `+deployCols+` FROM deployments d
		LEFT JOIN stacks s ON s.id = d.stack_id WHERE d.id = ?`, id)
	d, err := scanDeployment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// TrimDeployments оставляет последние keep записей на стек.
func (s *Store) TrimDeployments(stackID int64, keep int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM deployments WHERE stack_id = ? AND id NOT IN (
		SELECT id FROM deployments WHERE stack_id = ? ORDER BY id DESC LIMIT ?)`, stackID, stackID, keep)
	return err
}

// ---------------------------------------------------------------- cloudflare

func (s *Store) CFConfig() CFConfig {
	var c CFConfig
	raw, _ := s.GetSetting("cloudflare")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &c)
	}
	if c.Mode == "" {
		c.Mode = "off"
	}
	return c
}

// cfConfigWire — внутреннее представление с секретами (в API они не отдаются).
type cfConfigWire struct {
	Mode        string `json:"mode"`
	APIToken    string `json:"api_token"`
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	TunnelToken string `json:"tunnel_token"`
	TunnelID    string `json:"tunnel_id"`
	TunnelName  string `json:"tunnel_name"`
	Credentials string `json:"credentials"`
}

func (c CFConfig) MarshalJSON() ([]byte, error) {
	return json.Marshal(cfConfigWire{c.Mode, c.APIToken, c.AccountID, c.AccountName,
		c.TunnelToken, c.TunnelID, c.TunnelName, c.Credentials})
}

func (c *CFConfig) UnmarshalJSON(b []byte) error {
	var w cfConfigWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*c = CFConfig{w.Mode, w.APIToken, w.AccountID, w.AccountName, w.TunnelToken,
		w.TunnelID, w.TunnelName, w.Credentials}
	return nil
}

func (s *Store) SaveCFConfig(c CFConfig) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.SetSetting("cloudflare", string(b))
}

func (s *Store) ListRoutes() ([]*CFRoute, error) {
	rows, err := s.db.Query(`SELECT r.id,r.hostname,r.zone_id,r.zone_name,r.stack_id,r.service,r.port,
		r.scheme,r.path,r.dns_record,r.created_at, s.name FROM cf_routes r
		LEFT JOIN stacks s ON s.id = r.stack_id ORDER BY r.hostname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CFRoute
	for rows.Next() {
		var r CFRoute
		var created string
		var stackName sql.NullString
		if err := rows.Scan(&r.ID, &r.Hostname, &r.ZoneID, &r.ZoneName, &r.StackID, &r.Service,
			&r.Port, &r.Scheme, &r.Path, &r.DNSRecord, &created, &stackName); err != nil {
			return nil, err
		}
		r.CreatedAt = tsParse(created)
		r.StackName = stackName.String
		r.DNSOK = r.DNSRecord != ""
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (s *Store) GetRoute(id int64) (*CFRoute, error) {
	all, err := s.ListRoutes()
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Store) CreateRoute(r *CFRoute) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	r.CreatedAt = now
	res, err := s.db.Exec(`INSERT INTO cf_routes(hostname,zone_id,zone_name,stack_id,service,port,scheme,path,dns_record,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		r.Hostname, r.ZoneID, r.ZoneName, r.StackID, r.Service, r.Port, r.Scheme, r.Path, r.DNSRecord, tsFmt(now))
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateRoute(r *CFRoute) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE cf_routes SET hostname=?,zone_id=?,zone_name=?,stack_id=?,service=?,port=?,
		scheme=?,path=?,dns_record=? WHERE id=?`,
		r.Hostname, r.ZoneID, r.ZoneName, r.StackID, r.Service, r.Port, r.Scheme, r.Path, r.DNSRecord, r.ID)
	return err
}

func (s *Store) DeleteRoute(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM cf_routes WHERE id = ?`, id)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

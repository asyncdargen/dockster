package store

import (
	"database/sql"
	"errors"
	"time"
)

// Роли узлов кластера.
const (
	// RoleMaster — узел с веб-интерфейсом и базой; он же оркестрирует остальных.
	RoleMaster = "master"
	// RoleAgent — исполнитель: держит свой docker, свой cloudflared, команд не инициирует.
	RoleAgent = "agent"
)

// Состояния узла.
const (
	NodeOnline  = "online"
	NodeOffline = "offline"
	NodeError   = "error"
)

// Node — узел кластера. Локальный узел (Local=true) всегда ровно один — сам мастер.
type Node struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Local       bool   `json:"local"`
	Endpoint    string `json:"endpoint"` // http(s)://host:port, куда мастер шлёт команды
	Token       string `json:"-"`        // bearer для агента
	Description string `json:"description"`

	// WireGuard — приватная сеть между узлами.
	WGEnabled    bool   `json:"wg_enabled"`
	WGAddress    string `json:"wg_address"` // 10.90.0.N
	WGPublicKey  string `json:"wg_public_key"`
	WGPrivateKey string `json:"-"`           // мастер хранит ключи, чтобы раздавать конфиги
	WGEndpoint   string `json:"wg_endpoint"` // публичный host:port для пиров, задаётся вручную
	WGPort       int    `json:"wg_port"`     // порт, который узел слушает
	// DockerSubnet — подсеть, из которой на этом узле выделяются docker-сети.
	// У каждого узла своя, иначе маршрутизация между ними невозможна.
	DockerSubnet string `json:"docker_subnet"`

	// Cloudflare Tunnel у каждого узла свой: домен стека публикует та машина,
	// на которой стек работает, — так публикация не зависит от связности между узлами.
	CFTunnelID    string `json:"cf_tunnel_id"`
	CFTunnelName  string `json:"cf_tunnel_name"`
	CFCredentials string `json:"-"`
	CFToken       string `json:"-"`

	// SSH — доступ к самой машине. По нему Dockster ставит агента, обновляет его
	// и переключает роль узла. Секреты наружу не отдаются.
	SSHHost     string `json:"ssh_host"`
	SSHPort     int    `json:"ssh_port"`
	SSHUser     string `json:"ssh_user"`
	SSHAuth     string `json:"ssh_auth"` // password | key | managed
	SSHPassword string `json:"-"`
	SSHKey      string `json:"-"`
	// ManageSSH — Dockster держит вход на машину под своим контролем: раскладывает
	// публичные ключи из настроек и выключает вход по паролю.
	ManageSSH bool `json:"manage_ssh"`

	Status        string     `json:"status"`
	Version       string     `json:"version"`
	DockerVersion string     `json:"docker_version"`
	LastError     string     `json:"last_error"`
	LastSeen      *time.Time `json:"last_seen"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	// Вычисляемые поля
	Stacks     int  `json:"stacks"`
	Containers int  `json:"containers"`
	HasSSH     bool `json:"has_ssh"`
	// LatestVersion — последняя доступная версия образа, Outdated — узел отстаёт от неё.
	LatestVersion string `json:"latest_version"`
	Outdated      bool   `json:"outdated"`
	// Role — master у локального узла, agent у остальных. Узлы отличаются только этим.
	Role string `json:"role"`
}

const nodesSchema = `
CREATE TABLE IF NOT EXISTS nodes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	slug TEXT NOT NULL UNIQUE,
	local INTEGER NOT NULL DEFAULT 0,
	endpoint TEXT NOT NULL DEFAULT '',
	token TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	wg_enabled INTEGER NOT NULL DEFAULT 0,
	wg_address TEXT NOT NULL DEFAULT '',
	wg_public_key TEXT NOT NULL DEFAULT '',
	wg_private_key TEXT NOT NULL DEFAULT '',
	wg_endpoint TEXT NOT NULL DEFAULT '',
	wg_port INTEGER NOT NULL DEFAULT 51820,
	docker_subnet TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'offline',
	version TEXT NOT NULL DEFAULT '',
	docker_version TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	last_seen TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`

// Колонки туннеля и доступа по SSH добавляются отдельно: таблица узлов могла быть
// создана раньше, чем появились эти возможности.
var nodeTunnelColumns = map[string]string{
	"cf_tunnel_id":   "TEXT NOT NULL DEFAULT ''",
	"cf_tunnel_name": "TEXT NOT NULL DEFAULT ''",
	"cf_credentials": "TEXT NOT NULL DEFAULT ''",
	"cf_token":       "TEXT NOT NULL DEFAULT ''",
	"ssh_host":       "TEXT NOT NULL DEFAULT ''",
	"ssh_port":       "INTEGER NOT NULL DEFAULT 22",
	"ssh_user":       "TEXT NOT NULL DEFAULT ''",
	"ssh_auth":       "TEXT NOT NULL DEFAULT ''",
	"ssh_password":   "TEXT NOT NULL DEFAULT ''",
	"ssh_key":        "TEXT NOT NULL DEFAULT ''",
	"manage_ssh":     "INTEGER NOT NULL DEFAULT 0",
}

// MigrateNodes создаёт таблицу узлов и добавляет стекам привязку к узлу.
func (s *Store) MigrateNodes() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(nodesSchema); err != nil {
		return err
	}
	// ALTER TABLE выполняем отдельно: на повторном запуске колонка уже существует,
	// и это не ошибка миграции.
	if !s.columnExists("stacks", "node_id") {
		if _, err := s.db.Exec(`ALTER TABLE stacks ADD COLUMN node_id INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	for col, def := range nodeTunnelColumns {
		if s.columnExists("nodes", col) {
			continue
		}
		if _, err := s.db.Exec(`ALTER TABLE nodes ADD COLUMN ` + col + ` ` + def); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) columnExists(table, column string) bool {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && name == column {
			return true
		}
	}
	return false
}

const nodeCols = `id,name,slug,local,endpoint,token,description,wg_enabled,wg_address,wg_public_key,
	wg_private_key,wg_endpoint,wg_port,docker_subnet,status,version,docker_version,last_error,
	last_seen,created_at,updated_at,cf_tunnel_id,cf_tunnel_name,cf_credentials,cf_token,
	ssh_host,ssh_port,ssh_user,ssh_auth,ssh_password,ssh_key,manage_ssh`

func scanNode(sc interface{ Scan(...any) error }) (*Node, error) {
	var n Node
	var local, wgEnabled, manageSSH int
	var lastSeen sql.NullString
	var created, updated string
	if err := sc.Scan(&n.ID, &n.Name, &n.Slug, &local, &n.Endpoint, &n.Token, &n.Description,
		&wgEnabled, &n.WGAddress, &n.WGPublicKey, &n.WGPrivateKey, &n.WGEndpoint, &n.WGPort,
		&n.DockerSubnet, &n.Status, &n.Version, &n.DockerVersion, &n.LastError,
		&lastSeen, &created, &updated,
		&n.CFTunnelID, &n.CFTunnelName, &n.CFCredentials, &n.CFToken,
		&n.SSHHost, &n.SSHPort, &n.SSHUser, &n.SSHAuth, &n.SSHPassword, &n.SSHKey,
		&manageSSH); err != nil {
		return nil, err
	}
	n.Local = local == 1
	n.WGEnabled = wgEnabled == 1
	n.ManageSSH = manageSSH == 1
	n.CreatedAt = tsParse(created)
	n.UpdatedAt = tsParse(updated)
	if lastSeen.Valid && lastSeen.String != "" {
		t := tsParse(lastSeen.String)
		n.LastSeen = &t
	}
	n.HasSSH = n.SSHHost != "" && n.SSHUser != ""
	n.Role = RoleAgent
	if n.Local {
		n.Role = RoleMaster
	}
	return &n, nil
}

func (s *Store) ListNodes() ([]*Node, error) {
	rows, err := s.db.Query(`SELECT ` + nodeCols + ` FROM nodes ORDER BY local DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetNode(id int64) (*Node, error) {
	row := s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE id = ?`, id)
	n, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return n, err
}

// LocalNode возвращает узел самого мастера, создавая его при первом обращении.
func (s *Store) LocalNode() (*Node, error) {
	row := s.db.QueryRow(`SELECT ` + nodeCols + ` FROM nodes WHERE local = 1 LIMIT 1`)
	n, err := scanNode(row)
	if err == nil {
		return n, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	n = &Node{
		Name: "Локальный узел", Slug: "local", Local: true,
		Status: NodeOnline, DockerSubnet: "172.28.0.0/16", WGPort: 51820,
		WGAddress: "10.90.0.1",
	}
	if err := s.CreateNode(n); err != nil {
		return nil, err
	}
	return n, nil
}

func (s *Store) CreateNode(n *Node) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	n.CreatedAt, n.UpdatedAt = now, now
	if n.Status == "" {
		n.Status = NodeOffline
	}
	if n.WGPort == 0 {
		n.WGPort = 51820
	}
	if n.SSHPort == 0 {
		n.SSHPort = 22
	}
	res, err := s.db.Exec(`INSERT INTO nodes(name,slug,local,endpoint,token,description,
		wg_enabled,wg_address,wg_public_key,wg_private_key,wg_endpoint,wg_port,docker_subnet,
		status,version,docker_version,last_error,last_seen,created_at,updated_at,
		ssh_host,ssh_port,ssh_user,ssh_auth,ssh_password,ssh_key,manage_ssh)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,NULL,?,?,?,?,?,?,?,?,?)`,
		n.Name, n.Slug, boolInt(n.Local), n.Endpoint, n.Token, n.Description,
		boolInt(n.WGEnabled), n.WGAddress, n.WGPublicKey, n.WGPrivateKey, n.WGEndpoint, n.WGPort,
		n.DockerSubnet, n.Status, n.Version, n.DockerVersion, n.LastError,
		tsFmt(now), tsFmt(now),
		n.SSHHost, n.SSHPort, n.SSHUser, n.SSHAuth, n.SSHPassword, n.SSHKey, boolInt(n.ManageSSH))
	if err != nil {
		return err
	}
	n.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateNode(n *Node) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n.UpdatedAt = time.Now()
	var lastSeen any
	if n.LastSeen != nil {
		lastSeen = tsFmt(*n.LastSeen)
	}
	if n.SSHPort == 0 {
		n.SSHPort = 22
	}
	_, err := s.db.Exec(`UPDATE nodes SET name=?,slug=?,local=?,endpoint=?,token=?,description=?,
		wg_enabled=?,wg_address=?,wg_public_key=?,wg_private_key=?,wg_endpoint=?,wg_port=?,
		docker_subnet=?,status=?,version=?,docker_version=?,last_error=?,last_seen=?,updated_at=?,
		cf_tunnel_id=?,cf_tunnel_name=?,cf_credentials=?,cf_token=?,
		ssh_host=?,ssh_port=?,ssh_user=?,ssh_auth=?,ssh_password=?,ssh_key=?,manage_ssh=?
		WHERE id=?`,
		n.Name, n.Slug, boolInt(n.Local), n.Endpoint, n.Token, n.Description,
		boolInt(n.WGEnabled), n.WGAddress, n.WGPublicKey, n.WGPrivateKey, n.WGEndpoint, n.WGPort,
		n.DockerSubnet, n.Status, n.Version, n.DockerVersion, n.LastError, lastSeen,
		tsFmt(n.UpdatedAt), n.CFTunnelID, n.CFTunnelName, n.CFCredentials, n.CFToken,
		n.SSHHost, n.SSHPort, n.SSHUser, n.SSHAuth, n.SSHPassword, n.SSHKey,
		boolInt(n.ManageSSH), n.ID)
	return err
}

// SetNodeError записывает ошибку фоновой операции над узлом: она видна в карточке
// узла и не требует отдельного опроса.
func (s *Store) SetNodeError(id int64, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE nodes SET last_error = ? WHERE id = ?`, msg, id)
	return err
}

// ManagedSSHNodes возвращает узлы, у которых включено управление SSH-доступом.
func (s *Store) ManagedSSHNodes() ([]*Node, error) {
	list, err := s.ListNodes()
	if err != nil {
		return nil, err
	}
	out := make([]*Node, 0, len(list))
	for _, n := range list {
		if n.ManageSSH {
			out = append(out, n)
		}
	}
	return out, nil
}

// SwapMasterNode переводит роль мастера на другой узел прямо в базе.
// Локальным становится target, бывший мастер получает адрес и токен агента,
// а стеки переезжают вместе с ролью: привязка 0 всегда означает «узел мастера».
func (s *Store) SwapMasterNode(targetID int64, oldEndpoint, oldToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var oldID int64
	if err := s.db.QueryRow(`SELECT id FROM nodes WHERE local = 1 LIMIT 1`).Scan(&oldID); err != nil {
		return err
	}
	if oldID == targetID {
		return errors.New("узел уже является мастером")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Стеки: сначала уводим «нулевые» на бывшего мастера, потом целевые — в ноль.
	if _, err := tx.Exec(`UPDATE stacks SET node_id = ? WHERE node_id = 0`, oldID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE stacks SET node_id = 0 WHERE node_id = ?`, targetID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE nodes SET local = 0, endpoint = ?, token = ?, status = 'offline'
		WHERE id = ?`, oldEndpoint, oldToken, oldID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE nodes SET local = 1, endpoint = '', token = '', status = 'online'
		WHERE id = ?`, targetID); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkNodeSeen обновляет состояние узла по результату опроса.
func (s *Store) MarkNodeSeen(id int64, status, version, dockerVersion, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	_, err := s.db.Exec(`UPDATE nodes SET status=?,version=?,docker_version=?,last_error=?,last_seen=?
		WHERE id=?`, status, version, dockerVersion, errMsg, tsFmt(now), id)
	return err
}

func (s *Store) DeleteNode(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM nodes WHERE id = ? AND local = 0`, id)
	return err
}

func (s *Store) NodeSlugTaken(slug string, excludeID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE slug = ? AND id <> ?`, slug, excludeID).Scan(&n)
	return n > 0, err
}

// UsedWGAddresses возвращает занятые адреса приватной сети.
func (s *Store) UsedWGAddresses() ([]string, error) {
	rows, err := s.db.Query(`SELECT wg_address FROM nodes WHERE wg_address <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UsedDockerSubnets возвращает занятые docker-подсети узлов.
func (s *Store) UsedDockerSubnets() ([]string, error) {
	rows, err := s.db.Query(`SELECT docker_subnet FROM nodes WHERE docker_subnet <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetStackNode переносит стек на другой узел (в учётной записи; контейнеры не мигрируют).
func (s *Store) SetStackNode(stackID, nodeID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE stacks SET node_id = ? WHERE id = ?`, nodeID, stackID)
	return err
}

// StackNodeID возвращает узел, на котором работает стек (0 — локальный).
func (s *Store) StackNodeID(stackID int64) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT node_id FROM stacks WHERE id = ?`, stackID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// StackCountByNode считает стеки на каждом узле.
func (s *Store) StackCountByNode() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT node_id, COUNT(*) FROM stacks GROUP BY node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

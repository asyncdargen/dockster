package store

import (
	"database/sql"
	"errors"
	"time"
)

// APIToken — токен для внешнего доступа к API. Само значение нигде не хранится,
// только sha256 (hex) и первые символы для опознания в интерфейсе.
type APIToken struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Hash      string     `json:"-"`
	Scopes    []string   `json:"scopes"`
	CreatedAt time.Time  `json:"created_at"`
	LastUsed  *time.Time `json:"last_used_at"`
	ExpiresAt *time.Time `json:"expires_at"`
}

const tokensSchema = `
CREATE TABLE IF NOT EXISTS api_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	prefix TEXT NOT NULL DEFAULT '',
	hash TEXT NOT NULL UNIQUE,
	scopes TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	last_used_at TEXT,
	expires_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_api_tokens_hash ON api_tokens(hash);
`

// MigrateTokens создаёт таблицу токенов. Вызывается отдельно после Open.
func (s *Store) MigrateTokens() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(tokensSchema)
	return err
}

const tokenCols = `id,name,prefix,hash,scopes,created_at,last_used_at,expires_at`

func scanToken(sc interface{ Scan(...any) error }) (*APIToken, error) {
	var t APIToken
	var scopes, created string
	var lastUsed, expires sql.NullString
	if err := sc.Scan(&t.ID, &t.Name, &t.Prefix, &t.Hash, &scopes, &created, &lastUsed, &expires); err != nil {
		return nil, err
	}
	t.Scopes = decodeStrings(scopes)
	t.CreatedAt = tsParse(created)
	if lastUsed.Valid && lastUsed.String != "" {
		v := tsParse(lastUsed.String)
		t.LastUsed = &v
	}
	if expires.Valid && expires.String != "" {
		v := tsParse(expires.String)
		t.ExpiresAt = &v
	}
	return &t, nil
}

func (s *Store) ListTokens() ([]*APIToken, error) {
	rows, err := s.db.Query(`SELECT ` + tokenCols + ` FROM api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*APIToken
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CreateToken(t *APIToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	t.CreatedAt = now
	var expires any
	if t.ExpiresAt != nil {
		expires = tsFmt(*t.ExpiresAt)
	}
	res, err := s.db.Exec(`INSERT INTO api_tokens(name,prefix,hash,scopes,created_at,expires_at)
		VALUES(?,?,?,?,?,?)`,
		t.Name, t.Prefix, t.Hash, encodeJSON(t.Scopes), tsFmt(now), expires)
	if err != nil {
		return err
	}
	t.ID, _ = res.LastInsertId()
	return nil
}

// TokenByHash ищет токен по sha256. Просроченный считается отсутствующим.
func (s *Store) TokenByHash(hash string) (*APIToken, error) {
	row := s.db.QueryRow(`SELECT `+tokenCols+` FROM api_tokens WHERE hash = ?`, hash)
	t, err := scanToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if t.ExpiresAt != nil && t.ExpiresAt.Before(time.Now()) {
		return nil, ErrNotFound
	}
	return t, nil
}

func (s *Store) TouchToken(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, tsFmt(time.Now()), id)
	return err
}

func (s *Store) DeleteToken(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM api_tokens WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

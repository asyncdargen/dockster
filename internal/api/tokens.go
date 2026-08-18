package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/store"
)

const (
	// tokenValuePrefix — узнаваемое начало токена, чтобы его можно было опознать в логах и секрет-сканерах.
	tokenValuePrefix = "dk_"
	scopeRead        = "read"
	scopeWrite       = "write"
)

// newAPITokenValue генерирует значение вида dk_<40 hex>.
func newAPITokenValue() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return tokenValuePrefix + hex.EncodeToString(b), nil
}

func hashAPIToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// normalizeScopes оставляет только известные области доступа; read подразумевается всегда.
func normalizeScopes(in []string) []string {
	out := []string{scopeRead}
	for _, s := range in {
		if strings.EqualFold(strings.TrimSpace(s), scopeWrite) {
			out = append(out, scopeWrite)
			break
		}
	}
	return out
}

func tokenHasScope(t *store.APIToken, scope string) bool {
	for _, s := range t.Scopes {
		if strings.EqualFold(s, scope) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- хендлеры

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	list, err := s.db.ListTokens()
	if err != nil {
		s.fail(w, err)
		return
	}
	if list == nil {
		list = []*store.APIToken{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string   `json:"name"`
		Scopes      []string `json:"scopes"`
		ExpiresDays int      `json:"expires_days"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		s.fail(w, core.ErrBadRequest("укажите название токена"))
		return
	}
	value, err := newAPITokenValue()
	if err != nil {
		s.fail(w, err)
		return
	}
	t := &store.APIToken{
		Name:   name,
		Prefix: value[:8],
		Hash:   hashAPIToken(value),
		Scopes: normalizeScopes(body.Scopes),
	}
	if body.ExpiresDays > 0 {
		exp := time.Now().AddDate(0, 0, body.ExpiresDays)
		t.ExpiresAt = &exp
	}
	if err := s.db.CreateToken(t); err != nil {
		s.fail(w, err)
		return
	}
	// Полное значение отдаём один раз: дальше в базе только хеш.
	writeJSON(w, http.StatusCreated, map[string]any{"token": value, "item": t})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.db.DeleteToken(id); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// ---------------------------------------------------------------- аутентификация по токену

// bearerToken достаёт и проверяет токен из заголовка Authorization.
func (s *Server) bearerToken(r *http.Request) (*store.APIToken, bool) {
	value, present := bearerValue(r)
	if !present || value == "" {
		return nil, false
	}
	// Ищем по хешу: индекс в БД заодно даёт сравнение без утечки времени на префиксе.
	t, err := s.db.TokenByHash(hashAPIToken(value))
	if err != nil {
		return nil, false
	}
	return t, true
}

// bearerValue возвращает значение схемы Bearer и признак того, что заголовок вообще был.
func bearerValue(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", false
	}
	const scheme = "bearer "
	if len(h) < len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return "", false
	}
	return strings.TrimSpace(h[len(scheme):]), true
}

// apiAuth пропускает запрос по Bearer-токену либо, если его нет, по обычной cookie-сессии.
func (s *Server) apiAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, present := bearerValue(r); !present {
			s.protect(h)(w, r)
			return
		}
		t, valid := s.bearerToken(r)
		if !valid {
			writeError(w, http.StatusUnauthorized, "недействительный или истёкший API-токен")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !tokenHasScope(t, scopeWrite) {
			writeError(w, http.StatusForbidden,
				"токену доступно только чтение: для изменяющих запросов нужна область доступа write")
			return
		}
		if err := s.db.TouchToken(t.ID); err != nil {
			s.log.Printf("отметка использования токена %d: %v", t.ID, err)
		}
		h(w, r)
	}
}

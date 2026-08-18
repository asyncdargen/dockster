package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/store"
)

const sessionCookie = "dockster_session"

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Server) currentUser(r *http.Request) (*store.User, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, errors.New("нет сессии")
	}
	return s.db.SessionUser(c.Value)
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	token, err := newToken()
	if err != nil {
		return err
	}
	ttl := time.Duration(s.cfg.SessionTTLHours) * time.Hour
	if err := s.db.CreateSession(token, userID, time.Now().Add(ttl)); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isTLS(r),
		Expires:  time.Now().Add(ttl),
	})
	return nil
}

// isTLS определяет, пришёл ли запрос по HTTPS (в т.ч. через доверенный прокси).
func isTLS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	count, err := s.db.UserCount()
	if err != nil {
		s.fail(w, err)
		return
	}
	resp := map[string]any{
		"setup_required": count == 0,
		"authenticated":  false,
		"username":       "",
		"version":        s.version(),
	}
	if u, err := s.currentUser(r); err == nil {
		resp["authenticated"] = true
		resp["username"] = u.Username
	}
	writeJSON(w, http.StatusOK, resp)
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func validateCredentials(c credentials) error {
	if utf8.RuneCountInString(strings.TrimSpace(c.Username)) < 3 {
		return core.ErrBadRequest("имя пользователя — минимум 3 символа")
	}
	if utf8.RuneCountInString(c.Password) < 8 {
		return core.ErrBadRequest("пароль — минимум 8 символов")
	}
	return nil
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	count, err := s.db.UserCount()
	if err != nil {
		s.fail(w, err)
		return
	}
	if count > 0 {
		writeError(w, http.StatusConflict, "первичная настройка уже выполнена")
		return
	}
	var c credentials
	if err := decodeBody(r, &c); err != nil {
		s.fail(w, err)
		return
	}
	if err := validateCredentials(c); err != nil {
		s.fail(w, err)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), bcrypt.DefaultCost)
	if err != nil {
		s.fail(w, err)
		return
	}
	u, err := s.db.CreateUser(strings.TrimSpace(c.Username), string(hash))
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.setSession(w, r, u.ID); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": u.Username})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if err := decodeBody(r, &c); err != nil {
		s.fail(w, err)
		return
	}
	u, err := s.db.UserByName(strings.TrimSpace(c.Username))
	if err != nil {
		// Считаем хеш вхолостую, чтобы по времени ответа нельзя было перебирать логины.
		_ = bcrypt.CompareHashAndPassword([]byte("$2a$10$invalidinvalidinvalidinvalidinvalidinvalidinvalidinvalidinv"), []byte(c.Password))
		writeError(w, http.StatusUnauthorized, "неверный логин или пароль")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(c.Password)); err != nil {
		writeError(w, http.StatusUnauthorized, "неверный логин или пароль")
		return
	}
	if err := s.setSession(w, r, u.ID); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": u.Username})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.db.DeleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, MaxAge: -1,
	})
	ok(w)
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u, err := s.currentUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "требуется вход")
		return
	}
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(body.OldPassword)); err != nil {
		writeError(w, http.StatusBadRequest, "текущий пароль указан неверно")
		return
	}
	if utf8.RuneCountInString(body.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "новый пароль — минимум 8 символов")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.db.UpdatePassword(u.ID, string(hash)); err != nil {
		s.fail(w, err)
		return
	}
	// Все прочие сессии больше не действительны.
	_ = s.db.PurgeSessions(u.ID)
	if err := s.setSession(w, r, u.ID); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

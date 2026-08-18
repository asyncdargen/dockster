package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/sshx"
	"github.com/dargen/dockster/internal/store"
)

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Cluster().Nodes(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var in core.NodeInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	n, err := s.engine.Cluster().CreateNode(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, n)
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var in core.NodeInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	n, err := s.engine.Cluster().UpdateNode(r.Context(), id, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.Cluster().DeleteNode(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleProbeNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	n, err := s.db.GetNode(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.engine.Cluster().Probe(r.Context(), n)
	fresh, err := s.db.GetNode(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fresh)
}

// handleNodeBootstrap отдаёт скрипт полной установки узла и токен, который в него вшит.
func (s *Server) handleNodeBootstrap(w http.ResponseWriter, r *http.Request) {
	opts := core.BootstrapOptions{
		Token: r.URL.Query().Get("token"),
		Image: r.URL.Query().Get("image"),
		Port:  queryInt(r, "port", 0),
	}
	writeJSON(w, http.StatusOK, s.engine.NodeBootstrap(opts))
}

// handleProvisionNode ставит узел на машину по SSH и добавляет его в кластер.
func (s *Server) handleProvisionNode(w http.ResponseWriter, r *http.Request) {
	var in core.ProvisionInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	res, err := s.engine.ProvisionNode(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

// handleUpdateNode... — обновление самого Dockster на узле.
func (s *Server) handleUpdateNodeVersion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var body struct {
		Image string `json:"image"`
	}
	if r.ContentLength > 0 {
		_ = decodeBody(r, &body)
	}
	res, err := s.engine.Cluster().UpdateNodeVersion(r.Context(), id, body.Image)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleVersion отдаёт свою версию и последнюю доступную; refresh=1 обходит кэш.
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.VersionInfo(r.Context(), queryBool(r, "refresh")))
}

// ---------------------------------------------------------------- ключи доступа

func (s *Server) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, withFingerprints(s.db.SSHKeys()))
}

func (s *Server) handleCreateSSHKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	key, err := normalizePubKey(body.Key)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = keyComment(key)
	}
	created, err := s.db.AddSSHKey(store.SSHPubKey{Name: name, Key: key})
	if err != nil {
		s.fail(w, err)
		return
	}
	created.Fingerprint = sshx.Fingerprint(created.Key)
	s.engine.SyncManagedSSHAsync()
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateSSHKey(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	upd := store.SSHPubKey{ID: id, Name: strings.TrimSpace(body.Name)}
	// Пустой ключ означает «менять только название».
	if strings.TrimSpace(body.Key) != "" {
		if upd.Key, err = normalizePubKey(body.Key); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.db.UpdateSSHKey(upd); err != nil {
		s.fail(w, err)
		return
	}
	s.engine.SyncManagedSSHAsync()
	ok(w)
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.db.DeleteSSHKey(id); err != nil {
		s.fail(w, err)
		return
	}
	s.engine.SyncManagedSSHAsync()
	ok(w)
}

// handleApplyNodeSSH приводит SSH на машине узла в заданное состояние прямо сейчас.
func (s *Server) handleApplyNodeSSH(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	res, err := s.engine.ApplyNodeSSH(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// normalizePubKey проверяет, что строка — действительно публичный ключ, и убирает
// лишние пробелы: в authorized_keys каждая строка должна быть ровно одним ключом.
func normalizePubKey(raw string) (string, error) {
	key := strings.TrimSpace(strings.ReplaceAll(raw, "\n", " "))
	if key == "" {
		return "", core.ErrBadRequest("вставьте публичный ключ")
	}
	if sshx.Fingerprint(key) == "" {
		return "", core.ErrBadRequest("это не похоже на публичный ключ SSH (ожидается строка вида ssh-ed25519 AAAA…)")
	}
	return key, nil
}

// keyComment достаёт из ключа комментарий — обычно это user@host, готовое название.
func keyComment(key string) string {
	parts := strings.Fields(key)
	if len(parts) >= 3 {
		return strings.Join(parts[2:], " ")
	}
	return "ключ"
}

func withFingerprints(list []store.SSHPubKey) []store.SSHPubKey {
	for i := range list {
		list[i].Fingerprint = sshx.Fingerprint(list[i].Key)
	}
	return list
}

func (s *Server) handleGetSSHKey(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.SSHKey())
}

func (s *Server) handleGenerateSSHKey(w http.ResponseWriter, r *http.Request) {
	info, err := s.engine.GenerateSSHKey()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// ---------------------------------------------------------------- перенос мастера

func (s *Server) handleStartHandover(w http.ResponseWriter, r *http.Request) {
	var in core.HandoverInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.StartHandover(in); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.engine.HandoverState())
}

func (s *Server) handleHandoverState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.HandoverState())
}

// handleHandoverStream ведёт живой лог переноса. Поток обрывается вместе с панелью:
// на последнем шаге мастер перезапускается агентом — это и есть признак успеха.
func (s *Server) handleHandoverStream(w http.ResponseWriter, r *http.Request) {
	sse, err := newSSE(w)
	if err != nil {
		s.fail(w, err)
		return
	}
	events, unsubscribe := s.engine.Bus().Subscribe(core.HandoverTopic)
	defer unsubscribe()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if err := sse.ping(); err != nil {
				return
			}
		case ev, alive := <-events:
			if !alive {
				return
			}
			if err := sse.send(ev.Type, ev.Data); err != nil {
				return
			}
			if ev.Type == "done" {
				return
			}
		}
	}
}

// handleApplyMesh раздаёт конфигурацию приватной сети всем узлам.
func (s *Server) handleApplyMesh(w http.ResponseWriter, r *http.Request) {
	var sb strings.Builder
	err := s.engine.Cluster().ApplyMesh(r.Context(), func(line string) {
		sb.WriteString(line)
		sb.WriteByte('\n')
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": err.Error(), "log": sb.String(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "log": sb.String()})
}

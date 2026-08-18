package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/store"
)

func (s *Server) handleListBackupDests(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.ListBackupDests()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateBackupDest(w http.ResponseWriter, r *http.Request) {
	var in core.BackupDestInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	d, err := s.engine.CreateBackupDest(in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) handleUpdateBackupDest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var in core.BackupDestInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	d, err := s.engine.UpdateBackupDest(id, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDeleteBackupDest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.DeleteBackupDest(id); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// handleCheckBackupDest проверяет доступность хранилища, ничего в него не записывая
// сверх пробного файла.
func (s *Server) handleCheckBackupDest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.CheckBackupDest(r.Context(), id); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRunBackup(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	runID, err := s.engine.RunBackup(id, store.BackupKindManual)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"run_id": runID})
}

func (s *Server) handleListBackupArtifacts(w http.ResponseWriter, r *http.Request) {
	destID := int64(queryInt(r, "dest_id", 0))
	list, err := s.engine.ListBackupArtifacts(r.Context(), destID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDeleteBackupArtifact(w http.ResponseWriter, r *http.Request) {
	destID := int64(queryInt(r, "dest_id", 0))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if destID <= 0 || name == "" {
		s.fail(w, core.ErrBadRequest("укажите назначение и имя копии"))
		return
	}
	if err := s.engine.DeleteBackupArtifact(r.Context(), destID, name); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	var in core.RestoreInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	runID, err := s.engine.RunRestore(in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"run_id": runID})
}

func (s *Server) handleListBackupRuns(w http.ResponseWriter, r *http.Request) {
	destID := int64(queryInt(r, "dest_id", 0))
	list, err := s.db.ListBackupRuns(destID, queryInt(r, "limit", 50))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetBackupRun(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	run, err := s.db.GetBackupRun(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

// handleBackupRunStream отдаёт лог прогона: завершённый — из истории, идущий — из шины.
func (s *Server) handleBackupRunStream(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	run, err := s.db.GetBackupRun(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	sse, err := newSSE(w)
	if err != nil {
		s.fail(w, err)
		return
	}
	if run.Status != store.BackupRunning {
		for _, line := range strings.Split(strings.TrimRight(run.Log, "\n"), "\n") {
			if err := sse.send("log", map[string]string{"line": line}); err != nil {
				return
			}
		}
		_ = sse.send("done", map[string]any{"status": run.Status, "error": run.Error,
			"duration_ms": run.DurationMS})
		return
	}

	events, unsubscribe := s.engine.Bus().Subscribe(core.BackupTopic(id))
	defer unsubscribe()

	ticker := time.NewTicker(20 * time.Second)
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

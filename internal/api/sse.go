package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// sseWriter — обёртка для отправки событий Server-Sent Events.
type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func newSSE(w http.ResponseWriter) (*sseWriter, error) {
	fl, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("поток не поддерживается")
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // чтобы nginx не буферизовал поток
	w.WriteHeader(http.StatusOK)
	fl.Flush()
	return &sseWriter{w: w, flusher: fl}, nil
}

func (s *sseWriter) send(event string, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if event != "" {
		if _, err := fmt.Fprintf(s.w, "event: %s\n", event); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", payload); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

func (s *sseWriter) ping() error {
	if _, err := io.WriteString(s.w, ": ping\n\n"); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

// ---------------------------------------------------------------- лог деплоя

func (s *Server) handleDeploymentStream(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	dep, err := s.db.GetDeployment(id)
	if err != nil {
		s.fail(w, err)
		return
	}

	sse, err := newSSE(w)
	if err != nil {
		s.fail(w, err)
		return
	}

	// Завершённый деплой отдаём из истории одним куском.
	if dep.Status != store.DeployRunning {
		for _, line := range strings.Split(strings.TrimRight(dep.Log, "\n"), "\n") {
			if err := sse.send("log", map[string]string{"line": line}); err != nil {
				return
			}
		}
		_ = sse.send("done", map[string]any{"status": dep.Status, "error": dep.Error,
			"duration_ms": dep.DurationMS})
		return
	}

	events, unsubscribe := s.engine.Bus().Subscribe(core.DeployTopic(id))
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

// ---------------------------------------------------------------- логи контейнера

func (s *Server) handleContainerLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tail := queryInt(r, "tail", s.db.Settings().LogTail)
	follow := queryInt(r, "follow", 1) != 0 && !queryBool(r, "nofollow")

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	rc, err := s.engine.Docker().Logs(ctx, id, tail, follow, false)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rc.Close()

	sse, err := newSSE(w)
	if err != nil {
		return
	}
	streamLogs(ctx, sse, rc)
}

func (s *Server) handleCFLogs(w http.ResponseWriter, r *http.Request) {
	tail := queryInt(r, "tail", 200)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	rc, err := s.engine.Tunnel().Logs(ctx, tail, true)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rc.Close()

	sse, err := newSSE(w)
	if err != nil {
		return
	}
	streamLogs(ctx, sse, rc)
}

// streamLogs разбирает мультиплексированный поток docker и шлёт строки клиенту.
func streamLogs(ctx context.Context, sse *sseWriter, rc io.ReadCloser) {
	demux := dockerx.NewDemuxReader(rc)
	lines := make(chan map[string]string, 256)

	go func() {
		defer close(lines)
		var pending strings.Builder
		var pendingStream string
		flush := func() {
			if pending.Len() == 0 {
				return
			}
			lines <- map[string]string{"line": pending.String(), "stream": pendingStream}
			pending.Reset()
		}
		for {
			frame, err := demux.Next()
			if err != nil {
				flush()
				return
			}
			pendingStream = frame.Stream
			// Кадр может содержать несколько строк или обрывок одной.
			text := string(frame.Data)
			for {
				idx := strings.IndexByte(text, '\n')
				if idx < 0 {
					pending.WriteString(text)
					break
				}
				pending.WriteString(text[:idx])
				flush()
				text = text[idx+1:]
			}
			if pending.Len() > 64<<10 {
				flush()
			}
		}
	}()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := sse.ping(); err != nil {
				return
			}
		case line, alive := <-lines:
			if !alive {
				_ = sse.send("done", map[string]string{"status": "closed"})
				return
			}
			if err := sse.send("log", line); err != nil {
				return
			}
		}
	}
}

// ---------------------------------------------------------------- статистика контейнера

func (s *Server) handleContainerStats(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	rc, err := s.engine.Docker().Stats(ctx, r.PathValue("id"), true)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rc.Close()

	sse, err := newSSE(w)
	if err != nil {
		return
	}

	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			return
		}
		sample, err := dockerx.ParseStats(sc.Bytes())
		if err != nil {
			continue
		}
		if err := sse.send("data", sample); err != nil {
			return
		}
	}
}

// ---------------------------------------------------------------- метрики хоста

func (s *Server) handleSystemStats(w http.ResponseWriter, r *http.Request) {
	sse, err := newSSE(w)
	if err != nil {
		s.fail(w, err)
		return
	}
	ctx := r.Context()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	emit := func() bool {
		info, err := s.engine.Docker().Info(ctx)
		if err != nil {
			return sse.send("error", map[string]string{"error": err.Error()}) == nil
		}
		host, herr := s.engine.Cluster().Local().HostStats(ctx)
		if herr != nil {
			host = &nodes.HostStats{}
		}
		return sse.send("data", map[string]any{
			"cpu_percent":        host.CPUPercent,
			"mem_used":           host.MemUsed,
			"mem_total":          host.MemTotal,
			"containers_running": info.Running,
			"containers_total":   info.Containers,
			"images":             info.Images,
		}) == nil
	}
	if !emit() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !emit() {
				return
			}
		}
	}
}

// ---------------------------------------------------------------- события docker

func (s *Server) handleSystemEvents(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	rc, err := s.engine.Docker().Events(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rc.Close()

	sse, err := newSSE(w)
	if err != nil {
		return
	}

	dec := json.NewDecoder(rc)
	for {
		var ev struct {
			Type   string `json:"Type"`
			Action string `json:"Action"`
			Actor  struct {
				ID         string            `json:"ID"`
				Attributes map[string]string `json:"Attributes"`
			} `json:"Actor"`
		}
		if err := dec.Decode(&ev); err != nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		payload := map[string]any{
			"type":    ev.Type,
			"action":  ev.Action,
			"id":      ev.Actor.ID,
			"name":    ev.Actor.Attributes["name"],
			"project": ev.Actor.Attributes[dockerx.LabelProject],
			"service": ev.Actor.Attributes[dockerx.LabelService],
		}
		if err := sse.send("data", payload); err != nil {
			return
		}
	}
}

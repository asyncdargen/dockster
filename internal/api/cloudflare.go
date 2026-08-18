package api

import (
	"net/http"
	"strings"

	"github.com/dargen/dockster/internal/core"
)

func (s *Server) handleCFStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.Tunnel().Status(r.Context()))
}

func (s *Server) handleCFConfig(w http.ResponseWriter, r *http.Request) {
	var in core.ConfigInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.Tunnel().SaveConfig(r.Context(), in); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.Tunnel().Status(r.Context()))
}

func (s *Server) handleCFVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		APIToken string `json:"api_token"`
	}
	if r.ContentLength > 0 {
		if err := decodeBody(r, &body); err != nil {
			s.fail(w, err)
			return
		}
	}
	accounts, err := s.engine.Tunnel().Verify(r.Context(), strings.TrimSpace(body.APIToken))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": accounts})
}

func (s *Server) handleCFZones(w http.ResponseWriter, r *http.Request) {
	zones, err := s.engine.Tunnel().Zones(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, zones)
}

func (s *Server) handleCFTunnels(w http.ResponseWriter, r *http.Request) {
	tunnels, err := s.engine.Tunnel().ListTunnels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tunnels)
}

// handleCFCreateTunnel заводит туннель и закрепляет его за узлом.
func (s *Server) handleCFCreateTunnel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string `json:"name"`
		NodeID int64  `json:"node_id"`
	}
	if r.ContentLength > 0 {
		if err := decodeBody(r, &body); err != nil {
			s.fail(w, err)
			return
		}
	}
	if _, err := s.engine.Tunnel().CreateNodeTunnel(r.Context(), body.NodeID, body.Name); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.engine.Tunnel().Status(r.Context()))
}

// handleCFSelectTunnel закрепляет существующий туннель за узлом.
func (s *Server) handleCFSelectTunnel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeID int64 `json:"node_id"`
	}
	if r.ContentLength > 0 {
		if err := decodeBody(r, &body); err != nil {
			s.fail(w, err)
			return
		}
	}
	if _, err := s.engine.Tunnel().SelectNodeTunnel(r.Context(), body.NodeID, r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.Tunnel().Status(r.Context()))
}

// handleCFDetachTunnel снимает туннель с узла, не удаляя его в Cloudflare.
func (s *Server) handleCFDetachTunnel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.Tunnel().DetachNodeTunnel(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.Tunnel().Status(r.Context()))
}

func (s *Server) handleCFDeleteTunnel(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.Tunnel().DeleteTunnel(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleCFRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := s.engine.Tunnel().ListRoutes(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, routes)
}

func (s *Server) handleCFCreateRoute(w http.ResponseWriter, r *http.Request) {
	var in core.RouteInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	route, err := s.engine.Tunnel().CreateRoute(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, route)
}

func (s *Server) handleCFUpdateRoute(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var in core.RouteInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	route, err := s.engine.Tunnel().UpdateRoute(r.Context(), id, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, route)
}

func (s *Server) handleCFDeleteRoute(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.Tunnel().DeleteRoute(r.Context(), id, queryBool(r, "delete_dns")); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleCFApply(w http.ResponseWriter, r *http.Request) {
	var sb strings.Builder
	err := s.engine.Tunnel().Apply(r.Context(), func(line string) {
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

func (s *Server) handleCFRestart(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.Tunnel().Restart(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleCFPreview(w http.ResponseWriter, r *http.Request) {
	nodeID := int64(queryInt(r, "node_id", 0))
	body, err := s.engine.Tunnel().ConfigPreview(r.Context(), nodeID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"config": body})
}

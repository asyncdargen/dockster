package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/dargen/dockster/internal/core"
)

// Сети живут на узлах, поэтому у всех обработчиков есть параметр node_id
// (0 — узел мастера). Без него ответ прежний — сети мастера.

// nodeKeyParam читает узел из query; отсутствие параметра означает узел мастера.
func nodeKeyParam(r *http.Request, name string) int64 {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return 0
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

func (s *Server) handleListNetworks(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Networks().ListOnNode(r.Context(), nodeKeyParam(r, "node_id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// handleClusterNetworks отдаёт сети всех узлов сразу: кто где есть, какие подсети
// выделены и где они пересекаются.
func (s *Server) handleClusterNetworks(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Networks().Overview(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateNetwork(w http.ResponseWriter, r *http.Request) {
	var in core.NetworkInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.Networks().Create(r.Context(), in); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"name": strings.TrimSpace(in.Name)})
}

func (s *Server) handleDeleteNetwork(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == s.db.Settings().SharedNetwork {
		writeError(w, http.StatusBadRequest, "нельзя удалить общую сеть; смените её в настройках")
		return
	}
	var keys []int64
	if v := strings.TrimSpace(r.URL.Query().Get("node_id")); v != "" {
		keys = append(keys, nodeKeyParam(r, "node_id"))
	}
	if err := s.engine.Networks().Remove(r.Context(), name, keys); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// handleSetClusterNetwork включает или выключает кластерный режим руками.
func (s *Server) handleSetClusterNetwork(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cluster bool    `json:"cluster"`
		Nodes   []int64 `json:"nodes"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.Networks().SetCluster(r.Context(), r.PathValue("name"), body.Cluster, body.Nodes); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// handleApplyNetworks раскладывает кластерные сети по узлам и обновляет таблицу имён.
func (s *Server) handleApplyNetworks(w http.ResponseWriter, r *http.Request) {
	res, err := s.engine.Networks().Apply(r.Context(), nil)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleNetworkDNS показывает таблицу имён кластера и состояние резолверов.
func (s *Server) handleNetworkDNS(w http.ResponseWriter, r *http.Request) {
	records, err := s.engine.Networks().DNSTable(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"records": records,
		"nodes":   s.engine.Networks().DNSStatus(r.Context()),
	})
}

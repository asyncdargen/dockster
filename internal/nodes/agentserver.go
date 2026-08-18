package nodes

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/dargen/dockster/internal/dockerx"
)

// AgentServer — HTTP-интерфейс узла-исполнителя. Мастер ходит сюда с bearer-токеном;
// сам агент наружу не инициирует ничего, кроме загрузки образов.
type AgentServer struct {
	local *Local
	token string
	log   *log.Logger
}

func NewAgentServer(local *Local, token string, logger *log.Logger) *AgentServer {
	return &AgentServer{local: local, token: token, log: logger}
}

const agentPrefix = "/agent/v1"

func (a *AgentServer) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET "+agentPrefix+"/info", a.guard(a.handleInfo))
	mux.HandleFunc("GET "+agentPrefix+"/stats", a.guard(a.handleStats))
	mux.HandleFunc("POST "+agentPrefix+"/deploy", a.guard(a.handleDeploy))
	mux.HandleFunc("POST "+agentPrefix+"/project/remove", a.guard(a.handleRemoveProject))

	mux.HandleFunc("GET "+agentPrefix+"/containers", a.guard(a.handleContainers))
	mux.HandleFunc("GET "+agentPrefix+"/containers/{id}", a.guard(a.handleInspect))
	mux.HandleFunc("POST "+agentPrefix+"/containers/{id}/{action}", a.guard(a.handleContainerAction))
	mux.HandleFunc("DELETE "+agentPrefix+"/containers/{id}", a.guard(a.handleRemoveContainer))
	mux.HandleFunc("GET "+agentPrefix+"/containers/{id}/logs", a.guard(a.handleLogs))
	mux.HandleFunc("GET "+agentPrefix+"/containers/{id}/stats", a.guard(a.handleContainerStats))

	mux.HandleFunc("GET "+agentPrefix+"/networks", a.guard(a.handleNetworks))
	mux.HandleFunc("POST "+agentPrefix+"/networks", a.guard(a.handleCreateNetwork))
	mux.HandleFunc("POST "+agentPrefix+"/networks/ensure", a.guard(a.handleEnsureNetworks))
	mux.HandleFunc("POST "+agentPrefix+"/networks/cluster", a.guard(a.handleClusterNetworks))
	mux.HandleFunc("DELETE "+agentPrefix+"/networks/{name}", a.guard(a.handleRemoveNetwork))

	mux.HandleFunc("POST "+agentPrefix+"/dns", a.guard(a.handleApplyDNS))
	mux.HandleFunc("GET "+agentPrefix+"/dns", a.guard(a.handleDNSState))
	mux.HandleFunc("GET "+agentPrefix+"/dns/endpoints", a.guard(a.handleDNSEndpoints))

	mux.HandleFunc("POST "+agentPrefix+"/firewall", a.guard(a.handleApplyFirewall))
	mux.HandleFunc("GET "+agentPrefix+"/firewall", a.guard(a.handleFirewallStatus))
	mux.HandleFunc("POST "+agentPrefix+"/firewall/install-ufw", a.guard(a.handleInstallUFW))

	mux.HandleFunc("GET "+agentPrefix+"/volumes/export", a.guard(a.handleExportVolume))
	mux.HandleFunc("POST "+agentPrefix+"/volumes/import", a.guard(a.handleImportVolume))

	mux.HandleFunc("POST "+agentPrefix+"/registries/login", a.guard(a.handleRegistryLogin))

	mux.HandleFunc("GET "+agentPrefix+"/usage", a.guard(a.handleUsage))

	mux.HandleFunc("GET "+agentPrefix+"/volumes", a.guard(a.handleVolumes))
	mux.HandleFunc("POST "+agentPrefix+"/volumes", a.guard(a.handleCreateVolume))
	mux.HandleFunc("DELETE "+agentPrefix+"/volumes/{name}", a.guard(a.handleRemoveVolume))

	mux.HandleFunc("GET "+agentPrefix+"/images", a.guard(a.handleImages))
	mux.HandleFunc("GET "+agentPrefix+"/images/inspect", a.guard(a.handleInspectImage))
	mux.HandleFunc("POST "+agentPrefix+"/images/prune", a.guard(a.handlePruneImages))

	mux.HandleFunc("POST "+agentPrefix+"/tunnel", a.guard(a.handleApplyTunnel))
	mux.HandleFunc("GET "+agentPrefix+"/tunnel", a.guard(a.handleTunnelState))
	mux.HandleFunc("GET "+agentPrefix+"/tunnel/logs", a.guard(a.handleTunnelLogs))

	mux.HandleFunc("POST "+agentPrefix+"/wireguard", a.guard(a.handleApplyWG))
	mux.HandleFunc("GET "+agentPrefix+"/wireguard", a.guard(a.handleWGState))

	mux.HandleFunc("POST "+agentPrefix+"/master/state", a.guard(a.handleImportState))
	mux.HandleFunc("POST "+agentPrefix+"/self/role", a.guard(a.handleApplyRole))
	mux.HandleFunc("GET "+agentPrefix+"/self/role", a.guard(a.handleRoleState))
	mux.HandleFunc("POST "+agentPrefix+"/self/update", a.guard(a.handleSelfUpdate))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "узел работает в режиме агента; веб-интерфейс доступен на мастере")
	})
	return mux
}

// guard проверяет общий секрет узла.
func (a *AgentServer) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.token == "" {
			writeErr(w, http.StatusServiceUnavailable, "на узле не задан DOCKSTER_AGENT_TOKEN")
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(a.token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "неверный токен узла")
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (a *AgentServer) fail(w http.ResponseWriter, err error) {
	a.log.Printf("агент: %v", err)
	writeErr(w, http.StatusInternalServerError, err.Error())
}

// ---------------------------------------------------------------- обработчики

func (a *AgentServer) handleInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.local.Info(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *AgentServer) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := a.local.HostStats(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleDeploy отдаёт лог операции построчно, чтобы мастер показывал его вживую.
func (a *AgentServer) handleDeploy(w http.ResponseWriter, r *http.Request) {
	var req DeployRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "некорректный запрос: "+err.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "поток не поддерживается")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	enc := json.NewEncoder(w)
	emit := func(kind, text string) {
		_ = enc.Encode(map[string]string{"type": kind, "text": text})
		flusher.Flush()
	}

	err := a.local.Deploy(r.Context(), req, func(line string) { emit("log", line) })
	if err != nil {
		emit("error", err.Error())
		return
	}
	emit("done", "")
}

func (a *AgentServer) handleRemoveProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SpaceSlug string `json:"space_slug"`
		StackSlug string `json:"stack_slug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.RemoveProject(r.Context(), body.SpaceSlug, body.StackSlug); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleContainers(w http.ResponseWriter, r *http.Request) {
	list, err := a.local.Containers(r.Context(), r.URL.Query().Get("project"), r.URL.Query().Get("all") != "")
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *AgentServer) handleInspect(w http.ResponseWriter, r *http.Request) {
	res, err := a.local.Inspect(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *AgentServer) handleContainerAction(w http.ResponseWriter, r *http.Request) {
	if err := a.local.ContainerAction(r.Context(), r.PathValue("id"), r.PathValue("action")); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleRemoveContainer(w http.ResponseWriter, r *http.Request) {
	volumes := r.URL.Query().Get("volumes") != ""
	if err := a.local.RemoveContainer(r.Context(), r.PathValue("id"), volumes); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleLogs проксирует сырой поток docker: мастер сам разберёт мультиплексирование.
func (a *AgentServer) handleLogs(w http.ResponseWriter, r *http.Request) {
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	follow := r.URL.Query().Get("follow") != ""
	rc, err := a.local.Logs(r.Context(), r.PathValue("id"), tail, follow)
	if err != nil {
		a.fail(w, err)
		return
	}
	defer rc.Close()
	pipe(w, rc)
}

func (a *AgentServer) handleContainerStats(w http.ResponseWriter, r *http.Request) {
	rc, err := a.local.Stats(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	defer rc.Close()
	pipe(w, rc)
}

func pipe(w http.ResponseWriter, rc io.Reader) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := rc.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func (a *AgentServer) handleNetworks(w http.ResponseWriter, r *http.Request) {
	list, err := a.local.Networks(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *AgentServer) handleCreateNetwork(w http.ResponseWriter, r *http.Request) {
	var spec struct {
		Name       string `json:"name"`
		Driver     string `json:"driver"`
		Subnet     string `json:"subnet"`
		Gateway    string `json:"gateway"`
		Internal   bool   `json:"internal"`
		Attachable bool   `json:"attachable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	err := a.local.CreateNetwork(r.Context(), networkSpec(spec.Name, spec.Driver, spec.Subnet, spec.Gateway, spec.Internal, spec.Attachable))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (a *AgentServer) handleEnsureNetworks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.EnsureNetworks(r.Context(), body.Names); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleClusterNetworks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Networks []ClusterNetSpec `json:"networks"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	state, err := a.local.EnsureClusterNetworks(r.Context(), body.Networks)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (a *AgentServer) handleApplyDNS(w http.ResponseWriter, r *http.Request) {
	var spec DNSSpec
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.ApplyDNS(r.Context(), spec); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleDNSState(w http.ResponseWriter, r *http.Request) {
	st, err := a.local.DNSState(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *AgentServer) handleDNSEndpoints(w http.ResponseWriter, r *http.Request) {
	list, err := a.local.DNSEndpoints(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *AgentServer) handleRemoveNetwork(w http.ResponseWriter, r *http.Request) {
	if err := a.local.RemoveNetwork(r.Context(), r.PathValue("name")); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleApplyFirewall(w http.ResponseWriter, r *http.Request) {
	var spec FirewallSpec
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.ApplyFirewall(r.Context(), spec); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleInstallUFW(w http.ResponseWriter, r *http.Request) {
	out, err := a.local.InstallUFW(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"log": out})
}

func (a *AgentServer) handleFirewallStatus(w http.ResponseWriter, r *http.Request) {
	st, err := a.local.FirewallStatus(r.Context(), r.URL.Query().Get("backend"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *AgentServer) handleExportVolume(w http.ResponseWriter, r *http.Request) {
	rc, err := a.local.ExportVolume(r.Context(), r.URL.Query().Get("name"))
	if err != nil {
		a.fail(w, err)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	if _, err := io.Copy(w, rc); err != nil {
		a.log.Printf("экспорт тома прерван: %v", err)
	}
}

func (a *AgentServer) handleImportVolume(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := a.local.ImportVolume(r.Context(), r.URL.Query().Get("name"), r.Body); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleRegistryLogin(w http.ResponseWriter, r *http.Request) {
	var spec RegistrySpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.RegistryLogin(r.Context(), spec); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleUsage(w http.ResponseWriter, r *http.Request) {
	list, err := a.local.Usage(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *AgentServer) handleVolumes(w http.ResponseWriter, r *http.Request) {
	list, err := a.local.Volumes(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *AgentServer) handleCreateVolume(w http.ResponseWriter, r *http.Request) {
	var spec struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
	}
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.CreateVolume(r.Context(), dockerx.VolumeSpec{Name: spec.Name, Driver: spec.Driver}); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleRemoveVolume(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") != ""
	if err := a.local.RemoveVolume(r.Context(), r.PathValue("name"), force); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleInspectImage(w http.ResponseWriter, r *http.Request) {
	info, err := a.local.InspectImage(r.Context(), r.URL.Query().Get("ref"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *AgentServer) handleImages(w http.ResponseWriter, r *http.Request) {
	list, err := a.local.Images(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *AgentServer) handlePruneImages(w http.ResponseWriter, r *http.Request) {
	freed, err := a.local.PruneImages(r.Context(), r.URL.Query().Get("all") == "")
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"reclaimed": freed})
}

func (a *AgentServer) handleApplyTunnel(w http.ResponseWriter, r *http.Request) {
	var spec TunnelSpec
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.ApplyTunnel(r.Context(), spec); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleTunnelState(w http.ResponseWriter, r *http.Request) {
	st, err := a.local.TunnelState(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *AgentServer) handleTunnelLogs(w http.ResponseWriter, r *http.Request) {
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	rc, err := a.local.TunnelLogs(r.Context(), tail, r.URL.Query().Get("follow") != "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer rc.Close()
	pipe(w, rc)
}

func (a *AgentServer) handleApplyWG(w http.ResponseWriter, r *http.Request) {
	var spec WGSpec
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.ApplyWireGuard(r.Context(), spec); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleImportState принимает состояние мастера. Роль при этом не меняется:
// повышение — отдельная команда, чтобы мастер успел убедиться, что данные доехали.
func (a *AgentServer) handleImportState(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := a.local.ImportState(r.Context(), r.Body); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *AgentServer) handleApplyRole(w http.ResponseWriter, r *http.Request) {
	var spec RoleSpec
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.local.ApplyRole(r.Context(), spec); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.log.Printf("узел переводится в роль %s", spec.Role)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSelfUpdate обновляет сам узел. Ответ уходит до перезапуска контейнера —
// иначе мастер увидел бы оборванное соединение вместо результата.
func (a *AgentServer) handleSelfUpdate(w http.ResponseWriter, r *http.Request) {
	var spec UpdateSpec
	if r.ContentLength > 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&spec); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	res, err := a.local.SelfUpdate(r.Context(), spec)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if res.Started {
		a.log.Printf("узел обновляется на образ %s", res.Image)
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *AgentServer) handleRoleState(w http.ResponseWriter, r *http.Request) {
	st, err := a.local.NodeRole(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *AgentServer) handleWGState(w http.ResponseWriter, r *http.Request) {
	st, err := a.local.WireGuardState(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

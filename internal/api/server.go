package api

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/mcp"
	"github.com/dargen/dockster/internal/store"
)

type Server struct {
	engine *core.Engine
	db     *store.Store
	cfg    config.Config
	log    *log.Logger
	assets fs.FS
}

func NewServer(engine *core.Engine, logger *log.Logger, assets fs.FS) *Server {
	return &Server{
		engine: engine,
		db:     engine.DB(),
		cfg:    engine.Config(),
		log:    logger,
		assets: assets,
	}
}

// Handler собирает маршруты приложения.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// --- аутентификация
	mux.HandleFunc("GET /api/auth/state", s.handleAuthState)
	mux.HandleFunc("POST /api/auth/setup", s.handleSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("POST /api/auth/password", s.protect(s.handleChangePassword))

	// --- пространства
	mux.HandleFunc("GET /api/spaces", s.protect(s.handleListSpaces))
	mux.HandleFunc("POST /api/spaces", s.protect(s.handleCreateSpace))
	mux.HandleFunc("GET /api/spaces/{id}", s.protect(s.handleGetSpace))
	mux.HandleFunc("PUT /api/spaces/{id}", s.protect(s.handleUpdateSpace))
	mux.HandleFunc("DELETE /api/spaces/{id}", s.protect(s.handleDeleteSpace))
	mux.HandleFunc("GET /api/spaces/{id}/stacks", s.protect(s.handleSpaceStacks))

	// --- стеки
	mux.HandleFunc("GET /api/stacks", s.protect(s.handleListStacks))
	mux.HandleFunc("POST /api/stacks", s.protect(s.handleCreateStack))
	mux.HandleFunc("GET /api/stacks/{id}", s.protect(s.handleGetStack))
	mux.HandleFunc("PUT /api/stacks/{id}", s.protect(s.handleUpdateStack))
	mux.HandleFunc("DELETE /api/stacks/{id}", s.protect(s.handleDeleteStack))
	mux.HandleFunc("POST /api/stacks/{id}/validate", s.protect(s.handleValidateStack))
	mux.HandleFunc("GET /api/stacks/{id}/rendered", s.protect(s.handleRenderedStack))
	mux.HandleFunc("GET /api/stacks/{id}/services", s.protect(s.handleStackServices))
	mux.HandleFunc("GET /api/stacks/{id}/containers", s.protect(s.handleStackContainers))
	mux.HandleFunc("GET /api/stacks/{id}/routes", s.protect(s.handleStackRoutes))
	mux.HandleFunc("POST /api/stacks/{id}/actions/{action}", s.protect(s.handleStackAction))
	mux.HandleFunc("POST /api/stacks/{id}/services/{service}/rolling", s.protect(s.handleServiceRolling))

	// --- деплои
	mux.HandleFunc("GET /api/deployments", s.protect(s.handleListDeployments))
	mux.HandleFunc("GET /api/deployments/{id}", s.protect(s.handleGetDeployment))
	mux.HandleFunc("GET /api/deployments/{id}/stream", s.protect(s.handleDeploymentStream))

	// --- контейнеры
	mux.HandleFunc("GET /api/containers/usage", s.protect(s.handleContainersUsage))
	mux.HandleFunc("GET /api/containers", s.protect(s.handleListContainers))
	mux.HandleFunc("GET /api/containers/{id}", s.protect(s.handleGetContainer))
	mux.HandleFunc("POST /api/containers/{id}/{action}", s.protect(s.handleContainerAction))
	mux.HandleFunc("DELETE /api/containers/{id}", s.protect(s.handleRemoveContainer))
	mux.HandleFunc("GET /api/containers/{id}/logs", s.protect(s.handleContainerLogs))
	mux.HandleFunc("GET /api/containers/{id}/stats", s.protect(s.handleContainerStats))

	// --- сети и образы
	mux.HandleFunc("GET /api/networks", s.protect(s.handleListNetworks))
	mux.HandleFunc("POST /api/networks", s.protect(s.handleCreateNetwork))
	mux.HandleFunc("DELETE /api/networks/{name}", s.protect(s.handleDeleteNetwork))
	// --- сети кластера: обзор по узлам, ручное объявление, раскладка и таблица имён
	mux.HandleFunc("GET /api/networks/cluster", s.protect(s.handleClusterNetworks))
	mux.HandleFunc("GET /api/networks/dns", s.protect(s.handleNetworkDNS))
	mux.HandleFunc("POST /api/networks/apply", s.protect(s.handleApplyNetworks))
	mux.HandleFunc("PUT /api/networks/{name}/cluster", s.protect(s.handleSetClusterNetwork))
	mux.HandleFunc("POST /api/stacks/{id}/migrate", s.protect(s.handleStackMigrate))
	mux.HandleFunc("POST /api/stacks/migrate/plan", s.protect(s.handleMigrationPlan))
	mux.HandleFunc("POST /api/stacks/migrate", s.protect(s.handleBulkMigrate))

	mux.HandleFunc("GET /api/firewall", s.protect(s.handleGetFirewall))
	mux.HandleFunc("PUT /api/firewall", s.protect(s.handleUpdateFirewall))
	mux.HandleFunc("POST /api/firewall/apply", s.protect(s.handleApplyFirewall))
	mux.HandleFunc("GET /api/firewall/preview", s.protect(s.handleFirewallPreview))
	mux.HandleFunc("POST /api/firewall/install-ufw", s.protect(s.handleInstallUFW))

	mux.HandleFunc("GET /api/registries", s.protect(s.handleListRegistries))
	mux.HandleFunc("POST /api/registries", s.protect(s.handleCreateRegistry))
	mux.HandleFunc("PUT /api/registries/{id}", s.protect(s.handleUpdateRegistry))
	mux.HandleFunc("DELETE /api/registries/{id}", s.protect(s.handleDeleteRegistry))
	mux.HandleFunc("POST /api/registries/login", s.protect(s.handleLoginRegistries))

	mux.HandleFunc("GET /api/volumes", s.protect(s.handleListVolumes))
	mux.HandleFunc("POST /api/volumes", s.protect(s.handleCreateVolume))
	mux.HandleFunc("DELETE /api/volumes/{name}", s.protect(s.handleDeleteVolume))
	mux.HandleFunc("GET /api/images/inspect", s.protect(s.handleInspectImage))
	mux.HandleFunc("GET /api/images", s.protect(s.handleListImages))
	mux.HandleFunc("POST /api/images/prune", s.protect(s.handlePruneImages))

	// --- узлы кластера
	mux.HandleFunc("GET /api/nodes", s.apiAuth(s.handleListNodes))
	mux.HandleFunc("POST /api/nodes", s.apiAuth(s.handleCreateNode))
	mux.HandleFunc("GET /api/nodes/bootstrap", s.protect(s.handleNodeBootstrap))
	mux.HandleFunc("POST /api/nodes/provision", s.protect(s.handleProvisionNode))
	mux.HandleFunc("GET /api/nodes/ssh-key", s.protect(s.handleGetSSHKey))
	mux.HandleFunc("POST /api/nodes/ssh-key", s.protect(s.handleGenerateSSHKey))
	mux.HandleFunc("PUT /api/nodes/{id}", s.apiAuth(s.handleUpdateNode))
	mux.HandleFunc("DELETE /api/nodes/{id}", s.apiAuth(s.handleDeleteNode))
	mux.HandleFunc("POST /api/nodes/{id}/probe", s.apiAuth(s.handleProbeNode))
	mux.HandleFunc("POST /api/nodes/{id}/update", s.apiAuth(s.handleUpdateNodeVersion))
	mux.HandleFunc("POST /api/nodes/{id}/ssh-access", s.apiAuth(s.handleApplyNodeSSH))
	mux.HandleFunc("POST /api/nodes/mesh/apply", s.apiAuth(s.handleApplyMesh))

	// --- публичные ключи, которые Dockster раскладывает по машинам узлов
	mux.HandleFunc("GET /api/ssh-keys", s.protect(s.handleListSSHKeys))
	mux.HandleFunc("POST /api/ssh-keys", s.protect(s.handleCreateSSHKey))
	mux.HandleFunc("PUT /api/ssh-keys/{id}", s.protect(s.handleUpdateSSHKey))
	mux.HandleFunc("DELETE /api/ssh-keys/{id}", s.protect(s.handleDeleteSSHKey))

	// --- перенос роли мастера
	mux.HandleFunc("GET /api/cluster/handover", s.protect(s.handleHandoverState))
	mux.HandleFunc("POST /api/cluster/handover", s.protect(s.handleStartHandover))
	mux.HandleFunc("GET /api/cluster/handover/stream", s.protect(s.handleHandoverStream))

	// --- резервные копии
	mux.HandleFunc("GET /api/backups/destinations", s.protect(s.handleListBackupDests))
	mux.HandleFunc("POST /api/backups/destinations", s.protect(s.handleCreateBackupDest))
	mux.HandleFunc("PUT /api/backups/destinations/{id}", s.protect(s.handleUpdateBackupDest))
	mux.HandleFunc("DELETE /api/backups/destinations/{id}", s.protect(s.handleDeleteBackupDest))
	mux.HandleFunc("POST /api/backups/destinations/{id}/check", s.protect(s.handleCheckBackupDest))
	mux.HandleFunc("POST /api/backups/destinations/{id}/run", s.protect(s.handleRunBackup))
	mux.HandleFunc("GET /api/backups/artifacts", s.protect(s.handleListBackupArtifacts))
	mux.HandleFunc("DELETE /api/backups/artifacts", s.protect(s.handleDeleteBackupArtifact))
	mux.HandleFunc("POST /api/backups/restore", s.protect(s.handleRestoreBackup))
	mux.HandleFunc("GET /api/backups/runs", s.protect(s.handleListBackupRuns))
	mux.HandleFunc("GET /api/backups/runs/{id}", s.protect(s.handleGetBackupRun))
	mux.HandleFunc("GET /api/backups/runs/{id}/stream", s.protect(s.handleBackupRunStream))

	// --- API-токены
	mux.HandleFunc("GET /api/tokens", s.protect(s.handleListTokens))
	mux.HandleFunc("POST /api/tokens", s.protect(s.handleCreateToken))
	mux.HandleFunc("DELETE /api/tokens/{id}", s.protect(s.handleDeleteToken))

	// --- MCP для внешних агентов; доступ только по токену с правом записи
	mux.Handle("/mcp", s.mcpAuth(mcp.NewServer(s.engine, s.log).Handler()))

	// --- система
	mux.HandleFunc("GET /api/system/info", s.protect(s.handleSystemInfo))
	mux.HandleFunc("GET /api/system/version", s.protect(s.handleVersion))
	mux.HandleFunc("GET /api/system/stats", s.protect(s.handleSystemStats))
	mux.HandleFunc("GET /api/system/events", s.protect(s.handleSystemEvents))
	mux.HandleFunc("GET /api/settings", s.protect(s.handleGetSettings))
	mux.HandleFunc("PUT /api/settings", s.protect(s.handleUpdateSettings))

	// --- cloudflare
	mux.HandleFunc("GET /api/cloudflare/status", s.protect(s.handleCFStatus))
	mux.HandleFunc("PUT /api/cloudflare/config", s.protect(s.handleCFConfig))
	mux.HandleFunc("POST /api/cloudflare/verify", s.protect(s.handleCFVerify))
	mux.HandleFunc("GET /api/cloudflare/zones", s.protect(s.handleCFZones))
	mux.HandleFunc("GET /api/cloudflare/tunnels", s.protect(s.handleCFTunnels))
	mux.HandleFunc("POST /api/cloudflare/tunnels", s.protect(s.handleCFCreateTunnel))
	mux.HandleFunc("POST /api/cloudflare/tunnels/{id}/select", s.protect(s.handleCFSelectTunnel))
	mux.HandleFunc("DELETE /api/cloudflare/tunnels/{id}", s.protect(s.handleCFDeleteTunnel))
	mux.HandleFunc("POST /api/cloudflare/nodes/{id}/detach", s.protect(s.handleCFDetachTunnel))
	mux.HandleFunc("GET /api/cloudflare/routes", s.protect(s.handleCFRoutes))
	mux.HandleFunc("POST /api/cloudflare/routes", s.protect(s.handleCFCreateRoute))
	mux.HandleFunc("PUT /api/cloudflare/routes/{id}", s.protect(s.handleCFUpdateRoute))
	mux.HandleFunc("DELETE /api/cloudflare/routes/{id}", s.protect(s.handleCFDeleteRoute))
	mux.HandleFunc("POST /api/cloudflare/apply", s.protect(s.handleCFApply))
	mux.HandleFunc("POST /api/cloudflare/restart", s.protect(s.handleCFRestart))
	mux.HandleFunc("GET /api/cloudflare/logs", s.protect(s.handleCFLogs))
	mux.HandleFunc("GET /api/cloudflare/config-preview", s.protect(s.handleCFPreview))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})

	// --- статика SPA
	mux.Handle("/", s.spaHandler())

	return s.recoverPanic(mux)
}

// mcpAuth пускает к MCP только по API-токену с правом записи: клиенты MCP не умеют
// ни cookie-сессию, ни заголовок X-Requested-With, а инструменты умеют менять состояние.
func (s *Server) mcpAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := s.bearerToken(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="dockster"`)
			writeError(w, http.StatusUnauthorized, "нужен API-токен: заголовок Authorization: Bearer <токен>")
			return
		}
		if !hasScope(token.Scopes, "write") {
			writeError(w, http.StatusForbidden, "для MCP нужен токен с правом записи")
			return
		}
		h.ServeHTTP(w, r)
	})
}

func hasScope(scopes []string, want string) bool {
	for _, s := range scopes {
		if s == want {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- middleware

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Printf("паника при обработке %s %s: %v", r.Method, r.URL.Path, rec)
				writeError(w, http.StatusInternalServerError, "внутренняя ошибка сервера")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// protect требует активной сессии и защищает изменяющие запросы от CSRF.
func (s *Server) protect(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := s.currentUser(r); err != nil {
			writeError(w, http.StatusUnauthorized, "требуется вход")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-Requested-With") == "" {
				writeError(w, http.StatusForbidden, "запрос отклонён: отсутствует заголовок X-Requested-With")
				return
			}
		}
		h(w, r)
	}
}

// ---------------------------------------------------------------- утилиты ответа

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func ok(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

// fail подбирает HTTP-код по типу ошибки.
func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "не найдено")
	case core.IsBadRequest(err):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.log.Printf("ошибка: %v", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(v); err != nil {
		return core.ErrBadRequest("некорректное тело запроса: " + err.Error())
	}
	return nil
}

func pathID(r *http.Request, name string) (int64, error) {
	v := r.PathValue(name)
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, core.ErrBadRequest("некорректный идентификатор")
	}
	return id, nil
}

func queryInt(r *http.Request, name string, def int) int {
	if v := r.URL.Query().Get(name); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func queryBool(r *http.Request, name string) bool {
	v := strings.ToLower(r.URL.Query().Get(name))
	return v == "1" || v == "true" || v == "yes"
}

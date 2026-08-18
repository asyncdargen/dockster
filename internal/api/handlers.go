package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

func (s *Server) version() string { return config.Version }

// ---------------------------------------------------------------- пространства

func (s *Server) handleListSpaces(w http.ResponseWriter, r *http.Request) {
	spaces, err := s.engine.ListSpaces(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskSpaces(spaces))
}

func (s *Server) handleGetSpace(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	sp, err := s.engine.GetSpace(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sp)
}

func (s *Server) handleCreateSpace(w http.ResponseWriter, r *http.Request) {
	var in core.SpaceInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	sp, err := s.engine.CreateSpace(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sp)
}

func (s *Server) handleUpdateSpace(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var in core.SpaceInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	sp, err := s.engine.UpdateSpace(r.Context(), id, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sp)
}

func (s *Server) handleDeleteSpace(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.DeleteSpace(r.Context(), id, queryBool(r, "purge")); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleSpaceStacks(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	stacks, err := s.engine.ListStacks(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskStacks(stacks))
}

// maskSpaces скрывает значения секретных переменных в списках.
func maskSpaces(list []*store.Space) []*store.Space {
	for _, sp := range list {
		sp.Env = maskEnv(sp.Env)
	}
	return list
}

func maskStacks(list []*store.Stack) []*store.Stack {
	for _, st := range list {
		st.Env = maskEnv(st.Env)
		st.Compose = "" // в списке тело файла не нужно
	}
	return list
}

func maskEnv(env []store.EnvVar) []store.EnvVar {
	out := make([]store.EnvVar, len(env))
	copy(out, env)
	for i := range out {
		if out[i].Secret && out[i].Value != "" {
			out[i].Value = "••••••"
		}
	}
	return out
}

// ---------------------------------------------------------------- стеки

func (s *Server) handleListStacks(w http.ResponseWriter, r *http.Request) {
	spaceID := int64(queryInt(r, "space_id", 0))
	stacks, err := s.engine.ListStacks(r.Context(), spaceID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskStacks(stacks))
}

func (s *Server) handleGetStack(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	st, err := s.engine.GetStack(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleCreateStack(w http.ResponseWriter, r *http.Request) {
	var in core.StackInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	st, err := s.engine.CreateStack(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) handleUpdateStack(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var in core.StackInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, err)
		return
	}
	st, err := s.engine.UpdateStack(r.Context(), id, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDeleteStack(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.engine.DeleteStack(r.Context(), id, queryBool(r, "purge")); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleValidateStack(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var body struct {
		Compose string `json:"compose"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}

	infos, verr := composer.Validate(body.Compose)
	resp := map[string]any{"valid": verr == nil, "error": "", "rendered": ""}
	if verr != nil {
		resp["error"] = verr.Error()
	}
	names := make([]string, 0, len(infos))
	for _, i := range infos {
		names = append(names, i.Name)
	}
	resp["services"] = names

	// Показываем, во что превратится файл после подмешивания сетей пространства.
	if verr == nil {
		if st, err := s.db.GetStack(id); err == nil {
			st.Compose = body.Compose
			if rendered, _, err := s.engine.RenderStack(st); err == nil {
				resp["rendered"] = rendered
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRenderedStack(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	st, err := s.db.GetStack(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	compose, env, err := s.engine.RenderStack(st)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"compose": compose, "env": env})
}

func (s *Server) handleStackServices(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	st, err := s.db.GetStack(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	services, err := s.engine.StackServices(r.Context(), st)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, services)
}

func (s *Server) handleStackContainers(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	st, err := s.db.GetStack(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.StackContainers(r.Context(), st))
}

// handleStackRoutes отдаёт домены, привязанные к стеку.
func (s *Server) handleStackRoutes(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	all, err := s.engine.Tunnel().ListRoutes(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]*store.CFRoute, 0, len(all))
	for _, rt := range all {
		if rt.StackID == id {
			out = append(out, rt)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type actionBody struct {
	Services []string `json:"services"`
	Volumes  bool     `json:"volumes"`
}

func (s *Server) handleStackAction(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	action := r.PathValue("action")

	var body actionBody
	if r.ContentLength > 0 {
		if err := decodeBody(r, &body); err != nil {
			s.fail(w, err)
			return
		}
	}
	depID, err := s.engine.RunAction(id, action, body.Services, body.Volumes)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"deployment_id": depID})
}

// handleStackMigrate переносит стек на другой узел вместе с данными томов.
func (s *Server) handleStackMigrate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	var body struct {
		NodeID *int64 `json:"node_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	if body.NodeID == nil {
		writeError(w, http.StatusBadRequest, "укажите целевой узел")
		return
	}
	depID, err := s.engine.RunMigration(id, *body.NodeID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"deployment_id": depID})
}

type bulkMigrateBody struct {
	StackIDs []int64 `json:"stack_ids"`
	NodeID   *int64  `json:"node_id"`
}

// handleMigrationPlan показывает порядок массового переноса, ничего не двигая.
func (s *Server) handleMigrationPlan(w http.ResponseWriter, r *http.Request) {
	var body bulkMigrateBody
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	if body.NodeID == nil {
		writeError(w, http.StatusBadRequest, "укажите целевой узел")
		return
	}
	plan, err := s.engine.PlanMigration(body.StackIDs, *body.NodeID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

// handleBulkMigrate переносит несколько стеков подряд, соблюдая зависимости.
func (s *Server) handleBulkMigrate(w http.ResponseWriter, r *http.Request) {
	var body bulkMigrateBody
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	if body.NodeID == nil {
		writeError(w, http.StatusBadRequest, "укажите целевой узел")
		return
	}
	plan, err := s.engine.RunBulkMigration(body.StackIDs, *body.NodeID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, plan)
}

// handleContainersUsage отдаёт потребление контейнеров: по стеку или по всему кластеру.
func (s *Server) handleContainersUsage(w http.ResponseWriter, r *http.Request) {
	if id := queryInt(r, "stack_id", 0); id > 0 {
		st, err := s.db.GetStack(int64(id))
		if err != nil {
			s.fail(w, err)
			return
		}
		ex, _, err := s.engine.Cluster().ExecutorForStack(st.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		list, err := ex.Usage(r.Context(), st.Project)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.Cluster().Usage(r.Context()))
}

// ---------------------------------------------------------------- фаервол

func (s *Server) handleGetFirewall(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"config": s.db.FirewallConfig(),
		"nodes":  s.engine.Firewall().Status(r.Context()),
	})
}

func (s *Server) handleUpdateFirewall(w http.ResponseWriter, r *http.Request) {
	var cfg store.FirewallConfig
	if err := decodeBody(r, &cfg); err != nil {
		s.fail(w, err)
		return
	}
	if cfg.DefaultIncoming != "allow" && cfg.DefaultIncoming != "deny" {
		writeError(w, http.StatusBadRequest, "политика по умолчанию: allow или deny")
		return
	}
	// Правила приходят из трёх мест: общие, пресеты и настройки узлов.
	groups := [][]store.FirewallRule{cfg.Rules}
	for _, p := range cfg.Presets {
		if strings.TrimSpace(p.Name) == "" {
			writeError(w, http.StatusBadRequest, "у пресета должно быть название")
			return
		}
		groups = append(groups, p.Rules)
	}
	for _, n := range cfg.Nodes {
		groups = append(groups, n.Rules)
	}
	for _, group := range groups {
		for _, rule := range group {
			if !nodes.ParsePort(rule.Port) {
				writeError(w, http.StatusBadRequest, "некорректный порт: "+rule.Port)
				return
			}
		}
	}
	if err := s.db.SaveFirewallConfig(cfg); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.db.FirewallConfig())
}

func (s *Server) handleApplyFirewall(w http.ResponseWriter, r *http.Request) {
	var log []string
	err := s.engine.Firewall().Apply(r.Context(), func(line string) { log = append(log, line) })
	res := map[string]any{"log": log, "nodes": s.engine.Firewall().Status(r.Context())}
	if err != nil {
		res["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

// handleInstallUFW ставит ufw на узел его пакетным менеджером.
func (s *Server) handleInstallUFW(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeID int64 `json:"node_id"`
	}
	if r.ContentLength > 0 {
		_ = decodeBody(r, &body)
	}
	out, err := s.engine.Firewall().InstallUFW(r.Context(), body.NodeID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"log": out})
}

func (s *Server) handleFirewallPreview(w http.ResponseWriter, r *http.Request) {
	var nodeID int64
	if v := r.URL.Query().Get("node_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "некорректный узел")
			return
		}
		nodeID = n
	}
	script, err := s.engine.Firewall().Preview(nodeID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"script": script})
}

func (s *Server) handleServiceRolling(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	service := r.PathValue("service")
	depID, err := s.engine.RunAction(id, core.ActionRolling, []string{service}, false)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"deployment_id": depID})
}

// ---------------------------------------------------------------- деплои

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	stackID := int64(queryInt(r, "stack_id", 0))
	limit := queryInt(r, "limit", 50)
	list, err := s.db.ListDeployments(stackID, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	if list == nil {
		list = []*store.Deployment{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetDeployment(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, err)
		return
	}
	d, err := s.db.GetDeployment(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// ---------------------------------------------------------------- контейнеры

func (s *Server) handleListContainers(w http.ResponseWriter, r *http.Request) {
	// Контейнеры стека живут на его узле, а общий список — на узле мастера.
	if id := int64(queryInt(r, "stack_id", 0)); id > 0 {
		st, err := s.db.GetStack(id)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, s.engine.StackContainers(r.Context(), st))
		return
	}
	list, err := s.engine.Docker().ListContainers(r.Context(), "", queryBool(r, "all"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetContainer(w http.ResponseWriter, r *http.Request) {
	info, err := s.engine.Docker().Inspect(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleContainerAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d := s.engine.Docker()
	var err error
	switch r.PathValue("action") {
	case "start":
		err = d.StartContainer(r.Context(), id)
	case "stop":
		err = d.StopContainer(r.Context(), id, 15)
	case "restart":
		err = d.RestartContainer(r.Context(), id, 15)
	case "kill":
		err = d.KillContainer(r.Context(), id)
	default:
		writeError(w, http.StatusBadRequest, "неизвестное действие")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) handleRemoveContainer(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.Docker().RemoveContainer(r.Context(), r.PathValue("id"), true, queryBool(r, "volumes")); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// ---------------------------------------------------------------- реестры

// hideSecrets убирает пароли: наружу уходит только факт их наличия.
func hideSecrets(list []store.Registry) []store.Registry {
	out := make([]store.Registry, len(list))
	for i, r := range list {
		r.Password = ""
		out[i] = r
	}
	return out
}

func (s *Server) handleListRegistries(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, hideSecrets(s.db.Registries()))
}

func (s *Server) handleCreateRegistry(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	url := strings.TrimSpace(body.URL)
	if url == "" {
		writeError(w, http.StatusBadRequest, "укажите адрес реестра")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = url
	}
	reg, err := s.db.AddRegistry(store.Registry{
		Name: name, URL: url,
		Username: strings.TrimSpace(body.Username), Password: body.Password,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.engine.ApplyRegistries(r.Context())
	reg.Password = ""
	writeJSON(w, http.StatusCreated, reg)
}

func (s *Server) handleUpdateRegistry(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "некорректный идентификатор")
		return
	}
	var body struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	upd := store.Registry{
		ID: id, Name: strings.TrimSpace(body.Name), URL: strings.TrimSpace(body.URL),
		Username: strings.TrimSpace(body.Username), Password: body.Password,
	}
	if err := s.db.UpdateRegistry(upd); err != nil {
		s.fail(w, err)
		return
	}
	s.engine.ApplyRegistries(r.Context())
	ok(w)
}

func (s *Server) handleDeleteRegistry(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "некорректный идентификатор")
		return
	}
	if err := s.db.DeleteRegistry(id); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// handleLoginRegistries повторяет авторизацию во всех реестрах на всех узлах.
func (s *Server) handleLoginRegistries(w http.ResponseWriter, r *http.Request) {
	s.engine.ApplyRegistries(r.Context())
	writeJSON(w, http.StatusOK, hideSecrets(s.db.Registries()))
}

// ---------------------------------------------------------------- тома

func (s *Server) handleListVolumes(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Docker().ListVolumes(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, err)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "укажите имя тома")
		return
	}
	if err := s.engine.Docker().CreateVolume(r.Context(), dockerx.VolumeSpec{Name: name, Driver: body.Driver}); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"name": name})
}

func (s *Server) handleDeleteVolume(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	force := r.URL.Query().Get("force") != ""
	if err := s.engine.Docker().RemoveVolume(r.Context(), name, force); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

// ---------------------------------------------------------------- образы

// handleInspectImage отдаёт порты и точки монтирования образа —
// конструктор сервисов подсказывает их при пробросе портов.
func (s *Server) handleInspectImage(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		writeError(w, http.StatusBadRequest, "укажите образ")
		return
	}
	info, err := s.engine.Docker().InspectImage(r.Context(), ref)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleListImages(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Docker().ListImages(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handlePruneImages(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dangling *bool `json:"dangling"`
	}
	if r.ContentLength > 0 {
		_ = decodeBody(r, &body)
	}
	dangling := body.Dangling == nil || *body.Dangling
	freed, err := s.engine.Docker().PruneImages(r.Context(), dangling)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"reclaimed": freed})
}

// ---------------------------------------------------------------- система

func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	info, err := s.engine.Docker().Info(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	spaces, _ := s.db.ListSpaces()
	stacks, _ := s.db.ListStacks(0)
	writeJSON(w, http.StatusOK, map[string]any{
		"docker_version":   info.DockerVersion,
		"compose_version":  s.engine.Compose().Version(r.Context()),
		"dockster_version": s.version(),
		"os":               info.OS,
		"arch":             info.Arch,
		"kernel":           info.Kernel,
		"cpu":              info.CPU,
		"mem_total":        info.MemTotal,
		"host":             info.Name,
		"images":           info.Images,
		"containers":       map[string]int{"running": info.Running, "total": info.Containers},
		"spaces":           len(spaces),
		"stacks":           len(stacks),
		"data_dir":         s.cfg.DataDir,
		"shared_network":   s.db.Settings().SharedNetwork,
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.db.Settings())
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	cur := s.db.Settings()
	if err := decodeBody(r, &cur); err != nil {
		s.fail(w, err)
		return
	}
	if cur.SharedNetwork != "" {
		if err := s.engine.Docker().EnsureNetwork(r.Context(), cur.SharedNetwork); err != nil {
			s.fail(w, err)
			return
		}
	}
	if err := s.db.SaveSettings(cur); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cur)
}

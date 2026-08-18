package core

import (
	"context"
	"fmt"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Engine — прикладное ядро: связывает БД, docker и compose.
type Engine struct {
	cfg      config.Config
	db       *store.Store
	docker   *dockerx.Client
	compose  *composer.Manager
	bus      *Bus
	tunnel   *TunnelManager
	cluster  *Cluster
	handover handover
	log      *log.Logger
}

func NewEngine(cfg config.Config, db *store.Store, docker *dockerx.Client, logger *log.Logger) *Engine {
	e := &Engine{
		cfg:     cfg,
		db:      db,
		docker:  docker,
		compose: composer.NewManager(cfg.SpacesDir()),
		bus:     NewBus(),
		log:     logger,
	}
	e.tunnel = NewTunnelManager(e)
	e.cluster = NewCluster(e, nodes.NewLocal(cfg, docker))
	return e
}

func (e *Engine) DB() *store.Store           { return e.db }
func (e *Engine) Docker() *dockerx.Client    { return e.docker }
func (e *Engine) Compose() *composer.Manager { return e.compose }
func (e *Engine) Bus() *Bus                  { return e.bus }
func (e *Engine) Tunnel() *TunnelManager     { return e.tunnel }
func (e *Engine) Cluster() *Cluster          { return e.cluster }
func (e *Engine) Config() config.Config      { return e.cfg }

// ExecutorForStack возвращает исполнителя узла, на котором работает стек.
func (e *Engine) ExecutorForStack(stackID int64) (nodes.Executor, error) {
	ex, _, err := e.cluster.ExecutorForStack(stackID)
	return ex, err
}

// Bootstrap готовит окружение при старте: каталоги и общая сеть.
func (e *Engine) Bootstrap(ctx context.Context) error {
	for _, dir := range []string{e.cfg.DataDir, e.cfg.SpacesDir(), e.cfg.TunnelDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("каталог %s: %w", dir, err)
		}
	}
	// Первый запуск: переносим значения по умолчанию из окружения в настройки.
	if raw, _ := e.db.GetSetting("app"); raw == "" {
		s := e.db.Settings()
		if e.cfg.SharedNetwork != "" {
			s.SharedNetwork = e.cfg.SharedNetwork
		}
		if err := e.db.SaveSettings(s); err != nil {
			return fmt.Errorf("сохранение настроек: %w", err)
		}
	}
	// Узел самого мастера заводится сразу: к нему по умолчанию привязаны все стеки.
	if _, err := e.db.LocalNode(); err != nil {
		return fmt.Errorf("локальный узел: %w", err)
	}
	if shared := e.db.Settings().SharedNetwork; shared != "" {
		if err := e.docker.EnsureNetwork(ctx, shared); err != nil {
			e.log.Printf("не удалось создать общую сеть %s: %v", shared, err)
		}
	}
	// Туннель, настроенный до появления кластера, закрепляем за локальным узлом.
	if err := e.tunnel.AdoptLegacyTunnel(); err != nil {
		e.log.Printf("перенос туннеля на локальный узел: %v", err)
	}
	// Узел, только что повышенный до мастера, поднимает у себя недостающую инфраструктуру.
	if raw, _ := e.db.GetSetting(handoverMarker); raw != "" {
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			e.finishPromotion(c)
		}()
		return nil
	}
	// Восстанавливаем туннель, если он был настроен.
	if cfg := e.db.CFConfig(); cfg.Mode != "off" && cfg.Mode != "" {
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			if err := e.tunnel.Apply(c, nil); err != nil {
				e.log.Printf("восстановление cloudflared: %v", err)
			}
		}()
	}
	// Авторизация в реестрах живёт в конфиге docker-клиента и теряется при пересоздании
	// контейнера — восстанавливаем её на каждом старте.
	if len(e.db.Registries()) > 0 {
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			e.ApplyRegistries(c)
		}()
	}
	return nil
}

// ListenAddr — адрес, который панель слушает: настройка из БД важнее переменной окружения.
func (e *Engine) ListenAddr() string {
	if v := strings.TrimSpace(e.db.Settings().Listen); v != "" {
		return v
	}
	return e.cfg.Listen
}

// ListenPort вытаскивает порт из адреса прослушивания (`:8080`, `127.0.0.1:8090`).
func (e *Engine) ListenPort() string {
	addr := e.ListenAddr()
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}
	return addr
}

// SelfEndpoint определяет контейнер, в котором работает сам Dockster: его имя и сети.
// По ним cloudflared достучится до панели, не требуя проброса порта на хост.
func (e *Engine) SelfEndpoint(ctx context.Context) (name string, networks []string) {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "", nil
	}
	insp, err := e.docker.Inspect(ctx, host)
	if err != nil || insp == nil || insp.Name == "" {
		// Dockster запущен не в контейнере — адрес придётся задать вручную.
		return "", nil
	}
	for n := range insp.NetworkSettings.Networks {
		networks = append(networks, n)
	}
	sort.Strings(networks)
	return insp.Name, networks
}

// PanelTarget — адрес панели для ingress-правила cloudflared.
func (e *Engine) PanelTarget(ctx context.Context) string {
	if v := strings.TrimSpace(e.db.Settings().PanelTarget); v != "" {
		return v
	}
	name, _ := e.SelfEndpoint(ctx)
	if name == "" {
		return ""
	}
	return "http://" + name + ":" + e.ListenPort()
}

// ApplyRegistries логинит docker во всех сохранённых реестрах на каждом узле кластера
// и запоминает результат последней попытки.
func (e *Engine) ApplyRegistries(ctx context.Context) {
	list := e.db.Registries()
	if len(list) == 0 {
		return
	}
	nodeList, err := e.db.ListNodes()
	if err != nil {
		e.log.Printf("реестры: не удалось получить узлы: %v", err)
		return
	}
	for i := range list {
		spec := nodes.RegistrySpec{
			URL:      list[i].URL,
			Username: list[i].Username,
			Password: list[i].Password,
		}
		var lastErr error
		for _, n := range nodeList {
			ex, err := e.cluster.Executor(n.ID)
			if err != nil {
				lastErr = err
				continue
			}
			if err := ex.RegistryLogin(ctx, spec); err != nil {
				lastErr = fmt.Errorf("%s: %w", n.Name, err)
			}
		}
		list[i].LoggedIn = lastErr == nil
		if lastErr != nil {
			list[i].LastError = lastErr.Error()
		} else {
			list[i].LastError = ""
		}
	}
	if err := e.db.SaveRegistries(list); err != nil {
		e.log.Printf("реестры: сохранение статуса: %v", err)
	}
}

// ---------------------------------------------------------------- пространства

type SpaceInput struct {
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	Env            []store.EnvVar `json:"env"`
	Networks       []string       `json:"networks"`
	AttachNetworks *bool          `json:"attach_networks"`
	CreateNetwork  bool           `json:"create_network"`
	// AttachShared — подключать ли общую сеть кластера. Она удобна по умолчанию,
	// но пространство вправе жить и без неё: nil означает «да».
	AttachShared *bool `json:"attach_shared"`
}

func (e *Engine) ListSpaces(ctx context.Context) ([]*store.Space, error) {
	spaces, err := e.db.ListSpaces()
	if err != nil {
		return nil, err
	}
	stacks, err := e.db.ListStacks(0)
	if err != nil {
		return nil, err
	}
	counts := map[int64]int{}
	for _, st := range stacks {
		counts[st.SpaceID]++
	}
	byNode := e.containersByNode(ctx, stacks)

	for _, sp := range spaces {
		sp.StacksCount = counts[sp.ID]
		for _, st := range stacks {
			if st.SpaceID != sp.ID {
				continue
			}
			r, t := countRunning(byNode[st.NodeID][store.ProjectName(sp.Slug, st.Slug)])
			sp.Running += r
			sp.Total += t
		}
	}
	if spaces == nil {
		spaces = []*store.Space{}
	}
	return spaces, nil
}

func (e *Engine) GetSpace(id int64) (*store.Space, error) { return e.db.GetSpace(id) }

func (e *Engine) CreateSpace(ctx context.Context, in SpaceInput) (*store.Space, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, ErrBadRequest("укажите название пространства")
	}
	slug, err := e.uniqueSpaceSlug(Slugify(name), 0)
	if err != nil {
		return nil, err
	}
	sp := &store.Space{
		Name:           name,
		Slug:           slug,
		Description:    strings.TrimSpace(in.Description),
		Env:            normalizeEnv(in.Env),
		Networks:       in.Networks,
		AttachNetworks: in.AttachNetworks == nil || *in.AttachNetworks,
	}
	if sp.Networks == nil {
		sp.Networks = []string{}
	}

	if in.CreateNetwork {
		netName := "dockster_" + strings.ReplaceAll(slug, "-", "_")
		if err := e.docker.EnsureNetwork(ctx, netName); err != nil {
			return nil, fmt.Errorf("создание сети %s: %w", netName, err)
		}
		if !contains(sp.Networks, netName) {
			sp.Networks = append(sp.Networks, netName)
		}
	}
	// Общая сеть подключается по умолчанию, но её можно и не брать: пространство
	// со своими сетями обходится без неё.
	shared := e.db.Settings().SharedNetwork
	if (in.AttachShared == nil || *in.AttachShared) && shared != "" && !contains(sp.Networks, shared) {
		sp.Networks = append([]string{shared}, sp.Networks...)
	}
	if err := e.db.CreateSpace(sp); err != nil {
		return nil, err
	}
	return sp, nil
}

func (e *Engine) UpdateSpace(ctx context.Context, id int64, in SpaceInput) (*store.Space, error) {
	sp, err := e.db.GetSpace(id)
	if err != nil {
		return nil, err
	}
	if n := strings.TrimSpace(in.Name); n != "" && n != sp.Name {
		sp.Name = n
	}
	sp.Description = strings.TrimSpace(in.Description)
	sp.Env = normalizeEnv(in.Env)
	if in.Networks != nil {
		sp.Networks = in.Networks
	}
	if in.AttachNetworks != nil {
		sp.AttachNetworks = *in.AttachNetworks
	}
	for _, n := range sp.Networks {
		if err := e.docker.EnsureNetwork(ctx, n); err != nil {
			e.log.Printf("сеть %s: %v", n, err)
		}
	}
	if err := e.db.UpdateSpace(sp); err != nil {
		return nil, err
	}
	return sp, nil
}

// DeleteSpace удаляет пространство; при purge — вместе со стеками и их контейнерами.
func (e *Engine) DeleteSpace(ctx context.Context, id int64, purge bool) error {
	sp, err := e.db.GetSpace(id)
	if err != nil {
		return err
	}
	stacks, err := e.db.ListStacks(id)
	if err != nil {
		return err
	}
	if len(stacks) > 0 && !purge {
		return ErrBadRequest(fmt.Sprintf("в пространстве %d стек(ов); удалите их или включите режим полной очистки", len(stacks)))
	}
	for _, st := range stacks {
		if err := e.DeleteStack(ctx, st.ID, true); err != nil {
			e.log.Printf("удаление стека %s: %v", st.Slug, err)
		}
	}
	if purge {
		if err := e.compose.RemoveSpaceDir(sp.Slug); err != nil {
			e.log.Printf("очистка каталога пространства: %v", err)
		}
	}
	return e.db.DeleteSpace(id)
}

// ---------------------------------------------------------------- стеки

type StackInput struct {
	SpaceID    int64          `json:"space_id"`
	Name       string         `json:"name"`
	Compose    string         `json:"compose"`
	Env        []store.EnvVar `json:"env"`
	AutoUpdate *bool          `json:"auto_update"`
	// NodeID — узел, на котором работает стек; 0 означает узел мастера.
	NodeID *int64 `json:"node_id"`
}

const defaultCompose = `services:
  app:
    image: nginx:alpine
    restart: unless-stopped
    # Порт наружу не публикуем: доступ удобнее раздать через Cloudflare Tunnel
    expose:
      - "80"
`

func (e *Engine) ListStacks(ctx context.Context, spaceID int64) ([]*store.Stack, error) {
	stacks, err := e.db.ListStacks(spaceID)
	if err != nil {
		return nil, err
	}
	byNode := e.containersByNode(ctx, stacks)
	for _, st := range stacks {
		e.fillRuntime(st, byNode[st.NodeID][st.Project])
	}
	if stacks == nil {
		stacks = []*store.Stack{}
	}
	return stacks, nil
}

func (e *Engine) GetStack(ctx context.Context, id int64) (*store.Stack, error) {
	st, err := e.db.GetStack(id)
	if err != nil {
		return nil, err
	}
	e.fillRuntime(st, e.StackContainers(ctx, st))
	return st, nil
}

// StackContainers берёт контейнеры стека с того узла, где он работает.
func (e *Engine) StackContainers(ctx context.Context, st *store.Stack) []dockerx.Container {
	ex, err := e.cluster.Executor(st.NodeID)
	if err != nil {
		return nil
	}
	list, err := ex.Containers(ctx, st.Project, true)
	if err != nil {
		return nil
	}
	return list
}

// containersByNode собирает контейнеры со всех узлов, где есть перечисленные стеки.
// Узлы опрашиваются параллельно: недоступный узел не должен тормозить весь список.
func (e *Engine) containersByNode(ctx context.Context, stacks []*store.Stack) map[int64]map[string][]dockerx.Container {
	needed := map[int64]bool{0: true}
	for _, st := range stacks {
		needed[st.NodeID] = true
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[int64]map[string][]dockerx.Container{}

	for nodeID := range needed {
		ex, err := e.cluster.Executor(nodeID)
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(id int64, ex nodes.Executor) {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			list, err := ex.Containers(c, "", true)
			if err != nil {
				return
			}
			grouped := groupByProject(list)
			mu.Lock()
			out[id] = grouped
			mu.Unlock()
		}(nodeID, ex)
	}
	wg.Wait()
	return out
}

// fillRuntime дополняет стек фактическим состоянием контейнеров.
func (e *Engine) fillRuntime(st *store.Stack, containers []dockerx.Container) {
	st.Services = composer.ServiceNames(st.Compose)
	if st.Services == nil {
		st.Services = []string{}
	}
	running, total := countRunning(containers)
	st.Running, st.Total = running, total

	declared := len(st.Services)
	switch {
	case total == 0:
		st.Status = store.StatusStopped
	case running == 0:
		st.Status = store.StatusStopped
	case running >= declared && running == total:
		st.Status = store.StatusRunning
	default:
		st.Status = store.StatusPartial
	}
	for _, c := range containers {
		if c.Health == "unhealthy" {
			st.Status = store.StatusError
			break
		}
	}
}

func (e *Engine) CreateStack(ctx context.Context, in StackInput) (*store.Stack, error) {
	sp, err := e.db.GetSpace(in.SpaceID)
	if err != nil {
		return nil, ErrBadRequest("пространство не найдено")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, ErrBadRequest("укажите название стека")
	}
	body := in.Compose
	if strings.TrimSpace(body) == "" {
		body = defaultCompose
	}
	if _, err := composer.Validate(body); err != nil {
		return nil, ErrBadRequest(err.Error())
	}
	slug, err := e.uniqueStackSlug(sp.ID, Slugify(name), 0)
	if err != nil {
		return nil, err
	}
	st := &store.Stack{
		SpaceID: sp.ID, Name: name, Slug: slug, Compose: body,
		Env: normalizeEnv(in.Env), AutoUpdate: in.AutoUpdate != nil && *in.AutoUpdate,
	}
	if in.NodeID != nil {
		if err := e.checkNode(*in.NodeID); err != nil {
			return nil, err
		}
		st.NodeID = *in.NodeID
	}
	if err := e.db.CreateStack(st); err != nil {
		return nil, err
	}
	st.SpaceSlug, st.SpaceName = sp.Slug, sp.Name
	st.Project = store.ProjectName(sp.Slug, slug)
	st.Status = store.StatusStopped
	st.Services = composer.ServiceNames(st.Compose)
	return st, nil
}

func (e *Engine) UpdateStack(ctx context.Context, id int64, in StackInput) (*store.Stack, error) {
	st, err := e.db.GetStack(id)
	if err != nil {
		return nil, err
	}
	if n := strings.TrimSpace(in.Name); n != "" {
		st.Name = n
	}
	if in.Compose != "" {
		if _, err := composer.Validate(in.Compose); err != nil {
			return nil, ErrBadRequest(err.Error())
		}
		st.Compose = in.Compose
	}
	if in.Env != nil {
		st.Env = normalizeEnv(in.Env)
	}
	if in.AutoUpdate != nil {
		st.AutoUpdate = *in.AutoUpdate
	}
	if in.NodeID != nil && *in.NodeID != st.NodeID {
		if err := e.checkNode(*in.NodeID); err != nil {
			return nil, err
		}
		// Контейнеры сами не переезжают: на старом узле стек нужно погасить вручную.
		st.NodeID = *in.NodeID
	}
	if err := e.db.UpdateStack(st); err != nil {
		return nil, err
	}
	return e.GetStack(ctx, id)
}

// DeleteStack убирает стек; при purge — с контейнерами, томами и файлами.
func (e *Engine) DeleteStack(ctx context.Context, id int64, purge bool) error {
	st, err := e.db.GetStack(id)
	if err != nil {
		return err
	}
	if purge {
		unlock := e.compose.Lock(st.Project)
		p, perr := e.prepareProject(st)
		if perr == nil {
			c, cancel := context.WithTimeout(ctx, 3*time.Minute)
			if err := e.compose.Down(c, p, nil, true); err != nil {
				e.log.Printf("down стека %s: %v", st.Slug, err)
			}
			cancel()
		}
		unlock()
		if err := e.compose.RemoveProjectDir(st.SpaceSlug, st.Slug); err != nil {
			e.log.Printf("очистка каталога стека: %v", err)
		}
	}
	return e.db.DeleteStack(id)
}

// prepareProject материализует стек на диске и возвращает описание compose-проекта.
func (e *Engine) prepareProject(st *store.Stack) (*composer.Project, error) {
	sp, err := e.db.GetSpace(st.SpaceID)
	if err != nil {
		return nil, err
	}
	return e.compose.Prepare(composer.PrepareInput{
		SpaceSlug:      sp.Slug,
		StackSlug:      st.Slug,
		Project:        st.Project,
		Compose:        st.Compose,
		Env:            mergeEnv(sp.Env, st.Env),
		Networks:       sp.Networks,
		AttachNetworks: sp.AttachNetworks,
	})
}

// RenderStack возвращает итоговый compose-файл и .env без записи на диск.
func (e *Engine) RenderStack(st *store.Stack) (string, string, error) {
	sp, err := e.db.GetSpace(st.SpaceID)
	if err != nil {
		return "", "", err
	}
	env := mergeEnv(sp.Env, st.Env)
	rendered, _, err := composer.RenderPreview(composer.PrepareInput{
		SpaceSlug: sp.Slug, StackSlug: st.Slug, Project: st.Project,
		Compose: st.Compose, Env: env, Networks: sp.Networks, AttachNetworks: sp.AttachNetworks,
	})
	if err != nil {
		return "", "", err
	}
	return rendered, composer.RenderEnv(env), nil
}

// StackServices отдаёт сервисы стека, дополненные фактическим состоянием.
func (e *Engine) StackServices(ctx context.Context, st *store.Stack) ([]ServiceView, error) {
	sp, err := e.db.GetSpace(st.SpaceID)
	if err != nil {
		return nil, err
	}
	_, infos, err := composer.RenderPreview(composer.PrepareInput{
		SpaceSlug: sp.Slug, StackSlug: st.Slug, Project: st.Project,
		Compose: st.Compose, Networks: sp.Networks, AttachNetworks: sp.AttachNetworks,
	})
	if err != nil {
		return nil, ErrBadRequest(err.Error())
	}
	byService := map[string][]dockerx.Container{}
	for _, c := range e.StackContainers(ctx, st) {
		byService[c.Service] = append(byService[c.Service], c)
	}

	out := make([]ServiceView, 0, len(infos))
	for _, info := range infos {
		v := ServiceView{ServiceInfo: info, State: "stopped", Health: "none", Containers: []dockerx.Container{}}
		if list, ok := byService[info.Name]; ok {
			v.Containers = list
			v.Health = "none"
			for _, c := range list {
				if c.State == "running" {
					v.State = "running"
				}
				if c.Health != "none" {
					v.Health = c.Health
				}
			}
			v.Replicas = len(list)
		}
		if len(info.Aliases) > 0 {
			v.Target = info.Aliases[0]
		} else {
			v.Target = composer.ServiceTarget(st.Slug, info.Name)
		}
		out = append(out, v)
	}
	return out, nil
}

// ServiceView — сервис compose вместе с фактическим состоянием.
type ServiceView struct {
	composer.ServiceInfo
	State      string              `json:"state"`
	Health     string              `json:"health"`
	Target     string              `json:"target"`
	Containers []dockerx.Container `json:"containers"`
}

// checkNode проверяет, что узел существует и локальный узел обозначается нулём.
func (e *Engine) checkNode(id int64) error {
	if id == 0 {
		return nil
	}
	n, err := e.db.GetNode(id)
	if err != nil {
		return ErrBadRequest("узел не найден")
	}
	if n.Local {
		return nil
	}
	if n.Endpoint == "" {
		return ErrBadRequest("у выбранного узла не задан адрес")
	}
	return nil
}

// ---------------------------------------------------------------- вспомогательное

func groupByProject(list []dockerx.Container) map[string][]dockerx.Container {
	out := map[string][]dockerx.Container{}
	for _, c := range list {
		if c.Project == "" {
			continue
		}
		out[c.Project] = append(out[c.Project], c)
	}
	return out
}

func countRunning(list []dockerx.Container) (int, int) {
	running := 0
	for _, c := range list {
		if c.State == "running" {
			running++
		}
	}
	return running, len(list)
}

func mergeEnv(layers ...[]store.EnvVar) map[string]string {
	out := map[string]string{}
	for _, l := range layers {
		for _, v := range l {
			// Выключенная переменная не участвует ни в интерполяции, ни в .env —
			// ровно как закомментированная строка в файле.
			if v.Key == "" || !v.Enabled {
				continue
			}
			out[v.Key] = v.Value
		}
	}
	// Значения могут ссылаться друг на друга: собираем все слои и только потом разворачиваем.
	return expandEnv(out)
}

var envKeyRe = regexp.MustCompile(`[^A-Za-z0-9_]`)

func normalizeEnv(in []store.EnvVar) []store.EnvVar {
	out := make([]store.EnvVar, 0, len(in))
	seen := map[string]bool{}
	for _, v := range in {
		key := envKeyRe.ReplaceAllString(strings.TrimSpace(v.Key), "_")
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, store.EnvVar{Key: key, Value: v.Value, Secret: v.Secret, Enabled: v.Enabled})
	}
	return out
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Slugify превращает произвольное название в безопасный идентификатор.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var sb strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			sb.WriteRune(r)
			prevDash = false
		case unicode.Is(unicode.Cyrillic, r):
			if tr, ok := translit[r]; ok {
				sb.WriteString(tr)
				prevDash = false
			}
		default:
			if !prevDash && sb.Len() > 0 {
				sb.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(sb.String(), "-")
	if out == "" {
		out = "item"
	}
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	return out
}

var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh",
	'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o",
	'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f", 'х': "h", 'ц': "c",
	'ч': "ch", 'ш': "sh", 'щ': "sch", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
}

func (e *Engine) uniqueSpaceSlug(base string, exclude int64) (string, error) {
	slug := base
	for i := 2; i < 100; i++ {
		taken, err := e.db.SlugTaken("spaces", slug, exclude)
		if err != nil {
			return "", err
		}
		if !taken {
			return slug, nil
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return "", ErrBadRequest("не удалось подобрать уникальный идентификатор")
}

func (e *Engine) uniqueStackSlug(spaceID int64, base string, exclude int64) (string, error) {
	slug := base
	for i := 2; i < 100; i++ {
		taken, err := e.db.StackSlugTaken(spaceID, slug, exclude)
		if err != nil {
			return "", err
		}
		if !taken {
			return slug, nil
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return "", ErrBadRequest("не удалось подобрать уникальный идентификатор")
}

// ---------------------------------------------------------------- ошибки

type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

func ErrBadRequest(msg string) error { return &BadRequestError{Msg: msg} }

func IsBadRequest(err error) bool {
	_, ok := err.(*BadRequestError)
	return ok
}

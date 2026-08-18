package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/cloudflare"
	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// TunnelManager управляет интеграцией с Cloudflare Tunnel.
type TunnelManager struct {
	e *Engine
}

func NewTunnelManager(e *Engine) *TunnelManager { return &TunnelManager{e: e} }

// api возвращает клиент Cloudflare API, если настроен токен.
func (t *TunnelManager) api() (*cloudflare.Client, error) {
	cfg := t.e.db.CFConfig()
	if cfg.APIToken == "" {
		return nil, ErrBadRequest("не задан API-токен Cloudflare")
	}
	return cloudflare.NewClient(cfg.APIToken), nil
}

// ---------------------------------------------------------------- статус

type TunnelInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Connections int    `json:"connections"`
}

type CloudflaredInfo struct {
	Running     bool     `json:"running"`
	ContainerID string   `json:"container_id"`
	Image       string   `json:"image"`
	Version     string   `json:"version"`
	State       string   `json:"state"`
	Status      string   `json:"status"`
	Networks    []string `json:"networks"`
}

// NodeTunnel — состояние туннеля одного узла.
type NodeTunnel struct {
	NodeID      int64  `json:"node_id"`
	NodeName    string `json:"node_name"`
	Local       bool   `json:"local"`
	TunnelID    string `json:"tunnel_id"`
	TunnelName  string `json:"tunnel_name"`
	Status      string `json:"status"`
	Connections int    `json:"connections"`
	Routes      int    `json:"routes"`
	Running     bool   `json:"cloudflared_running"`
	Error       string `json:"error,omitempty"`
}

type Status struct {
	Configured  bool             `json:"configured"`
	Nodes       []NodeTunnel     `json:"nodes"`
	Mode        string           `json:"mode"`
	AccountID   string           `json:"account_id"`
	AccountName string           `json:"account_name"`
	HasToken    bool             `json:"has_token"`
	Tunnel      *TunnelInfo      `json:"tunnel"`
	Cloudflared *CloudflaredInfo `json:"cloudflared"`
	RoutesCount int              `json:"routes_count"`
	Error       string           `json:"error,omitempty"`
}

func (t *TunnelManager) Status(ctx context.Context) *Status {
	cfg := t.e.db.CFConfig()
	routes, _ := t.e.db.ListRoutes()

	st := &Status{
		Mode:        cfg.Mode,
		AccountID:   cfg.AccountID,
		AccountName: cfg.AccountName,
		HasToken:    cfg.APIToken != "" || cfg.TunnelToken != "",
		Configured:  cfg.Mode == "api" && cfg.TunnelID != "" || cfg.Mode == "token" && cfg.TunnelToken != "",
		RoutesCount: len(routes),
	}
	st.Nodes = t.nodeTunnels(ctx, cfg, routes)
	for _, nt := range st.Nodes {
		if nt.TunnelID != "" {
			st.Configured = true
			if st.Tunnel == nil {
				st.Tunnel = &TunnelInfo{ID: nt.TunnelID, Name: nt.TunnelName,
					Status: nt.Status, Connections: nt.Connections}
			}
		}
	}
	if cfg.Mode == "token" && cfg.TunnelToken != "" {
		st.Configured = true
	}

	info := &CloudflaredInfo{Image: t.e.cfg.CloudflaredImage, Networks: []string{}}
	if state, err := t.e.cluster.Local().TunnelState(ctx); err == nil {
		info.ContainerID = state.ContainerID
		info.Running = state.Running
		info.State = state.State
		info.Status = state.Status
		info.Networks = state.Networks
		if state.Image != "" {
			info.Image = state.Image
		}
	}
	st.Cloudflared = info
	return st
}

// nodeTunnels собирает состояние туннелей всех узлов.
func (t *TunnelManager) nodeTunnels(ctx context.Context, cfg store.CFConfig,
	routes []*store.CFRoute) []NodeTunnel {

	list, err := t.e.db.ListNodes()
	if err != nil {
		return []NodeTunnel{}
	}
	byNode := map[int64]int{}
	for _, r := range routes {
		byNode[t.nodeForStack(r.StackID)]++
	}

	var api *cloudflare.Client
	if cfg.Mode == "api" && cfg.APIToken != "" && cfg.AccountID != "" {
		api = cloudflare.NewClient(cfg.APIToken)
	}

	out := make([]NodeTunnel, 0, len(list))
	for _, n := range list {
		nt := NodeTunnel{
			NodeID: n.ID, NodeName: n.Name, Local: n.Local,
			TunnelID: n.CFTunnelID, TunnelName: n.CFTunnelName,
			Status: "unknown", Routes: byNode[nodeKey(n)],
		}
		if n.CFTunnelID != "" && api != nil {
			c, cancel := context.WithTimeout(ctx, 8*time.Second)
			if tn, err := api.GetTunnel(c, cfg.AccountID, n.CFTunnelID); err == nil {
				nt.Status, nt.Connections, nt.TunnelName = tn.Status, tn.Connections, tn.Name
			} else {
				nt.Error = err.Error()
			}
			cancel()
		}
		// Состояние контейнера спрашиваем только у доступных узлов.
		if n.Local || n.Status == store.NodeOnline {
			if ex, err := t.e.cluster.Executor(n.ID); err == nil {
				c, cancel := context.WithTimeout(ctx, 8*time.Second)
				if state, err := ex.TunnelState(c); err == nil {
					nt.Running = state.Running
				}
				cancel()
			}
		}
		out = append(out, nt)
	}
	return out
}

// ---------------------------------------------------------------- настройка

type ConfigInput struct {
	Mode        string `json:"mode"`
	APIToken    string `json:"api_token"`
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	TunnelToken string `json:"tunnel_token"`
}

func (t *TunnelManager) SaveConfig(ctx context.Context, in ConfigInput) error {
	cfg := t.e.db.CFConfig()
	switch in.Mode {
	case "off":
		cfg.Mode = "off"
		if err := t.e.db.SaveCFConfig(cfg); err != nil {
			return err
		}
		return t.stopContainer(ctx)

	case "api":
		if in.APIToken != "" {
			cfg.APIToken = strings.TrimSpace(in.APIToken)
		}
		if cfg.APIToken == "" {
			return ErrBadRequest("укажите API-токен Cloudflare")
		}
		api := cloudflare.NewClient(cfg.APIToken)
		if err := api.VerifyToken(ctx); err != nil {
			return ErrBadRequest("токен отклонён Cloudflare: " + err.Error())
		}
		cfg.Mode = "api"
		if in.AccountID != "" {
			cfg.AccountID = in.AccountID
			cfg.AccountName = in.AccountName
		}
		if cfg.AccountID == "" {
			accs, err := t.resolveAccounts(ctx, api)
			if err != nil {
				return err
			}
			cfg.AccountID, cfg.AccountName = accs[0].ID, accs[0].Name
		}
		return t.e.db.SaveCFConfig(cfg)

	case "token":
		token := strings.TrimSpace(in.TunnelToken)
		if token == "" {
			return ErrBadRequest("укажите токен туннеля")
		}
		cfg.Mode = "token"
		cfg.TunnelToken = token
		if err := t.e.db.SaveCFConfig(cfg); err != nil {
			return err
		}
		return t.Apply(ctx, nil)
	}
	return ErrBadRequest("режим должен быть api, token или off")
}

// tunnelIDFromToken достаёт идентификатор туннеля из base64-токена дашборда.
func tunnelIDFromToken(token string) string {
	raw, err := base64Decode(token)
	if err != nil {
		return ""
	}
	var payload struct {
		T string `json:"t"`
		A string `json:"a"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	return payload.T
}

// resolveAccounts возвращает аккаунты, доступные токену.
//
// Эндпоинт /accounts требует разрешения «Account Settings: Read», которого в токенах
// для туннелей обычно нет — Cloudflare тогда отдаёт пустой список без ошибки.
// В этом случае вытаскиваем аккаунт из зон: там он приходит вложенным объектом.
func (t *TunnelManager) resolveAccounts(ctx context.Context, api *cloudflare.Client) ([]cloudflare.Account, error) {
	accs, err := api.Accounts(ctx)
	if err == nil && len(accs) > 0 {
		return accs, nil
	}
	zones, zerr := api.Zones(ctx)
	if zerr != nil {
		if err != nil {
			return nil, err
		}
		return nil, zerr
	}
	seen := map[string]bool{}
	var out []cloudflare.Account
	for _, z := range zones {
		if z.AccountID == "" || seen[z.AccountID] {
			continue
		}
		seen[z.AccountID] = true
		name := z.AccountName
		if name == "" {
			name = "Аккаунт " + z.AccountID[:8]
		}
		out = append(out, cloudflare.Account{ID: z.AccountID, Name: name})
	}
	if len(out) == 0 {
		return nil, ErrBadRequest("токен не видит ни одного аккаунта и ни одной зоны — " +
			"проверьте, что выданы права Account → Cloudflare Tunnel: Edit и Zone → DNS: Edit")
	}
	return out, nil
}

func (t *TunnelManager) Verify(ctx context.Context, token string) ([]cloudflare.Account, error) {
	if token == "" {
		cfg := t.e.db.CFConfig()
		token = cfg.APIToken
	}
	if token == "" {
		return nil, ErrBadRequest("укажите API-токен")
	}
	api := cloudflare.NewClient(token)
	if err := api.VerifyToken(ctx); err != nil {
		return nil, ErrBadRequest("токен отклонён Cloudflare: " + err.Error())
	}
	return t.resolveAccounts(ctx, api)
}

func (t *TunnelManager) Zones(ctx context.Context) ([]cloudflare.Zone, error) {
	api, err := t.api()
	if err != nil {
		return nil, err
	}
	return api.Zones(ctx)
}

func (t *TunnelManager) ListTunnels(ctx context.Context) ([]cloudflare.Tunnel, error) {
	api, err := t.api()
	if err != nil {
		return nil, err
	}
	cfg := t.e.db.CFConfig()
	if cfg.AccountID == "" {
		return nil, ErrBadRequest("не выбран аккаунт Cloudflare")
	}
	return api.ListTunnels(ctx, cfg.AccountID)
}

// CreateNodeTunnel заводит в Cloudflare новый туннель и закрепляет его за узлом.
func (t *TunnelManager) CreateNodeTunnel(ctx context.Context, nodeID int64, name string) (*store.Node, error) {
	api, err := t.api()
	if err != nil {
		return nil, err
	}
	cfg := t.e.db.CFConfig()
	if cfg.AccountID == "" {
		return nil, ErrBadRequest("не выбран аккаунт Cloudflare")
	}
	n, err := t.tunnelNodeFor(nodeID)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "dockster-" + n.Slug
	}

	tn, creds, err := api.CreateTunnel(ctx, cfg.AccountID, name)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(creds)
	n.CFTunnelID, n.CFTunnelName, n.CFCredentials, n.CFToken = tn.ID, tn.Name, string(raw), ""
	if err := t.e.db.UpdateNode(n); err != nil {
		return nil, err
	}
	if err := t.Apply(ctx, nil); err != nil {
		return n, err
	}
	return n, nil
}

// SelectNodeTunnel закрепляет за узлом существующий туннель. Локальных учётных данных
// для него нет, поэтому подключаемся по сервисному токену из API.
func (t *TunnelManager) SelectNodeTunnel(ctx context.Context, nodeID int64, tunnelID string) (*store.Node, error) {
	api, err := t.api()
	if err != nil {
		return nil, err
	}
	cfg := t.e.db.CFConfig()
	n, err := t.tunnelNodeFor(nodeID)
	if err != nil {
		return nil, err
	}
	tn, err := api.GetTunnel(ctx, cfg.AccountID, tunnelID)
	if err != nil {
		return nil, err
	}
	token, err := api.TunnelToken(ctx, cfg.AccountID, tunnelID)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить токен туннеля: %w", err)
	}
	if used, err := t.tunnelUsedBy(tunnelID, n.ID); err == nil && used != "" {
		return nil, ErrBadRequest("этот туннель уже закреплён за узлом «" + used + "»")
	}
	n.CFTunnelID, n.CFTunnelName, n.CFToken, n.CFCredentials = tn.ID, tn.Name, token, ""
	if err := t.e.db.UpdateNode(n); err != nil {
		return nil, err
	}
	if err := t.Apply(ctx, nil); err != nil {
		return n, err
	}
	return n, nil
}

// DetachNodeTunnel отвязывает туннель от узла и гасит там cloudflared.
func (t *TunnelManager) DetachNodeTunnel(ctx context.Context, nodeID int64) error {
	n, err := t.tunnelNodeFor(nodeID)
	if err != nil {
		return err
	}
	n.CFTunnelID, n.CFTunnelName, n.CFCredentials, n.CFToken = "", "", "", ""
	if err := t.e.db.UpdateNode(n); err != nil {
		return err
	}
	return t.Apply(ctx, nil)
}

// tunnelUsedBy сообщает, за каким другим узлом уже закреплён туннель.
func (t *TunnelManager) tunnelUsedBy(tunnelID string, exceptNode int64) (string, error) {
	list, err := t.e.db.ListNodes()
	if err != nil {
		return "", err
	}
	for _, n := range list {
		if n.ID != exceptNode && n.CFTunnelID == tunnelID {
			return n.Name, nil
		}
	}
	return "", nil
}

// DeleteTunnel удаляет туннель в Cloudflare и снимает его со всех узлов.
func (t *TunnelManager) DeleteTunnel(ctx context.Context, tunnelID string) error {
	api, err := t.api()
	if err != nil {
		return err
	}
	cfg := t.e.db.CFConfig()
	if err := api.DeleteTunnel(ctx, cfg.AccountID, tunnelID); err != nil {
		return err
	}
	list, _ := t.e.db.ListNodes()
	for _, n := range list {
		if n.CFTunnelID != tunnelID {
			continue
		}
		n.CFTunnelID, n.CFTunnelName, n.CFCredentials, n.CFToken = "", "", "", ""
		_ = t.e.db.UpdateNode(n)
	}
	return t.Apply(ctx, nil)
}

// AdoptLegacyTunnel переносит туннель, настроенный до появления кластера, на локальный узел.
func (t *TunnelManager) AdoptLegacyTunnel() error {
	cfg := t.e.db.CFConfig()
	if cfg.TunnelID == "" {
		return nil
	}
	local, err := t.e.db.LocalNode()
	if err != nil {
		return err
	}
	if local.CFTunnelID == "" {
		local.CFTunnelID = cfg.TunnelID
		local.CFTunnelName = cfg.TunnelName
		local.CFCredentials = cfg.Credentials
		local.CFToken = cfg.TunnelToken
		if err := t.e.db.UpdateNode(local); err != nil {
			return err
		}
	}
	cfg.TunnelID, cfg.TunnelName, cfg.Credentials = "", "", ""
	return t.e.db.SaveCFConfig(cfg)
}

// ---------------------------------------------------------------- маршруты

type RouteInput struct {
	Hostname  string `json:"hostname"`
	ZoneID    string `json:"zone_id"`
	StackID   int64  `json:"stack_id"`
	Service   string `json:"service"`
	Port      int    `json:"port"`
	Scheme    string `json:"scheme"`
	Path      string `json:"path"`
	CreateDNS *bool  `json:"create_dns"`
}

func (t *TunnelManager) ListRoutes(ctx context.Context) ([]*store.CFRoute, error) {
	routes, err := t.e.db.ListRoutes()
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		r.Target = t.routeTarget(r)
	}
	if routes == nil {
		routes = []*store.CFRoute{}
	}
	return routes, nil
}

// routeTarget строит адрес, по которому cloudflared достучится до контейнера.
func (t *TunnelManager) routeTarget(r *store.CFRoute) string {
	st, err := t.e.db.GetStack(r.StackID)
	if err != nil {
		return ""
	}
	scheme := r.Scheme
	if scheme == "" {
		scheme = "http"
	}
	return fmt.Sprintf("%s://%s:%d", scheme, composer.ServiceTarget(st.Slug, r.Service), r.Port)
}

func (t *TunnelManager) CreateRoute(ctx context.Context, in RouteInput) (*store.CFRoute, error) {
	host := strings.ToLower(strings.TrimSpace(in.Hostname))
	if err := cloudflare.ValidateHostname(host); err != nil {
		return nil, ErrBadRequest("некорректный домен: " + err.Error())
	}
	st, err := t.e.db.GetStack(in.StackID)
	if err != nil {
		return nil, ErrBadRequest("стек не найден")
	}
	if strings.TrimSpace(in.Service) == "" {
		return nil, ErrBadRequest("укажите сервис")
	}
	if in.Port <= 0 || in.Port > 65535 {
		return nil, ErrBadRequest("некорректный порт")
	}
	scheme := in.Scheme
	if scheme == "" {
		scheme = "http"
	}

	zoneID, zoneName := in.ZoneID, ""
	cfg := t.e.db.CFConfig()
	if cfg.Mode == "api" && cfg.APIToken != "" {
		if api, err := t.api(); err == nil {
			if zones, err := api.Zones(ctx); err == nil {
				if z := api.ZoneForHostname(zones, host); z != nil {
					if zoneID == "" {
						zoneID = z.ID
					}
					zoneName = z.Name
				}
			}
		}
	}

	r := &store.CFRoute{
		Hostname: host, ZoneID: zoneID, ZoneName: zoneName, StackID: st.ID,
		Service: strings.TrimSpace(in.Service), Port: in.Port, Scheme: scheme,
		Path: strings.TrimSpace(in.Path),
	}
	if err := t.e.db.CreateRoute(r); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, ErrBadRequest("маршрут для этого домена уже существует")
		}
		return nil, err
	}
	r.Target = t.routeTarget(r)

	if in.CreateDNS == nil || *in.CreateDNS {
		if err := t.syncDNS(ctx, r); err != nil {
			t.e.log.Printf("DNS для %s: %v", r.Hostname, err)
		}
	}
	return r, t.Apply(ctx, nil)
}

func (t *TunnelManager) UpdateRoute(ctx context.Context, id int64, in RouteInput) (*store.CFRoute, error) {
	r, err := t.e.db.GetRoute(id)
	if err != nil {
		return nil, err
	}
	if h := strings.ToLower(strings.TrimSpace(in.Hostname)); h != "" && h != r.Hostname {
		if err := cloudflare.ValidateHostname(h); err != nil {
			return nil, ErrBadRequest("некорректный домен: " + err.Error())
		}
		r.Hostname = h
		r.DNSRecord = ""
	}
	if in.StackID > 0 {
		r.StackID = in.StackID
	}
	if in.Service != "" {
		r.Service = in.Service
	}
	if in.Port > 0 {
		r.Port = in.Port
	}
	if in.Scheme != "" {
		r.Scheme = in.Scheme
	}
	r.Path = strings.TrimSpace(in.Path)
	if err := t.e.db.UpdateRoute(r); err != nil {
		return nil, err
	}
	r.Target = t.routeTarget(r)
	if in.CreateDNS == nil || *in.CreateDNS {
		if err := t.syncDNS(ctx, r); err != nil {
			t.e.log.Printf("DNS для %s: %v", r.Hostname, err)
		}
	}
	return r, t.Apply(ctx, nil)
}

func (t *TunnelManager) DeleteRoute(ctx context.Context, id int64, deleteDNS bool) error {
	r, err := t.e.db.GetRoute(id)
	if err != nil {
		return err
	}
	if deleteDNS && r.DNSRecord != "" && r.ZoneID != "" {
		if api, err := t.api(); err == nil {
			if err := api.DeleteDNS(ctx, r.ZoneID, r.DNSRecord); err != nil {
				t.e.log.Printf("удаление DNS-записи %s: %v", r.Hostname, err)
			}
		}
	}
	if err := t.e.db.DeleteRoute(id); err != nil {
		return err
	}
	return t.Apply(ctx, nil)
}

// syncDNS создаёт или обновляет CNAME на адрес туннеля.
func (t *TunnelManager) syncDNS(ctx context.Context, r *store.CFRoute) error {
	cfg := t.e.db.CFConfig()
	if cfg.Mode != "api" || cfg.APIToken == "" {
		return nil // в token-режиме DNS настраивается в дашборде Cloudflare
	}
	// CNAME ведёт на туннель того узла, где работает стек.
	node, err := t.tunnelForStack(r.StackID)
	if err != nil {
		return fmt.Errorf("узел стека не найден: %w", err)
	}
	if node.CFTunnelID == "" {
		return fmt.Errorf("для узла «%s» туннель не выбран", node.Name)
	}
	api, err := t.api()
	if err != nil {
		return err
	}
	if r.ZoneID == "" {
		zones, err := api.Zones(ctx)
		if err != nil {
			return err
		}
		z := api.ZoneForHostname(zones, r.Hostname)
		if z == nil {
			return fmt.Errorf("зона для %s не найдена в аккаунте", r.Hostname)
		}
		r.ZoneID, r.ZoneName = z.ID, z.Name
	}
	target := node.CFTunnelID + ".cfargotunnel.com"
	rec, err := api.UpsertCNAME(ctx, r.ZoneID, r.Hostname, target, true)
	if err != nil {
		return err
	}
	r.DNSRecord = rec.ID
	r.DNSOK = true
	return t.e.db.UpdateRoute(r)
}

// syncPanelDNS ведёт домен панели на туннель того узла, где панель сейчас работает.
// Без этого перенос мастера оставил бы CNAME смотреть на старую машину.
func (t *TunnelManager) syncPanelDNS(ctx context.Context) error {
	host := strings.TrimSpace(t.e.db.Settings().PanelHostname)
	if host == "" {
		return nil
	}
	cfg := t.e.db.CFConfig()
	if cfg.Mode != "api" || cfg.APIToken == "" {
		return nil // в token-режиме DNS живёт в дашборде Cloudflare
	}
	local, err := t.e.db.LocalNode()
	if err != nil {
		return err
	}
	if local.CFTunnelID == "" {
		return fmt.Errorf("у узла мастера нет туннеля — домен панели %s не на что направить", host)
	}
	api, err := t.api()
	if err != nil {
		return err
	}
	zones, err := api.Zones(ctx)
	if err != nil {
		return err
	}
	z := api.ZoneForHostname(zones, host)
	if z == nil {
		return fmt.Errorf("зона для %s не найдена в аккаунте", host)
	}
	_, err = api.UpsertCNAME(ctx, z.ID, host, local.CFTunnelID+".cfargotunnel.com", true)
	return err
}

// SyncPanelDNS — публичная обёртка: домен панели переезжает вместе с мастером.
func (t *TunnelManager) SyncPanelDNS(ctx context.Context) error { return t.syncPanelDNS(ctx) }

// AfterStackMoved переносит публикацию стека вслед за ним: CNAME доменов
// перецепляется на туннель нового узла, а ingress пересобирается на обоих узлах.
//
// Сами туннели при этом не переезжают — у каждого узла свой. Переезжает привязка:
// домен обслуживает та машина, где стек теперь работает.
func (t *TunnelManager) AfterStackMoved(ctx context.Context, stackID int64, log composer.LogFunc) {
	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	cfg := t.e.db.CFConfig()
	if cfg.Mode == "" || cfg.Mode == "off" {
		return
	}
	routes, err := t.e.db.ListRoutes()
	if err != nil {
		logf("! Не удалось получить маршруты: %v", err)
		return
	}
	var mine []*store.CFRoute
	for _, r := range routes {
		if r.StackID == stackID {
			mine = append(mine, r)
		}
	}

	node, nerr := t.tunnelForStack(stackID)
	if len(mine) > 0 && nerr == nil && node.CFTunnelID == "" && cfg.Mode != "token" {
		logf("! У узла «%s» нет туннеля Cloudflare — домены стека (%d) публиковать нечем; "+
			"заведите туннель на этом узле в разделе Cloudflare", node.Name, len(mine))
	}
	for _, r := range mine {
		if err := t.syncDNS(ctx, r); err != nil {
			logf("! DNS %s: %v", r.Hostname, err)
			continue
		}
		if nerr == nil {
			logf("✓ Домен %s → туннель узла %s", r.Hostname, node.Name)
		}
	}
	// Ingress пересобираем на всех узлах: маршрут ушёл с одного и появился на другом.
	if err := t.Apply(ctx, nil); err != nil {
		logf("! Не удалось пересобрать туннели: %v", err)
		return
	}
	if len(mine) > 0 {
		logf("✓ Конфигурация cloudflared обновлена на узлах")
	}
}

// SyncAllDNS приводит DNS-записи всех маршрутов в соответствие с туннелем.
func (t *TunnelManager) SyncAllDNS(ctx context.Context, log composer.LogFunc) {
	routes, err := t.e.db.ListRoutes()
	if err != nil {
		return
	}
	for _, r := range routes {
		if err := t.syncDNS(ctx, r); err != nil {
			if log != nil {
				log(fmt.Sprintf("! DNS %s: %v", r.Hostname, err))
			}
		} else if log != nil && r.DNSRecord != "" {
			if n, nerr := t.tunnelForStack(r.StackID); nerr == nil {
				log(fmt.Sprintf("✓ DNS %s → %s.cfargotunnel.com (узел %s)",
					r.Hostname, n.CFTunnelID, n.Name))
			}
		}
	}
}

// ---------------------------------------------------------------- применение конфигурации

// buildRoutes собирает ingress-правила для конкретного узла: домен обслуживает та
// машина, где работает стек, поэтому чужие маршруты в конфигурацию не попадают.
func (t *TunnelManager) buildRoutes(ctx context.Context, nodeID int64) []cloudflare.Route {
	routes, err := t.e.db.ListRoutes()
	if err != nil {
		return nil
	}
	out := make([]cloudflare.Route, 0, len(routes))
	for _, r := range routes {
		if t.nodeForStack(r.StackID) != nodeID {
			continue
		}
		target := t.routeTarget(r)
		if target == "" {
			continue
		}
		out = append(out, cloudflare.Route{Hostname: r.Hostname, Path: r.Path, Service: target})
	}
	// Панель публикует только узел мастера: именно там она и работает.
	if nodeID == 0 {
		if pr := t.panelRoute(ctx); pr != nil {
			out = append(out, *pr)
		}
	}
	return out
}

// panelRoute — ingress-правило на саму панель Dockster. Когда домен задан, порт панели
// можно не выставлять наружу: cloudflared ходит к ней по внутренней сети docker.
func (t *TunnelManager) panelRoute(ctx context.Context) *cloudflare.Route {
	host := strings.TrimSpace(t.e.db.Settings().PanelHostname)
	if host == "" {
		return nil
	}
	target := t.e.PanelTarget(ctx)
	if target == "" {
		t.e.log.Printf("панель %s не опубликована: не удалось определить адрес самой панели, "+
			"задайте его вручную в настройках", host)
		return nil
	}
	return &cloudflare.Route{Hostname: host, Service: target}
}

// nodeForStack возвращает узел, на котором работает стек (0 — узел мастера).
func (t *TunnelManager) nodeForStack(stackID int64) int64 {
	id, err := t.e.db.StackNodeID(stackID)
	if err != nil {
		return 0
	}
	return id
}

// tunnelNodeFor приводит идентификатор узла к записи узла, подставляя локальный для нуля.
func (t *TunnelManager) tunnelNodeFor(nodeID int64) (*store.Node, error) {
	if nodeID == 0 {
		return t.e.db.LocalNode()
	}
	return t.e.db.GetNode(nodeID)
}

// tunnelForStack возвращает туннель узла, на котором работает стек.
func (t *TunnelManager) tunnelForStack(stackID int64) (*store.Node, error) {
	return t.tunnelNodeFor(t.nodeForStack(stackID))
}

// ConfigPreview показывает итоговый config.yml узла.
func (t *TunnelManager) ConfigPreview(ctx context.Context, nodeID int64) (string, error) {
	n, err := t.tunnelNodeFor(nodeID)
	if err != nil {
		return "", err
	}
	if t.e.db.CFConfig().Mode == "token" {
		return "# Режим токена: маршруты настраиваются в панели Cloudflare Zero Trust\n", nil
	}
	if n.CFTunnelID == "" {
		return "", ErrBadRequest("для узла «" + n.Name + "» туннель не выбран")
	}
	body, err := cloudflare.BuildConfig(t.ingressOptions(n.CFTunnelID), t.buildRoutes(ctx, nodeKey(n)))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func (t *TunnelManager) ingressOptions(tunnelID string) cloudflare.IngressOptions {
	return cloudflare.IngressOptions{
		TunnelID:        tunnelID,
		CredentialsFile: cloudflare.DefaultCredentialsPath,
		MetricsAddr:     cloudflare.DefaultMetricsAddr,
		LogLevel:        cloudflare.DefaultLogLevel,
		OriginRequest:   map[string]any{"connectTimeout": "30s", "noTLSVerify": true},
	}
}

// nodeKey приводит узел к идентификатору, которым помечены стеки: у локального это 0.
func nodeKey(n *store.Node) int64 {
	if n.Local {
		return 0
	}
	return n.ID
}

// Apply приводит туннели всех узлов в соответствие с маршрутами и перезапускает cloudflared.
func (t *TunnelManager) Apply(ctx context.Context, log composer.LogFunc) error {
	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	cfg := t.e.db.CFConfig()
	if cfg.Mode == "" || cfg.Mode == "off" {
		logf("Интеграция выключена — останавливаем cloudflared на всех узлах")
		return t.stopContainer(ctx)
	}

	list, err := t.e.db.ListNodes()
	if err != nil {
		return err
	}

	var failed []string
	for _, n := range list {
		if err := t.applyNode(ctx, cfg, n, logf); err != nil {
			logf("! Узел %s: %v", n.Name, err)
			failed = append(failed, n.Name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("не удалось настроить туннель на узлах: %s", strings.Join(failed, ", "))
	}
	return nil
}

// applyNode настраивает туннель одного узла.
func (t *TunnelManager) applyNode(ctx context.Context, cfg store.CFConfig,
	n *store.Node, logf func(string, ...any)) error {

	ex, err := t.e.cluster.Executor(n.ID)
	if err != nil {
		return err
	}

	// В режиме общего токена маршрутизация живёт в панели Cloudflare — конфигурацию
	// не генерируем, просто держим cloudflared с этим токеном.
	if cfg.Mode == "token" {
		if cfg.TunnelToken == "" {
			return ErrBadRequest("не задан токен туннеля")
		}
		return ex.ApplyTunnel(ctx, nodes.TunnelSpec{
			Mode: "token", Token: cfg.TunnelToken,
			Image: t.e.cfg.CloudflaredImage, Networks: t.tunnelNetworks(ctx),
		})
	}

	if n.CFTunnelID == "" {
		// Узел без туннеля ничего не публикует — гасим cloudflared, если он там был.
		if err := ex.ApplyTunnel(ctx, nodes.TunnelSpec{Mode: "off"}); err != nil {
			return err
		}
		logf("• Узел %s: туннель не выбран", n.Name)
		return nil
	}

	routes := t.buildRoutes(ctx, nodeKey(n))
	spec := nodes.TunnelSpec{
		Image:    t.e.cfg.CloudflaredImage,
		Networks: t.tunnelNetworks(ctx),
	}
	switch {
	case n.CFCredentials != "":
		body, err := cloudflare.BuildConfig(t.ingressOptions(n.CFTunnelID), routes)
		if err != nil {
			return err
		}
		spec.Mode, spec.Config, spec.Credentials = "config", string(body), n.CFCredentials
	case n.CFToken != "":
		spec.Mode, spec.Token = "token", n.CFToken
	default:
		return ErrBadRequest("для туннеля нет ни учётных данных, ни токена")
	}

	if err := ex.ApplyTunnel(ctx, spec); err != nil {
		return err
	}
	logf("✓ Узел %s: туннель %s, маршрутов %d", n.Name, n.CFTunnelName, len(routes))
	return nil
}

// tunnelNetworks — сети, в которые нужно включить cloudflared, чтобы он видел сервисы.
func (t *TunnelManager) tunnelNetworks(ctx context.Context) []string {
	seen := map[string]bool{}
	var out []string
	add := func(n string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	add(t.e.db.Settings().SharedNetwork)
	// Публикуем панель — cloudflared должен оказаться с ней в одной сети.
	if strings.TrimSpace(t.e.db.Settings().PanelHostname) != "" {
		if _, nets := t.e.SelfEndpoint(ctx); len(nets) > 0 {
			for _, n := range nets {
				add(n)
			}
		}
	}
	if spaces, err := t.e.db.ListSpaces(); err == nil {
		for _, sp := range spaces {
			if !sp.AttachNetworks {
				continue
			}
			for _, n := range sp.Networks {
				add(n)
			}
		}
	}
	sort.Strings(out)
	return out
}

// stopContainer убирает cloudflared со всех узлов.
func (t *TunnelManager) stopContainer(ctx context.Context) error {
	list, err := t.e.db.ListNodes()
	if err != nil {
		return err
	}
	for _, n := range list {
		ex, err := t.e.cluster.Executor(n.ID)
		if err != nil {
			continue
		}
		if err := ex.ApplyTunnel(ctx, nodes.TunnelSpec{Mode: "off"}); err != nil {
			t.e.log.Printf("остановка cloudflared на узле %s: %v", n.Name, err)
		}
	}
	return nil
}

// Restart пересобирает туннель на всех узлах.
func (t *TunnelManager) Restart(ctx context.Context) error {
	return t.Apply(ctx, nil)
}

// Logs возвращает поток логов cloudflared.
// Logs отдаёт лог cloudflared с локального узла.
func (t *TunnelManager) Logs(ctx context.Context, tail int, follow bool) (io.ReadCloser, error) {
	return t.e.cluster.Local().TunnelLogs(ctx, tail, follow)
}

// base64Decode разбирает base64 в любом из принятых Cloudflare вариантов
// (со стандартным алфавитом или URL-safe, с выравниванием и без).
func base64Decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	var lastErr error
	for _, enc := range encodings {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

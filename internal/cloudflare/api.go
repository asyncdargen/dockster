// Package cloudflare — клиент Cloudflare API v4 и генератор конфигурации cloudflared.
package cloudflare

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL — корень Cloudflare API v4.
	DefaultBaseURL = "https://api.cloudflare.com/client/v4"

	defaultTimeout  = 30 * time.Second
	defaultPerPage  = 50
	maxPages        = 100      // предохранитель от бесконечной пагинации
	maxResponseSize = 16 << 20 // 16 MiB
)

// Client — клиент Cloudflare API, аутентификация через Bearer-токен.
type Client struct {
	token   string
	baseURL string
	hc      *http.Client
}

// NewClient создаёт клиент с таймаутом 30 с.
func NewClient(apiToken string) *Client {
	return &Client{
		token:   strings.TrimSpace(apiToken),
		baseURL: DefaultBaseURL,
		hc:      &http.Client{Timeout: defaultTimeout},
	}
}

// WithHTTPClient подменяет http.Client (прокси, свой таймаут, тесты).
func (c *Client) WithHTTPClient(h *http.Client) *Client {
	if h != nil {
		c.hc = h
	}
	return c
}

// WithBaseURL подменяет базовый URL API (нужно для тестов и self-hosted прокси).
func (c *Client) WithBaseURL(u string) *Client {
	if s := strings.TrimRight(strings.TrimSpace(u), "/"); s != "" {
		c.baseURL = s
	}
	return c
}

// ---------------------------------------------------------------------------
// Ошибки и обёртка ответа
// ---------------------------------------------------------------------------

// ErrorDetail — один элемент массива errors в ответе Cloudflare.
type ErrorDetail struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// APIError — ошибка Cloudflare API (success:false либо не-2xx статус).
type APIError struct {
	Status int
	Errors []ErrorDetail
}

func (e *APIError) Error() string {
	if len(e.Errors) == 0 {
		return fmt.Sprintf("cloudflare: HTTP %d", e.Status)
	}
	parts := make([]string, 0, len(e.Errors))
	for _, d := range e.Errors {
		parts = append(parts, fmt.Sprintf("%d %s", d.Code, d.Message))
	}
	return "cloudflare: " + strings.Join(parts, "; ")
}

// Code возвращает код первой ошибки (0, если ошибок нет).
func (e *APIError) Code() int {
	if len(e.Errors) == 0 {
		return 0
	}
	return e.Errors[0].Code
}

type resultInfo struct {
	Page       int `json:"page"`
	PerPage    int `json:"per_page"`
	TotalPages int `json:"total_pages"`
	TotalCount int `json:"total_count"`
}

type envelope struct {
	Success    bool            `json:"success"`
	Errors     []ErrorDetail   `json:"errors"`
	Result     json.RawMessage `json:"result"`
	ResultInfo *resultInfo     `json:"result_info"`
}

// do выполняет запрос и распаковывает поле result в out.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	_, err := c.doPaged(ctx, method, path, body, out)
	return err
}

// doPaged дополнительно возвращает result_info — используется пагинацией.
func (c *Client) doPaged(ctx context.Context, method, path string, body, out any) (*resultInfo, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("cloudflare: сериализация запроса: %w", err)
		}
		rdr = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return nil, fmt.Errorf("cloudflare: %s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cloudflare: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("cloudflare: чтение ответа: %w", err)
	}

	ok2xx := resp.StatusCode >= 200 && resp.StatusCode < 300
	trimmed := bytes.TrimSpace(raw)

	// Пустое тело: успех определяется только HTTP-статусом.
	if len(trimmed) == 0 {
		if !ok2xx {
			return nil, &APIError{Status: resp.StatusCode}
		}
		return nil, nil
	}

	var env envelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		if !ok2xx {
			return nil, &APIError{Status: resp.StatusCode}
		}
		return nil, fmt.Errorf("cloudflare: разбор ответа %s %s: %w", method, path, err)
	}
	if !env.Success || !ok2xx {
		return nil, &APIError{Status: resp.StatusCode, Errors: env.Errors}
	}

	if out != nil && len(env.Result) > 0 && !bytes.Equal(bytes.TrimSpace(env.Result), []byte("null")) {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return nil, fmt.Errorf("cloudflare: разбор result %s %s: %w", method, path, err)
		}
	}
	return env.ResultInfo, nil
}

// listAll обходит все страницы списочного эндпоинта.
func listAll[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	if q.Get("per_page") == "" {
		q.Set("per_page", strconv.Itoa(defaultPerPage))
	}

	var all []T
	for page := 1; page <= maxPages; page++ {
		q.Set("page", strconv.Itoa(page))

		var chunk []T
		info, err := c.doPaged(ctx, http.MethodGet, path+"?"+q.Encode(), nil, &chunk)
		if err != nil {
			return nil, err
		}
		all = append(all, chunk...)

		if len(chunk) == 0 || info == nil {
			break
		}
		if info.TotalPages > 0 {
			if page >= info.TotalPages {
				break
			}
			continue
		}
		// result_info без total_pages — ориентируемся на размер страницы.
		if info.PerPage <= 0 || len(chunk) < info.PerPage {
			break
		}
	}
	return all, nil
}

// ---------------------------------------------------------------------------
// Типы
// ---------------------------------------------------------------------------

// Account — аккаунт Cloudflare.
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Zone — DNS-зона.
type Zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// AccountID и AccountName приходят вложенным объектом account —
	// это единственный способ узнать аккаунт, если у токена нет прав на /accounts.
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
}

// Tunnel — cloudflared-туннель.
type Tunnel struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Status       string    `json:"status"` // healthy/degraded/down/inactive
	CreatedAt    time.Time `json:"created_at"`
	Connections  int       `json:"connections"`
	RemoteConfig bool      `json:"remote_config"`
}

// Credentials — содержимое credentials.json для cloudflared.
type Credentials struct {
	AccountTag   string `json:"AccountTag"`
	TunnelID     string `json:"TunnelID"`
	TunnelName   string `json:"TunnelName"`
	TunnelSecret string `json:"TunnelSecret"` // base64
}

// DNSRecord — DNS-запись зоны.
type DNSRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	ZoneID  string `json:"zone_id"`
}

// zoneJSON — сырой вид зоны: account_id лежит во вложенном объекте.
type zoneJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Account struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"account"`
	AccountID string `json:"account_id"`
}

func (z zoneJSON) toZone() Zone {
	acc := z.Account.ID
	if acc == "" {
		acc = z.AccountID
	}
	return Zone{ID: z.ID, Name: z.Name, Status: z.Status,
		AccountID: acc, AccountName: z.Account.Name}
}

// tunnelJSON — сырой вид туннеля. connections приходит массивом; при его
// отсутствии считаем число соединений нулём.
type tunnelJSON struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Status        string            `json:"status"`
	CreatedAt     time.Time         `json:"created_at"`
	DeletedAt     *time.Time        `json:"deleted_at"`
	Connections   []json.RawMessage `json:"connections"`
	ConnsActiveAt *time.Time        `json:"conns_active_at"`
	RemoteConfig  bool              `json:"remote_config"`
}

func (t tunnelJSON) toTunnel() Tunnel {
	out := Tunnel{
		ID:           t.ID,
		Name:         t.Name,
		Status:       strings.ToLower(t.Status),
		CreatedAt:    t.CreatedAt,
		Connections:  len(t.Connections),
		RemoteConfig: t.RemoteConfig,
	}
	if out.Status == "" {
		switch {
		case out.Connections > 0:
			out.Status = "healthy"
		case t.ConnsActiveAt != nil && !t.ConnsActiveAt.IsZero():
			out.Status = "down"
		default:
			out.Status = "inactive"
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Методы API
// ---------------------------------------------------------------------------

// VerifyToken проверяет, что токен валиден и активен.
func (c *Client) VerifyToken(ctx context.Context) error {
	if c.token == "" {
		return fmt.Errorf("cloudflare: пустой API-токен")
	}
	var res struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := c.do(ctx, http.MethodGet, "/user/tokens/verify", nil, &res); err != nil {
		return err
	}
	if res.Status != "" && !strings.EqualFold(res.Status, "active") {
		return fmt.Errorf("cloudflare: токен в статусе %q", res.Status)
	}
	return nil
}

// Accounts возвращает все доступные токену аккаунты.
func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	return listAll[Account](ctx, c, "/accounts", nil)
}

// Zones возвращает все зоны (все страницы).
func (c *Client) Zones(ctx context.Context) ([]Zone, error) {
	raw, err := listAll[zoneJSON](ctx, c, "/zones", nil)
	if err != nil {
		return nil, err
	}
	out := make([]Zone, 0, len(raw))
	for _, z := range raw {
		out = append(out, z.toZone())
	}
	return out, nil
}

// ListTunnels возвращает неудалённые туннели аккаунта.
func (c *Client) ListTunnels(ctx context.Context, accountID string) ([]Tunnel, error) {
	if accountID == "" {
		return nil, fmt.Errorf("cloudflare: не задан accountID")
	}
	q := url.Values{}
	q.Set("is_deleted", "false")

	raw, err := listAll[tunnelJSON](ctx, c, "/accounts/"+url.PathEscape(accountID)+"/cfd_tunnel", q)
	if err != nil {
		return nil, err
	}
	out := make([]Tunnel, 0, len(raw))
	for _, t := range raw {
		out = append(out, t.toTunnel())
	}
	return out, nil
}

// GetTunnel возвращает один туннель.
func (c *Client) GetTunnel(ctx context.Context, accountID, tunnelID string) (*Tunnel, error) {
	if accountID == "" || tunnelID == "" {
		return nil, fmt.Errorf("cloudflare: не задан accountID или tunnelID")
	}
	var raw tunnelJSON
	path := "/accounts/" + url.PathEscape(accountID) + "/cfd_tunnel/" + url.PathEscape(tunnelID)
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	t := raw.toTunnel()
	return &t, nil
}

// CreateTunnel создаёт туннель с локальной конфигурацией и возвращает
// учётные данные для credentials.json.
func (c *Client) CreateTunnel(ctx context.Context, accountID, name string) (*Tunnel, *Credentials, error) {
	if accountID == "" {
		return nil, nil, fmt.Errorf("cloudflare: не задан accountID")
	}
	if strings.TrimSpace(name) == "" {
		return nil, nil, fmt.Errorf("cloudflare: не задано имя туннеля")
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, nil, fmt.Errorf("cloudflare: генерация секрета: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(secret)

	body := map[string]any{
		"name":          name,
		"tunnel_secret": b64,
		"config_src":    "local",
	}

	var raw tunnelJSON
	path := "/accounts/" + url.PathEscape(accountID) + "/cfd_tunnel"
	if err := c.do(ctx, http.MethodPost, path, body, &raw); err != nil {
		return nil, nil, err
	}

	t := raw.toTunnel()
	creds := &Credentials{
		AccountTag:   accountID,
		TunnelID:     raw.ID,
		TunnelName:   name,
		TunnelSecret: b64,
	}
	return &t, creds, nil
}

// DeleteTunnel удаляет туннель.
func (c *Client) DeleteTunnel(ctx context.Context, accountID, tunnelID string) error {
	if accountID == "" || tunnelID == "" {
		return fmt.Errorf("cloudflare: не задан accountID или tunnelID")
	}
	path := "/accounts/" + url.PathEscape(accountID) + "/cfd_tunnel/" + url.PathEscape(tunnelID)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// TunnelToken возвращает токен туннеля для запуска cloudflared без credentials.json.
func (c *Client) TunnelToken(ctx context.Context, accountID, tunnelID string) (string, error) {
	if accountID == "" || tunnelID == "" {
		return "", fmt.Errorf("cloudflare: не задан accountID или tunnelID")
	}
	var token string
	path := "/accounts/" + url.PathEscape(accountID) + "/cfd_tunnel/" + url.PathEscape(tunnelID) + "/token"
	if err := c.do(ctx, http.MethodGet, path, nil, &token); err != nil {
		return "", err
	}
	return token, nil
}

// TunnelConnections возвращает число активных соединений туннеля.
func (c *Client) TunnelConnections(ctx context.Context, accountID, tunnelID string) (int, error) {
	t, err := c.GetTunnel(ctx, accountID, tunnelID)
	if err != nil {
		return 0, err
	}
	return t.Connections, nil
}

// ListDNS возвращает записи зоны; при непустом name фильтрует по имени.
func (c *Client) ListDNS(ctx context.Context, zoneID, name string) ([]DNSRecord, error) {
	if zoneID == "" {
		return nil, fmt.Errorf("cloudflare: не задан zoneID")
	}
	q := url.Values{}
	if n := normalizeHost(name); n != "" {
		q.Set("name", n)
	}
	return listAll[DNSRecord](ctx, c, "/zones/"+url.PathEscape(zoneID)+"/dns_records", q)
}

// UpsertCNAME создаёт CNAME или обновляет существующую запись с тем же именем.
func (c *Client) UpsertCNAME(ctx context.Context, zoneID, name, target string, proxied bool) (*DNSRecord, error) {
	host := normalizeHost(name)
	if zoneID == "" || host == "" {
		return nil, fmt.Errorf("cloudflare: не задан zoneID или имя записи")
	}
	if strings.TrimSpace(target) == "" {
		return nil, fmt.Errorf("cloudflare: не задан target для %s", host)
	}

	existing, err := c.ListDNS(ctx, zoneID, host)
	if err != nil {
		return nil, err
	}

	// Предпочитаем существующий CNAME, но перезапишем и запись другого типа.
	var cur *DNSRecord
	for i := range existing {
		if normalizeHost(existing[i].Name) != host {
			continue
		}
		if cur == nil || strings.EqualFold(existing[i].Type, "CNAME") {
			cur = &existing[i]
		}
		if strings.EqualFold(existing[i].Type, "CNAME") {
			break
		}
	}

	body := map[string]any{
		"type":    "CNAME",
		"name":    host,
		"content": strings.TrimSpace(target),
		"proxied": proxied,
		"ttl":     1,
	}

	base := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	method, path := http.MethodPost, base
	if cur != nil {
		method, path = http.MethodPut, base+"/"+url.PathEscape(cur.ID)
	}

	var out DNSRecord
	if err := c.do(ctx, method, path, body, &out); err != nil {
		return nil, err
	}
	if out.ZoneID == "" {
		out.ZoneID = zoneID
	}
	return &out, nil
}

// DeleteDNS удаляет DNS-запись.
func (c *Client) DeleteDNS(ctx context.Context, zoneID, recordID string) error {
	if zoneID == "" || recordID == "" {
		return fmt.Errorf("cloudflare: не задан zoneID или recordID")
	}
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records/" + url.PathEscape(recordID)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// ZoneForHostname подбирает зону по суффиксу имени хоста, выбирая самое
// длинное совпадение (sub.a.example.com → a.example.com, а не example.com).
func (c *Client) ZoneForHostname(zones []Zone, hostname string) *Zone {
	h := normalizeHost(hostname)
	if h == "" {
		return nil
	}
	var best *Zone
	for i := range zones {
		zn := normalizeHost(zones[i].Name)
		if zn == "" {
			continue
		}
		if h != zn && !strings.HasSuffix(h, "."+zn) {
			continue
		}
		if best == nil || len(zn) > len(normalizeHost(best.Name)) {
			best = &zones[i]
		}
	}
	return best
}

// normalizeHost приводит имя к нижнему регистру и убирает завершающую точку.
func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

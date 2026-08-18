package cloudflare

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// writeEnvelope отдаёт стандартную обёртку Cloudflare.
func writeEnvelope(t *testing.T, w http.ResponseWriter, result any, info map[string]any) {
	t.Helper()
	env := map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   result,
	}
	if info != nil {
		env["result_info"] = info
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(env); err != nil {
		t.Fatalf("encode envelope: %v", err)
	}
}

func writeCFError(t *testing.T, w http.ResponseWriter, status, code int, msg string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":  false,
		"errors":   []any{map[string]any{"code": code, "message": msg}},
		"messages": []any{},
		"result":   nil,
	})
}

func newTestClient(t *testing.T, h http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient("test-token").WithBaseURL(srv.URL).WithHTTPClient(srv.Client()), srv
}

func TestVerifyTokenOK(t *testing.T) {
	var gotAuth string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/tokens/verify" {
			t.Errorf("неожиданный путь %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		writeEnvelope(t, w, map[string]any{"id": "abc", "status": "active"}, nil)
	}))

	if err := c.VerifyToken(context.Background()); err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if gotAuth != "Bearer test-token" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
}

func TestVerifyTokenError(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeCFError(t, w, http.StatusUnauthorized, 1000, "Invalid API Token")
	}))

	err := c.VerifyToken(context.Background())
	if err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if got, want := err.Error(), "cloudflare: 1000 Invalid API Token"; got != want {
		t.Fatalf("err = %q, want %q", got, want)
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("тип ошибки %T, want *APIError", err)
	}
	if apiErr.Status != http.StatusUnauthorized || apiErr.Code() != 1000 {
		t.Fatalf("APIError = %+v", apiErr)
	}
}

func TestVerifyTokenInactive(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, map[string]any{"id": "abc", "status": "disabled"}, nil)
	}))
	if err := c.VerifyToken(context.Background()); err == nil {
		t.Fatal("ожидалась ошибка для неактивного токена")
	}
}

func TestAccountsPagination(t *testing.T) {
	var pages []string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/accounts" {
			t.Errorf("неожиданный путь %s", r.URL.Path)
		}
		if r.URL.Query().Get("per_page") != "50" {
			t.Errorf("per_page = %q, want 50", r.URL.Query().Get("per_page"))
		}
		page := r.URL.Query().Get("page")
		pages = append(pages, page)

		info := map[string]any{"page": 1, "per_page": 2, "total_pages": 2, "total_count": 3}
		switch page {
		case "1":
			writeEnvelope(t, w, []map[string]any{
				{"id": "a1", "name": "Acc 1"},
				{"id": "a2", "name": "Acc 2"},
			}, info)
		case "2":
			info["page"] = 2
			writeEnvelope(t, w, []map[string]any{{"id": "a3", "name": "Acc 3"}}, info)
		default:
			t.Errorf("лишняя страница %s", page)
			writeEnvelope(t, w, []map[string]any{}, info)
		}
	}))

	accs, err := c.Accounts(context.Background())
	if err != nil {
		t.Fatalf("Accounts: %v", err)
	}
	if len(accs) != 3 {
		t.Fatalf("получено %d аккаунтов: %+v", len(accs), accs)
	}
	if accs[2].ID != "a3" || accs[0].Name != "Acc 1" {
		t.Fatalf("аккаунты разобраны неверно: %+v", accs)
	}
	if strings.Join(pages, ",") != "1,2" {
		t.Fatalf("запрошены страницы %v", pages)
	}
}

func TestZones(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/zones" {
			t.Errorf("неожиданный путь %s", r.URL.Path)
		}
		writeEnvelope(t, w, []map[string]any{
			{"id": "z1", "name": "example.com", "status": "active", "account": map[string]any{"id": "a1"}},
		}, map[string]any{"page": 1, "per_page": 50, "total_pages": 1, "total_count": 1})
	}))

	zones, err := c.Zones(context.Background())
	if err != nil {
		t.Fatalf("Zones: %v", err)
	}
	if len(zones) != 1 {
		t.Fatalf("получено %d зон", len(zones))
	}
	if zones[0].AccountID != "a1" || zones[0].Status != "active" || zones[0].Name != "example.com" {
		t.Fatalf("зона разобрана неверно: %+v", zones[0])
	}
}

func TestListAndGetTunnel(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/accounts/a1/cfd_tunnel":
			if r.URL.Query().Get("is_deleted") != "false" {
				t.Errorf("is_deleted = %q", r.URL.Query().Get("is_deleted"))
			}
			writeEnvelope(t, w, []map[string]any{
				{
					"id": "t1", "name": "dockster", "status": "healthy",
					"created_at":    "2024-05-01T10:00:00Z",
					"connections":   []any{map[string]any{"id": "c1"}, map[string]any{"id": "c2"}},
					"remote_config": false,
				},
				{"id": "t2", "name": "other", "created_at": "2024-05-02T10:00:00Z"},
			}, map[string]any{"page": 1, "per_page": 50, "total_pages": 1, "total_count": 2})
		case "/accounts/a1/cfd_tunnel/t1":
			writeEnvelope(t, w, map[string]any{
				"id": "t1", "name": "dockster", "status": "healthy",
				"connections": []any{map[string]any{"id": "c1"}, map[string]any{"id": "c2"}, map[string]any{"id": "c3"}},
			}, nil)
		default:
			t.Errorf("неожиданный путь %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	ctx := context.Background()
	tunnels, err := c.ListTunnels(ctx, "a1")
	if err != nil {
		t.Fatalf("ListTunnels: %v", err)
	}
	if len(tunnels) != 2 {
		t.Fatalf("получено %d туннелей", len(tunnels))
	}
	if tunnels[0].Connections != 2 || tunnels[0].Status != "healthy" {
		t.Fatalf("туннель 1: %+v", tunnels[0])
	}
	if tunnels[0].CreatedAt.IsZero() || tunnels[0].CreatedAt.Year() != 2024 {
		t.Fatalf("created_at не разобран: %v", tunnels[0].CreatedAt)
	}
	// Без connections и без status — считаем inactive и 0 соединений.
	if tunnels[1].Connections != 0 || tunnels[1].Status != "inactive" {
		t.Fatalf("туннель 2: %+v", tunnels[1])
	}

	one, err := c.GetTunnel(ctx, "a1", "t1")
	if err != nil {
		t.Fatalf("GetTunnel: %v", err)
	}
	if one.Connections != 3 {
		t.Fatalf("connections = %d, want 3", one.Connections)
	}

	n, err := c.TunnelConnections(ctx, "a1", "t1")
	if err != nil || n != 3 {
		t.Fatalf("TunnelConnections = %d, %v", n, err)
	}
}

func TestCreateTunnel(t *testing.T) {
	var body map[string]any
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/accounts/a1/cfd_tunnel" {
			t.Errorf("неожиданный запрос %s %s", r.Method, r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		writeEnvelope(t, w, map[string]any{
			"id": "t-new", "name": body["name"], "created_at": "2024-06-01T00:00:00Z",
			"remote_config": false,
		}, nil)
	}))

	tun, creds, err := c.CreateTunnel(context.Background(), "a1", "dockster")
	if err != nil {
		t.Fatalf("CreateTunnel: %v", err)
	}
	if body["name"] != "dockster" || body["config_src"] != "local" {
		t.Fatalf("тело запроса: %+v", body)
	}

	secret, _ := body["tunnel_secret"].(string)
	decoded, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		t.Fatalf("tunnel_secret не base64: %v", err)
	}
	if len(decoded) != 32 {
		t.Fatalf("длина секрета %d, want 32", len(decoded))
	}

	if tun.ID != "t-new" || tun.Name != "dockster" {
		t.Fatalf("туннель: %+v", tun)
	}
	if creds.AccountTag != "a1" || creds.TunnelID != "t-new" ||
		creds.TunnelName != "dockster" || creds.TunnelSecret != secret {
		t.Fatalf("credentials: %+v", creds)
	}

	// Credentials должны сериализоваться в формате cloudflared.
	raw, _ := json.Marshal(creds)
	for _, key := range []string{`"AccountTag"`, `"TunnelID"`, `"TunnelName"`, `"TunnelSecret"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("в credentials.json нет ключа %s: %s", key, raw)
		}
	}
}

func TestDeleteTunnelAndToken(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/accounts/a1/cfd_tunnel/t1":
			writeEnvelope(t, w, map[string]any{"id": "t1"}, nil)
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/a1/cfd_tunnel/t1/token":
			writeEnvelope(t, w, "eyJhIjoiMSJ9", nil)
		default:
			t.Errorf("неожиданный запрос %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	ctx := context.Background()
	if err := c.DeleteTunnel(ctx, "a1", "t1"); err != nil {
		t.Fatalf("DeleteTunnel: %v", err)
	}
	tok, err := c.TunnelToken(ctx, "a1", "t1")
	if err != nil {
		t.Fatalf("TunnelToken: %v", err)
	}
	if tok != "eyJhIjoiMSJ9" {
		t.Fatalf("token = %q", tok)
	}
}

func TestUpsertCNAMECreate(t *testing.T) {
	var method, path string
	var body map[string]any

	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if got := r.URL.Query().Get("name"); got != "app.example.com" {
				t.Errorf("фильтр name = %q", got)
			}
			writeEnvelope(t, w, []map[string]any{}, map[string]any{"page": 1, "per_page": 50, "total_pages": 1})
			return
		}
		method, path = r.Method, r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeEnvelope(t, w, map[string]any{
			"id": "rec1", "type": "CNAME", "name": "app.example.com",
			"content": "t1.cfargotunnel.com", "proxied": true, "zone_id": "z1",
		}, nil)
	}))

	rec, err := c.UpsertCNAME(context.Background(), "z1", "app.example.com", "t1.cfargotunnel.com", true)
	if err != nil {
		t.Fatalf("UpsertCNAME: %v", err)
	}
	if method != http.MethodPost || path != "/zones/z1/dns_records" {
		t.Fatalf("создание: %s %s", method, path)
	}
	if body["type"] != "CNAME" || body["content"] != "t1.cfargotunnel.com" || body["proxied"] != true {
		t.Fatalf("тело запроса: %+v", body)
	}
	if rec.ID != "rec1" || !rec.Proxied || rec.ZoneID != "z1" {
		t.Fatalf("запись: %+v", rec)
	}
}

func TestUpsertCNAMEUpdate(t *testing.T) {
	var method, path string
	var body map[string]any

	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeEnvelope(t, w, []map[string]any{
				{"id": "old", "type": "CNAME", "name": "app.example.com",
					"content": "prev.cfargotunnel.com", "proxied": false, "zone_id": "z1"},
			}, map[string]any{"page": 1, "per_page": 50, "total_pages": 1})
			return
		}
		method, path = r.Method, r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeEnvelope(t, w, map[string]any{
			"id": "old", "type": "CNAME", "name": "app.example.com",
			"content": "t2.cfargotunnel.com", "proxied": true, "zone_id": "z1",
		}, nil)
	}))

	rec, err := c.UpsertCNAME(context.Background(), "z1", "APP.example.com.", "t2.cfargotunnel.com", true)
	if err != nil {
		t.Fatalf("UpsertCNAME: %v", err)
	}
	if method != http.MethodPut || path != "/zones/z1/dns_records/old" {
		t.Fatalf("обновление: %s %s", method, path)
	}
	if body["name"] != "app.example.com" {
		t.Fatalf("имя не нормализовано: %+v", body)
	}
	if rec.Content != "t2.cfargotunnel.com" {
		t.Fatalf("запись: %+v", rec)
	}
}

func TestDeleteDNS(t *testing.T) {
	var method, path string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		writeEnvelope(t, w, map[string]any{"id": "rec1"}, nil)
	}))

	if err := c.DeleteDNS(context.Background(), "z1", "rec1"); err != nil {
		t.Fatalf("DeleteDNS: %v", err)
	}
	if method != http.MethodDelete || path != "/zones/z1/dns_records/rec1" {
		t.Fatalf("%s %s", method, path)
	}
}

// Пустое тело с 2xx не должно считаться ошибкой.
func TestEmptyBodyOK(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if err := c.DeleteDNS(context.Background(), "z1", "rec1"); err != nil {
		t.Fatalf("ожидался успех, получено: %v", err)
	}
}

// Не-JSON ответ с 5xx превращается в APIError со статусом.
func TestNonJSONError(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>502</html>"))
	}))
	err := c.VerifyToken(context.Background())
	if err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if got := err.Error(); got != "cloudflare: HTTP 502" {
		t.Fatalf("err = %q", got)
	}
}

func TestZoneForHostname(t *testing.T) {
	zones := []Zone{
		{ID: "z1", Name: "example.com"},
		{ID: "z2", Name: "dev.example.com"},
		{ID: "z3", Name: "other.org"},
	}
	c := NewClient("t")

	cases := []struct {
		host string
		want string
	}{
		{"app.example.com", "z1"},
		{"app.dev.example.com", "z2"}, // самое длинное совпадение
		{"dev.example.com", "z2"},     // точное совпадение с зоной
		{"example.com", "z1"},
		{"API.Other.ORG.", "z3"},   // регистр и завершающая точка
		{"app.notexample.com", ""}, // не суффикс по границе метки
		{"nothing.test", ""},
		{"", ""},
	}
	for _, tc := range cases {
		got := c.ZoneForHostname(zones, tc.host)
		switch {
		case tc.want == "" && got != nil:
			t.Errorf("%s: ожидалось nil, получено %s", tc.host, got.ID)
		case tc.want != "" && got == nil:
			t.Errorf("%s: ожидалось %s, получено nil", tc.host, tc.want)
		case tc.want != "" && got != nil && got.ID != tc.want:
			t.Errorf("%s: получено %s, want %s", tc.host, got.ID, tc.want)
		}
	}
}

func TestListDNSWithoutNameFilter(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.URL.Query()["name"]; ok {
			t.Errorf("фильтр name не должен передаваться: %s", r.URL.RawQuery)
		}
		writeEnvelope(t, w, []map[string]any{
			{"id": "r1", "type": "A", "name": "a.example.com", "content": "1.2.3.4"},
		}, map[string]any{"page": 1, "per_page": 50, "total_pages": 1})
	}))

	recs, err := c.ListDNS(context.Background(), "z1", "")
	if err != nil {
		t.Fatalf("ListDNS: %v", err)
	}
	if len(recs) != 1 || recs[0].Type != "A" {
		t.Fatalf("записи: %+v", recs)
	}
}

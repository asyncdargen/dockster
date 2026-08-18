package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dargen/dockster/internal/config"
)

// rpc отправляет запрос в сервер и возвращает код ответа с сырым телом.
func rpc(t *testing.T, s *Server, body string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Session-Id", "тестовая-сессия") // stateless-сервер не должен на неё падать
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// decode разбирает одиночный JSON-RPC ответ.
func decode(t *testing.T, raw []byte) rpcResponse {
	t.Helper()
	var resp rpcResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("ответ не разобрался: %v (%s)", err, raw)
	}
	if resp.JSONRPC != "2.0" {
		t.Fatalf("ожидали jsonrpc 2.0, получили %q", resp.JSONRPC)
	}
	return resp
}

// resultMap достаёт result как map.
func resultMap(t *testing.T, resp rpcResponse) map[string]any {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("неожиданная ошибка JSON-RPC: %+v", resp.Error)
	}
	b, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("result не объект: %v", err)
	}
	return m
}

// engineless — сервер с реальным набором инструментов, но без движка:
// сами инструменты в тестах не вызываются, проверяется только протокол.
func engineless() *Server { return NewServer(nil, nil) }

func TestInitialize(t *testing.T) {
	code, raw := rpc(t, engineless(),
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{}}}`)
	if code != http.StatusOK {
		t.Fatalf("ожидали 200, получили %d", code)
	}
	res := resultMap(t, decode(t, raw))

	if got := res["protocolVersion"]; got != ProtocolVersion {
		t.Errorf("protocolVersion = %v, ожидали %s", got, ProtocolVersion)
	}
	info, _ := res["serverInfo"].(map[string]any)
	if info == nil {
		t.Fatal("нет serverInfo")
	}
	if info["name"] != "dockster" {
		t.Errorf("serverInfo.name = %v", info["name"])
	}
	if info["version"] != config.Version {
		t.Errorf("serverInfo.version = %v, ожидали %s", info["version"], config.Version)
	}
	caps, _ := res["capabilities"].(map[string]any)
	if _, has := caps["tools"]; !has {
		t.Errorf("в capabilities нет tools: %v", caps)
	}
}

func TestToolsList(t *testing.T) {
	_, raw := rpc(t, engineless(), `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	res := resultMap(t, decode(t, raw))

	tools, _ := res["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("список инструментов пуст")
	}
	seen := map[string]bool{}
	for i, item := range tools {
		tool, _ := item.(map[string]any)
		if tool == nil {
			t.Fatalf("инструмент %d не объект", i)
		}
		name, _ := tool["name"].(string)
		if name == "" {
			t.Errorf("инструмент %d без имени", i)
		}
		if seen[name] {
			t.Errorf("имя инструмента %s повторяется", name)
		}
		seen[name] = true
		if desc, _ := tool["description"].(string); strings.TrimSpace(desc) == "" {
			t.Errorf("инструмент %s без описания", name)
		}
		schema, _ := tool["inputSchema"].(map[string]any)
		if schema == nil {
			t.Fatalf("инструмент %s без inputSchema", name)
		}
		if schema["type"] != "object" {
			t.Errorf("инструмент %s: inputSchema.type = %v", name, schema["type"])
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Errorf("инструмент %s: нет properties", name)
		}
		req, ok := schema["required"].([]any)
		if !ok {
			t.Errorf("инструмент %s: нет required", name)
		}
		for _, r := range req {
			key, _ := r.(string)
			if _, has := props[key]; !has {
				t.Errorf("инструмент %s: обязательный параметр %q отсутствует в properties", name, key)
			}
		}
	}
	// Базовые инструменты должны быть на месте.
	for _, want := range []string{"list_spaces", "list_stacks", "get_stack", "stack_action", "container_logs"} {
		if !seen[want] {
			t.Errorf("нет инструмента %s", want)
		}
	}
}

func TestUnknownMethod(t *testing.T) {
	_, raw := rpc(t, engineless(), `{"jsonrpc":"2.0","id":7,"method":"такого/нет"}`)
	resp := decode(t, raw)
	if resp.Error == nil {
		t.Fatal("ожидали ошибку JSON-RPC")
	}
	if resp.Error.Code != codeMethodNotFound {
		t.Errorf("код = %d, ожидали %d", resp.Error.Code, codeMethodNotFound)
	}
}

func TestCallUnknownTool(t *testing.T) {
	_, raw := rpc(t, engineless(),
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"нет_такого","arguments":{}}}`)
	res := resultMap(t, decode(t, raw))

	if res["isError"] != true {
		t.Fatalf("ожидали isError=true, получили %v", res["isError"])
	}
	if text := contentText(t, res); !strings.Contains(text, "нет_такого") {
		t.Errorf("в тексте нет имени инструмента: %q", text)
	}
}

func TestCallToolError(t *testing.T) {
	s := newServer(nil, []Tool{{
		Name:        "падает",
		Description: "инструмент для теста",
		Schema:      objSchema(nil),
		Run: func(ctx context.Context, a map[string]any) (string, error) {
			return "", errors.New("всё сломалось")
		},
	}, {
		Name:        "паникует",
		Description: "инструмент для теста",
		Schema:      objSchema(nil),
		Run: func(ctx context.Context, a map[string]any) (string, error) {
			panic("ой")
		},
	}, {
		Name:        "работает",
		Description: "инструмент для теста",
		Schema:      objSchema(nil),
		Run: func(ctx context.Context, a map[string]any) (string, error) {
			return "всё хорошо", nil
		},
	}})

	_, raw := rpc(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"падает"}}`)
	res := resultMap(t, decode(t, raw))
	if res["isError"] != true {
		t.Errorf("ошибка инструмента должна давать isError=true")
	}
	if text := contentText(t, res); !strings.Contains(text, "всё сломалось") {
		t.Errorf("текст ошибки потерян: %q", text)
	}

	_, raw = rpc(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"паникует"}}`)
	res = resultMap(t, decode(t, raw))
	if res["isError"] != true {
		t.Errorf("паника должна давать isError=true")
	}

	_, raw = rpc(t, s, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"работает"}}`)
	res = resultMap(t, decode(t, raw))
	if res["isError"] != false {
		t.Errorf("успешный вызов не должен быть ошибкой")
	}
	if text := contentText(t, res); text != "всё хорошо" {
		t.Errorf("текст результата = %q", text)
	}
}

func TestNotificationAndPing(t *testing.T) {
	s := engineless()

	code, raw := rpc(t, s, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if code != http.StatusAccepted {
		t.Errorf("на уведомление ожидали 202, получили %d", code)
	}
	if len(strings.TrimSpace(string(raw))) != 0 {
		t.Errorf("на уведомление пришло тело: %s", raw)
	}

	_, raw = rpc(t, s, `{"jsonrpc":"2.0","id":9,"method":"ping"}`)
	if resp := decode(t, raw); resp.Error != nil {
		t.Errorf("ping вернул ошибку: %+v", resp.Error)
	}
}

func TestBrokenInput(t *testing.T) {
	s := engineless()

	_, raw := rpc(t, s, `{не json`)
	if resp := decode(t, raw); resp.Error == nil || resp.Error.Code != codeParseError {
		t.Errorf("ожидали ошибку разбора, получили %+v", resp.Error)
	}

	// Батч не обязан работать содержательно, но падать нельзя.
	code, raw := rpc(t, s, `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
	if code != http.StatusOK {
		t.Fatalf("батч вернул %d", code)
	}
	var batch []rpcResponse
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatalf("батч-ответ не разобрался: %v (%s)", err, raw)
	}
	if len(batch) != 1 {
		t.Errorf("ожидали один ответ на батч, получили %d", len(batch))
	}
}

func TestGetNotAllowed(t *testing.T) {
	rec := httptest.NewRecorder()
	engineless().Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET вернул %d, ожидали 405", rec.Code)
	}
}

func contentText(t *testing.T, res map[string]any) string {
	t.Helper()
	items, _ := res["content"].([]any)
	if len(items) == 0 {
		t.Fatalf("пустой content: %v", res)
	}
	first, _ := items[0].(map[string]any)
	if first["type"] != "text" {
		t.Fatalf("тип содержимого = %v", first["type"])
	}
	text, _ := first["text"].(string)
	return text
}

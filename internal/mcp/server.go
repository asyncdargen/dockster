// Package mcp — встроенный сервер Model Context Protocol поверх HTTP
// (transport «Streamable HTTP»): даёт модели инструменты управления Dockster.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"

	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/core"
)

// ProtocolVersion — версия MCP, которую мы объявляем при инициализации.
const ProtocolVersion = "2025-06-18"

// Коды ошибок JSON-RPC 2.0.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// Tool — инструмент, доступный модели.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	// Run возвращает текст результата; ошибка превращается в результат с isError.
	Run func(ctx context.Context, args map[string]any) (string, error)
}

type Server struct {
	log   *log.Logger
	tools []Tool
	index map[string]Tool
}

// NewServer собирает сервер со стандартным набором инструментов над движком.
func NewServer(engine *core.Engine, logger *log.Logger) *Server {
	return newServer(logger, buildTools(engine))
}

// newServer позволяет подменить реестр инструментов — так удобнее тестировать протокол.
func newServer(logger *log.Logger, tools []Tool) *Server {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	s := &Server{log: logger, tools: tools, index: make(map[string]Tool, len(tools))}
	for _, t := range tools {
		s.index[t.Name] = t
	}
	return s
}

func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

// ---------------------------------------------------------------- JSON-RPC

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// notification — уведомление, ответа на него быть не должно.
func (r *rpcRequest) notification() bool {
	return len(r.ID) == 0 || string(r.ID) == "null"
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func result(id json.RawMessage, v any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: v}
}

func failure(id json.RawMessage, code int, msg string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

// ---------------------------------------------------------------- транспорт

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		// Обратный SSE-канал не нужен: сервер stateless, ответы идут в теле POST.
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed,
			failure(nil, codeInvalidRequest, "поддерживается только POST"))
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeJSON(w, http.StatusOK, failure(nil, codeParseError, "не удалось прочитать тело запроса"))
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeJSON(w, http.StatusOK, failure(nil, codeInvalidRequest, "пустой запрос"))
		return
	}

	// Батч поддерживаем формально: обрабатываем по очереди, ответы собираем в массив.
	if trimmed[0] == '[' {
		var batch []rpcRequest
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			writeJSON(w, http.StatusOK, failure(nil, codeParseError, "некорректный JSON: "+err.Error()))
			return
		}
		out := make([]*rpcResponse, 0, len(batch))
		for i := range batch {
			if resp := s.dispatch(r.Context(), &batch[i]); resp != nil {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		writeJSON(w, http.StatusOK, failure(nil, codeParseError, "некорректный JSON: "+err.Error()))
		return
	}
	resp := s.dispatch(r.Context(), &req)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted) // уведомление: ответа нет
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ---------------------------------------------------------------- методы

func (s *Server) dispatch(ctx context.Context, req *rpcRequest) *rpcResponse {
	if req.Method == "" {
		if req.notification() {
			return nil
		}
		return failure(req.ID, codeInvalidRequest, "не указан метод")
	}

	switch req.Method {
	case "initialize":
		return result(req.ID, s.initialize())

	case "ping":
		return result(req.ID, map[string]any{})

	case "tools/list":
		return result(req.ID, map[string]any{"tools": s.toolDescriptors()})

	case "tools/call":
		return s.callTool(ctx, req)

	case "notifications/initialized", "notifications/cancelled", "notifications/progress":
		return nil

	case "resources/list":
		return result(req.ID, map[string]any{"resources": []any{}})

	case "prompts/list":
		return result(req.ID, map[string]any{"prompts": []any{}})
	}

	if req.notification() {
		return nil
	}
	return failure(req.ID, codeMethodNotFound, "метод не поддерживается: "+req.Method)
}

func (s *Server) initialize() map[string]any {
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "dockster", "version": config.Version},
	}
}

func (s *Server) toolDescriptors() []map[string]any {
	out := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		out = append(out, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.Schema,
		})
	}
	return out
}

// content — текстовый результат инструмента.
type content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []content `json:"content"`
	IsError bool      `json:"isError"`
}

func textResult(text string, isErr bool) toolResult {
	if text == "" {
		text = "готово"
	}
	return toolResult{Content: []content{{Type: "text", Text: text}}, IsError: isErr}
}

func (s *Server) callTool(ctx context.Context, req *rpcRequest) *rpcResponse {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return failure(req.ID, codeInvalidParams, "некорректные параметры: "+err.Error())
		}
	}
	if params.Name == "" {
		return failure(req.ID, codeInvalidParams, "не указано имя инструмента")
	}
	tool, found := s.index[params.Name]
	if !found {
		// Ошибку отдаём как результат: модель должна прочитать текст и исправиться.
		return result(req.ID, textResult("неизвестный инструмент: "+params.Name, true))
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}

	text, err := s.run(ctx, tool, params.Arguments)
	if err != nil {
		s.log.Printf("mcp: инструмент %s: %v", tool.Name, err)
		return result(req.ID, textResult(err.Error(), true))
	}
	return result(req.ID, textResult(text, false))
}

// run вызывает инструмент, страхуясь от паники внутри него.
func (s *Server) run(ctx context.Context, tool Tool, args map[string]any) (text string, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("внутренняя ошибка инструмента %s: %v", tool.Name, rec)
		}
	}()
	if tool.Run == nil {
		return "", fmt.Errorf("инструмент %s не реализован", tool.Name)
	}
	return tool.Run(ctx, args)
}

// Package mcp exposes assh tools over the Model Context Protocol on stdio, so
// an external AI agent (Claude Desktop, Cursor, a custom agent) can manage
// servers through the same policy and masking engine as the built-in chat.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/guaixian/assh/internal/ai"
	"github.com/guaixian/assh/internal/store"
)

type Deps struct {
	AI          *ai.Engine
	DB          *store.Store
	Version     string
	AutoApprove bool
	ApprovalURL string
}

type Server struct {
	deps Deps
	mu   sync.Mutex
	out  *bufio.Writer
}

func New(d Deps) *Server { return &Server{deps: d} }

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) Serve(in io.Reader, out io.Writer) error {
	s.out = bufio.NewWriter(out)
	defer s.out.Flush()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		s.handle(req)
		s.out.Flush()
	}
	return sc.Err()
}

func (s *Server) handle(req request) {
	switch req.Method {
	case "initialize":
		s.reply(req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{"name": "assh", "version": s.deps.Version},
		})
	case "notifications/initialized", "initialized":
		return
	case "ping":
		s.reply(req.ID, map[string]any{})
	case "tools/list":
		var tools []map[string]any
		for _, t := range s.deps.AI.Tools() {
			tools = append(tools, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": t.Parameters,
			})
		}
		s.reply(req.ID, map[string]any{"tools": tools})
	case "resources/list":
		s.reply(req.ID, map[string]any{"resources": []any{}})
	case "tools/call":
		s.callTool(req)
	case "shutdown":
		s.reply(req.ID, map[string]any{})
	default:
		// Notifications have no id and must not be answered.
		if len(req.ID) == 0 {
			return
		}
		s.fail(req.ID, -32601, "unknown method "+req.Method)
	}
}

func (s *Server) callTool(req request) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		s.fail(req.ID, -32602, "invalid params: "+err.Error())
		return
	}
	if p.Name == "" {
		s.fail(req.ID, -32602, "missing tool name")
		return
	}
	args, _ := json.Marshal(p.Arguments)
	out, step := s.deps.AI.CallTool(context.Background(), p.Name, string(args), ai.ChatOptions{
		Actor:       "mcp",
		Via:         "mcp",
		AutoApprove: s.deps.AutoApprove,
	})
	status, _ := step["status"].(string)
	isError := status == "error" || status == "denied"
	result := map[string]any{
		"content": []map[string]any{{"type": "text", "text": out}},
		"isError": isError,
	}
	if status == "awaiting_approval" {
		result["content"] = []map[string]any{{"type": "text", "text": out}, {
			"type": "text",
			"text": "审批未完成：请在 assh 网页控制台处理该请求，然后再次调用。",
		}}
		result["isError"] = false
	}
	s.reply(req.ID, result)
}

func (s *Server) reply(id json.RawMessage, result any) {
	b, err := json.Marshal(response{JSONRPC: "2.0", ID: id, Result: result})
	if err != nil {
		return
	}
	s.mu.Lock()
	_, _ = s.out.Write(append(b, '\n'))
	s.mu.Unlock()
}

func (s *Server) fail(id json.RawMessage, code int, msg string) {
	b, err := json.Marshal(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}})
	if err != nil {
		return
	}
	s.mu.Lock()
	_, _ = s.out.Write(append(b, '\n'))
	s.mu.Unlock()
}

var _ = errors.New

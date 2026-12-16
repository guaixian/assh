// Package mcp exposes assh tools over the Model Context Protocol on stdio, so
// an external AI agent (Claude Desktop, Cursor, a custom agent) can manage
// servers through the same policy and masking engine as the built-in chat.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/oulanxian/assh/internal/ai"
	"github.com/oulanxian/assh/internal/store"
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
				"prompts":   map[string]any{"listChanged": false},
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
	case "prompts/list":
		var prompts []map[string]any
		for _, c := range ai.SlashCommands() {
			prompts = append(prompts, map[string]any{
				"name":        c.Name,
				"description": c.Description + "（" + c.Usage + "）",
				"arguments": []map[string]any{
					{"name": "hosts", "description": "@主机 / @group:分组 / @tag:标签 / @all", "required": false},
					{"name": "args", "description": "命令参数", "required": false},
				},
			})
		}
		s.reply(req.ID, map[string]any{"prompts": prompts})
	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &p)
		text := "/" + p.Name
		if h := strings.TrimSpace(p.Arguments["hosts"]); h != "" {
			text += " " + h
		}
		if a := strings.TrimSpace(p.Arguments["args"]); a != "" {
			text += " " + a
		}
		s.reply(req.ID, map[string]any{
			"description": "assh slash command",
			"messages": []map[string]any{
				{"role": "user", "content": map[string]any{"type": "text", "text": "请用 slash_command 工具执行：" + text}},
			},
		})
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
	auto := s.deps.AutoApprove || s.deps.DB.Setting("security.approvals") == "auto"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	opt := ai.ChatOptions{Actor: "mcp", Via: "mcp", AutoApprove: auto}
	if !auto {
		// MCP has no terminal of its own. Wait for the human decision written
		// by the web UI into the same local database, so "接受" in the approval
		// queue actually lets the tool call continue.
		opt.Approve = func(ctx context.Context, ap *store.Approval) (bool, error) {
			where := s.deps.ApprovalURL
			if where == "" {
				where = "assh 网页控制台"
			}
			fmt.Fprintf(os.Stderr, "assh: 等待审批 [%s] %s\n      在 %s 的审批队列里接受或拒绝。\n", ap.Risk, ap.Command, where)
			return s.awaitDecision(ctx, ap.ID)
		}
	}
	out, step := s.deps.AI.CallTool(ctx, p.Name, string(args), opt)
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

func (s *Server) awaitDecision(ctx context.Context, id string) (bool, error) {
	t := time.NewTicker(600 * time.Millisecond)
	defer t.Stop()
	for {
		if a, err := s.deps.DB.Approval(id); err == nil {
			switch a.Status {
			case "approved":
				return true, nil
			case "denied", "expired":
				return false, nil
			}
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-t.C:
		}
	}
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

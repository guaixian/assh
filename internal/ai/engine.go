package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/policy"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
	"github.com/oulanxian/assh/internal/vault"
)

type Engine struct {
	db      *store.Store
	mgr     *sshmgr.Manager
	redact  *redact.Engine
	v       *vault.Vault
	plugins *plugin.Manager
	mu      sync.Mutex
}

func New(db *store.Store, mgr *sshmgr.Manager, r *redact.Engine, v *vault.Vault, plugins *plugin.Manager) *Engine {
	return &Engine{db: db, mgr: mgr, redact: r, v: v, plugins: plugins}
}

type SettingsView struct {
	Protocol     string  `json:"protocol"`
	BaseURL      string  `json:"baseUrl"`
	Model        string  `json:"model"`
	Temperature  float64 `json:"temperature"`
	MaxTokens    int     `json:"maxTokens"`
	APIKeySet    bool    `json:"apiKeySet"`
	APIKeyHint   string  `json:"apiKeyHint"`
	AutoSafe     bool    `json:"autoSafe"`
	SystemPrompt string  `json:"systemPrompt"`
}

func (e *Engine) Settings() SettingsView {
	get := func(k, def string) string {
		if v := e.db.Setting(k); v != "" {
			return v
		}
		return def
	}
	v := SettingsView{
		Protocol:     get("ai.protocol", "openai"),
		BaseURL:      get("ai.base_url", ""),
		Model:        get("ai.model", ""),
		Temperature:  0.2,
		MaxTokens:    4096,
		AutoSafe:     get("ai.auto_safe", "true") == "true",
		SystemPrompt: get("ai.system_prompt", ""),
	}
	if f, err := strconv.ParseFloat(get("ai.temperature", "0.2"), 64); err == nil {
		v.Temperature = f
	}
	if n, err := strconv.Atoi(get("ai.max_tokens", "4096")); err == nil {
		v.MaxTokens = n
	}
	if enc := e.db.Setting("ai.api_key_enc"); enc != "" {
		v.APIKeySet = true
		if key, err := e.v.Decrypt(enc); err == nil && len(key) > 4 {
			v.APIKeyHint = key[:3] + "…" + key[len(key)-2:]
			e.redact.Remember("AI_KEY", key)
		}
	}
	return v
}

func (e *Engine) SaveSettings(in SettingsView, apiKey *string) error {
	m := map[string]string{
		"ai.protocol":      in.Protocol,
		"ai.base_url":      strings.TrimSpace(in.BaseURL),
		"ai.model":         strings.TrimSpace(in.Model),
		"ai.temperature":   fmt.Sprintf("%.2f", in.Temperature),
		"ai.max_tokens":    strconv.Itoa(in.MaxTokens),
		"ai.auto_safe":     strconv.FormatBool(in.AutoSafe),
		"ai.system_prompt": in.SystemPrompt,
	}
	if apiKey != nil {
		key := strings.TrimSpace(*apiKey)
		if key == "" {
			m["ai.api_key_enc"] = ""
		} else {
			enc, err := e.v.Encrypt(key)
			if err != nil {
				return err
			}
			m["ai.api_key_enc"] = enc
			e.redact.Remember("AI_KEY", key)
		}
	}
	return e.db.SetSettings(m)
}

func (e *Engine) provider() (Provider, error) {
	s := e.Settings()
	var key string
	if enc := e.db.Setting("ai.api_key_enc"); enc != "" {
		var err error
		key, err = e.v.Decrypt(enc)
		if err != nil {
			return Provider{}, err
		}
	}
	if s.Protocol == "" {
		s.Protocol = "openai"
	}
	return Provider{Protocol: s.Protocol, BaseURL: s.BaseURL, APIKey: key, Model: s.Model,
		Temperature: s.Temperature, MaxTokens: s.MaxTokens}, nil
}

// SavedKey returns the decrypted provider key, for model discovery and
// connection tests. It never leaves the server package as part of a view.
func (e *Engine) SavedKey() string {
	if enc := e.db.Setting("ai.api_key_enc"); enc != "" {
		if key, err := e.v.Decrypt(enc); err == nil {
			return key
		}
	}
	return ""
}

func (e *Engine) Configured() bool {
	p, _ := e.provider()
	return p.Model != ""
}

// Emit is how the chat loop tells the web page what is happening.
type Emit func(kind string, data any)

// Approver is given a pending destructive action. Returning true runs it.
type Approver func(ctx context.Context, a *store.Approval) (bool, error)

type ChatOptions struct {
	Emit        Emit
	Approve     Approver
	Actor       string // human | cli | mcp
	Via         string // web | cli | mcp: the client that started the chat
	AutoApprove bool   // --yes: approve everything
	// ForceApprove is set when tool arguments contained a redaction
	// placeholder: restoring a real secret into a command or plugin call
	// always needs a human, whatever the command's risk level.
	ForceApprove bool
}

type ChatRequest struct {
	SessionID string   `json:"sessionId"`
	Message   string   `json:"message"`
	HostIDs   []string `json:"hostIds"`
}

type ChatResult struct {
	SessionID string `json:"sessionId"`
	Message   string `json:"message"`
	Masked    int    `json:"masked"`
}

func (e *Engine) Chat(ctx context.Context, req ChatRequest, opt ChatOptions) (ChatResult, error) {
	if opt.Emit == nil {
		opt.Emit = func(string, any) {}
	}
	if opt.Actor == "" {
		opt.Actor = "human"
	}
	// @mentions scope the message to servers; /commands run
	// deterministically without a model (and without AI configured).
	if allHosts, herr := e.db.Hosts(); herr == nil {
		clean, mentioned, _ := ParseMentions(req.Message, allHosts)
		if len(mentioned) > 0 {
			seen := map[string]bool{}
			for _, id := range req.HostIDs {
				seen[id] = true
			}
			for _, id := range mentioned {
				if !seen[id] {
					req.HostIDs = append(req.HostIDs, id)
				}
			}
			if strings.HasPrefix(strings.TrimSpace(req.Message), "/") {
				// Keep the command word, drop the mentions from the text.
				parts := strings.Fields(clean)
				if len(parts) > 0 && strings.HasPrefix(parts[0], "/") {
					req.Message = clean
				}
			} else if clean != "" {
				req.Message = clean
			}
		}
	}
	if strings.HasPrefix(strings.TrimSpace(req.Message), "/") {
		sid := req.SessionID
		if sid == "" {
			sid = util.ID("chat")
			_ = e.db.SaveChatSession(&store.ChatSession{ID: sid, Title: strings.TrimSpace(req.Message)})
		}
		opt.Emit("session", map[string]any{"id": sid})
		_ = e.db.AddChatMessage(&store.ChatMessage{SessionID: sid, Role: "user", Content: req.Message})
		out, _ := e.runSlash(ctx, strings.TrimSpace(req.Message), req.HostIDs, opt)
		red := e.redact.RedactForced(out)
		_ = e.db.AddChatMessage(&store.ChatMessage{SessionID: sid, Role: "assistant", Content: red.Text})
		opt.Emit("done", map[string]any{})
		return ChatResult{SessionID: sid, Message: red.Text}, nil
	}
	p, err := e.provider()
	if err != nil {
		return ChatResult{}, err
	}
	if p.Model == "" {
		return ChatResult{}, errors.New("请先在 AI 设置中填写模型名称")
	}
	sid := req.SessionID
	if sid == "" {
		sid = util.ID("chat")
	}
	// A stale/deleted session id must not orphan the messages: ensure
	// the session row exists so the conversation stays findable.
	title := strings.TrimSpace(req.Message)
	if len([]rune(title)) > 32 {
		title = string([]rune(title)[:32])
	}
	if title == "" {
		title = "新的运维对话"
	}
	_ = e.db.EnsureChatSession(sid, title)
	opt.Emit("session", map[string]any{"id": sid})

	prior, _ := e.db.ChatMessages(sid)
	userMsg := &store.ChatMessage{SessionID: sid, Role: "user", Content: req.Message}
	if err := e.db.AddChatMessage(userMsg); err != nil {
		return ChatResult{}, err
	}

	hosts, err := e.db.Hosts()
	if err != nil {
		return ChatResult{}, err
	}
	systemPrompt := e.systemPrompt(hosts, req.HostIDs)
	msgs := []Message{{Role: "system", Content: systemPrompt}}
	start := len(prior) - 40
	if start < 0 {
		start = 0
	}
	for _, m := range prior[start:] {
		if m.Role == "user" || m.Role == "assistant" {
			msgs = append(msgs, Message{Role: m.Role, Content: m.Content})
		}
	}
	msgs = append(msgs, Message{Role: "user", Content: req.Message})

	totalMasked := 0
	var steps []map[string]any
	final := ""
	tokensIn, tokensOut := 0, 0
	for round := 0; round < 8; round++ {
		// Redact the whole outbound context on every turn. Tool output is
		// already masked, but a user may have typed a key by hand since.
		out := redactMessages(e.redact, msgs)
		if round == 0 {
			// Later rounds re-redact the same context; counting again
			// would multiply masking records for one request.
			totalMasked += out.masked
		}
		if round == 0 && out.masked > 0 {
			opt.Emit("masked", map[string]any{"count": out.masked, "hits": out.hits, "text": out.sample})
		}
		stream := &deltaRestorer{e: e.redact}
		roundText := ""
		turn, err := p.Stream(ctx, out.msgs, e.tools(), func(d string) {
			if s := stream.push(d); s != "" {
				roundText += s
				opt.Emit("delta", map[string]any{"text": s})
			}
		})
		if err != nil {
			opt.Emit("error", map[string]any{"message": err.Error()})
			return ChatResult{SessionID: sid}, err
		}
		if tail := stream.flush(); tail != "" {
			roundText += tail
			opt.Emit("delta", map[string]any{"text": tail})
		}
		tokensIn += turn.PromptTok
		tokensOut += turn.OutputTok
		// Accumulate prose across tool rounds. Never replace the streamed
		// text with turn.Content: some gateways return only the last
		// fragment there, which truncated replies to a few characters
		// even though the full text had streamed (and been billed).
		if roundText == "" && turn.Content != "" {
			roundText = e.redact.Restore(turn.Content)
			opt.Emit("delta", map[string]any{"text": roundText})
		}
		if roundText != "" {
			if final != "" && !strings.HasSuffix(final, "\n") {
				final += "\n"
			}
			final += roundText
		}
		if len(turn.ToolCalls) == 0 {
			break
		}
		assistant := Message{Role: "assistant", Content: turn.Content, ToolCalls: turn.ToolCalls}
		msgs = append(msgs, assistant)
		for _, tc := range turn.ToolCalls {
			args := e.redact.Restore(tc.Arguments)
			toolOpt := opt
			if e.redact.HasPlaceholder(tc.Arguments) {
				toolOpt.ForceApprove = true
			}
			// Emit the placeholder form, never the restored secret.
			opt.Emit("tool_start", map[string]any{"name": tc.Name, "arguments": tc.Arguments})
			res, step := e.runTool(ctx, tc.Name, args, toolOpt)
			steps = append(steps, step)
			opt.Emit("tool_result", step)
			// Mask tool output before it reaches the model.
			red := e.redact.RedactForced(res)
			totalMasked += red.Count
			if red.Count > 0 {
				opt.Emit("masked", map[string]any{"count": red.Count, "hits": red.Hits, "text": red.Text})
			}
			msgs = append(msgs, Message{Role: "tool", ToolCallID: tc.ID, Name: tc.Name, Content: red.Text})
		}
		if final == "" {
			// A tool-only turn has no prose; keep the loop going.
			final = ""
		}
	}
	if strings.TrimSpace(final) == "" && len(steps) > 0 {
		final = "已完成工具调用。"
	}
	e.redactStreamCheck(final)
	meta, _ := json.Marshal(map[string]any{"steps": steps})
	assistantMsg := &store.ChatMessage{SessionID: sid, Role: "assistant", Content: e.redact.RedactForced(final).Text, MetaJSON: string(meta)}
	_ = e.db.AddChatMessage(assistantMsg)
	if tokensIn+tokensOut > 0 {
		_, _ = e.db.Exec(`INSERT INTO settings(key,value) VALUES('ai.tokens',?)
ON CONFLICT(key) DO UPDATE SET value=CAST(CAST(value AS INTEGER)+? AS TEXT)`, strconv.Itoa(tokensIn+tokensOut), tokensIn+tokensOut)
		opt.Emit("usage", map[string]any{"input": tokensIn, "output": tokensOut})
	}
	opt.Emit("done", map[string]any{"sessionId": sid, "message": final, "steps": steps, "masked": totalMasked})
	return ChatResult{SessionID: sid, Message: final, Masked: totalMasked}, nil
}

func (e *Engine) redactStreamCheck(s string) {} // reserved for a final sweep

type redactedContext struct {
	msgs   []Message
	masked int
	hits   []redact.Hit
	sample string
}

func redactMessages(r *redact.Engine, in []Message) redactedContext {
	out := make([]Message, 0, len(in))
	counts := map[string]int{}
	total := 0
	for _, m := range in {
		mm := m
		if m.Content != "" {
			rr := r.RedactForced(m.Content)
			mm.Content = rr.Text
			total += rr.Count
			for _, h := range rr.Hits {
				counts[h.Kind] += h.Count
			}
		}
		if len(m.ToolCalls) > 0 {
			mm.ToolCalls = make([]ToolCall, len(m.ToolCalls))
			for i, tc := range m.ToolCalls {
				rr := r.RedactForced(tc.Arguments)
				mm.ToolCalls[i] = ToolCall{ID: tc.ID, Name: tc.Name, Arguments: rr.Text}
				total += rr.Count
				for _, h := range rr.Hits {
					counts[h.Kind] += h.Count
				}
			}
		}
		out = append(out, mm)
	}
	hits := make([]redact.Hit, 0, len(counts))
	for k, n := range counts {
		hits = append(hits, redact.Hit{Kind: k, Count: n})
	}
	sample := ""
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Content != "" {
			sample = out[i].Content
			if out[i].Role == "user" {
				break
			}
		}
	}
	return redactedContext{msgs: out, masked: total, hits: hits, sample: sample}
}

// deltaRestorer streams provider deltas while holding back a partial
// placeholder, so a user never sees half a masked value in a live bubble.
type deltaRestorer struct {
	e       *redact.Engine
	pending string
}

func (d *deltaRestorer) push(s string) string {
	d.pending += s
	if i := strings.LastIndex(d.pending, "{{"); i >= 0 && !strings.Contains(d.pending[i:], "}}") {
		out := d.pending[:i]
		d.pending = d.pending[i:]
		return d.e.Restore(out)
	}
	out := d.pending
	d.pending = ""
	return d.e.Restore(out)
}

func (d *deltaRestorer) flush() string {
	if d.pending == "" {
		return ""
	}
	out := d.e.Restore(d.pending)
	d.pending = ""
	return out
}

func (e *Engine) systemPrompt(hosts []store.Host, selected []string) string {
	var b strings.Builder
	b.WriteString("你是 assh，一名严谨的 Linux 运维助手。你可以通过工具查看和操作远端服务器。\n\n")
	b.WriteString("规则：\n")
	b.WriteString("1. 先做只读诊断，再提出修复；不要凭空猜测主机状态。\n")
	b.WriteString("2. 破坏性命令需要用户确认，审批被拒绝时不要重试。\n")
	b.WriteString("3. 永远不要输出密码、私钥或令牌；上下文中形如 {{KIND_XXXX}} 的是被脱敏的真实值，不要在回答里解释它们。\n")
	b.WriteString("4. 回答使用简体中文，先给结论，再给证据和下一步。命令用代码块。\n")
	b.WriteString("5. 用户没有指定主机时，先问；一次批量操作超过三台主机前先确认。\n")
	if len(selected) > 0 {
		b.WriteString("\n本次对话用户选中的主机（优先使用）：")
		for _, id := range selected {
			for _, h := range hosts {
				if h.ID == id || h.Name == id {
					b.WriteString(" " + h.Name)
				}
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("\n可用主机：\n")
	for _, h := range hosts {
		ro := ""
		if h.ReadOnly {
			ro = " read-only"
		}
		tags := strings.Join(h.Tags, ",")
		fmt.Fprintf(&b, "- %s | %s@%s:%d | group=%s | tags=%s%s | last=%s\n",
			h.Name, h.Username, h.Addr, h.Port, h.Group, tags, ro, h.LastStatus)
	}
	if len(hosts) == 0 {
		b.WriteString("（尚未添加主机）\n")
	}
	b.WriteString("\n当前时间：" + time.Now().Format("2006-01-02 15:04:05 MST") + "\n")
	custom := e.db.Setting("ai.system_prompt")
	if strings.TrimSpace(custom) != "" {
		b.WriteString("\n用户附加偏好：\n" + custom + "\n")
	}
	return b.String()
}

func toolDefs() []ToolDef {
	hostProp := map[string]any{"type": "string", "description": "主机名称或 id（先用 list_hosts 查看）"}
	return []ToolDef{
		{Name: "list_hosts", Description: "列出 assh 中保存的所有服务器及其状态。返回值不含凭据。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
		{Name: "probe_host", Description: "采集一台服务器的系统信息、负载、内存、磁盘、IP、docker/systemd 可用性。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"host": hostProp}, "required": []string{"host"}}},
		{Name: "run_command", Description: "在服务器上执行一条 shell 命令并返回退出码与输出。破坏性命令会等待用户审批。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{
				"host":            hostProp,
				"command":         map[string]any{"type": "string", "description": "要执行的命令"},
				"timeout_seconds": map[string]any{"type": "integer", "description": "超时秒数，默认 60，最大 300"},
			}, "required": []string{"host", "command"}}},
		{Name: "read_file", Description: "读取服务器上的一个文本文件（有大小限制）。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{
				"host": hostProp, "path": map[string]any{"type": "string"},
				"max_bytes": map[string]any{"type": "integer"},
			}, "required": []string{"host", "path"}}},
		{Name: "list_dir", Description: "列出服务器上的目录内容。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{
				"host": hostProp, "path": map[string]any{"type": "string"},
			}, "required": []string{"host", "path"}}},
		{Name: "service_action", Description: "查看或操作 systemd 服务。start/stop/restart/enable/disable 属于破坏性操作，需要审批。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{
				"host": hostProp, "service": map[string]any{"type": "string"},
				"action": map[string]any{"type": "string", "enum": []string{"status", "start", "stop", "restart", "reload", "enable", "disable"}},
			}, "required": []string{"host", "service", "action"}}},
		{Name: "slash_command", Description: "执行 assh 的 / 命令（/help /hosts /health /logs /ports /disk /docker /security /probe /run /service /history），用 @主机、@group:分组、@tag:标签、@all 指定服务器。确定性执行，不经过模型。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{
				"command": map[string]any{"type": "string", "description": "完整命令，例如 /health @web1 或 /run @all uptime"},
			}, "required": []string{"command"}}},
		{Name: "get_history", Description: "查看某台服务器最近执行过的命令历史。",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{
				"host": hostProp, "limit": map[string]any{"type": "integer"},
			}, "required": []string{"host"}}},
	}
}

// Tools exposes the same definitions the chat model sees, for the CLI and the
// MCP server.
func (e *Engine) Tools() []ToolDef { return e.tools() }

// pluginToolPrefix keeps plugin tool names independent from built-ins. Tool
// names are flattened because both OpenAI and Anthropic expect plain names.
const pluginToolPrefix = "plugin__"

func pluginToolName(pluginID, tool string) string {
	clean := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r == '_' || r == '-' || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	return pluginToolPrefix + clean(pluginID) + "__" + clean(tool)
}

func splitPluginTool(name string) (pluginID, tool string, ok bool) {
	if !strings.HasPrefix(name, pluginToolPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(name, pluginToolPrefix)
	i := strings.Index(rest, "__")
	if i <= 0 || i+2 >= len(rest) {
		return "", "", false
	}
	return rest[:i], rest[i+2:], true
}

// tools is the model-facing tool list: built-ins first, then tools exposed by
// enabled local plugins. A plugin that fails to load is silently skipped.
func (e *Engine) tools() []ToolDef {
	defs := toolDefs()
	if e.plugins == nil {
		return defs
	}
	for _, mf := range e.plugins.Discover() {
		if mf.Error != "" || !e.db.PluginEnabled(mf.ID, true) {
			continue
		}
		for _, t := range mf.Tools {
			if strings.TrimSpace(t.Name) == "" {
				continue
			}
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			desc := strings.TrimSpace(t.Description)
			if desc == "" {
				desc = "调用插件 " + mf.Name + " 的工具 " + t.Name
			}
			defs = append(defs, ToolDef{
				Name:        pluginToolName(mf.ID, t.Name),
				Description: desc + "（插件：" + mf.Name + "，风险：" + pluginRisk(mf, t.Name) + "）",
				Parameters:  params,
			})
		}
	}
	return defs
}

func pluginRisk(mf *plugin.Manifest, toolName string) string {
	for _, t := range mf.Tools {
		if t.Name == toolName {
			if strings.TrimSpace(t.Risk) == "" {
				return "safe"
			}
			return strings.ToLower(strings.TrimSpace(t.Risk))
		}
	}
	// Undeclared tools are not safe by default.
	return "destructive"
}

// CallTool runs one tool with the same redaction, policy and approval rules as
// a chat turn. It is used by MCP and `assh tool`.
func (e *Engine) CallTool(ctx context.Context, name, argsJSON string, opt ChatOptions) (string, map[string]any) {
	if opt.Emit == nil {
		opt.Emit = func(string, any) {}
	}
	if opt.Actor == "" {
		opt.Actor = "cli"
	}
	out, step := e.runTool(ctx, name, argsJSON, opt)
	red := e.redact.RedactForced(out)
	return red.Text, step
}

func (e *Engine) findHost(s string) (store.Host, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return store.Host{}, errors.New("缺少 host 参数")
	}
	if h, err := e.db.Host(s); err == nil {
		return h, nil
	}
	h, err := e.db.HostByName(s)
	if err != nil {
		return h, fmt.Errorf("找不到主机 %q（先用 list_hosts 确认）", s)
	}
	return h, nil
}

func (e *Engine) runTool(ctx context.Context, name, argsJSON string, opt ChatOptions) (string, map[string]any) {
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "参数不是合法 JSON: " + err.Error(), map[string]any{"name": name, "status": "error"}
	}
	str := func(k string) string {
		v, _ := args[k].(string)
		return strings.TrimSpace(v)
	}
	num := func(k string) int {
		switch v := args[k].(type) {
		case float64:
			return int(v)
		case json.Number:
			n, _ := v.Int64()
			return int(n)
		}
		return 0
	}
	switch name {
	case "slash_command":
		cmd := str("command")
		hosts, _ := e.db.Hosts()
		clean, ids, _ := ParseMentions(cmd, hosts)
		if parts := strings.Fields(clean); len(parts) > 0 && strings.HasPrefix(parts[0], "/") {
			cmd = clean
		}
		out, handled := e.runSlash(ctx, cmd, ids, opt)
		if !handled {
			out = "不是 / 命令，输入 /help 查看可用命令。"
		}
		return out, map[string]any{"name": name, "status": "success"}
	case "list_hosts":
		hosts, err := e.db.Hosts()
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		var lines []string
		for _, h := range hosts {
			lines = append(lines, fmt.Sprintf("%s\t%s@%s:%d\tgroup=%s\ttags=%s\treadOnly=%v\tstatus=%s",
				h.Name, h.Username, h.Addr, h.Port, h.Group, strings.Join(h.Tags, ","), h.ReadOnly, h.LastStatus))
		}
		return strings.Join(lines, "\n"), map[string]any{"name": name, "status": "success", "count": len(hosts)}
	case "probe_host":
		h, err := e.findHost(str("host"))
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		p, err := e.mgr.Probe(ctx, h)
		if err != nil {
			return "probe failed: " + err.Error(), map[string]any{"name": name, "host": h.Name, "status": "error"}
		}
		_ = e.db.HostStatus(h.ID, "online", 0)
		b, _ := json.Marshal(p)
		return string(b), map[string]any{"name": name, "host": h.Name, "status": "success"}
	case "run_command":
		h, err := e.findHost(str("host"))
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		cmd := str("command")
		if cmd == "" {
			return "command 不能为空", map[string]any{"name": name, "host": h.Name, "status": "error"}
		}
		timeout := time.Duration(num("timeout_seconds")) * time.Second
		if timeout <= 0 {
			timeout = 60 * time.Second
		}
		if timeout > 5*time.Minute {
			timeout = 5 * time.Minute
		}
		via := opt.Via
		if via == "" {
			via = "web"
		}
		return e.execute(ctx, h, cmd, timeout, opt, via)
	case "read_file":
		h, err := e.findHost(str("host"))
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		max := int64(num("max_bytes"))
		if max <= 0 || max > 4<<20 {
			max = 256 << 10
		}
		b, err := e.mgr.ReadFile(ctx, h, str("path"), max)
		if err != nil {
			return "read failed: " + err.Error(), map[string]any{"name": name, "host": h.Name, "path": str("path"), "status": "error"}
		}
		return string(b), map[string]any{"name": name, "host": h.Name, "path": str("path"), "status": "success"}
	case "list_dir":
		h, err := e.findHost(str("host"))
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		files, err := e.mgr.ListDir(ctx, h, str("path"))
		if err != nil {
			return "list failed: " + err.Error(), map[string]any{"name": name, "host": h.Name, "path": str("path"), "status": "error"}
		}
		var lines []string
		for _, f := range files {
			kind := "file"
			if f.Dir {
				kind = "dir"
			}
			lines = append(lines, fmt.Sprintf("%s\t%d\t%s\t%s", f.Name, f.Size, f.Mode, kind))
		}
		return strings.Join(lines, "\n"), map[string]any{"name": name, "host": h.Name, "path": str("path"), "status": "success", "count": len(files)}
	case "service_action":
		h, err := e.findHost(str("host"))
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		svc, action := str("service"), str("action")
		if !sshmgr.ValidServiceName(svc) {
			return "invalid service name", map[string]any{"name": name, "host": h.Name, "status": "error"}
		}
		switch action {
		case "status", "start", "stop", "restart", "reload", "enable", "disable":
		default:
			return "invalid service action", map[string]any{"name": name, "host": h.Name, "status": "error"}
		}
		if action == "status" {
			return e.execute(ctx, h, "systemctl status "+svc+" --no-pager", 30*time.Second, opt, "ai")
		}
		return e.execute(ctx, h, "systemctl "+action+" "+svc, 60*time.Second, opt, "ai")
	case "get_history":
		h, err := e.findHost(str("host"))
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		n := num("limit")
		if n <= 0 || n > 50 {
			n = 20
		}
		runs, _, err := e.db.Runs(store.RunFilter{HostID: h.ID, Limit: n})
		if err != nil {
			return err.Error(), map[string]any{"name": name, "status": "error"}
		}
		var lines []string
		for _, r := range runs {
			line := fmt.Sprintf("%s\t%s\texit=%d\t%s", r.StartedAt.Format("01-02 15:04"), r.Status, r.ExitCode, r.Command)
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n"), map[string]any{"name": name, "host": h.Name, "status": "success"}
	default:
		if id, toolName, ok := splitPluginTool(name); ok {
			return e.callPluginTool(ctx, id, toolName, args, opt, argsJSON)
		}
		return "unknown tool " + name, map[string]any{"name": name, "status": "error"}
	}
}

// callPluginTool executes a tool exposed by a local plugin. Plugins are
// ordinary processes, so a declared risk is enforced with the same approval
// gate as shell commands. Their stdout is masked before it reaches the model.
func (e *Engine) callPluginTool(ctx context.Context, id, toolName string, args map[string]any, opt ChatOptions, argsJSON string) (string, map[string]any) {
	if e.plugins == nil {
		return "插件系统未启用", map[string]any{"name": pluginToolName(id, toolName), "status": "error"}
	}
	mf, found := e.plugins.Get(id)
	if !found {
		return "找不到插件 " + id, map[string]any{"name": pluginToolName(id, toolName), "status": "error"}
	}
	if mf.Error != "" {
		return mf.Error, map[string]any{"name": pluginToolName(id, toolName), "status": "error"}
	}
	if !e.db.PluginEnabled(mf.ID, true) {
		return "插件已停用", map[string]any{"name": pluginToolName(id, toolName), "status": "denied"}
	}
	declared := false
	for _, t := range mf.Tools {
		if t.Name == toolName {
			declared = true
		}
	}
	if !declared {
		return "插件未声明工具 " + toolName, map[string]any{"name": pluginToolName(id, toolName), "status": "denied"}
	}
	risk := pluginRisk(mf, toolName)
	step := map[string]any{"name": "plugin:" + mf.Name + "/" + toolName, "plugin": mf.ID, "tool": toolName, "arguments": e.redact.RedactForced(argsJSON).Text, "risk": risk, "status": "running"}
	if risk != "safe" && e.db.Setting("security.readonly_all") == "true" {
		step["status"] = "denied"
		return "denied: global read-only mode blocks non-safe plugin tools", step
	}
	if (risk != "safe" || opt.ForceApprove) && !opt.AutoApprove {
		ap := &store.Approval{
			ID: util.ID("ap"), HostName: "插件 " + mf.Name,
			Command: "plugin " + mf.ID + "." + toolName + " " + e.redact.RedactForced(argsJSON).Text,
			Risk:    risk, Reason: "插件工具声明为 " + risk + "，需要人工确认", Actor: opt.Actor, Status: "pending",
		}
		_ = e.db.SaveApproval(ap)
		_ = e.db.Audit(&store.AuditEntry{Actor: opt.Actor, Action: "approval.requested", Detail: ap.Command, Risk: risk})
		opt.Emit("approval", ap)
		if opt.Approve == nil {
			step["status"] = "awaiting_approval"
			step["approvalId"] = ap.ID
			return "approval required: a human must approve this plugin tool call (approval id " + ap.ID + "). Do not retry automatically.", step
		}
		ok, err := opt.Approve(ctx, ap)
		if err != nil || !ok {
			_, _ = e.db.DecideApproval(ap.ID, "denied", "")
			opt.Emit("approval_decided", map[string]any{"id": ap.ID, "status": "denied"})
			step["status"] = "denied"
			step["approvalId"] = ap.ID
			return "the user denied this plugin tool call.", step
		}
		_, _ = e.db.DecideApproval(ap.ID, "approved", "")
		opt.Emit("approval_decided", map[string]any{"id": ap.ID, "status": "approved"})
	}
	res, err := e.plugins.Call(ctx, mf, toolName, args, []string{"ASSH_PLUGIN_ID=" + mf.ID, "ASSH_PLUGIN_TOOL=" + toolName})
	if err != nil {
		step["status"] = "error"
		step["reason"] = err.Error()
		return "plugin call failed: " + err.Error(), step
	}
	step["status"] = "success"
	content := res.Content
	if strings.TrimSpace(content) == "" && res.Data != nil {
		if b, err := json.Marshal(res.Data); err == nil {
			content = string(b)
		}
	}
	return content, step
}

func (e *Engine) execute(ctx context.Context, h store.Host, command string, timeout time.Duration, opt ChatOptions, via string) (string, map[string]any) {
	// Records (step, approval, run, audit) keep the redacted form; only the
	// SSH session sees a restored secret.
	record := e.redact.RedactForced(command).Text
	step := map[string]any{"name": "run_command", "host": h.Name, "hostId": h.ID, "command": record, "status": "running"}
	v := policy.Classify(command)
	step["risk"] = string(v.Level)
	if e.db.Setting("security.readonly_all") == "true" && !policy.AllowedOnReadOnly(v.Level) {
		step["status"] = "denied"
		step["reason"] = "全局只读模式"
		return "denied: global read-only mode, only safe diagnostic commands are allowed", step
	}
	if h.ReadOnly && !policy.AllowedOnReadOnly(v.Level) {
		step["status"] = "denied"
		step["reason"] = "该主机是只读模式"
		return "denied: this host is read-only, only safe diagnostic commands are allowed", step
	}
	if policy.NeedsApproval(v.Level) || opt.ForceApprove {
		// Caution is intentionally gated too: installs, redirects and
		// unlisted writers deserve a human's eyes. Safe diagnostics flow.
		if !opt.AutoApprove {
			ap := &store.Approval{
				ID: util.ID("ap"), HostID: h.ID, HostName: h.Name, Command: record,
				Risk: string(v.Level), Reason: v.Reason, Actor: opt.Actor, Status: "pending",
			}
			_ = e.db.SaveApproval(ap)
			_ = e.db.Audit(&store.AuditEntry{Actor: opt.Actor, Action: "approval.requested", HostID: h.ID, Detail: record, Risk: string(v.Level)})
			opt.Emit("approval", ap)
			if opt.Approve == nil {
				step["status"] = "awaiting_approval"
				step["approvalId"] = ap.ID
				return fmt.Sprintf("approval required: a human must approve this %s command in the assh web UI (approval id %s). Do not retry automatically.", v.Level, ap.ID), step
			}
			ok, err := opt.Approve(ctx, ap)
			if err != nil || !ok {
				_, _ = e.db.DecideApproval(ap.ID, "denied", "")
				opt.Emit("approval_decided", map[string]any{"id": ap.ID, "status": "denied"})
				step["status"] = "denied"
				step["approvalId"] = ap.ID
				return "the user denied this command; do not retry it without asking.", step
			}
			_, _ = e.db.DecideApproval(ap.ID, "approved", "")
			opt.Emit("approval_decided", map[string]any{"id": ap.ID, "status": "approved"})
			ap.Status = "approved"
		}
	}
	run := &store.Run{ID: util.ID("run"), HostID: h.ID, HostName: h.Name, Command: record,
		Via: via, Risk: string(v.Level), Actor: opt.Actor, Status: "running", StartedAt: time.Now().UTC()}
	_ = e.db.SaveRun(run)
	step["runId"] = run.ID
	step["status"] = "running"
	opt.Emit("run_start", run)
	res, err := e.mgr.Exec(ctx, h, command, timeout, func(stream, chunk string) {
		opt.Emit("run_output", map[string]any{"runId": run.ID, "stream": stream, "chunk": chunk})
	})
	run.Stdout, run.Stderr, run.ExitCode = res.Stdout, res.Stderr, res.ExitCode
	run.Truncated, run.DurationMS = res.Truncated, res.Duration.Milliseconds()
	run.FinishedAt = time.Now().UTC()
	switch {
	case res.TimedOut:
		run.Status = "timeout"
	case err != nil:
		run.Status = "error"
	case res.ExitCode != 0:
		run.Status = "failed"
	default:
		run.Status = "success"
	}
	_ = e.db.SaveRun(run)
	if err == nil {
		_ = e.db.HostStatus(h.ID, "online", res.Duration.Milliseconds())
	} else {
		_ = e.db.HostStatus(h.ID, "offline", 0)
	}
	_ = e.db.Audit(&store.AuditEntry{Actor: opt.Actor, Action: "run", HostID: h.ID, Detail: record, Risk: string(v.Level)})
	step["status"] = run.Status
	step["exitCode"] = run.ExitCode
	step["durationMs"] = run.DurationMS
	step["runId"] = run.ID
	preview := res.Stdout
	if len(preview) > 800 {
		preview = util.Truncate(preview, 800)
	}
	step["preview"] = preview
	combined := res.Stdout
	if res.Stderr != "" {
		if combined != "" {
			combined += "\n"
		}
		combined += "[stderr] " + res.Stderr
	}
	combined = util.Truncate(combined, 20000)
	out := fmt.Sprintf("exit=%d status=%s run=%s\n%s", res.ExitCode, run.Status, run.ID, combined)
	if err != nil && res.ExitCode < 0 {
		out += "\n[error] " + err.Error()
	}
	return out, step
}

// TestConnection sends a minimal "hello" turn through the configured
// provider to verify protocol, endpoint, key and model actually work
// together. It bypasses chat history, tools and redaction records.
func (e *Engine) TestConnection(ctx context.Context, override *Provider) (map[string]any, error) {
	p, err := e.provider()
	if err != nil {
		return nil, err
	}
	if override != nil {
		if override.Protocol != "" {
			p.Protocol = override.Protocol
		}
		if override.BaseURL != "" {
			p.BaseURL = override.BaseURL
		}
		if override.Model != "" {
			p.Model = override.Model
		}
		if override.APIKey != "" {
			p.APIKey = override.APIKey
		}
	}
	if p.Model == "" {
		return nil, errors.New("尚未选择模型")
	}
	p.MaxTokens = 64
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	start := time.Now()
	turn, err := p.Stream(ctx, []Message{
		{Role: "system", Content: "You are a connectivity test. Reply with one short greeting."},
		{Role: "user", Content: "hello"},
	}, nil, nil)
	if err != nil {
		return nil, err
	}
	reply := strings.TrimSpace(turn.Content)
	if reply == "" {
		return nil, errors.New("模型没有返回文本（协议或模型不匹配？）")
	}
	return map[string]any{
		"ok": true, "protocol": p.Protocol, "model": p.Model,
		"reply":       util.Truncate(reply, 200),
		"latencyMs":   time.Since(start).Milliseconds(),
		"inputTokens": turn.PromptTok, "outputTokens": turn.OutputTok,
	}, nil
}

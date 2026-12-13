package server

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/guaixian/assh/internal/ai"
	"github.com/guaixian/assh/internal/redact"
	"github.com/guaixian/assh/internal/store"
	"github.com/guaixian/assh/internal/util"
)

// The gateway is a small OpenAI-compatible door in front of the provider the
// user configured. Agents and editors can point at it; keys stay here, and
// every message is masked before it leaves the machine. This is the same idea
// as magpie's gateway page, with assh's local policy in the path.

type gwCall struct {
	ID         string         `json:"id"`
	At         time.Time      `json:"at"`
	Agent      string         `json:"agent"`
	Model      string         `json:"model"`
	Account    string         `json:"account"`
	AccountID  string         `json:"accountId"`
	Group      string         `json:"group"`
	Session    string         `json:"session"`
	Status     string         `json:"status"`
	In         int            `json:"in"`
	Out        int            `json:"out"`
	MS         int64          `json:"ms"`
	TTFT       int64          `json:"ttftMs"`
	Speed      float64        `json:"speed"`
	Cache      float64        `json:"cache"`
	ToolResult bool           `json:"toolResult"`
	Prompt     string         `json:"prompt"`
	Reply      string         `json:"reply"`
	Masked     int            `json:"masked"`
	Kinds      []string       `json:"kinds"`
	Trace      []ai.TraceStep `json:"trace"`
}

type maskEvent struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Route string    `json:"route"`
	Model string    `json:"model"`
	Count int       `json:"count"`
	Kinds []string  `json:"kinds"`
}

func kindsOf(hits []redact.Hit) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, h := range hits {
		if h.Kind == "" || seen[h.Kind] {
			continue
		}
		seen[h.Kind] = true
		out = append(out, h.Kind)
	}
	return out
}

func (s *Server) recordMask(route, model string, count int, hits []redact.Hit) {
	if count <= 0 {
		return
	}
	ev := maskEvent{ID: util.ID("mask"), At: time.Now().UTC(), Route: route, Model: model, Count: count, Kinds: kindsOf(hits)}
	s.gwMu.Lock()
	s.maskLog = append([]maskEvent{ev}, s.maskLog...)
	if len(s.maskLog) > 120 {
		s.maskLog = s.maskLog[:120]
	}
	s.gwMu.Unlock()
	s.Hub.Publish("mask_recorded", ev)
}

func (s *Server) maskEvents() []maskEvent {
	s.gwMu.Lock()
	defer s.gwMu.Unlock()
	return append([]maskEvent(nil), s.maskLog...)
}

func (s *Server) gwCallsList() []gwCall {
	s.gwMu.Lock()
	defer s.gwMu.Unlock()
	return append([]gwCall(nil), s.gwCalls...)
}

func (s *Server) gatewayStatus(w http.ResponseWriter, r *http.Request) {
	st := s.AI.Settings()
	calls := s.gwCallsList()
	writeJSON(w, 200, map[string]any{
		"url":        s.baseURLHint() + "/v1",
		"token":      s.Token,
		"configured": strings.TrimSpace(st.Model) != "",
		"model":      st.Model,
		"protocol":   st.Protocol,
		"keySet":     st.APIKeySet,
		"noAuth":     s.NoAuth,
		"calls":      calls,
		"accounts":   s.AI.AccountViews(),
		"usage":      s.DB.Setting("ai.tokens"),
	})
}

func (s *Server) gatewayClear(w http.ResponseWriter, r *http.Request) {
	s.gwMu.Lock()
	s.gwCalls = nil
	s.gwMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) gatewayAuthed(r *http.Request) bool {
	if s.authed(r) {
		return true
	}
	if k := r.Header.Get("x-api-key"); k != "" && s.tokenOK(k) {
		return true
	}
	return false
}

func (s *Server) gatewayModels(w http.ResponseWriter, r *http.Request) {
	if !s.gatewayAuthed(r) {
		writeErr(w, http.StatusUnauthorized, "需要网关密钥")
		return
	}
	st := s.AI.Settings()
	data := []map[string]any{}
	seen := map[string]bool{}
	for _, a := range s.AI.AccountViews() {
		m := strings.TrimSpace(a.Model)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		owner := a.Name
		if owner == "" {
			owner = "assh"
		}
		data = append(data, map[string]any{"id": m, "object": "model", "owned_by": owner})
	}
	if len(data) == 0 && strings.TrimSpace(st.Model) != "" {
		data = append(data, map[string]any{"id": st.Model, "object": "model", "owned_by": "assh"})
	}
	writeJSON(w, 200, map[string]any{"object": "list", "data": data})
}

func (s *Server) gatewayChat(w http.ResponseWriter, r *http.Request) {
	if !s.gatewayAuthed(r) {
		writeErr(w, http.StatusUnauthorized, "需要网关密钥")
		return
	}
	var in struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if len(in.Messages) == 0 {
		writeErr(w, 400, "messages 不能为空")
		return
	}
	agent := strings.TrimSpace(r.Header.Get("X-Assh-Agent"))
	if agent == "" {
		agent = "OpenAI 客户端"
	}
	requested := strings.TrimSpace(in.Model)
	session := strings.TrimSpace(r.Header.Get("X-Assh-Session"))
	if session == "" {
		session = strings.TrimSpace(r.Header.Get("X-Session-Id"))
	}
	if session == "" {
		h := sha1.Sum([]byte(in.Messages[0].Role + "\x00" + messageText(in.Messages[0].Content)))
		session = hex.EncodeToString(h[:6])
	}
	toolResult := in.Messages[len(in.Messages)-1].Role == "tool"

	start := time.Now()
	msgs := make([]ai.Message, 0, len(in.Messages))
	masked := 0
	var hits []redact.Hit
	for _, m := range in.Messages {
		text := messageText(m.Content)
		red := s.Redact.RedactForced(text)
		masked += red.Count
		hits = append(hits, red.Hits...)
		msgs = append(msgs, ai.Message{Role: m.Role, Content: red.Text})
	}
	if masked > 0 {
		s.recordMask("本地网关", requested, masked, hits)
	}
	call := gwCall{ID: util.ID("gw"), At: time.Now().UTC(), Agent: agent, Model: requested,
		Session: session, ToolResult: toolResult, Masked: masked, Kinds: kindsOf(hits)}
	if call.Model == "" {
		if views := s.AI.AccountViews(); len(views) > 0 {
			call.Model = views[0].Model
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			call.Prompt = clip(msgs[i].Content, 600)
			break
		}
	}

	var (
		p     ai.Provider
		acct  store.AIAccount
		steps []ai.TraceStep
		turn  ai.Turn
		err   error
		wrote bool
		first time.Time
	)
	flusher, _ := w.(http.Flusher)
	tried := map[string]bool{}
	writeSSEHead := func() {
		if wrote || !in.Stream {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		wrote = true
		writeGWSSE(w, map[string]any{
			"id": call.ID, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": p.Model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": ""}, "finish_reason": nil}},
		})
		if flusher != nil {
			flusher.Flush()
		}
	}
	for attempt := 0; attempt < 3; attempt++ {
		var next []ai.TraceStep
		p, acct, next, err = s.AI.SelectAccount(requested, session, toolResult)
		if err != nil {
			break
		}
		steps = next
		if acct.ID != "" && tried[acct.ID] {
			break
		}
		if acct.ID != "" {
			tried[acct.ID] = true
		}
		if requested != "" {
			p.Model = requested
		}
		if strings.TrimSpace(p.Model) == "" {
			err = fmt.Errorf("请先在设置中填写 AI 模型")
			break
		}
		call.Account, call.AccountID, call.Group = acct.Name, acct.ID, acct.Group
		if call.Group == "" {
			call.Group = p.Model
		}
		turn, err = p.Stream(r.Context(), msgs, nil, func(delta string) {
			if first.IsZero() {
				first = time.Now()
			}
			if !in.Stream {
				return
			}
			writeSSEHead()
			if delta == "" {
				return
			}
			writeGWSSE(w, map[string]any{
				"id": call.ID, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": p.Model,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": delta}, "finish_reason": nil}},
			})
			if flusher != nil {
				flusher.Flush()
			}
		})
		if err == nil {
			break
		}
		// A failure before any byte reached the client may be retried on the
		// next account; one after the stream started can only be reported.
		cooldown := 5 * time.Minute
		if strings.Contains(err.Error(), "429") || strings.Contains(strings.ToLower(err.Error()), "rate") {
			cooldown = 10 * time.Minute
		}
		s.AI.RecordAccountFailure(acct.ID, err.Error(), cooldown)
		steps = append(steps, ai.TraceStep{Kind: "rest", Text: fmt.Sprintf("%s 失败（%s），休息 %s；换下一个账号。", acct.Name, shortErr(err.Error()), leftCN(cooldown))})
		if wrote {
			break
		}
	}
	if err != nil {
		call.Status = "error"
		call.MS = time.Since(start).Milliseconds()
		call.Trace = steps
		s.pushGwCall(call)
		if wrote {
			writeGWSSE(w, map[string]any{"error": map[string]any{"message": err.Error(), "type": "upstream_error"}})
			fmt.Fprint(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		writeErr(w, 502, err.Error())
		return
	}

	text := s.Redact.Restore(turn.Content)
	call.Reply = clip(text, 600)
	call.Status = "success"
	call.In, call.Out = turn.PromptTok, turn.OutputTok
	call.MS = time.Since(start).Milliseconds()
	if !first.IsZero() {
		call.TTFT = first.Sub(start).Milliseconds()
	}
	if call.MS > 0 {
		call.Speed = float64(call.Out) / (float64(call.MS) / 1000)
	}
	call.Cache = -1
	if turn.PromptTok > 0 && turn.CachedTok > 0 {
		call.Cache = float64(turn.CachedTok) / float64(turn.PromptTok)
	}
	if call.Account == "" {
		call.Account = "默认账号"
	}
	steps = append(steps, completionStep(call))
	call.Trace = steps
	s.AI.RecordAccountSuccess(acct.ID, int64(turn.PromptTok+turn.OutputTok))
	s.AI.RememberSession(session, acct.ID)
	s.pushGwCall(call)

	if in.Stream {
		writeSSEHead()
		writeGWSSE(w, map[string]any{
			"id": call.ID, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": p.Model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		})
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	writeJSON(w, 200, map[string]any{
		"id": call.ID, "object": "chat.completion", "created": time.Now().Unix(), "model": p.Model,
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": turn.PromptTok, "completion_tokens": turn.OutputTok, "total_tokens": turn.PromptTok + turn.OutputTok},
	})
}

func completionStep(c gwCall) ai.TraceStep {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s) 用 %s 完成回答 · %s token", c.Account, c.Model, durCN(c.MS), tokCN(c.In+c.Out))
	if c.TTFT > 0 && c.TTFT < c.MS {
		fmt.Fprintf(&b, " · %s 后出首字", durCN(c.TTFT))
	}
	if c.Speed > 0 {
		fmt.Fprintf(&b, " · %.0f token/秒", c.Speed)
	}
	if c.Cache >= 0 {
		fmt.Fprintf(&b, " · 请求缓存命中率 %.2f%%", c.Cache*100)
	} else {
		b.WriteString(" · 缓存命中率未知")
	}
	b.WriteString("。")
	return ai.TraceStep{Kind: "chosen", Text: b.String()}
}

func durCN(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d 毫秒", ms)
	}
	return fmt.Sprintf("%.1f 秒", float64(ms)/1000)
}

func tokCN(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

func leftCN(d time.Duration) string {
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h > 0 {
		return fmt.Sprintf("%d 小时 %d 分钟", h, m)
	}
	return fmt.Sprintf("%d 分钟", m)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func shortErr(s string) string {
	if len([]rune(s)) > 48 {
		return string([]rune(s)[:48]) + "…"
	}
	return s
}

func (s *Server) pushGwCall(c gwCall) {
	s.gwMu.Lock()
	s.gwCalls = append([]gwCall{c}, s.gwCalls...)
	if len(s.gwCalls) > 40 {
		s.gwCalls = s.gwCalls[:40]
	}
	s.gwMu.Unlock()
	s.Hub.Publish("gateway_call", c)
}

func writeGWSSE(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(w, "data: %s\n\n", b)
}

// OpenAI clients send content as a string or as an array of typed parts.
func messageText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return string(raw)
}

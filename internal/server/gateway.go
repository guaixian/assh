package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/guaixian/assh/internal/ai"
	"github.com/guaixian/assh/internal/redact"
	"github.com/guaixian/assh/internal/util"
)

// The gateway is a small OpenAI-compatible door in front of the provider the
// user configured. Agents and editors can point at it; keys stay here, and
// every message is masked before it leaves the machine. This is the same idea
// as magpie's gateway page, with assh's local policy in the path.

type gwCall struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Agent  string    `json:"agent"`
	Model  string    `json:"model"`
	Status string    `json:"status"`
	In     int       `json:"in"`
	Out    int       `json:"out"`
	MS     int64     `json:"ms"`
	Masked int       `json:"masked"`
	Kinds  []string  `json:"kinds"`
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
	if strings.TrimSpace(st.Model) != "" {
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
	p, err := s.AI.Provider()
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if m := strings.TrimSpace(in.Model); m != "" {
		p.Model = m
	}
	if strings.TrimSpace(p.Model) == "" {
		writeErr(w, 400, "请先在设置中填写 AI 模型")
		return
	}
	agent := strings.TrimSpace(r.Header.Get("X-Assh-Agent"))
	if agent == "" {
		agent = "OpenAI 客户端"
	}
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
		s.recordMask("本地网关", p.Model, masked, hits)
	}
	turn, err := p.Stream(r.Context(), msgs, nil, nil)
	call := gwCall{ID: util.ID("gw"), At: time.Now().UTC(), Agent: agent, Model: p.Model, Masked: masked, Kinds: kindsOf(hits)}
	if err != nil {
		call.Status = "error"
		call.MS = time.Since(start).Milliseconds()
		s.pushGwCall(call)
		writeErr(w, 502, err.Error())
		return
	}
	text := s.Redact.Restore(turn.Content)
	call.Status = "success"
	call.In, call.Out = turn.PromptTok, turn.OutputTok
	call.MS = time.Since(start).Milliseconds()
	s.pushGwCall(call)
	id := util.ID("chatcmpl")
	if in.Stream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, _ := w.(http.Flusher)
		writeGWSSE(w, map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": p.Model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}},
		})
		writeGWSSE(w, map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": p.Model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		})
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	writeJSON(w, 200, map[string]any{
		"id": id, "object": "chat.completion", "created": time.Now().Unix(), "model": p.Model,
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": turn.PromptTok, "completion_tokens": turn.OutputTok, "total_tokens": turn.PromptTok + turn.OutputTok},
	})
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

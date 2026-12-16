package server

import (
	"net/http"
	"strings"

	"github.com/oulanxian/assh/internal/ai"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
)

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var req ai.ChatRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		writeErr(w, 400, "消息不能为空")
		return
	}
	sid := req.SessionID
	emit := func(kind string, data any) {
		// A single chat turn may create the session; keep every event
		// addressed so multiple browser tabs do not cross-render.
		name := "chat_" + kind
		switch kind {
		case "run_start", "run_output", "run_end", "approval", "hosts_changed", "masked":
			name = kind
		}
		if m, ok := data.(map[string]any); ok {
			if _, exists := m["sessionId"]; !exists && sid != "" {
				m["sessionId"] = sid
			}
			if kind == "session" {
				if v, ok := m["id"].(string); ok {
					sid = v
				}
			}
		}
		if kind == "masked" {
			if m, ok := data.(map[string]any); ok {
				count, _ := m["count"].(int)
				hits, _ := m["hits"].([]redact.Hit)
				sample, _ := m["text"].(string)
				s.recordMask("对话运维", s.AI.Settings().Model, sample, count, hits)
			}
		}
		s.Hub.Publish(name, data)
	}
	res, err := s.AI.Chat(r.Context(), req, ai.ChatOptions{
		Emit:        emit,
		Approve:     s.approvalForAI,
		Actor:       "human",
		Via:         "web",
		AutoApprove: s.autoApprove(),
	})
	if err != nil {
		s.audit(r, "human", "chat.error", "", err.Error(), "")
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "human", "chat", "", util.Truncate(req.Message, 200), "")
	writeJSON(w, 200, res)
}

func (s *Server) chatSessions(w http.ResponseWriter, r *http.Request) {
	x, err := s.DB.ChatSessions()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, x)
}

func (s *Server) newChatSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
	}
	_ = decode(r, &in)
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "新的运维对话"
	}
	c := &store.ChatSession{ID: util.ID("chat"), Title: util.Truncate(title, 48)}
	if err := s.DB.SaveChatSession(c); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) deleteChatSession(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.DeleteChatSession(r.PathValue("id")); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) chatMessages(w http.ResponseWriter, r *http.Request) {
	x, err := s.DB.ChatMessages(r.PathValue("id"))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Messages are stored redacted; restore placeholders for display only.
	for i := range x {
		x[i].Content = s.Redact.Restore(x[i].Content)
	}
	writeJSON(w, 200, x)
}

func (s *Server) aiSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.AI.Settings())
}

func (s *Server) saveAISettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ai.SettingsView
		APIKey *string `json:"apiKey"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if err := s.AI.SaveSettings(in.SettingsView, in.APIKey); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "human", "ai.settings", "", in.Model, "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "ai"})
	writeJSON(w, 200, s.AI.Settings())
}

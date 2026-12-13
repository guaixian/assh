package server

import (
	"net/http"

	"github.com/guaixian/assh/internal/ai"
)

func (s *Server) aiAccounts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.AI.AccountViews())
}

func (s *Server) saveAIAccount(w http.ResponseWriter, r *http.Request) {
	var in ai.AccountInput
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	v, err := s.AI.SaveAccount(in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "human", "ai.account.save", "", v.Name+" · "+v.Model, "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "ai"})
	writeJSON(w, 200, v)
}

func (s *Server) deleteAIAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.AI.DeleteAccount(id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "human", "ai.account.delete", "", id, "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "ai"})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) resetAIAccount(w http.ResponseWriter, r *http.Request) {
	if err := s.AI.ResetAccount(r.PathValue("id")); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.Hub.Publish("settings_changed", map[string]any{"section": "ai"})
	writeJSON(w, 200, map[string]any{"ok": true})
}

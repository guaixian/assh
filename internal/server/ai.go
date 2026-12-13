package server

import (
	"net/http"
	"strings"

	"github.com/guaixian/assh/internal/ai"
)

// aiModels asks the configured provider what models it serves, so the
// settings page can offer a list instead of making the reader type an id
// from memory. An empty key uses the one already saved on this machine.
func (s *Server) aiModels(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Protocol string `json:"protocol"`
		BaseURL  string `json:"baseUrl"`
		APIKey   string `json:"apiKey"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	key := strings.TrimSpace(in.APIKey)
	if key == "" {
		key = s.AI.SavedKey()
	}
	models, err := ai.FetchModels(in.Protocol, in.BaseURL, key)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

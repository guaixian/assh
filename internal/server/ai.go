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
		// The saved key may only go to the saved base URL. Sending it to a
		// caller-chosen URL would hand the credential to whoever asks.
		saved := strings.TrimRight(strings.TrimSpace(s.AI.Settings().BaseURL), "/")
		asked := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
		if asked != "" && asked != saved {
			writeErr(w, 400, "更换 Base URL 时请同时填写 API Key")
			return
		}
		key = s.AI.SavedKey()
	}
	models, err := ai.FetchModels(in.Protocol, in.BaseURL, key)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

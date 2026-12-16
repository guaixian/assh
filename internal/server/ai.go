package server

import (
	"net/http"
	"strings"

	"github.com/oulanxian/assh/internal/ai"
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

// aiTest sends a minimal "hello" through the (possibly just-saved) AI
// configuration so protocol/endpoint/key/model mismatches surface at
// setup time instead of on the first real chat.
func (s *Server) aiTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Protocol string `json:"protocol"`
		BaseURL  string `json:"baseUrl"`
		Model    string `json:"model"`
		APIKey   string `json:"apiKey"`
	}
	_ = decode(r, &in)
	key := strings.TrimSpace(in.APIKey)
	if key == "" && strings.TrimSpace(in.BaseURL) != "" {
		saved := strings.TrimRight(strings.TrimSpace(s.AI.Settings().BaseURL), "/")
		asked := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
		if asked != saved {
			writeErr(w, 400, "更换 Base URL 时请同时填写 API Key")
			return
		}
	}
	res, err := s.AI.TestConnection(r.Context(), &ai.Provider{
		Protocol: in.Protocol, BaseURL: in.BaseURL, Model: in.Model, APIKey: key,
	})
	if err != nil {
		writeErr(w, 502, "AI 测试失败: "+err.Error())
		return
	}
	s.audit(r, "human", "ai.test", "", res["model"].(string), "")
	writeJSON(w, 200, res)
}

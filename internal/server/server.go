package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/oulanxian/assh/internal/ai"
	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

type Server struct {
	DB         *store.Store
	V          *vault.Vault
	Redact     *redact.Engine
	Mgr        *sshmgr.Manager
	AI         *ai.Engine
	Plugins    *plugin.Manager
	Hub        *Hub
	Gate       *Gate
	PendingWeb *pendingWeb

	Token     string
	TokenFile string
	NoAuth    bool
	Version   string
	Started   time.Time
	DataDir   string
	BaseURL   string
	WebFS     fs.FS
	Web       http.Handler
	Logf      func(string, ...any)
	termMu    sync.Mutex
	terminals map[string]*termSession
	maskMu    sync.Mutex
	maskLog   []maskEvent
	router    http.Handler
}

type Deps struct {
	DB      *store.Store
	V       *vault.Vault
	Redact  *redact.Engine
	Mgr     *sshmgr.Manager
	AI      *ai.Engine
	Plugins *plugin.Manager
	WebFS   fs.FS
	Token   string
	// TokenFile, when set, is re-read on every auth check so
	// `assh token --rotate` takes effect on the running server.
	TokenFile string
	NoAuth    bool
	Version   string
	DataDir   string
}

func New(d Deps) *Server {
	s := &Server{
		DB: d.DB, V: d.V, Redact: d.Redact, Mgr: d.Mgr, AI: d.AI, Plugins: d.Plugins,
		Hub: NewHub(), Gate: NewGate(), PendingWeb: newPendingWeb(),
		Token: d.Token, TokenFile: d.TokenFile, NoAuth: d.NoAuth, Version: d.Version, Started: time.Now().UTC(),
		DataDir: d.DataDir, WebFS: d.WebFS, Logf: log.Printf, terminals: map[string]*termSession{},
	}
	s.Web = http.FileServer(http.FS(d.WebFS))
	s.router = s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	// Static shell. Its files carry no data; every /api call is guarded.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/") {
			http.NotFound(w, r)
			return
		}
		if v := r.URL.Query().Get("key"); v != "" {
			if s.tokenOK(v) {
				http.SetCookie(w, &http.Cookie{Name: "assh_session", Value: s.currentToken(), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
				q := r.URL.Query()
				q.Del("key")
				r.URL.RawQuery = q.Encode()
				http.Redirect(w, r, r.URL.RequestURI(), http.StatusFound)
				return
			}
			http.Error(w, "invalid access key", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			if _, err := fs.Stat(s.WebFS, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
				r.URL.Path = "/"
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		s.Web.ServeHTTP(w, r)
	})

	g := func(h http.HandlerFunc) http.HandlerFunc { return s.guard(h) }
	mux.HandleFunc("GET /api/state", g(s.state))
	mux.HandleFunc("GET /api/events", g(s.events))
	mux.HandleFunc("GET /api/hosts", g(s.listHosts))
	mux.HandleFunc("POST /api/hosts", g(s.createHost))
	mux.HandleFunc("PUT /api/hosts/{id}", g(s.updateHost))
	mux.HandleFunc("DELETE /api/hosts/{id}", g(s.deleteHost))
	mux.HandleFunc("POST /api/hosts/{id}/check", g(s.checkHost))
	mux.HandleFunc("POST /api/hosts/{id}/forget-key", g(s.forgetKey))
	mux.HandleFunc("POST /api/hosts/{id}/probe", g(s.probeHost))
	mux.HandleFunc("GET /api/hosts/{id}/processes", g(s.processes))
	mux.HandleFunc("GET /api/hosts/{id}/services", g(s.services))
	mux.HandleFunc("GET /api/hosts/{id}/services/logs", g(s.serviceLogs))
	mux.HandleFunc("POST /api/hosts/{id}/services/action", g(s.serviceAction))
	mux.HandleFunc("GET /api/hosts/{id}/containers", g(s.containers))
	mux.HandleFunc("GET /api/hosts/{id}/files", g(s.listFiles))
	mux.HandleFunc("GET /api/hosts/{id}/file", g(s.readFile))
	mux.HandleFunc("GET /api/hosts/{id}/download", g(s.downloadFile))
	mux.HandleFunc("POST /api/hosts/{id}/upload", g(s.uploadFile))
	mux.HandleFunc("POST /api/hosts/{id}/files/mkdir", g(s.mkdir))
	mux.HandleFunc("POST /api/hosts/{id}/files/rename", g(s.renameFile))
	mux.HandleFunc("POST /api/hosts/{id}/files/delete", g(s.deleteFile))
	mux.HandleFunc("POST /api/exec", g(s.execCommand))
	mux.HandleFunc("POST /api/batch-exec", g(s.batchExec))
	mux.HandleFunc("GET /api/runs", g(s.listRuns))
	mux.HandleFunc("GET /api/runs/{id}", g(s.getRun))
	mux.HandleFunc("DELETE /api/runs/{id}", g(s.deleteRun))
	mux.HandleFunc("GET /api/approvals", g(s.listApprovals))
	mux.HandleFunc("POST /api/approvals/{id}/approve", g(s.approve))
	mux.HandleFunc("POST /api/approvals/{id}/deny", g(s.deny))
	mux.HandleFunc("GET /api/audit", g(s.auditList))
	mux.HandleFunc("GET /api/ai/settings", g(s.aiSettings))
	mux.HandleFunc("PUT /api/ai/settings", g(s.saveAISettings))
	mux.HandleFunc("POST /api/ai/models", g(s.aiModels))
	mux.HandleFunc("POST /api/ai/test", g(s.aiTest))
	mux.HandleFunc("GET /api/chat/sessions", g(s.chatSessions))
	mux.HandleFunc("POST /api/chat/sessions", g(s.newChatSession))
	mux.HandleFunc("DELETE /api/chat/sessions/{id}", g(s.deleteChatSession))
	mux.HandleFunc("GET /api/chat/sessions/{id}/messages", g(s.chatMessages))
	mux.HandleFunc("POST /api/chat", g(s.chat))
	mux.HandleFunc("GET /api/masking", g(s.getMasking))
	mux.HandleFunc("PUT /api/masking", g(s.saveMasking))
	mux.HandleFunc("POST /api/masking/preview", g(s.previewMasking))
	mux.HandleFunc("GET /api/settings", g(s.getSettings))
	mux.HandleFunc("PUT /api/settings", g(s.saveSettings))
	mux.HandleFunc("GET /api/snippets", g(s.listSnippets))
	mux.HandleFunc("POST /api/snippets", g(s.saveSnippet))
	mux.HandleFunc("DELETE /api/snippets/{id}", g(s.deleteSnippet))
	mux.HandleFunc("POST /api/import/ssh-config", g(s.importSSHConfig))
	mux.HandleFunc("POST /api/hosts/{id}/terminal", g(s.openTerminal))
	mux.HandleFunc("/api/ws/terminal/{id}", g(s.terminalWS))
	mux.HandleFunc("GET /api/plugins", g(s.listPlugins))
	mux.HandleFunc("POST /api/plugins/{id}/toggle", g(s.togglePlugin))
	mux.HandleFunc("POST /api/plugins/{id}/call", g(s.callPlugin))
	mux.HandleFunc("GET /api/plugins/market", g(s.pluginMarket))
	mux.HandleFunc("POST /api/plugins/preview", g(s.previewPlugin))
	mux.HandleFunc("POST /api/plugins/install", g(s.installPlugin))
	mux.HandleFunc("DELETE /api/plugins/{id}", g(s.uninstallPlugin))
	mux.HandleFunc("GET /api/update/check", g(s.checkUpdate))
	mux.HandleFunc("POST /api/update/apply", g(s.applyUpdate))
	mux.HandleFunc("GET /api/export", g(s.exportData))
	return s.recover(mux)
}

func (s *Server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.NoAuth && !s.authed(r) {
			writeErr(w, http.StatusUnauthorized, "需要访问密钥")
			return
		}
		// CSRF: a page on another localhost port is same-site, so
		// SameSite=Strict does not stop it riding the session cookie.
		// Mutating requests authenticated by cookie (ambient authority)
		// must carry a same-origin Origin. Bearer requests are not
		// ambient and are exempt (CLI/curl send no Origin).
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.bearerAuthed(r) {
			if !sameOrigin(r) {
				writeErr(w, http.StatusForbidden, "跨站请求已被拒绝")
				return
			}
		}
		next(w, r)
	}
}

// sameOrigin checks Origin (falling back to Referer) against Host.
func sameOrigin(r *http.Request) bool {
	for _, h := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
		if h == "" {
			continue
		}
		u, err := url.Parse(h)
		return err == nil && u.Host == r.Host
	}
	return false
}

func (s *Server) bearerAuthed(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	return strings.HasPrefix(h, "Bearer ") && s.tokenOK(strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")))
}

func (s *Server) currentToken() string {
	if s.TokenFile != "" {
		if b, err := os.ReadFile(s.TokenFile); err == nil {
			if t := strings.TrimSpace(string(b)); len(t) >= 16 {
				return t
			}
		}
	}
	return s.Token
}

func (s *Server) tokenOK(v string) bool {
	tok := s.currentToken()
	return tok != "" && subtle.ConstantTimeCompare([]byte(v), []byte(tok)) == 1
}

func (s *Server) authed(r *http.Request) bool {
	if s.NoAuth {
		return true
	}
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") && s.tokenOK(strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))) {
		return true
	}
	if c, err := r.Cookie("assh_session"); err == nil && s.tokenOK(c.Value) {
		return true
	}
	return false
}

func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Logf("panic: %v", v)
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func decode(r *http.Request, v any) error {
	// Require JSON: a text/plain simple request is the CSRF vehicle, and
	// it must never reach a handler.
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return fmt.Errorf("Content-Type 必须是 application/json")
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	dec.UseNumber()
	return dec.Decode(v)
}

func (s *Server) audit(r *http.Request, actor, action, hostID, detail, risk string) {
	ip := ""
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		ip = h
	}
	_ = s.DB.Audit(&store.AuditEntry{Actor: actor, Action: action, HostID: hostID, Detail: detail, Risk: risk, IP: ip})
}

func (s *Server) view(h store.Host) store.HostView {
	v := store.HostView{Host: h}
	v.PasswordEnc, v.KeyPassEnc = "", ""
	v.HasPassword = h.PasswordEnc != ""
	v.HasKeyPass = h.KeyPassEnc != ""
	v.Online = h.LastStatus == "online" && time.Since(h.LastSeen) < 15*time.Minute
	return v
}

func (s *Server) hostViews() ([]store.HostView, error) {
	hosts, err := s.DB.Hosts()
	if err != nil {
		return nil, err
	}
	out := make([]store.HostView, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, s.view(h))
	}
	return out, nil
}

func (s *Server) hostByPath(r *http.Request) (store.Host, error) {
	id := r.PathValue("id")
	h, err := s.DB.Host(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return h, errors.New("服务器不存在")
		}
		return h, err
	}
	return h, nil
}

type stateResp struct {
	Hosts        []store.HostView `json:"hosts"`
	Stats        store.Stats      `json:"stats"`
	RecentRuns   []store.Run      `json:"recentRuns"`
	Approvals    []store.Approval `json:"approvals"`
	Snippets     []store.Snippet  `json:"snippets"`
	Server       store.ServerInfo `json:"server"`
	AIConfigured bool             `json:"aiConfigured"`
	AI           ai.SettingsView  `json:"ai"`
	Masking      redact.Options   `json:"masking"`
	MaskedCount  int              `json:"maskedCount"`
	ReadOnlyAll  bool             `json:"readOnlyAll"`
	ApprovalMode string           `json:"approvalMode"`
	Activity     []Event          `json:"activity"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.hostViews()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	stats, _ := s.DB.Stats()
	runs, _, _ := s.DB.Runs(store.RunFilter{Limit: 20})
	apps, _ := s.DB.Approvals("pending", 50)
	snippets, _ := s.DB.Snippets()
	roAll := s.DB.Setting("security.readonly_all") == "true"
	maskOn := s.DB.Setting("mask.enabled") != "false"
	info := store.ServerInfo{Version: s.Version, Started: s.Started, ReadOnly: roAll, Masking: maskOn}
	writeJSON(w, 200, stateResp{
		Hosts: hosts, Stats: stats, RecentRuns: runs, Approvals: apps, Snippets: snippets,
		Server: info, AIConfigured: s.AI.Configured(), AI: s.AI.Settings(),
		Masking: s.Redact.Options(), MaskedCount: s.Redact.Count(),
		ReadOnlyAll: roAll, ApprovalMode: s.approvalMode(), Activity: s.Hub.Recent(),
	})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	id, ch := s.Hub.Subscribe()
	defer s.Hub.Unsubscribe(id)
	// replay recent
	writeSSE(w, "hello", map[string]any{"ok": true, "version": s.Version})
	for _, ev := range s.Hub.Recent() {
		// Chat stream fragments must not replay: a reconnecting tab
		// would append them again and duplicate the bubble text.
		if ev.Type == "chat_delta" || ev.Type == "chat_tool_start" || ev.Type == "chat_tool_result" {
			continue
		}
		writeSSE(w, ev.Type, ev.Data)
	}
	fl.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			fl.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			writeSSE(w, ev.Type, ev.Data)
			fl.Flush()
		}
	}
}

func writeSSE(w io.Writer, event string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	_, _ = io.WriteString(w, "event: "+event+"\ndata: "+string(b)+"\n\n")
}

func (s *Server) exportData(w http.ResponseWriter, r *http.Request) {
	hosts, _ := s.DB.Hosts()
	for i := range hosts {
		hosts[i].PasswordEnc, hosts[i].KeyPassEnc = "", ""
	}
	runs, _, _ := s.DB.Runs(store.RunFilter{Limit: 500})
	audit, _ := s.DB.AuditList(1000)
	if hosts == nil {
		hosts = []store.Host{}
	}
	if runs == nil {
		runs = []store.Run{}
	}
	if audit == nil {
		audit = []store.AuditEntry{}
	}
	// Command output can contain secrets a command printed; mask it the
	// same way model-bound text is masked.
	for i := range runs {
		runs[i].Command = s.Redact.RedactForced(runs[i].Command).Text
		runs[i].Stdout = s.Redact.RedactForced(runs[i].Stdout).Text
		runs[i].Stderr = s.Redact.RedactForced(runs[i].Stderr).Text
	}
	for i := range audit {
		audit[i].Detail = s.Redact.RedactForced(audit[i].Detail).Text
	}
	writeJSON(w, 200, map[string]any{
		"exportedAt": time.Now().UTC(),
		"version":    s.Version,
		"hosts":      hosts,
		"runs":       runs,
		"audit":      audit,
		"note":       "stored credentials are never exported; command text and output are masked before export",
	})
}

func (s *Server) dataDir() string { return s.DataDir }

func (s *Server) baseURLHint() string {
	if s.BaseURL != "" {
		return s.BaseURL
	}
	return "http://127.0.0.1:3470"
}

func (s *Server) baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	u := url.URL{Scheme: scheme, Host: r.Host}
	return strings.TrimRight(u.String(), "/")
}

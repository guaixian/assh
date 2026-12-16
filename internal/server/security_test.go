package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/oulanxian/assh/internal/ai"
	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

const testToken = "0123456789abcdef0123456789abcdef"

func newTestServer(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "assh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v, err := vault.Open(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := redact.New(v, db)
	if err != nil {
		t.Fatal(err)
	}
	mgr := sshmgr.New(db, v, r)
	plugins := plugin.NewManager(filepath.Join(dir, "plugins"))
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{
		DB: db, V: v, Redact: r, Mgr: mgr, AI: ai.New(db, mgr, r, v, plugins),
		Plugins: plugins, WebFS: fstest.MapFS{"index.html": {Data: []byte("ok")}},
		Token: testToken, TokenFile: tokenFile, Version: "test", DataDir: dir,
	})
	return s, db, tokenFile
}

func doReq(s *Server, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:3470"+path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func cookie() map[string]string {
	return map[string]string{"Cookie": "assh_session=" + testToken, "Content-Type": "application/json"}
}

// A page on another localhost port is same-site; its cookie-riding POST
// must be refused for lack of a same-origin Origin.
func TestCSRFOriginRequiredForCookiePosts(t *testing.T) {
	s, _, _ := newTestServer(t)
	rec := doReq(s, "POST", "/api/hosts", `{"name":"x","addr":"10.0.0.1","username":"root"}`, cookie())
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site cookie POST = %d, want 403", rec.Code)
	}
	h := cookie()
	h["Origin"] = "http://127.0.0.1:3470"
	rec = doReq(s, "POST", "/api/hosts", `{"name":"x","addr":"10.0.0.1","username":"root"}`, h)
	if rec.Code == http.StatusForbidden {
		t.Fatalf("same-origin POST refused: %d %s", rec.Code, rec.Body)
	}
	// Bearer (CLI) needs no Origin.
	rec = doReq(s, "POST", "/api/hosts", `{"name":"y","addr":"10.0.0.2","username":"root"}`,
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
		t.Fatalf("bearer POST = %d %s", rec.Code, rec.Body)
	}
}

// approved:true from the client must not skip the approval queue.
func TestClientApprovedFlagIgnored(t *testing.T) {
	s, db, _ := newTestServer(t)
	h := &store.Host{ID: "h1", Name: "prod", Addr: "127.0.0.1", Port: 1, Username: "root"}
	if err := db.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	rec := doReq(s, "POST", "/api/exec", `{"hostId":"h1","command":"systemctl restart nginx","approved":true}`,
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if !strings.Contains(rec.Body.String(), "approval") {
		t.Fatalf("caution command with approved:true did not queue approval: %d %s", rec.Code, rec.Body)
	}
}

// Approving after the host became read-only must not execute.
func TestApproveAfterReadOnlyRefused(t *testing.T) {
	s, db, _ := newTestServer(t)
	h := &store.Host{ID: "h1", Name: "prod", Addr: "127.0.0.1", Port: 1, Username: "root"}
	if err := db.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	auth := map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"}
	rec := doReq(s, "POST", "/api/exec", `{"hostId":"h1","command":"rm -rf /tmp/x"}`, auth)
	body := rec.Body.String()
	i := strings.Index(body, `"id":"`)
	if i < 0 {
		t.Fatalf("no approval id in %s", body)
	}
	apID := body[i+6:]
	apID = apID[:strings.Index(apID, `"`)]
	h.ReadOnly = true
	if err := db.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	rec = doReq(s, "POST", "/api/approvals/"+apID+"/approve", `{}`, auth)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("approve on read-only host = %d %s, want 403", rec.Code, rec.Body)
	}
}

// service name injection must be rejected before it reaches a shell.
func TestServiceActionInjectionRefused(t *testing.T) {
	s, db, _ := newTestServer(t)
	h := &store.Host{ID: "h1", Name: "prod", Addr: "127.0.0.1", Port: 1, Username: "root"}
	if err := db.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	rec := doReq(s, "POST", "/api/hosts/h1/services/action", `{"service":"nginx; reboot","action":"status"}`,
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("injected service = %d %s, want 400", rec.Code, rec.Body)
	}
}

// Rotating the token file takes effect on the running server.
func TestTokenRotationEffective(t *testing.T) {
	s, _, tokenFile := newTestServer(t)
	newTok := "fedcba9876543210fedcba9876543210"
	if err := os.WriteFile(tokenFile, []byte(newTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := doReq(s, "GET", "/api/state", "", map[string]string{"Authorization": "Bearer " + testToken})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token still works after rotation: %d", rec.Code)
	}
	rec = doReq(s, "GET", "/api/state", "", map[string]string{"Authorization": "Bearer " + newTok})
	if rec.Code != http.StatusOK {
		t.Fatalf("new token rejected after rotation: %d %s", rec.Code, rec.Body)
	}
}

// The saved AI key must not be sent to a caller-chosen base URL.
func TestAIModelsSavedKeyNotSentElsewhere(t *testing.T) {
	s, db, _ := newTestServer(t)
	enc, err := s.V.Encrypt("sk-savedkeyvalue123456")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSettings(map[string]string{"ai.api_key_enc": enc, "ai.base_url": "https://api.example.com/v1"}); err != nil {
		t.Fatal(err)
	}
	rec := doReq(s, "POST", "/api/ai/models", `{"protocol":"openai","baseUrl":"https://attacker.example/v1","apiKey":""}`,
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("saved key to foreign base URL = %d %s, want 400", rec.Code, rec.Body)
	}
}

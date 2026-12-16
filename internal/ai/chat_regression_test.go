package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

// Gateway that streams a long reply, then a tool call, then a short
// final fragment — the shape that used to truncate the visible reply.
func TestChatKeepsFullStreamedReplyAndTestConnection(t *testing.T) {
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		w.Header().Set("Content-Type", "text/event-stream")
		switch round {
		case 1: // hello test
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello!\"}}]}\n\ndata: [DONE]\n\n")
		case 2: // long prose + tool call
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"我先检查一下服务器状态，\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"请稍等。\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"list_hosts\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		default: // short final fragment
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"完成。\"}}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := vault.Open(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	red, err := redact.New(v, db)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := v.Encrypt("sk-test")
	db.SetSetting("ai.protocol", "openai")
	db.SetSetting("ai.base_url", srv.URL+"/v1")
	db.SetSetting("ai.model", "test-model")
	db.SetSetting("ai.api_key_enc", enc)
	e := New(db, sshmgr.New(db, v, red), red, v, plugin.NewManager(filepath.Join(dir, "plugins")))

	res, err := e.TestConnection(context.Background(), nil)
	if err != nil || res["reply"] != "Hello!" {
		t.Fatalf("test connection: %v %+v", err, res)
	}
	chat, err := e.Chat(context.Background(), ChatRequest{Message: "检查服务器"}, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"我先检查一下服务器状态", "请稍等", "完成"} {
		if !strings.Contains(chat.Message, want) {
			t.Errorf("reply truncated, missing %q in %q", want, chat.Message)
		}
	}
}

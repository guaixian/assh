package sshmgr_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
	"golang.org/x/crypto/ssh"
)

// fakeSSH is a minimal in-process SSH server: it answers exec with a marker
// and starts a shell that prints a marker. It exists so the manager's capture
// and PTY paths are exercised against real protocol traffic, not a mock.
func fakeSSH(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(nc, cfg)
		}
	}()
	return ln.Addr().String()
}

func serveConn(nc net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			_ = nch.Reject(ssh.UnknownChannelType, "only sessions")
			continue
		}
		ch, rq, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for r := range rq {
				switch r.Type {
				case "exec":
					_, _ = fmt.Fprintf(ch, "ran:%s\n", strings.TrimSpace(string(r.Payload[4:])))
					_ = r.Reply(true, nil)
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					return
				case "shell":
					_ = r.Reply(true, nil)
					_, _ = io.WriteString(ch, "assh-terminal-ok\n")
					_, _ = io.Copy(ch, ch)
					return
				default:
					_ = r.Reply(true, nil)
				}
			}
		}()
	}
}

func newManager(t *testing.T) (*sshmgr.Manager, *store.Store, *vault.Vault) {
	t.Helper()
	dir := t.TempDir()
	v, err := vault.Open(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "assh.db"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := redact.New(v, db)
	if err != nil {
		t.Fatal(err)
	}
	m := sshmgr.New(db, v, r)
	t.Cleanup(m.Close)
	return m, db, v
}

func testHost(t *testing.T, db *store.Store, v *vault.Vault, addr string) store.Host {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	var p int
	_, _ = fmt.Sscanf(port, "%d", &p)
	enc, err := v.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	h := store.Host{
		ID: "host_test", Name: "fake", Addr: host, Port: p,
		Username: "tester", AuthType: "password", PasswordEnc: enc, UpdatedAt: time.Now().UTC(),
	}
	if err := db.SaveHost(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestExecCapturesOutput(t *testing.T) {
	addr := fakeSSH(t)
	m, db, v := newManager(t)
	h := testHost(t, db, v, addr)

	res, err := m.Exec(context.Background(), h, "echo hi", 5*time.Second, nil)
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "ran:echo hi") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
}

func TestExecTimesOutWhenPeerStalls(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Accept TCP but never speak SSH. The handshake must not hang past
			// the context deadline.
			_ = c
		}
	}()
	m, db, v := newManager(t)
	h := testHost(t, db, v, ln.Addr().String())
	start := time.Now()
	_, err = m.Exec(context.Background(), h, "id", 2*time.Second, nil)
	if err == nil {
		t.Fatal("expected handshake failure")
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("handshake took %s, expected bounded timeout", d)
	}
}

func TestOpenTerminalShell(t *testing.T) {
	addr := fakeSSH(t)
	m, db, v := newManager(t)
	h := testHost(t, db, v, addr)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	term, err := m.OpenTerminal(ctx, h, 80, 24)
	if err != nil {
		t.Fatalf("open terminal: %v", err)
	}
	defer term.Close()

	buf := make([]byte, 128)
	read := make(chan string, 1)
	go func() {
		n, _ := term.Read(buf)
		read <- string(buf[:n])
	}()
	select {
	case got := <-read:
		if !strings.Contains(got, "assh-terminal-ok") {
			t.Fatalf("terminal output = %q", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for shell output")
	}
}

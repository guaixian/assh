// Package app wires the local runtime together. The same object backs the web
// server, the CLI and the MCP bridge, so there is exactly one code path for
// policies, masking and connection handling.
package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/oulanxian/assh/internal/ai"
	"github.com/oulanxian/assh/internal/config"
	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

const Version = "1.2.1"

type App struct {
	Paths   config.Paths
	DB      *store.Store
	V       *vault.Vault
	Redact  *redact.Engine
	Mgr     *sshmgr.Manager
	AI      *ai.Engine
	Plugins *plugin.Manager
}

func Open(p config.Paths) (*App, error) {
	if err := p.Ensure(); err != nil {
		return nil, err
	}
	db, err := store.Open(p.DB)
	if err != nil {
		return nil, err
	}
	v, err := vault.Open(p.Key)
	if err != nil {
		db.Close()
		return nil, err
	}
	r, err := redact.New(v, db)
	if err != nil {
		db.Close()
		return nil, err
	}
	// Masking options live in settings. Apply the enabled switch even when the
	// options blob is absent (it may have been changed from the security page).
	o := redact.DefaultOptions()
	if raw := db.Setting("mask.options"); strings.TrimSpace(raw) != "" {
		var saved redact.Options
		if json.Unmarshal([]byte(raw), &saved) == nil {
			o = saved
		}
	}
	o.Enabled = db.Setting("mask.enabled") != "false"
	_ = r.SetOptions(o)
	mgr := sshmgr.New(db, v, r)
	// Credentials on file are remembered up front so even a shell command
	// printed by the AI is masked before it leaves the machine.
	hosts, _ := db.Hosts()
	for _, h := range hosts {
		if h.PasswordEnc != "" {
			if pw, err := v.Decrypt(h.PasswordEnc); err == nil && pw != "" {
				r.Remember("PASSWORD", pw)
			}
		}
		if h.KeyPassEnc != "" {
			if kp, err := v.Decrypt(h.KeyPassEnc); err == nil && kp != "" {
				r.Remember("KEY_PASSPHRASE", kp)
			}
		}
	}
	plugins := plugin.NewManager(p.Plugins)
	aiEng := ai.New(db, mgr, r, v, plugins)
	return &App{Paths: p, DB: db, V: v, Redact: r, Mgr: mgr, AI: aiEng, Plugins: plugins}, nil
}

func (a *App) Close() {
	if a.Mgr != nil {
		a.Mgr.Close()
	}
	if a.DB != nil {
		_ = a.DB.Close()
	}
}

// Token reads the local access token, creating one on first run.
func Token(p config.Paths) (string, error) {
	if err := p.Ensure(); err != nil {
		return "", err
	}
	b, err := os.ReadFile(p.Token)
	if err == nil {
		t := strings.TrimSpace(string(b))
		if len(t) >= 16 {
			return t, nil
		}
	}
	if !errors.Is(err, os.ErrNotExist) && err != nil {
		return "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	t := hex.EncodeToString(buf)
	if err := os.WriteFile(p.Token, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	return t, nil
}

// RotateToken replaces the local access token atomically. A running server
// re-reads the token file on every auth check, so the old token stops
// working immediately and the new one works without a restart.
func RotateToken(p config.Paths) (string, error) {
	if err := p.Ensure(); err != nil {
		return "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	t := hex.EncodeToString(buf)
	tmp := p.Token + ".tmp"
	if err := os.WriteFile(tmp, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p.Token); err != nil {
		return "", err
	}
	return t, nil
}

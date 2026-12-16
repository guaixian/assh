package ai

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

func TestPluginToolsAreExposedUnderNamespacedName(t *testing.T) {
	dir := t.TempDir()
	pdir := filepath.Join(dir, "demo")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"demo","name":"Demo","version":"1.0.0","description":"d","command":["true"],"tools":[{"name":"hello","description":"say hi","parameters":{"type":"object"},"risk":"safe"}]}`
	if err := os.WriteFile(filepath.Join(pdir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	v, err := vault.Open(filepath.Join(dataDir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dataDir, "assh.db"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := redact.New(v, db)
	if err != nil {
		t.Fatal(err)
	}
	pm := plugin.NewManager(dir)
	eng := New(db, nil, r, v, pm)

	name := pluginToolName("demo", "hello")
	if name != "plugin__demo__hello" {
		t.Fatalf("name = %q", name)
	}
	id, tool, ok := splitPluginTool(name)
	if !ok || id != "demo" || tool != "hello" {
		t.Fatalf("split = %q %q %v", id, tool, ok)
	}

	found := false
	for _, def := range eng.Tools() {
		if def.Name == name {
			found = true
			if def.Description == "" {
				t.Fatal("empty description")
			}
		}
	}
	if !found {
		t.Fatalf("tool %q not exposed; got %v", name, eng.Tools())
	}

	// A missing plugin must fail cleanly, never panic.
	out, step := eng.CallTool(context.Background(), pluginToolName("nope", "hello"), `{}`, ChatOptions{})
	if out == "" || step["status"] != "error" {
		t.Fatalf("missing plugin result = %q %v", out, step)
	}
}

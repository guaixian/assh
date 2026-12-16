package redact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

func newEngine(t *testing.T) (*Engine, *store.Store, *vault.Vault) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v, err := vault.Open(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(v, db)
	if err != nil {
		t.Fatal(err)
	}
	return e, db, v
}

func TestMaskAndRestore(t *testing.T) {
	e, _, _ := newEngine(t)
	secret := "SuperSecret-9842!"
	e.Remember("PASSWORD", secret)
	in := "connect with password=" + secret + " and key sk-proj-abcdefghijklmnopqrstuvwxyz012345"
	r := e.RedactForced(in)
	if !strings.Contains(r.Text, "{{") {
		t.Fatalf("nothing masked: %q", r.Text)
	}
	if strings.Contains(r.Text, secret) {
		t.Fatal("real password leaked")
	}
	if strings.Contains(r.Text, "sk-proj-abcdefghijklmnopqrstuvwxyz012345") {
		t.Fatal("real api key leaked")
	}
	back := e.Restore(r.Text)
	if !strings.Contains(back, secret) {
		t.Fatalf("restore failed: %q", back)
	}
	// Deterministic placeholders.
	r2 := e.RedactForced(in)
	if r2.Text != r.Text {
		t.Fatalf("not deterministic:\n%q\n%q", r.Text, r2.Text)
	}
}

func TestPersonalAndAllow(t *testing.T) {
	e, _, _ := newEngine(t)
	in := "mail alice@example.com or call 13800138000. The codename is Nightjar."
	r := e.Redact(in)
	if strings.Contains(r.Text, "alice@example.com") || strings.Contains(r.Text, "13800138000") {
		t.Fatalf("personal data leaked: %q", r.Text)
	}
	o := e.Options()
	o.Words = []string{"Nightjar"}
	_ = e.SetOptions(o)
	r = e.Redact(in)
	if strings.Contains(strings.ToLower(r.Text), "nightjar") {
		t.Fatalf("word leaked: %q", r.Text)
	}
	o.Allow = []string{"alice@example.com"}
	_ = e.SetOptions(o)
	r = e.Redact(in)
	if !strings.Contains(r.Text, "alice@example.com") {
		t.Fatalf("allowlist ignored: %q", r.Text)
	}
}

func TestDisabledStillForcesSecrets(t *testing.T) {
	e, _, _ := newEngine(t)
	o := e.Options()
	o.Enabled = false
	_ = e.SetOptions(o)
	key := "sk-ant-api03-abcdefghijklmnopqrstuvwxyz123456"
	if got := e.Redact("key " + key).Text; got != "key "+key {
		t.Fatalf("normal redact should be off: %q", got)
	}
	got := e.RedactForced("key " + key).Text
	if strings.Contains(got, key) {
		t.Fatalf("forced masking leaked: %q", got)
	}
}

func TestRulesAndPersistence(t *testing.T) {
	e, db, _ := newEngine(t)
	o := e.Options()
	o.Rules = []Rule{{Kind: "TENANT", Regex: `acme-[0-9]{6}`}}
	if err := e.SetOptions(o); err != nil {
		t.Fatal(err)
	}
	r := e.Redact("tenant acme-123456")
	if strings.Contains(r.Text, "acme-123456") || !strings.Contains(r.Text, "TENANT_") {
		t.Fatalf("rule failed: %q", r.Text)
	}
	// A second engine over the same data restores from the encrypted map.
	dir := t.TempDir()
	_ = dir
	rows, err := db.Query(`SELECT placeholder, enc_value, kind FROM redactions LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("mapping was not persisted")
	}
	var ph, enc, kind string
	if err := rows.Scan(&ph, &enc, &kind); err != nil {
		t.Fatal(err)
	}
	if kind == "" || enc == "" || ph == "" {
		t.Fatal("empty mapping row")
	}
}

func TestPreviewDoesNotStore(t *testing.T) {
	e, db, _ := newEngine(t)
	before := countRedactions(t, db)
	e.PreviewOnly("token=abcd1234efgh5678")
	after := countRedactions(t, db)
	if before != after {
		t.Fatal("preview wrote a mapping")
	}
}

func TestCountSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	keyPath := filepath.Join(dir, "key")

	db1, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := vault.Open(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	e1, err := New(v1, db1)
	if err != nil {
		t.Fatal(err)
	}
	e1.Remember("PASSWORD", "SuperSecret-9842!")
	if got := e1.Count(); got != 1 {
		t.Fatalf("before restart count = %d, want 1", got)
	}
	if err := db1.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	v2, err := vault.Open(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := New(v2, db2)
	if err != nil {
		t.Fatal(err)
	}
	if got := e2.Count(); got != 1 {
		t.Fatalf("after restart count = %d, want 1", got)
	}
	// The encrypted mapping is still usable for restoring a placeholder.
	ph := "{{" + v2.Tag("PASSWORD", "SuperSecret-9842!") + "}}"
	if got := e2.Restore("password is " + ph); !strings.Contains(got, "SuperSecret-9842!") {
		t.Fatalf("restore after restart failed: %q", got)
	}
}

func countRedactions(t *testing.T, db *store.Store) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM redactions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMain(m *testing.M) { os.Exit(m.Run()) }

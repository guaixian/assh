package redact

import (
	"strings"
	"testing"
)

// Credential shapes that leaked before the 2026-12 audit fix.
func TestMaskCommonCredentialShapes(t *testing.T) {
	e, _, _ := newEngine(t)
	for _, in := range []string{
		`{"password": "hunter2secret"}`,
		"DB_PASSWORD=hunter2secret",
		"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMIK7MDENGbPxRfiCYEXAMPLEKEY",
		"Authorization: Basic dXNlcjpwYXNzd29yZA==",
		"mysql_password: hunter2secret",
	} {
		r := e.RedactForced(in)
		if r.Count == 0 {
			t.Errorf("nothing masked in %q", in)
		}
		if strings.Contains(r.Text, "hunter2secret") || strings.Contains(r.Text, "dXNlcjpwYXNzd29yZA==") {
			t.Errorf("secret leaked in %q -> %q", in, r.Text)
		}
	}
}

// Persisted mappings must load even if Remember ran first (the AI key path),
// so old secrets are masked again after a restart.
func TestPersistedMappingsLoadAfterRemember(t *testing.T) {
	e, db, v := newEngine(t)
	r := e.RedactForced("password=oldsecretvalue")
	if r.Count == 0 {
		t.Fatal("setup: nothing masked")
	}
	e2, err := New(v, db)
	if err != nil {
		t.Fatal(err)
	}
	e2.Remember("AI_KEY", "sk-somekeyvalue123456")
	r2 := e2.RedactForced("the old value oldsecretvalue appears bare")
	if strings.Contains(r2.Text, "oldsecretvalue") {
		t.Fatalf("persisted mapping not loaded: %q", r2.Text)
	}
}

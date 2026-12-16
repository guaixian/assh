package server

import (
	"path/filepath"
	"testing"

	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/store"
)

func TestMaskEventsPersistAcrossServerRestart(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "assh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := &Server{DB: db, Hub: NewHub()}
	s.recordMask("对话运维", "alpha-1", "mail={{EMAIL_XYZ789}}", 1, []redact.Hit{{Kind: "EMAIL", Count: 1}})
	if got := s.maskEvents(); len(got) != 1 || got[0].Kinds[0] != "EMAIL" {
		t.Fatalf("in-memory events = %+v", got)
	}

	// A fresh server has no in-memory log; the database still has the record.
	s2 := &Server{DB: db, Hub: NewHub()}
	got := s2.maskEvents()
	if len(got) != 1 {
		t.Fatalf("after restart got %d events, want 1", len(got))
	}
	if got[0].Route != "对话运维" || got[0].Model != "alpha-1" || got[0].Count != 1 {
		t.Fatalf("fields lost: %+v", got[0])
	}
	if got[0].Sample != "mail={{EMAIL_XYZ789}}" {
		t.Fatalf("sample = %q", got[0].Sample)
	}
}

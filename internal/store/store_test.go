package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMaskEventsPersistAndOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assh.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	older := time.Now().UTC().Add(-time.Minute)
	newer := time.Now().UTC()
	events := []MaskEvent{
		{
			ID: "mask_old", At: older, Route: "对话运维", Model: "alpha-1",
			Count: 2, Kinds: []string{"PASSWORD", "EMAIL"},
			Hits:   []MaskHit{{Kind: "PASSWORD", Count: 1}, {Kind: "EMAIL", Count: 1}},
			Sample: "password={{PASSWORD_ABC234}} mail={{EMAIL_XYZ789}}",
		},
		{
			ID: "mask_new", At: newer, Route: "CLI", Model: "beta-2",
			Count: 1, Kinds: []string{"TOKEN"},
			Hits:   []MaskHit{{Kind: "TOKEN", Count: 1}},
			Sample: "token={{TOKEN_QWE456}}",
		},
	}
	for _, ev := range events {
		if err := s.SaveMaskEvent(ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen: the history must still be there, newest first.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.MaskEvents(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d events, want 2", len(got))
	}
	if got[0].ID != "mask_new" || got[1].ID != "mask_old" {
		t.Fatalf("wrong order: %s, %s", got[0].ID, got[1].ID)
	}
	if got[1].Count != 2 || len(got[1].Hits) != 2 || got[1].Hits[0].Kind != "PASSWORD" {
		t.Fatalf("event fields lost: %+v", got[1])
	}
	if got[1].Sample != events[0].Sample {
		t.Fatalf("sample changed: %q", got[1].Sample)
	}
	if !got[0].At.Equal(newer) {
		t.Fatalf("timestamp changed: %s != %s", got[0].At, newer)
	}
}

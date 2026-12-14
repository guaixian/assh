package store

import (
	"path/filepath"
	"testing"
)

func TestDuplicateHostNameRefused(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "assh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := &Host{ID: "h1", Name: "prod", Addr: "10.0.0.1", Username: "root"}
	if err := s.SaveHost(a); err != nil {
		t.Fatal(err)
	}
	b := &Host{ID: "h2", Name: "PROD", Addr: "10.0.0.2", Username: "root"}
	if err := s.SaveHost(b); err == nil {
		t.Fatal("duplicate host name accepted")
	}
	c := &Host{ID: "h3", Name: "10.0.0.1", Addr: "10.0.0.3", Username: "root"}
	if err := s.SaveHost(c); err == nil {
		t.Fatal("name colliding with another host's address accepted")
	}
	// Updating the same host stays fine.
	a.Note = "updated"
	if err := s.SaveHost(a); err != nil {
		t.Fatalf("self update refused: %v", err)
	}
}

func TestDecideApprovalOnlyOnce(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "assh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ap := &Approval{ID: "ap1", HostName: "prod", Command: "rm x", Risk: "destructive", Status: "pending"}
	if err := s.SaveApproval(ap); err != nil {
		t.Fatal(err)
	}
	won, err := s.DecideApproval("ap1", "approved", "")
	if err != nil || !won {
		t.Fatalf("first decide won=%v err=%v", won, err)
	}
	won, err = s.DecideApproval("ap1", "denied", "")
	if err != nil || won {
		t.Fatalf("second decide won=%v err=%v, want clean loss", won, err)
	}
	got, err := s.Approval("ap1")
	if err != nil || got.Status != "approved" {
		t.Fatalf("status = %q err=%v", got.Status, err)
	}
}

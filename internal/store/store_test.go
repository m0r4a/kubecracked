package store

import (
	"path/filepath"
	"testing"
)

func TestActiveChallenge(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	check := func(want string) {
		t.Helper()
		if got, err := s.Active(); err != nil || got != want {
			t.Fatalf("Active() = %q, %v; want %q", got, err, want)
		}
	}
	check("")
	if err := s.SetActive("pods-001"); err != nil {
		t.Fatal(err)
	}
	check("pods-001")
	if err := s.SetActive("svc-001"); err != nil { // replaces, never two
		t.Fatal(err)
	}
	check("svc-001")
	if err := s.ClearActive("pods-001"); err != nil { // not the active one: no-op
		t.Fatal(err)
	}
	check("svc-001")
	if err := s.ClearActive("svc-001"); err != nil {
		t.Fatal(err)
	}
	check("")
}

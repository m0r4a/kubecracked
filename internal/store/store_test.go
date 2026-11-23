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

func TestCompletionAndCleanupBonusOnce(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	points := func(Progress) int { return 30 }

	// The bonus needs a completed challenge.
	if got, err := s.MarkCleaned("pods-001", 6); err != nil || got {
		t.Fatalf("MarkCleaned before completion = %v, %v; want false", got, err)
	}
	if got, err := s.RecordAttempt("pods-001", false, 1, 2, points); err != nil || got {
		t.Fatalf("failed attempt completed = %v, %v; want false", got, err)
	}
	if got, err := s.RecordAttempt("pods-001", true, 0, 2, points); err != nil || !got {
		t.Fatalf("first pass completed = %v, %v; want true", got, err)
	}
	if got, err := s.RecordAttempt("pods-001", true, 0, 2, points); err != nil || got {
		t.Fatalf("second pass completed = %v, %v; want false", got, err)
	}
	if got, err := s.MarkCleaned("pods-001", 6); err != nil || !got {
		t.Fatalf("first MarkCleaned = %v, %v; want true", got, err)
	}
	if got, err := s.MarkCleaned("pods-001", 6); err != nil || got {
		t.Fatalf("second MarkCleaned = %v, %v; want false", got, err)
	}

	p, err := s.Get("pods-001")
	if err != nil {
		t.Fatal(err)
	}
	if p.Points != 30 || p.CleanupPoints != 6 || p.Attempts != 3 {
		t.Errorf("Get() = %d points, %d cleanup points, %d attempts; want 30, 6, 3", p.Points, p.CleanupPoints, p.Attempts)
	}
	if p, err := s.Get("never-started"); err != nil || p.Started() || p.ChallengeID != "never-started" {
		t.Errorf("Get(never-started) = %+v, %v; want empty progress", p, err)
	}
}

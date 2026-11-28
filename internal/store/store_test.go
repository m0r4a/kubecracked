package store

import (
	"path/filepath"
	"testing"
	"time"
)

// newStore opens a store in a temp dir, closed when the test ends.
func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestActiveChallenge(t *testing.T) {
	s := newStore(t)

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

// TestCleanedByKCLosesBonus checks that a reset or gc after completion
// (kc deleting the objects, not the user) forfeits the cleanup bonus, while a
// reset before completion doesn't.
func TestCleanedByKCLosesBonus(t *testing.T) {
	s := newStore(t)
	points := func(Progress) int { return 30 }

	// Reset before completion: nothing to forfeit yet.
	if err := s.MarkCleanedByKC("pods-001"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordAttempt("pods-001", true, 0, 2, points); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get("pods-001"); p.CleanedByKC {
		t.Fatalf("CleanedByKC set by a reset before completion")
	}

	// Reset after completion: the bonus is gone.
	if err := s.MarkCleanedByKC("pods-001"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MarkCleaned("pods-001", 6); err != nil || got {
		t.Fatalf("MarkCleaned after kc cleaned = %v, %v; want false", got, err)
	}
	p, err := s.Get("pods-001")
	if err != nil {
		t.Fatal(err)
	}
	if !p.CleanedByKC || p.CleanedAt != nil || p.CleanupPoints != 0 {
		t.Errorf("Get() = CleanedByKC %v, CleanedAt %v, %d cleanup points; want true, nil, 0", p.CleanedByKC, p.CleanedAt, p.CleanupPoints)
	}

	// A reset after the bonus was awarded changes nothing.
	if _, err := s.RecordAttempt("pods-002", true, 0, 2, points); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MarkCleaned("pods-002", 6); err != nil || !got {
		t.Fatalf("MarkCleaned = %v, %v; want true", got, err)
	}
	if err := s.MarkCleanedByKC("pods-002"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get("pods-002"); p.CleanedByKC || p.CleanupPoints != 6 {
		t.Errorf("after the bonus: CleanedByKC %v, %d cleanup points; want false, 6", p.CleanedByKC, p.CleanupPoints)
	}
}

func TestCompletionAndCleanupBonusOnce(t *testing.T) {
	s := newStore(t)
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

func TestStreaks(t *testing.T) {
	today := time.Date(2026, 3, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		days      []string
		cur, best int
	}{
		{"nothing", nil, 0, 0},
		{"today only", []string{"2026-03-30"}, 1, 1},
		{"yesterday keeps the streak", []string{"2026-03-28", "2026-03-29"}, 2, 2},
		{"a gap breaks it", []string{"2026-03-20", "2026-03-21", "2026-03-22", "2026-03-28"}, 0, 3},
		{"best is older", []string{"2026-03-01", "2026-03-02", "2026-03-03", "2026-03-29", "2026-03-30"}, 2, 3},
		// Europe's DST change was on 2026-03-29: days still follow each other.
		{"across DST", []string{"2026-03-28", "2026-03-29", "2026-03-30"}, 3, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			perDay := map[string]int{}
			for _, d := range c.days {
				perDay[d] = 1
			}
			for _, loc := range []string{"UTC", "Europe/Madrid", "America/Mexico_City"} {
				tz, err := time.LoadLocation(loc)
				if err != nil {
					t.Skip(err)
				}
				if cur, best := streaks(perDay, today.In(tz)); cur != c.cur || best != c.best {
					t.Errorf("%s (%s): streaks() = %d, %d; want %d, %d", c.name, loc, cur, best, c.cur, c.best)
				}
			}
		})
	}
}

func TestMigrations(t *testing.T) {
	orig := migrations
	t.Cleanup(func() { migrations = orig })
	path := filepath.Join(t.TempDir(), "p.db")

	migrations = []string{`ALTER TABLE progress ADD COLUMN note TEXT`}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Reopening doesn't run it again (a second ADD COLUMN would fail), and a
	// new migration runs on top.
	migrations = append(migrations, `CREATE TABLE notes (id INTEGER)`)
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != 2 {
		t.Fatalf("user_version = %d, %v; want 2", v, err)
	}
	if _, err := s.db.Exec(`UPDATE progress SET note = 'x'`); err != nil {
		t.Errorf("column from migration 1 missing: %v", err)
	}
}

// TestResetAllProgress checks that forgetting everything leaves an empty
// history but keeps the settings.
func TestResetAllProgress(t *testing.T) {
	s := newStore(t)
	steps := []error{
		s.MarkStarted("pods-001"),
		s.SetActive("pods-001"),
		s.SetDaily("2026-11-27", "pods-001"),
		s.SetSetting("tui.filters", "tag:cka"),
		s.SetNote("pods-001", "use kubectl run"),
	}
	_, err := s.RecordAttempt("pods-001", true, 0, 1, func(Progress) int { return 10 })
	steps = append(steps, err)
	_, err = s.StartExam([]string{"svc-001"}, time.Now().Add(time.Hour))
	steps = append(steps, err)
	for _, err := range steps {
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := s.ResetAllProgress(); err != nil {
		t.Fatal(err)
	}
	if all, err := s.All(); err != nil || len(all) != 0 {
		t.Errorf("All() = %v, %v; want empty", all, err)
	}
	if st, err := s.Stats(); err != nil || st.Points != 0 {
		t.Errorf("Stats() = %+v, %v; want no points", st, err)
	}
	if id, _ := s.Active(); id != "" {
		t.Errorf("Active() = %q; want none", id)
	}
	if id, _ := s.Daily("2026-11-27"); id != "" {
		t.Errorf("Daily() = %q; want none", id)
	}
	if _, ok, _ := s.CurrentExam(); ok {
		t.Error("an exam survived")
	}
	if v, _ := s.Setting("tui.filters"); v != "tag:cka" {
		t.Errorf("Setting(tui.filters) = %q; want it kept", v)
	}
	if n, _ := s.Notes(); n["pods-001"] != "use kubectl run" {
		t.Errorf("Notes() = %v; want the notes kept", n)
	}
}

// TestTimeAndNotes checks that time adds up and that blank notes are deleted.
func TestTimeAndNotes(t *testing.T) {
	s := newStore(t)
	for _, secs := range []int{40, 2} {
		if err := s.AddTime("pods-001", secs); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := s.Get("pods-001"); err != nil || p.SecondsSpent != 42 {
		t.Errorf("SecondsSpent = %d, %v; want 42", p.SecondsSpent, err)
	}

	for _, body := range []string{"first", "second"} {
		if err := s.SetNote("pods-001", body); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.Notes(); err != nil || n["pods-001"] != "second" {
		t.Errorf("Notes() = %v, %v; want pods-001: second", n, err)
	}
	if err := s.SetNote("pods-001", "  \n"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Notes(); err != nil || len(n) != 0 {
		t.Errorf("Notes() after blank notes = %v, %v; want none", n, err)
	}
}

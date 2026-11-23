// Package store persists progress in a local SQLite database.
package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS attempts (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	challenge_id  TEXT NOT NULL,
	passed        INTEGER NOT NULL,
	failed_checks INTEGER NOT NULL,
	total_checks  INTEGER NOT NULL,
	at            TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS attempts_challenge ON attempts(challenge_id);
CREATE TABLE IF NOT EXISTS progress (
	challenge_id    TEXT PRIMARY KEY,
	started_at      TIMESTAMP,
	completed_at    TIMESTAMP,
	cleaned_at      TIMESTAMP,
	hints_used      INTEGER NOT NULL DEFAULT 0,
	solution_viewed INTEGER NOT NULL DEFAULT 0,
	points          INTEGER NOT NULL DEFAULT 0,
	cleanup_points  INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS state (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

type Store struct{ db *sql.DB }

// Progress is the state of a single challenge.
type Progress struct {
	ChallengeID    string
	StartedAt      *time.Time
	CompletedAt    *time.Time
	CleanedAt      *time.Time
	HintsUsed      int
	SolutionViewed bool
	Points         int
	CleanupPoints  int
	Attempts       int
}

func (p Progress) Done() bool    { return p.CompletedAt != nil }
func (p Progress) Started() bool { return p.StartedAt != nil }

func DefaultPath() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "kubecracked", "progress.db")
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrating %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

func (s *Store) ensure(id string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO progress(challenge_id) VALUES (?)`, id)
	return err
}

func (s *Store) MarkStarted(id string) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET started_at = COALESCE(started_at, ?) WHERE challenge_id = ?`, now(), id)
	return err
}

// RecordAttempt stores a verification attempt. When it passed for the first
// time the challenge is marked completed with the given points; it returns
// whether this attempt completed the challenge.
func (s *Store) RecordAttempt(id string, passed bool, failed, total int, points func(Progress) int) (bool, error) {
	if _, err := s.db.Exec(`INSERT INTO attempts(challenge_id, passed, failed_checks, total_checks, at) VALUES (?,?,?,?,?)`,
		id, passed, failed, total, now()); err != nil {
		return false, err
	}
	if !passed {
		return false, nil
	}
	if err := s.ensure(id); err != nil {
		return false, err
	}
	p, err := s.Get(id)
	if err != nil || p.Done() {
		return false, err
	}
	_, err = s.db.Exec(`UPDATE progress SET completed_at = ?, started_at = COALESCE(started_at, ?), points = ? WHERE challenge_id = ?`,
		now(), now(), points(p), id)
	return err == nil, err
}

// Active returns the challenge the user is working on ("" if none). Only one
// is active at a time: starting another means giving up on this one.
func (s *Store) Active() (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT value FROM state WHERE key = 'active'`).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// SetActive makes id the active challenge.
func (s *Store) SetActive(id string) error {
	_, err := s.db.Exec(`INSERT INTO state(key, value) VALUES ('active', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, id)
	return err
}

// ClearActive forgets the active challenge if it is id (reset, completion).
func (s *Store) ClearActive(id string) error {
	_, err := s.db.Exec(`DELETE FROM state WHERE key = 'active' AND value = ?`, id)
	return err
}

// MarkCleaned records a verified cleanup; bonus is awarded once and only
// after completion.
func (s *Store) MarkCleaned(id string, bonus int) (bool, error) {
	p, err := s.Get(id)
	if err != nil {
		return false, err
	}
	if !p.Done() || p.CleanedAt != nil {
		return false, nil
	}
	_, err = s.db.Exec(`UPDATE progress SET cleaned_at = ?, cleanup_points = ? WHERE challenge_id = ?`, now(), bonus, id)
	return err == nil, err
}

func (s *Store) UseHint(id string, n int) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET hints_used = MAX(hints_used, ?) WHERE challenge_id = ?`, n, id)
	return err
}

func (s *Store) ViewSolution(id string) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET solution_viewed = 1 WHERE challenge_id = ?`, id)
	return err
}

// ResetProgress forgets everything about a challenge (used by `kc forget`).
func (s *Store) ResetProgress(id string) error {
	if _, err := s.db.Exec(`DELETE FROM progress WHERE challenge_id = ?`, id); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM attempts WHERE challenge_id = ?`, id); err != nil {
		return err
	}
	return s.ClearActive(id)
}

func (s *Store) Get(id string) (Progress, error) {
	all, err := s.All()
	if err != nil {
		return Progress{}, err
	}
	if p, ok := all[id]; ok {
		return p, nil
	}
	return Progress{ChallengeID: id}, nil
}

func (s *Store) All() (map[string]Progress, error) {
	rows, err := s.db.Query(`
		SELECT p.challenge_id, p.started_at, p.completed_at, p.cleaned_at, p.hints_used, p.solution_viewed,
		       p.points, p.cleanup_points, (SELECT COUNT(*) FROM attempts a WHERE a.challenge_id = p.challenge_id)
		FROM progress p`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Progress{}
	for rows.Next() {
		var p Progress
		var started, completed, cleaned sql.NullTime
		if err := rows.Scan(&p.ChallengeID, &started, &completed, &cleaned, &p.HintsUsed, &p.SolutionViewed,
			&p.Points, &p.CleanupPoints, &p.Attempts); err != nil {
			return nil, err
		}
		p.StartedAt, p.CompletedAt, p.CleanedAt = tp(started), tp(completed), tp(cleaned)
		out[p.ChallengeID] = p
	}
	return out, rows.Err()
}

func tp(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	l := t.Time.Local()
	return &l
}

// Stats aggregates progress for the dashboard.
type Stats struct {
	Completed     int
	Points        int
	Attempts      int
	Streak        int
	BestStreak    int
	PerDay        map[string]int // YYYY-MM-DD -> completions
	Recent        []Progress     // completed, newest first
}

func (s *Store) Stats() (Stats, error) {
	all, err := s.All()
	if err != nil {
		return Stats{}, err
	}
	st := Stats{PerDay: map[string]int{}}
	for _, p := range all {
		st.Attempts += p.Attempts
		st.Points += p.Points + p.CleanupPoints
		if p.Done() {
			st.Completed++
			st.PerDay[p.CompletedAt.Format(time.DateOnly)]++
			st.Recent = append(st.Recent, p)
		}
	}
	sort.Slice(st.Recent, func(i, j int) bool { return st.Recent[i].CompletedAt.After(*st.Recent[j].CompletedAt) })
	st.Streak, st.BestStreak = streaks(st.PerDay, time.Now())
	return st, nil
}

// streaks returns the current streak (ending today or yesterday) and the best
// streak of consecutive days with at least one completion.
func streaks(perDay map[string]int, today time.Time) (int, int) {
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	cur := 0
	d := today
	if perDay[day(d)] == 0 {
		d = d.AddDate(0, 0, -1)
	}
	for perDay[day(d)] > 0 {
		cur++
		d = d.AddDate(0, 0, -1)
	}
	var days []string
	for k := range perDay {
		days = append(days, k)
	}
	sort.Strings(days)
	best, run := 0, 0
	var prev time.Time
	for i, k := range days {
		t, _ := time.ParseInLocation(time.DateOnly, k, today.Location())
		if i > 0 && day(prev.AddDate(0, 0, 1)) == k {
			run++
		} else {
			run = 1
		}
		best = max(best, run)
		prev = t
	}
	return cur, best
}

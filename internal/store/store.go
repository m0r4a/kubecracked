// Package store persists progress in a local SQLite database.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver

	"github.com/m0r4a/kubecracked/internal/config"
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

// migrations change the schema after the tables above. Each runs once, in
// order, and PRAGMA user_version stores how many already ran. Append new ones
// at the end and never edit or remove one that was released: databases out
// there already ran it.
var migrations = []string{
	`CREATE TABLE exams (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		started_at  TIMESTAMP NOT NULL,
		deadline    TIMESTAMP NOT NULL,
		ended_at    TIMESTAMP,
		challenges  TEXT NOT NULL,
		passed      TEXT NOT NULL DEFAULT '',
		score       INTEGER NOT NULL DEFAULT 0,
		max_score   INTEGER NOT NULL DEFAULT 0
	)`,
	`ALTER TABLE progress ADD COLUMN task INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE progress ADD COLUMN cleaned_by_kc INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE progress ADD COLUMN seconds_spent INTEGER NOT NULL DEFAULT 0`,
	`CREATE TABLE notes (
		challenge_id TEXT PRIMARY KEY,
		body         TEXT NOT NULL,
		updated_at   TIMESTAMP NOT NULL
	)`,
}

// Store is the progress database.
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
	// Task is the current task (0-based) of a challenge with tasks.
	Task int
	// CleanedByKC is set when kc deleted the challenge's objects (reset, gc)
	// after it was completed and before the user cleaned up: the cleanup
	// bonus is lost.
	CleanedByKC bool
	// SecondsSpent is the time spent in the challenge's shell in the TUI.
	SecondsSpent int
}

// Done reports whether the challenge was completed.
func (p Progress) Done() bool { return p.CompletedAt != nil }

// Started reports whether the challenge was ever started.
func (p Progress) Started() bool { return p.StartedAt != nil }

// DefaultPath is the database location under $XDG_DATA_HOME.
func DefaultPath() string {
	return filepath.Join(config.DataDir(), "progress.db")
}

// Open opens the database at path, creating it and its tables if needed.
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
		return nil, fmt.Errorf("creating tables in %s: %w", path, err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrating %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// migrate runs the migrations the database hasn't run yet, each in its own
// transaction together with the version bump.
func migrate(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for ; v < len(migrations); v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		// PRAGMA takes no placeholders.
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// wrap says what the store was doing when err happened, since the driver's
// errors ("database is locked") don't. It returns nil for a nil err.
func wrap(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}

func (s *Store) ensure(id string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO progress(challenge_id) VALUES (?)`, id)
	return wrap(err, "adding progress for %s", id)
}

// MarkStarted records when a challenge was first started.
func (s *Store) MarkStarted(id string) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET started_at = COALESCE(started_at, ?) WHERE challenge_id = ?`, now(), id)
	return wrap(err, "marking %s started", id)
}

// RecordAttempt stores a verification attempt. When it passed for the first
// time the challenge is marked completed with the given points; it returns
// whether this attempt completed the challenge.
func (s *Store) RecordAttempt(id string, passed bool, failed, total int, points func(Progress) int) (bool, error) {
	// Progress rows carry the attempt count, so every attempt needs one,
	// even on a challenge that was never started.
	if err := s.ensure(id); err != nil {
		return false, err
	}
	if _, err := s.db.Exec(`INSERT INTO attempts(challenge_id, passed, failed_checks, total_checks, at) VALUES (?,?,?,?,?)`,
		id, passed, failed, total, now()); err != nil {
		return false, wrap(err, "recording an attempt of %s", id)
	}
	if !passed {
		return false, nil
	}
	p, err := s.Get(id)
	if err != nil || p.Done() {
		return false, err
	}
	// "completed_at IS NULL" makes completion happen once even when two
	// verifications pass at the same time.
	res, err := s.db.Exec(`UPDATE progress SET completed_at = ?, started_at = COALESCE(started_at, ?), points = ?
		WHERE challenge_id = ? AND completed_at IS NULL`, now(), now(), points(p), id)
	done, err := updatedOne(res, err)
	return done, wrap(err, "marking %s completed", id)
}

// updatedOne reports whether an UPDATE changed exactly one row.
func updatedOne(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Active returns the challenge the user is working on ("" if none). Only one
// is active at a time: starting another means giving up on this one.
func (s *Store) Active() (string, error) { return s.getState("active") }

// SetActive makes id the active challenge.
func (s *Store) SetActive(id string) error { return s.setState("active", id) }

// ClearActive forgets the active challenge if it is id (reset, completion).
func (s *Store) ClearActive(id string) error {
	_, err := s.db.Exec(`DELETE FROM state WHERE key = 'active' AND value = ?`, id)
	return wrap(err, "clearing the active challenge")
}

// getState returns the value stored under key in the state table, or "" when
// there is none.
func (s *Store) getState(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM state WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, wrap(err, "reading %s", key)
}

// setState stores value under key in the state table, replacing the old one.
func (s *Store) setState(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO state(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return wrap(err, "saving %s", key)
}

// MarkCleaned records a verified cleanup. The bonus is awarded once, and
// only after completion. It reports whether the bonus was awarded now.
func (s *Store) MarkCleaned(id string, bonus int) (bool, error) {
	res, err := s.db.Exec(`UPDATE progress SET cleaned_at = ?, cleanup_points = ?
		WHERE challenge_id = ? AND completed_at IS NOT NULL AND cleaned_at IS NULL AND cleaned_by_kc = 0`,
		now(), bonus, id)
	ok, err := updatedOne(res, err)
	return ok, wrap(err, "recording the cleanup of %s", id)
}

// MarkCleanedByKC records that kc, not the user, deleted what a completed
// challenge left, so its cleanup bonus can no longer be earned. It does
// nothing if the challenge isn't completed or the bonus was already awarded.
func (s *Store) MarkCleanedByKC(id string) error {
	_, err := s.db.Exec(`UPDATE progress SET cleaned_by_kc = 1
		WHERE challenge_id = ? AND completed_at IS NOT NULL AND cleaned_at IS NULL`, id)
	return wrap(err, "recording that kc cleaned %s", id)
}

// UseHint records that the first n hints were revealed.
func (s *Store) UseHint(id string, n int) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET hints_used = MAX(hints_used, ?) WHERE challenge_id = ?`, n, id)
	return wrap(err, "saving the hint of %s", id)
}

// ViewSolution records that the solution was revealed.
func (s *Store) ViewSolution(id string) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET solution_viewed = 1 WHERE challenge_id = ?`, id)
	return wrap(err, "recording the solution view of %s", id)
}

// ResetProgress forgets the progress of a challenge (used by `kc forget`). Its
// notes stay: they're the user's own writing.
func (s *Store) ResetProgress(id string) error {
	if _, err := s.db.Exec(`DELETE FROM progress WHERE challenge_id = ?`, id); err != nil {
		return wrap(err, "forgetting %s", id)
	}
	if _, err := s.db.Exec(`DELETE FROM attempts WHERE challenge_id = ?`, id); err != nil {
		return wrap(err, "forgetting the attempts of %s", id)
	}
	return s.ClearActive(id)
}

// ResetAllProgress forgets every challenge, attempt and exam, the challenge in
// progress and the daily picks (used by `kc forget --all`). Settings
// ('setting:*' keys, e.g. the TUI filters) are preferences, not progress, and
// stay, like the notes, which are the user's own writing.
func (s *Store) ResetAllProgress() error {
	tx, err := s.db.Begin()
	if err != nil {
		return wrap(err, "forgetting all progress")
	}
	for _, q := range []string{
		`DELETE FROM progress`,
		`DELETE FROM attempts`,
		`DELETE FROM exams`,
		`DELETE FROM state WHERE key NOT LIKE 'setting:%'`,
	} {
		if _, err := tx.Exec(q); err != nil {
			tx.Rollback()
			return wrap(err, "forgetting all progress")
		}
	}
	return wrap(tx.Commit(), "forgetting all progress")
}

const selectProgress = `
	SELECT p.challenge_id, p.started_at, p.completed_at, p.cleaned_at, p.hints_used, p.solution_viewed,
	       p.points, p.cleanup_points, (SELECT COUNT(*) FROM attempts a WHERE a.challenge_id = p.challenge_id), p.task,
	       p.cleaned_by_kc, p.seconds_spent
	FROM progress p`

// scanner is a *sql.Row or *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

func scanProgress(sc scanner) (Progress, error) {
	var p Progress
	var started, completed, cleaned sql.NullTime
	err := sc.Scan(&p.ChallengeID, &started, &completed, &cleaned, &p.HintsUsed, &p.SolutionViewed,
		&p.Points, &p.CleanupPoints, &p.Attempts, &p.Task, &p.CleanedByKC, &p.SecondsSpent)
	p.StartedAt, p.CompletedAt, p.CleanedAt = localTime(started), localTime(completed), localTime(cleaned)
	return p, err
}

// Get returns the progress of one challenge. A challenge that was never
// started has an empty Progress.
func (s *Store) Get(id string) (Progress, error) {
	p, err := scanProgress(s.db.QueryRow(selectProgress+` WHERE p.challenge_id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Progress{ChallengeID: id}, nil
	}
	return p, wrap(err, "reading the progress of %s", id)
}

// All returns the progress of every challenge that has any, by id.
func (s *Store) All() (map[string]Progress, error) {
	rows, err := s.db.Query(selectProgress)
	if err != nil {
		return nil, wrap(err, "reading progress")
	}
	defer rows.Close()
	out := map[string]Progress{}
	for rows.Next() {
		p, err := scanProgress(rows)
		if err != nil {
			return nil, wrap(err, "reading progress")
		}
		out[p.ChallengeID] = p
	}
	return out, wrap(rows.Err(), "reading progress")
}

func localTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	l := t.Time.Local()
	return &l
}

// Stats aggregates progress for the dashboard.
type Stats struct {
	Completed  int
	Points     int
	Attempts   int
	Seconds    int // time spent in challenge shells, in total
	Streak     int
	BestStreak int
	PerDay     map[string]int // YYYY-MM-DD -> completions
	Recent     []Progress     // completed, newest first
}

// Stats aggregates the progress of every challenge.
func (s *Store) Stats() (Stats, error) {
	all, err := s.All()
	if err != nil {
		return Stats{}, err
	}
	st := Stats{PerDay: map[string]int{}}
	for _, p := range all {
		st.Attempts += p.Attempts
		st.Seconds += p.SecondsSpent
		st.Points += p.Points + p.CleanupPoints
		if p.Done() {
			st.Completed++
			st.PerDay[p.CompletedAt.Format(time.DateOnly)]++
			st.Recent = append(st.Recent, p)
		}
	}
	// Newest first.
	slices.SortFunc(st.Recent, func(a, b Progress) int { return b.CompletedAt.Compare(*a.CompletedAt) })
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
	days := slices.Sorted(maps.Keys(perDay))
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

// Daily returns the challenge picked for date (YYYY-MM-DD), or "" if none was
// picked yet. The pick is stored so it stays the same all day, even after
// it's completed.
func (s *Store) Daily(date string) (string, error) { return s.getState("daily:" + date) }

// SetDaily stores the challenge picked for date.
func (s *Store) SetDaily(date, id string) error { return s.setState("daily:"+date, id) }

// Exam is a timed set of challenges (kc exam).
type Exam struct {
	ID         int64
	StartedAt  time.Time
	Deadline   time.Time
	EndedAt    *time.Time
	Challenges []string
	Passed     []string
	Score      int
	MaxScore   int
}

// StartExam records a new exam and returns it.
func (s *Store) StartExam(ids []string, deadline time.Time) (Exam, error) {
	e := Exam{StartedAt: now(), Deadline: deadline.UTC().Truncate(time.Second), Challenges: ids}
	res, err := s.db.Exec(`INSERT INTO exams(started_at, deadline, challenges) VALUES (?, ?, ?)`,
		e.StartedAt, e.Deadline, strings.Join(ids, " "))
	if err != nil {
		return Exam{}, wrap(err, "starting the exam")
	}
	e.ID, err = res.LastInsertId()
	return e, wrap(err, "starting the exam")
}

// CurrentExam returns the exam that hasn't ended, if any.
func (s *Store) CurrentExam() (Exam, bool, error) {
	var e Exam
	var ended sql.NullTime
	var ids, passed string
	err := s.db.QueryRow(`SELECT id, started_at, deadline, ended_at, challenges, passed, score, max_score
		FROM exams WHERE ended_at IS NULL ORDER BY id DESC LIMIT 1`).
		Scan(&e.ID, &e.StartedAt, &e.Deadline, &ended, &ids, &passed, &e.Score, &e.MaxScore)
	if errors.Is(err, sql.ErrNoRows) {
		return Exam{}, false, nil
	}
	if err != nil {
		return Exam{}, false, wrap(err, "reading the current exam")
	}
	e.StartedAt, e.Deadline = e.StartedAt.Local(), e.Deadline.Local()
	e.EndedAt = localTime(ended)
	e.Challenges, e.Passed = strings.Fields(ids), strings.Fields(passed)
	return e, true, nil
}

// EndExam stores an exam's result.
func (s *Store) EndExam(id int64, passed []string, score, maxScore int) error {
	_, err := s.db.Exec(`UPDATE exams SET ended_at = ?, passed = ?, score = ?, max_score = ? WHERE id = ?`,
		now(), strings.Join(passed, " "), score, maxScore, id)
	return wrap(err, "ending the exam")
}

// Setting returns a value kc keeps between runs (like the TUI's filters), or
// "" when it was never set.
func (s *Store) Setting(key string) (string, error) { return s.getState("setting:" + key) }

// SetSetting stores a value kc keeps between runs.
func (s *Store) SetSetting(key, value string) error { return s.setState("setting:"+key, value) }

// SetTask stores the current task (0-based) of a challenge with tasks.
func (s *Store) SetTask(id string, task int) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET task = ? WHERE challenge_id = ?`, task, id)
	return wrap(err, "saving the task of %s", id)
}

// AddTime adds seconds to the time spent on a challenge.
func (s *Store) AddTime(id string, seconds int) error {
	if err := s.ensure(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE progress SET seconds_spent = seconds_spent + ? WHERE challenge_id = ?`, seconds, id)
	return wrap(err, "saving the time spent on %s", id)
}

// Notes returns the notes of every challenge that has some, by id.
func (s *Store) Notes() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT challenge_id, body FROM notes`)
	if err != nil {
		return nil, wrap(err, "reading notes")
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, wrap(err, "reading notes")
		}
		out[id] = body
	}
	return out, wrap(rows.Err(), "reading notes")
}

// SetNote stores the notes of a challenge. Blank notes are deleted.
func (s *Store) SetNote(id, body string) error {
	if strings.TrimSpace(body) == "" {
		_, err := s.db.Exec(`DELETE FROM notes WHERE challenge_id = ?`, id)
		return wrap(err, "deleting the notes of %s", id)
	}
	_, err := s.db.Exec(`INSERT INTO notes(challenge_id, body, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(challenge_id) DO UPDATE SET body = excluded.body, updated_at = excluded.updated_at`, id, body, now())
	return wrap(err, "saving the notes of %s", id)
}

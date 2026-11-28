package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/m0r4a/kubecracked/challenges"
	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	cat, err := challenge.Load(challenges.FS)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &App{Catalog: cat, Store: st}
}

func TestInProgressRules(t *testing.T) {
	a := newTestApp(t)
	pods1, _ := a.Catalog.Get("pods-001")
	pods2, _ := a.Catalog.Get("pods-002")

	// Nothing in progress: no default, and verify refuses.
	if _, err := a.argOrActive(nil); err == nil {
		t.Error("argOrActive(nil) with nothing in progress: want an error")
	}
	if err := a.notInProgress("verify", pods1); err == nil || !strings.Contains(err.Error(), "kc start pods-001") {
		t.Errorf("notInProgress with nothing active = %v; want a hint to start it", err)
	}

	// pods-001 active: it's the default, pods-002 is refused and named.
	if err := a.Store.SetActive("pods-001"); err != nil {
		t.Fatal(err)
	}
	if ch, err := a.argOrActive(nil); err != nil || ch.ID != "pods-001" {
		t.Errorf("argOrActive(nil) = %v, %v; want pods-001", ch, err)
	}
	if err := a.notInProgress("verify", pods1); err != nil {
		t.Errorf("notInProgress(active) = %v; want nil", err)
	}
	if err := a.notInProgress("verify", pods2); err == nil || !strings.Contains(err.Error(), "pods-001 is") {
		t.Errorf("notInProgress(other) = %v; want it to name pods-001", err)
	}

	// An exam: its challenges are in progress, there's no single default.
	if err := a.Store.ClearActive("pods-001"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.StartExam([]string{"pods-002", "svc-001"}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.notInProgress("verify", pods2); err != nil {
		t.Errorf("notInProgress(exam challenge) = %v; want nil", err)
	}
	if err := a.notInProgress("verify", pods1); err == nil || !strings.Contains(err.Error(), "exam") {
		t.Errorf("notInProgress(outside the exam) = %v; want an exam error", err)
	}
	if _, err := a.argOrActive(nil); err == nil || !strings.Contains(err.Error(), "pods-002 svc-001") {
		t.Errorf("argOrActive(nil) during an exam = %v; want the exam's ids", err)
	}
}

func TestCleanTarget(t *testing.T) {
	a := newTestApp(t)
	if _, err := a.cleanTarget(nil); err == nil {
		t.Error("cleanTarget(nil) with nothing completed: want an error")
	}
	points := func(store.Progress) int { return 10 }
	for _, id := range []string{"pods-001", "pods-002"} {
		if _, err := a.Store.RecordAttempt(id, true, 0, 1, points); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond) // completion times have second precision
	}
	if ch, err := a.cleanTarget(nil); err != nil || ch.ID != "pods-002" {
		t.Errorf("cleanTarget(nil) = %v, %v; want the last completed, pods-002", ch, err)
	}
	if _, err := a.Store.MarkCleaned("pods-002", 2); err != nil {
		t.Fatal(err)
	}
	if ch, err := a.cleanTarget(nil); err != nil || ch.ID != "pods-001" {
		t.Errorf("cleanTarget(nil) after cleaning pods-002 = %v, %v; want pods-001", ch, err)
	}
}

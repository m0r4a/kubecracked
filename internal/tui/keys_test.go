package tui

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
)

// TestBypassLockWhileAnotherIsActive presses ! s s on a locked challenge
// while another one is in progress: the second s must start it, not report
// the lock again.
func TestBypassLockWhileAnotherIsActive(t *testing.T) {
	m := newLockTestModel(t)
	m.Update(envMsg(kube.Env{Has: map[string]bool{}}))
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	for i, r := range m.rows {
		if r.ch != nil && r.ch.ID == "pods-002" {
			m.cursor = i
		}
	}
	if ch := m.selected(); ch == nil || ch.ID != "pods-002" {
		t.Fatalf("selected %v; want pods-002", ch)
	}
	for _, k := range []string{"!", "s", "s"} {
		m.handleKey(tea.KeyPressMsg{Code: rune(k[0]), Text: k})
	}
	if !strings.Contains(m.busy, "setting up pods-002") {
		t.Errorf("after ! s s: busy = %q, message = %q; want pods-002 being set up", m.busy, m.msg)
	}
}

// newLockTestModel is a model over three Pod challenges, pods-002 locked
// by pods-001, with pods-003 in progress.
func newLockTestModel(t *testing.T) *model {
	t.Helper()
	pod := func(id, extra string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("id: " + id + `
title: Pod ` + id + `
category: workloads
resource: pods
type: build
difficulty: 3
description: Create a Pod.
checks: [{name: web exists, resource: pods, objName: web}]
solution: {script: kubectl run web --image=nginx}
` + extra)}
	}
	fsys := fstest.MapFS{
		challenge.IndexName:                 {Data: []byte("categories:\n  - {id: workloads, title: Workloads, resources: [pods]}\n")},
		"workloads/pods/001/challenge.yaml": pod("pods-001", ""),
		"workloads/pods/002/challenge.yaml": pod("pods-002", "prereqs: [pods-001]\n"),
		"workloads/pods/003/challenge.yaml": pod("pods-003", ""),
	}
	cat, err := challenge.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetActive("pods-003"); err != nil {
		t.Fatal(err)
	}

	m := newModel(runner.New(cat, nil, st, dir), config.Config{})
	return m
}

func TestHideBlocked(t *testing.T) {
	m := newLockTestModel(t)
	listed := func() bool {
		return slices.ContainsFunc(m.rows, func(r row) bool { return r.ch != nil && r.ch.ID == "pods-002" })
	}
	if !listed() {
		t.Fatal("pods-002 (locked) isn't listed by default")
	}
	m.hideBlocked = true
	m.rebuild()
	if listed() {
		t.Error("pods-002 (locked) is listed with blocked hidden")
	}
}

// TestExamMode lists only the exam's challenges, treats them as in progress
// (s doesn't set them up again) and needs E twice to end the exam.
func TestExamMode(t *testing.T) {
	m := newLockTestModel(t)
	if _, err := m.r.Store.StartExam([]string{"pods-001", "pods-002"}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	m.reload()
	var ids []string
	for _, r := range m.rows {
		if r.ch != nil {
			ids = append(ids, r.ch.ID)
		}
	}
	if !slices.Equal(ids, []string{"pods-001", "pods-002"}) {
		t.Fatalf("rows during the exam = %v; want only its challenges", ids)
	}
	m.selectID("pods-002")
	m.handleKey(tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.busy != "" || !strings.Contains(m.msg, "part of the exam") {
		t.Errorf("s on an exam challenge: busy %q, message %q; want no setup", m.busy, m.msg)
	}
	m.handleKey(tea.KeyPressMsg{Code: 'E', Text: "E"})
	if m.busy != "" || !strings.Contains(m.msg, "press E again") {
		t.Errorf("first E: busy %q, message %q; want a confirmation", m.busy, m.msg)
	}
	m.handleKey(tea.KeyPressMsg{Code: 'E', Text: "E"})
	if !strings.Contains(m.busy, "grading the exam") {
		t.Errorf("second E: busy %q; want the exam being graded", m.busy)
	}
}

// TestDailyCategory lists today's challenge first, under Daily, and in its
// own category too; the selection stays on the copy it was on.
func TestDailyCategory(t *testing.T) {
	m := newLockTestModel(t)
	m.Update(envMsg(kube.Env{Has: map[string]bool{}}))
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	if m.daily == nil {
		t.Fatal("no daily picked")
	}
	if m.rows[0].header != dailyTitle || m.rows[1].ch != m.daily || !m.rows[1].daily {
		t.Fatalf("first rows = %+v, %+v; want the Daily header and %s", m.rows[0], m.rows[1], m.daily.ID)
	}
	copies := 0
	for _, r := range m.rows {
		if r.ch == m.daily && r.task == 0 {
			copies++
		}
	}
	if copies != 2 {
		t.Errorf("%s is listed %d times; want 2 (Daily and its category)", m.daily.ID, copies)
	}
	// Select the copy in its category: a rebuild must not move the cursor to the Daily one.
	for i, r := range m.rows {
		if r.ch == m.daily && !r.daily {
			m.selectRow(i)
		}
	}
	m.rebuild()
	if r := m.rows[m.cursor]; r.ch != m.daily || r.daily {
		t.Errorf("after a rebuild the cursor is on %+v; want %s in its own category", r, m.daily.ID)
	}
}

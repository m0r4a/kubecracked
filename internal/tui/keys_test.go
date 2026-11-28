package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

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
	defer st.Close()
	if err := st.SetActive("pods-003"); err != nil {
		t.Fatal(err)
	}

	m := newModel(runner.New(cat, nil, st, dir), config.Config{})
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

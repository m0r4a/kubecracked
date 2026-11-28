package tui

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestInitialScreen renders the first screen of a small catalog and compares
// it, without colours, with testdata/initial.golden. After an intended UI
// change, run `go test ./internal/tui -run InitialScreen -update` and review
// the diff of the golden file.
func TestInitialScreen(t *testing.T) {
	fsys := fstest.MapFS{
		challenge.IndexName: {Data: []byte(`categories:
  - {id: workloads, title: Workloads, resources: [pods]}
  - {id: networking, title: Networking, resources: [services]}
`)},
		"workloads/pods/001/challenge.yaml": {Data: []byte(`id: pods-001
title: Your first Pod
category: workloads
resource: pods
type: build
difficulty: 1
description: Create a Pod named web.
hints: [Use kubectl run.]
checks: [{name: web exists, resource: pods, objName: web}]
solution: {script: kubectl run web --image=nginx}
`)},
		"networking/services/001/challenge.yaml": {Data: []byte(`id: svc-001
title: Expose it
category: networking
resource: services
type: imperative
difficulty: 3
requires: [helm]
description: Expose Deployment web on port 80.
checks: [{name: web exists, resource: services, objName: web}]
solution: {script: kubectl expose deployment web --port 80}
`)},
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

	// No cluster: the probe result is handed in, as Init would.
	m := newModel(runner.New(cat, nil, st, dir), config.Config{})
	m.now = func() time.Time { return time.Date(2026, 11, 27, 15, 30, 0, 0, time.Local) }
	m.Update(envMsg(kube.Env{Context: "kind-test", ServerVersion: "v1.34.0", Nodes: 3, Has: map[string]bool{"cilium": true}}))
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	got := ansi.Strip(m.View().Content)

	golden := filepath.Join("testdata", "initial.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (create it with -update)", err)
	}
	if got != string(want) {
		t.Errorf("the initial screen changed; if intended, rerun with -update and review the diff.\ngot:\n%s", got)
	}
}

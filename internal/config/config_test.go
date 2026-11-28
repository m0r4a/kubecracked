package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

func TestFilters(t *testing.T) {
	pod := &challenge.Challenge{ID: "pods-001", Category: "workloads", Type: "build", Difficulty: 2}
	cases := []struct {
		name            string
		f               Filters
		done            bool
		missing         []string
		allows, visible bool
	}{
		{"no filters", Filters{}, false, nil, true, true},
		{"inside the range", Filters{MinDifficulty: 2, MaxDifficulty: 2}, false, nil, true, true},
		{"too easy", Filters{MinDifficulty: 3}, false, nil, false, false},
		{"too hard", Filters{MaxDifficulty: 1}, false, nil, false, false},
		{"type listed", Filters{Types: []string{"fix", "build"}}, false, nil, true, true},
		{"type not listed", Filters{Types: []string{"fix"}}, false, nil, false, false},
		{"type excluded", Filters{ExcludeTypes: []string{"build"}}, false, nil, false, false},
		{"category not listed", Filters{Categories: []string{"helm"}}, false, nil, false, false},
		{"category excluded", Filters{ExcludeCategories: []string{"workloads"}}, false, nil, false, false},
		{"completed shown", Filters{}, true, nil, true, true},
		{"completed hidden", Filters{HideCompleted: true}, true, nil, true, false},
		{"unavailable shown", Filters{}, false, []string{"helm"}, true, true},
		{"unavailable hidden", Filters{HideUnavailable: true}, false, []string{"helm"}, true, false},
		{"available with the filter", Filters{HideUnavailable: true}, false, nil, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.f.Allows(pod); got != c.allows {
				t.Errorf("%s: Allows() = %v; want %v", c.name, got, c.allows)
			}
			if got := c.f.Visible(pod, c.done, c.missing); got != c.visible {
				t.Errorf("%s: Visible() = %v; want %v", c.name, got, c.visible)
			}
		})
	}
	if (Filters{}).Active() || !(Filters{HideCompleted: true}).Active() {
		t.Error("Active() should be false only with no filter set")
	}
}

func TestExpand(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("KC_TEST_DIR", "/srv/kc")
	cases := map[string]string{
		"":                "",
		"~":               home,
		"~/kc/db.sqlite":  filepath.Join(home, "kc/db.sqlite"),
		"$KC_TEST_DIR/ws": "/srv/kc/ws",
		"/abs/~/not-home": "/abs/~/not-home",
		"relative/path":   "relative/path",
	}
	for in, want := range cases {
		if got := Expand(in); got != want {
			t.Errorf("Expand(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	if c, err := Load(filepath.Join(dir, "missing.yaml")); err != nil || c.Cluster.Mode != "" {
		t.Errorf("a missing file should give the zero config, got %+v, %v", c, err)
	}
	if _, err := Load(write("cluster:\n  mode: kind\n  nmae: x\n")); err == nil || !strings.Contains(err.Error(), "nmae") {
		t.Errorf("a typo in a field name should fail and name the field, got %v", err)
	}
	if _, err := Load(write("cluster:\n  mode: minikube\n")); err == nil || !strings.Contains(err.Error(), "minikube") {
		t.Errorf("an unknown cluster.mode should fail, got %v", err)
	}
	c, err := Load(write("cluster:\n  mode: existing\nworkspace: ~/ws\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.KindMode() || strings.HasPrefix(c.Workspace, "~") {
		t.Errorf("Load() = mode %q, workspace %q; want existing mode and an expanded workspace", c.Cluster.Mode, c.Workspace)
	}
}

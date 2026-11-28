package runner

import (
	"strings"
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

// TestStepsNameTheWorkspaceFile checks the "how to solve" guide: always the
// shell then verify, and the shell step names the workspace file when one is
// part of the solution.
func TestStepsNameTheWorkspaceFile(t *testing.T) {
	r := &Runner{WSRoot: t.TempDir()}
	cases := []struct {
		name string
		ch   challenge.Challenge
		file string // named by the shell step, "" for none
	}{
		{"cluster-only build", challenge.Challenge{ID: "x", Type: challenge.TypeBuild}, ""},
		{"command-driven", challenge.Challenge{ID: "x", Type: challenge.TypeImperative}, ""},
		{"troubleshoot", challenge.Challenge{ID: "x", Type: challenge.TypeTroubleshoot}, ""},
		{"answer", challenge.Challenge{ID: "x", Type: challenge.TypeTroubleshoot, Files: map[string]string{"answer.txt": ""}}, "answer.txt"},
		{"starter file", challenge.Challenge{ID: "x", Type: challenge.TypeFix, Files: map[string]string{"solution.yaml": "kind: Deployment"}}, "solution.yaml"},
		{"other starter file", challenge.Challenge{ID: "x", Type: challenge.TypeHelm, Files: map[string]string{"values.yaml": ""}}, "values.yaml"},
		{"file check on solution.yaml", challenge.Challenge{ID: "x", Type: challenge.TypeBuild,
			Checks: []challenge.Check{{Type: challenge.CheckFile, Path: "solution.yaml"}}}, "solution.yaml"},
		{"file check on another file", challenge.Challenge{ID: "x", Type: challenge.TypeHelm,
			Checks: []challenge.Check{{Type: challenge.CheckFile, Path: "rendered.yaml"}}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			steps := r.Steps(&c.ch)
			if len(steps) != 2 || steps[0].Key != "t" || steps[1].Key != "v" {
				t.Fatalf("Steps() = %v; want a shell step, then verify", steps)
			}
			for _, name := range []string{"answer.txt", "solution.yaml", "values.yaml"} {
				if got := strings.Contains(steps[0].Text, name); got != (name == c.file) {
					t.Errorf("shell step %q names %s: %v; want %v", steps[0].Text, name, got, name == c.file)
				}
			}
		})
	}
}

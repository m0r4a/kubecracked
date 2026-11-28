package runner

import (
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

func TestStepsEditorOnlyWhenAFileMatters(t *testing.T) {
	r := &Runner{WSRoot: t.TempDir()}
	cases := []struct {
		name  string
		ch    challenge.Challenge
		first string
	}{
		{"cluster-only build", challenge.Challenge{ID: "x", Type: challenge.TypeBuild}, "t"},
		{"command-driven", challenge.Challenge{ID: "x", Type: challenge.TypeImperative}, "t"},
		{"answer", challenge.Challenge{ID: "x", Type: challenge.TypeTroubleshoot, Files: map[string]string{"answer.txt": ""}}, "t"},
		{"starter file", challenge.Challenge{ID: "x", Type: challenge.TypeFix, Files: map[string]string{"solution.yaml": "kind: Deployment"}}, "e"},
		{"file check on solution.yaml", challenge.Challenge{ID: "x", Type: challenge.TypeBuild,
			Checks: []challenge.Check{{Type: challenge.CheckFile, Path: "solution.yaml"}}}, "e"},
		{"file check on another file", challenge.Challenge{ID: "x", Type: challenge.TypeHelm,
			Checks: []challenge.Check{{Type: challenge.CheckFile, Path: "rendered.yaml"}}}, "t"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			steps := r.Steps(&c.ch)
			if got := steps[0].Key; got != c.first {
				t.Errorf("%s: first step %q, want %q (%v)", c.name, got, c.first, steps)
			}
			hasEdit := false
			for _, st := range steps {
				hasEdit = hasEdit || st.Key == "e"
			}
			if hasEdit != HasMainFile(&c.ch) {
				t.Errorf("%s: editor step %v, HasMainFile %v (%v)", c.name, hasEdit, HasMainFile(&c.ch), steps)
			}
		})
	}
}

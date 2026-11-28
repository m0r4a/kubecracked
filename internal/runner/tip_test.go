package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/verify"
)

func TestApplyTip(t *testing.T) {
	r := &Runner{WSRoot: t.TempDir()}
	ch := &challenge.Challenge{ID: "pods-001", Type: challenge.TypeBuild}
	missing := verify.Report{Results: []verify.CheckResult{{Name: "Pod web", Message: "pods web not found", Missing: true}}}
	wrong := verify.Report{Results: []verify.CheckResult{{Name: "Pod web", Message: "expected 80, got 8080"}}}
	write := func(name, s string) {
		dir := r.Workspace(ch)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if tip := r.applyTip(ch, missing); tip != "" {
		t.Errorf("empty workspace: got tip %q", tip)
	}
	write("notes.yaml", "# kind: Pod would go here\n#   kubectl apply -f notes.yaml\n")
	write("README.md", "kind: not yaml\n")
	if tip := r.applyTip(ch, missing); tip != "" {
		t.Errorf("only comments / non-yaml: got tip %q", tip)
	}
	write("pod.yaml", "apiVersion: v1\nkind: Pod\n")
	if tip := r.applyTip(ch, missing); !strings.Contains(tip, "kubectl apply -f pod.yaml -n kc-pods-001") {
		t.Errorf("one manifest + missing object: got tip %q", tip)
	}
	write("svc.yml", "---\nkind: Service\n")
	if tip := r.applyTip(ch, missing); !strings.Contains(tip, "pod.yaml, svc.yml have manifests") {
		t.Errorf("two manifests: got tip %q", tip)
	}
	if tip := r.applyTip(ch, wrong); tip != "" {
		t.Errorf("object exists but is wrong: got tip %q", tip)
	}
	imperative := &challenge.Challenge{ID: "pods-001", Type: challenge.TypeImperative}
	if tip := r.applyTip(imperative, missing); tip != "" {
		t.Errorf("command-driven challenge: got tip %q", tip)
	}
}

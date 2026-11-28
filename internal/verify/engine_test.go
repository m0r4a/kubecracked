package verify

import (
	"context"
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
)

func TestVerifyCleanupWithNothingToClean(t *testing.T) {
	none := ""
	ch := &challenge.Challenge{ID: "ssr-001", Namespace: &none}
	rep := (&Engine{}).VerifyCleanup(context.Background(), ch, Options{})
	if !rep.Passed() {
		t.Errorf("VerifyCleanup() = %+v; want a passing report", rep)
	}
}

func TestKubectlFailed(t *testing.T) {
	cases := []struct {
		name string
		r    kube.Result
		want bool
	}{
		{"command failed", kube.Result{ExitCode: 1, Stderr: "wget: download timed out\ncommand terminated with exit code 1"}, false},
		{"binary missing", kube.Result{ExitCode: -1}, true},
		{"wrong container", kube.Result{ExitCode: 1, Stderr: "error: unable to upgrade connection: container not found"}, true},
		{"api error", kube.Result{ExitCode: 1, Stderr: `Error from server (NotFound): pods "x" not found`}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := kubectlFailed(c.r); got != c.want {
				t.Errorf("%s: kubectlFailed() = %v; want %v", c.name, got, c.want)
			}
		})
	}
}

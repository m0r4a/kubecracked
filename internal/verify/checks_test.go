package verify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	authv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube/kubetest"
)

const ns = "kc-test-001"

func pod(name, phase string, labels map[string]any) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": ns, "labels": labels},
		"spec":     map[string]any{"containers": []any{map[string]any{"name": "app", "image": "nginx:1.27-alpine"}}},
		"status":   map[string]any{"phase": phase},
	}
}

// newEngine returns an engine over a fake cluster with three Pods (web-0 and
// web-1 Running with app=web, db Pending with app=db) and a workspace in a
// temp dir.
func newEngine(t *testing.T) (*Engine, *challenge.Challenge) {
	t.Helper()
	k, _ := kubetest.New(
		pod("web-0", "Running", map[string]any{"app": "web"}),
		pod("web-1", "Running", map[string]any{"app": "web"}),
		pod("db", "Pending", map[string]any{"app": "db"}),
		map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": ns}},
	)
	ws := t.TempDir()
	return &Engine{K: k, Workspace: func(*challenge.Challenge) string { return ws }}, &challenge.Challenge{ID: "test-001"}
}

// run runs one check and returns its message ("" when it passes).
func run(e *Engine, ch *challenge.Challenge, ck challenge.Check) string {
	ck.Name = "check"
	return e.runOne(context.Background(), ch, ck).Message
}

func TestResourceChecks(t *testing.T) {
	e, ch := newEngine(t)
	running := challenge.Assertion{Path: ".status.phase", Equals: "Running"}
	cases := []struct {
		name string
		ck   challenge.Check
		want string // "" = passes, else a substring of the message
	}{
		{"object exists", challenge.Check{Resource: "pods", ObjName: "web-0"}, ""},
		{"object missing", challenge.Check{Resource: "pods", ObjName: "api"}, "Pod api not found"},
		{"assert holds", challenge.Check{Resource: "pods", ObjName: "web-0", Assert: []challenge.Assertion{running}}, ""},
		{"assert fails", challenge.Check{Resource: "pods", ObjName: "db", Assert: []challenge.Assertion{running}}, "Pending"},
		{"absent and gone", challenge.Check{Resource: "pods", ObjName: "api", Absent: true}, ""},
		{"absent but there", challenge.Check{Resource: "pods", ObjName: "db", Absent: true}, "still exists"},
		{"absent by selector", challenge.Check{Resource: "pods", Selector: "app=web", Absent: true}, "2 pods still exist"},
		{"unknown type, absent", challenge.Check{Resource: "widgets", Absent: true}, ""},
		{"unknown type", challenge.Check{Resource: "widgets"}, `resource type "widgets" not found`},
		{"selector, all match", challenge.Check{Resource: "pods", Selector: "app=web", Assert: []challenge.Assertion{running}}, ""},
		{"all must match", challenge.Check{Resource: "pods", Assert: []challenge.Assertion{running}}, "db: "},
		{"any may match", challenge.Check{Resource: "pods", Match: "any", Assert: []challenge.Assertion{running}}, ""},
		{"none match", challenge.Check{Resource: "pods", Selector: "app=db", Match: "any", Assert: []challenge.Assertion{running}}, "none matched"},
		{"selector finds nothing", challenge.Check{Resource: "pods", Selector: "app=api"}, "no pods found"},
		{"count", challenge.Check{Resource: "pods", Selector: "app=web", Count: &challenge.Assertion{Equals: 2}}, ""},
		{"wrong count", challenge.Check{Resource: "pods", Count: &challenge.Assertion{Equals: 2}}, "count of pods"},
		{"count of zero", challenge.Check{Resource: "pods", Selector: "app=api", Count: &challenge.Assertion{Equals: 0}}, ""},
		{"cluster-scoped", challenge.Check{Resource: "namespaces", ObjName: ns}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := run(e, ch, c.ck)
			if (c.want == "" && got != "") || (c.want != "" && !strings.Contains(got, c.want)) {
				t.Errorf("%s: message %q; want %q", c.name, got, c.want)
			}
		})
	}
}

// TestMissingFlag checks that only "the object isn't there" failures set
// CheckResult.Missing, which the "did you apply it?" tip relies on.
func TestMissingFlag(t *testing.T) {
	e, ch := newEngine(t)
	cases := []struct {
		name string
		ck   challenge.Check
		want bool
	}{
		{"object missing", challenge.Check{Resource: "pods", ObjName: "api"}, true},
		{"selector finds nothing", challenge.Check{Resource: "pods", Selector: "app=api"}, true},
		{"exec pod missing", challenge.Check{Type: challenge.CheckExec, Pod: "api", Command: []string{"true"}}, true},
		{"assert fails", challenge.Check{Resource: "pods", ObjName: "db", Assert: []challenge.Assertion{{Path: ".status.phase", Equals: "Running"}}}, false},
		{"unknown type", challenge.Check{Resource: "widgets"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.ck.Name = "check"
			if got := e.runOne(context.Background(), ch, c.ck); got.Missing != c.want {
				t.Errorf("Missing = %v (message %q); want %v", got.Missing, got.Message, c.want)
			}
		})
	}
}

func TestCanICheck(t *testing.T) {
	k, typed := kubetest.New()
	// The fake API server allows only "get pods".
	typed.PrependReactor("create", "subjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		sar := a.(k8stesting.CreateAction).GetObject().(*authv1.SubjectAccessReview)
		attrs := sar.Spec.ResourceAttributes
		sar.Status.Allowed = attrs.Verb == "get" && attrs.Resource == "pods"
		return true, sar, nil
	})
	e := &Engine{K: k}
	ch := &challenge.Challenge{ID: "test-001"}
	yes, no := true, false
	cases := []struct {
		verb   string
		expect *bool
		want   string
	}{
		{"get", &yes, ""},
		{"delete", &no, ""},
		{"delete", &yes, "cannot delete pods in kc-test-001"},
		{"get", &no, "can get pods in kc-test-001, but should not"},
	}
	for _, c := range cases {
		ck := challenge.Check{Type: challenge.CheckCanI, As: "system:serviceaccount:kc-test-001:app", Verb: c.verb, Resource: "pods", Expect: c.expect}
		if got := run(e, ch, ck); (c.want == "" && got != "") || (c.want != "" && !strings.Contains(got, c.want)) {
			t.Errorf("%s, expect %v: message %q; want %q", c.verb, *c.expect, got, c.want)
		}
	}
}

func TestFileAndAnswerChecks(t *testing.T) {
	e, ch := newEngine(t)
	ws := e.Workspace(ch)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("solution.yaml", "apiVersion: v1\nkind: Service\nmetadata: {name: web}\n---\napiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web}\nspec: {replicas: 3}\n")
	write("answer.txt", "# header written by kc\n  Running \n")

	cases := []struct {
		name string
		ck   challenge.Check
		want string
	}{
		{"file, selected doc", challenge.Check{Type: challenge.CheckFile, Path: "solution.yaml", Select: map[string]string{"kind": "Deployment"},
			Assert: []challenge.Assertion{{Path: ".spec.replicas", Equals: 3}}}, ""},
		{"file, no such doc", challenge.Check{Type: challenge.CheckFile, Path: "solution.yaml", Select: map[string]string{"kind": "Ingress"}}, "no document matches"},
		{"file missing", challenge.Check{Type: challenge.CheckFile, Path: "other.yaml"}, "cannot read other.yaml"},
		{"answer, fixed value", challenge.Check{Type: challenge.CheckAnswer, Path: "answer.txt", Assert: []challenge.Assertion{{Equals: "Running"}}}, ""},
		{"answer, wrong value", challenge.Check{Type: challenge.CheckAnswer, Path: "answer.txt", Assert: []challenge.Assertion{{Equals: "Pending"}}}, "not the right answer"},
		{"answer from the cluster", challenge.Check{Type: challenge.CheckAnswer, Path: "answer.txt",
			FromResource: &challenge.ValueRef{Resource: "pods", ObjName: "web-0", Path: ".status.phase"}}, ""},
		{"answer differs from the cluster", challenge.Check{Type: challenge.CheckAnswer, Path: "answer.txt",
			FromResource: &challenge.ValueRef{Resource: "pods", ObjName: "db", Path: ".status.phase"}}, "not the right answer"},
		{"answer file missing", challenge.Check{Type: challenge.CheckAnswer, Path: "missing.txt"}, "write your answer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := run(e, ch, c.ck); (c.want == "" && got != "") || (c.want != "" && !strings.Contains(got, c.want)) {
				t.Errorf("%s: message %q; want %q", c.name, got, c.want)
			}
		})
	}

	write("answer.txt", "# only the header\n")
	if got := run(e, ch, challenge.Check{Type: challenge.CheckAnswer, Path: "answer.txt", Assert: []challenge.Assertion{{Equals: "x"}}}); !strings.Contains(got, "is empty") {
		t.Errorf("an answer with only the header: message %q; want it to say the file is empty", got)
	}
}

func TestScriptCheck(t *testing.T) {
	e, ch := newEngine(t)
	cases := []struct {
		run, want string
	}{
		{"true", ""},
		{"echo working on it; echo the real reason; exit 1", "the real reason"},
		{"exit 3", "exit status 3"},
		{`[ "$KC_ID" = test-001 ] && [ "$KC_NS" = kc-test-001 ]`, ""},
	}
	for _, c := range cases {
		if got := run(e, ch, challenge.Check{Type: challenge.CheckScript, Run: c.run}); (c.want == "" && got != "") || (c.want != "" && !strings.Contains(got, c.want)) {
			t.Errorf("script %q: message %q; want %q", c.run, got, c.want)
		}
	}
}

func TestVerifyStopsOnFail(t *testing.T) {
	e, _ := newEngine(t)
	ch := &challenge.Challenge{ID: "test-001", Checks: []challenge.Check{
		{Name: "web-0", Resource: "pods", ObjName: "web-0"},
		{Name: "api", Resource: "pods", ObjName: "api"},
		{Name: "db", Resource: "pods", ObjName: "db"},
	}}
	rep := e.VerifyChecks(context.Background(), ch, ch.Checks, Options{NoWait: true})
	if rep.Passed() || rep.Failed() != 1 || len(rep.Results) != 3 {
		t.Errorf("VerifyChecks() = %d results, %d failed; want 3 results, 1 failed", len(rep.Results), rep.Failed())
	}
	rep = e.VerifyChecks(context.Background(), ch, ch.Checks, Options{NoWait: true, StopOnFail: true})
	if len(rep.Results) != 2 {
		t.Errorf("VerifyChecks(StopOnFail) = %d results; want 2", len(rep.Results))
	}
}

package runner

import (
	"context"
	"path/filepath"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube/kubetest"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/verify"
)

func pod(name string) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": "kc-tasks-001"},
		"spec":     map[string]any{"containers": []any{map[string]any{"name": "app", "image": "nginx:1.27-alpine"}}},
	}
}

// TestVerifyTasks walks a challenge with two tasks: passing the first one
// unlocks the second without completing the challenge, and only passing the
// second completes it.
func TestVerifyTasks(t *testing.T) {
	k, _ := kubetest.New(pod("first"))
	st, err := store.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ch := &challenge.Challenge{ID: "tasks-001", Difficulty: 3, Tasks: []challenge.Task{
		{Title: "one", Checks: []challenge.Check{{Name: "first exists", Resource: "pods", ObjName: "first"}}},
		{Title: "two", Checks: []challenge.Check{{Name: "second exists", Resource: "pods", ObjName: "second"}}},
	}}
	r := New(nil, k, st, t.TempDir())
	ctx := context.Background()
	verifyOnce := func() VerifyResult {
		t.Helper()
		res, err := r.Verify(ctx, ch, verify.Options{NoWait: true})
		if err != nil {
			t.Fatalf("Verify() error: %v", err)
		}
		return res
	}
	progress := func() store.Progress {
		t.Helper()
		p, err := st.Get(ch.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Task 1 passes: task 2 unlocks, nothing is completed.
	if res := verifyOnce(); res.Unlocked != 2 || res.JustCompleted {
		t.Fatalf("first verify: Unlocked %d, JustCompleted %v; want 2, false", res.Unlocked, res.JustCompleted)
	}
	if p := progress(); p.Task != 1 || p.Done() {
		t.Fatalf("after task 1: Task %d, Done %v; want 1, false", p.Task, p.Done())
	}

	// Task 2 fails until its object exists.
	if res := verifyOnce(); res.Report.Passed() || res.JustCompleted {
		t.Fatalf("task 2 unsolved: passed %v, JustCompleted %v; want false, false", res.Report.Passed(), res.JustCompleted)
	}
	gvr := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	second := &unstructured.Unstructured{Object: pod("second")}
	if _, err := k.Dynamic.Resource(gvr).Namespace("kc-tasks-001").Create(ctx, second, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if res := verifyOnce(); !res.JustCompleted || res.Points == 0 {
		t.Fatalf("task 2 solved: JustCompleted %v, %d points; want true and points", res.JustCompleted, res.Points)
	}
	if p := progress(); !p.Done() {
		t.Errorf("after task 2: Done false; want true")
	}
}

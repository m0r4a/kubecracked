package verify

import (
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

func ptr[T any](v T) *T { return &v }

func TestEvaluate(t *testing.T) {
	pod := map[string]any{
		"metadata": map[string]any{
			"name":        "web",
			"labels":      map[string]any{"app": "web"},
			"annotations": map[string]any{"kubernetes.io/change-cause": "upgrade"},
		},
		"spec": map[string]any{
			"replicas": int64(3),
			"containers": []any{
				map[string]any{"name": "a", "image": "nginx:1.27", "ports": []any{map[string]any{"containerPort": int64(80)}}},
				map[string]any{"name": "b", "image": "busybox:1.37"},
			},
		},
	}
	cases := []struct {
		name string
		a    challenge.Assertion
		ok   bool
	}{
		{"equals string", challenge.Assertion{Path: ".metadata.name", Equals: "web"}, true},
		{"equals number from yaml float", challenge.Assertion{Path: ".spec.replicas", Equals: float64(3)}, true},
		{"equals mismatch", challenge.Assertion{Path: ".spec.replicas", Equals: float64(2)}, false},
		{"braces optional", challenge.Assertion{Path: "{.metadata.labels.app}", Equals: "web"}, true},
		{"escaped dots", challenge.Assertion{Path: `.metadata.annotations.kubernetes\.io/change-cause`, Equals: "upgrade"}, true},
		{"filter", challenge.Assertion{Path: `.spec.containers[?(@.name=="b")].image`, Equals: "busybox:1.37"}, true},
		{"contains in list", challenge.Assertion{Path: ".spec.containers[*].name", Contains: "b"}, true},
		{"contains number", challenge.Assertion{Path: ".spec.containers[*].ports[*].containerPort", Contains: float64(80)}, true},
		{"notContains", challenge.Assertion{Path: ".spec.containers[*].name", NotContains: "c"}, true},
		{"exists", challenge.Assertion{Path: ".spec.replicas", Exists: ptr(true)}, true},
		{"missing exists false", challenge.Assertion{Path: ".spec.nope", Exists: ptr(false)}, true},
		{"missing exists true", challenge.Assertion{Path: ".spec.nope", Exists: ptr(true)}, false},
		{"matches", challenge.Assertion{Path: ".spec.containers[0].image", Matches: `^nginx:1\.2\d$`}, true},
		{"gte", challenge.Assertion{Path: ".spec.replicas", Gte: ptr(3.0)}, true},
		{"lt fails", challenge.Assertion{Path: ".spec.replicas", Lt: ptr(3.0)}, false},
		{"in", challenge.Assertion{Path: ".metadata.name", In: []any{"api", "web"}}, true},
		{"len list", challenge.Assertion{Path: ".spec.containers", Len: ptr(2)}, true},
		{"len counts values", challenge.Assertion{Path: ".spec.containers[*].name", Len: ptr(2)}, true},
		{"len one value is one", challenge.Assertion{Path: `.spec.containers[?(@.name=="a")].image`, Len: ptr(1)}, true},
		{"len map", challenge.Assertion{Path: ".metadata.labels", Len: ptr(1)}, true},
		{"each", challenge.Assertion{Path: ".spec.containers[*].image", Each: true, Matches: ":"}, true},
		{"each fails", challenge.Assertion{Path: ".spec.containers[*].image", Each: true, Matches: "nginx"}, false},
		{"joined multi values", challenge.Assertion{Path: "{.metadata.name}{.metadata.labels.app}", Equals: "web web"}, true},
		{"notEquals on missing passes", challenge.Assertion{Path: ".spec.nope", NotEquals: "true"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg := Evaluate(pod, c.a)
			if (msg == "") != c.ok {
				t.Fatalf("ok=%v, got message %q", c.ok, msg)
			}
		})
	}
}

func TestCustomMessage(t *testing.T) {
	msg := Evaluate(map[string]any{}, challenge.Assertion{Path: ".x", Equals: "y", Message: "nope"})
	if msg != "nope" {
		t.Fatalf("got %q", msg)
	}
}

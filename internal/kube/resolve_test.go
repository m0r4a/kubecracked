package kube_test

import (
	"testing"

	"github.com/m0r4a/kubecracked/internal/kube/kubetest"
)

func TestResolve(t *testing.T) {
	k, _ := kubetest.New()
	cases := []struct {
		in, gvr    string
		namespaced bool
	}{
		{"pods", "/v1, Resource=pods", true},
		{"Pods", "/v1, Resource=pods", true},
		{"deployments.apps", "apps/v1, Resource=deployments", true},
		{"deployments.v1.apps", "apps/v1, Resource=deployments", true},
		{"namespaces", "/v1, Resource=namespaces", false},
	}
	for _, c := range cases {
		m, err := k.Resolve(c.in)
		if err != nil {
			t.Errorf("Resolve(%q): %v", c.in, err)
			continue
		}
		if m.GVR.String() != c.gvr || m.Namespaced != c.namespaced {
			t.Errorf("Resolve(%q) = %s namespaced %v; want %s namespaced %v", c.in, m.GVR, m.Namespaced, c.gvr, c.namespaced)
		}
	}
	if _, err := k.Resolve("widgets"); err == nil {
		t.Error("Resolve(widgets) should fail")
	}
}

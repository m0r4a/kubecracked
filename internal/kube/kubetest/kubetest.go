// Package kubetest builds a kube.Client backed by client-go's in-memory fakes,
// for unit tests that need a cluster. It lives apart from package kube so the
// fakes never end up in the kc binary.
package kubetest

import (
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/m0r4a/kubecracked/internal/kube"
)

// resources are the kinds the fake cluster knows, by plural name.
var resources = []struct {
	gvk        schema.GroupVersionKind
	plural     string
	namespaced bool
}{
	{schema.GroupVersionKind{Version: "v1", Kind: "Pod"}, "pods", true},
	{schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, "configmaps", true},
	{schema.GroupVersionKind{Version: "v1", Kind: "Service"}, "services", true},
	{schema.GroupVersionKind{Version: "v1", Kind: "Namespace"}, "namespaces", false},
	{schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, "deployments", true},
}

// New returns a Client whose dynamic client holds objs and whose typed
// client is an empty fake clientset (add reactors to it for
// SubjectAccessReviews). Objects are plain maps, as in YAML:
//
//	kubetest.New(map[string]any{"apiVersion": "v1", "kind": "Pod", ...})
func New(objs ...map[string]any) (*kube.Client, *kubefake.Clientset) {
	mapper := meta.NewDefaultRESTMapper(nil)
	listKinds := map[schema.GroupVersionResource]string{}
	for _, r := range resources {
		scope := meta.RESTScopeRoot
		if r.namespaced {
			scope = meta.RESTScopeNamespace
		}
		gvr := r.gvk.GroupVersion().WithResource(r.plural)
		mapper.AddSpecific(r.gvk, gvr, r.gvk.GroupVersion().WithResource(r.gvk.Kind), scope)
		listKinds[gvr] = r.gvk.Kind + "List"
	}
	var runtimeObjs []runtime.Object
	for _, o := range objs {
		runtimeObjs = append(runtimeObjs, &unstructured.Unstructured{Object: o})
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, runtimeObjs...)
	typed := kubefake.NewClientset()
	return kube.NewFromClients(dyn, typed, mapper), typed
}

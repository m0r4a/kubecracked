// Package kube wraps client-go plus the kubectl/helm binaries.
package kube

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

// Client talks to the cluster kc is configured for.
type Client struct {
	// Settings are what kc was told to use; Context below is the context
	// it resolved to.
	Settings Settings
	Context  string
	Server   string
	Dynamic  dynamic.Interface
	Typed    kubernetes.Interface

	// AllowNodeAccess reports node-access even when the nodes aren't kind
	// nodes (config nodeChallenges).
	AllowNodeAccess bool

	mu             sync.Mutex
	disc           discovery.CachedDiscoveryInterface // nil in tests
	mapper         meta.ResettableRESTMapper
	short          meta.RESTMapper
	lastInvalidate time.Time
}

// Settings say which kubeconfig and context kc talks to. Empty fields mean
// kubectl's defaults ($KUBECONFIG or ~/.kube/config, and its current-context).
// When set, they are also passed to kubectl, helm and scripts, so every tool
// talks to the same cluster.
type Settings struct {
	Kubeconfig string
	Context    string
}

// New builds a client from the default kubeconfig loading rules (the same
// cluster kubectl talks to), honouring the overrides in s.
func New(s Settings) (*Client, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if s.Kubeconfig != "" {
		rules.ExplicitPath = s.Kubeconfig
	}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: s.Context})
	raw, err := cc.RawConfig()
	if err != nil {
		return nil, fmt.Errorf("loading kubeconfig: %w", err)
	}
	current := raw.CurrentContext
	if s.Context != "" {
		current = s.Context
	}
	if err := checkContext(raw.Contexts, current, rules); err != nil {
		return nil, err
	}
	cfg, err := cc.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("building client config: %w", err)
	}
	cfg.QPS, cfg.Burst = 50, 100
	// Without a timeout, a dead API server hangs the TUI header and kc doctor.
	cfg.Timeout = 30 * time.Second
	cfg.WarningHandler = rest.NoWarnings{}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	typed, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	disc := memory.NewMemCacheClient(typed.Discovery())
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(disc)
	return &Client{
		Settings: s,
		Context:  current,
		Server:   cfg.Host,
		Dynamic:  dyn,
		Typed:    typed,
		disc:     disc,
		mapper:   mapper,
		short:    restmapper.NewShortcutExpander(mapper, disc, func(string) {}),
	}, nil
}

// Healthy reports why the cluster can't run challenges, or nil: the API
// server must be ready and kc's user must still be allowed everything. A
// challenge that breaks the cluster for good (an empty etcd loses kubeadm's
// admin RBAC) fails the second test.
func (c *Client) Healthy(ctx context.Context) error {
	ready, err := c.Typed.Discovery().RESTClient().Get().AbsPath("/readyz").DoRaw(ctx)
	if err != nil {
		return fmt.Errorf("the API server isn't ready: %w", err)
	}
	if strings.TrimSpace(string(ready)) != "ok" {
		return fmt.Errorf("the API server isn't ready: %s", ready)
	}
	review := &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{
		ResourceAttributes: &authv1.ResourceAttributes{Verb: "*", Group: "*", Resource: "*"},
	}}
	out, err := c.Typed.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("checking permissions: %w", err)
	}
	if !out.Status.Allowed {
		return errors.New("kc's user is no longer allowed everything on the cluster")
	}
	return nil
}

// NewFromClients builds a Client from clients that already exist, with a
// fixed REST mapper and no discovery: resources are resolved by their plural
// name only (no short names). Tests use it with client-go's fakes (see
// package kubetest).
func NewFromClients(dyn dynamic.Interface, typed kubernetes.Interface, mapper meta.RESTMapper) *Client {
	m := fixedMapper{mapper}
	return &Client{Dynamic: dyn, Typed: typed, mapper: m, short: m}
}

// fixedMapper is a RESTMapper that never changes, so resetting it does nothing.
type fixedMapper struct{ meta.RESTMapper }

func (fixedMapper) Reset() {}

// checkContext turns client-go's cryptic "no configuration has been provided"
// into an actionable message when no usable context is selected.
func checkContext(contexts map[string]*clientcmdapi.Context, current string, rules *clientcmd.ClientConfigLoadingRules) error {
	files := rules.ExplicitPath
	if files == "" {
		files = strings.Join(rules.GetLoadingPrecedence(), ":")
	}
	names := slices.Sorted(maps.Keys(contexts))
	available := "it has no contexts at all"
	if len(names) > 0 {
		available = "available: " + strings.Join(names, ", ")
	}
	switch {
	case current == "":
		return fmt.Errorf("kubeconfig %s has no current-context; set `context:` in the kc config (kc config path) or pass --context (%s)", files, available)
	case len(contexts) > 0:
		if _, ok := contexts[current]; !ok {
			return fmt.Errorf("context %q not found in kubeconfig %s (%s); note that --context takes a context name, not a file path", current, files, available)
		}
	}
	return nil
}

// Mapping describes a resolved resource.
type Mapping struct {
	GVR        schema.GroupVersionResource
	Kind       string
	Namespaced bool
}

// Resolve turns "pods", "po", "deploy", "deployments.apps" or
// "ciliumnetworkpolicies.cilium.io" into a GVR. On a miss it refreshes
// discovery, at most every 10 seconds, so freshly created CRDs are found
// without a full discovery on every verify.
func (c *Client) Resolve(resource string) (Mapping, error) {
	m, err := c.resolve(resource)
	if err == nil || !c.refreshDiscovery() {
		return m, err
	}
	return c.resolve(resource)
}

// refreshDiscovery drops the cached API discovery, unless it was dropped less
// than 10 seconds ago. It reports whether it did.
func (c *Client) refreshDiscovery() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disc == nil || time.Since(c.lastInvalidate) < 10*time.Second {
		return false
	}
	c.disc.Invalidate()
	c.mapper.Reset()
	c.lastInvalidate = time.Now()
	return true
}

func (c *Client) resolve(resource string) (Mapping, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	gvr, gr := schema.ParseResourceArg(strings.ToLower(resource))
	var in schema.GroupVersionResource
	if gvr != nil {
		in = *gvr
	} else {
		in = gr.WithVersion("")
	}
	full, err := c.short.ResourceFor(in)
	if err != nil && gvr != nil {
		// "x.y.z" parses both as resource.version.group and as resource.group:
		// try the second reading too.
		full, err = c.short.ResourceFor(gr.WithVersion(""))
	}
	if err != nil {
		return Mapping{}, err
	}
	gvk, err := c.short.KindFor(full)
	if err != nil {
		return Mapping{}, err
	}
	rm, err := c.short.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return Mapping{}, err
	}
	return Mapping{GVR: rm.Resource, Kind: gvk.Kind, Namespaced: rm.Scope.Name() == meta.RESTScopeNameNamespace}, nil
}

func (c *Client) ri(m Mapping, ns string) dynamic.ResourceInterface {
	if m.Namespaced {
		return c.Dynamic.Resource(m.GVR).Namespace(ns)
	}
	return c.Dynamic.Resource(m.GVR)
}

// Get returns one object. ns is ignored for cluster-scoped resources.
func (c *Client) Get(ctx context.Context, m Mapping, ns, name string) (*unstructured.Unstructured, error) {
	return c.ri(m, ns).Get(ctx, name, metav1.GetOptions{})
}

// List returns the objects matching the label and field selectors. ns is
// ignored for cluster-scoped resources.
func (c *Client) List(ctx context.Context, m Mapping, ns, labelSel, fieldSel string) ([]unstructured.Unstructured, error) {
	l, err := c.ri(m, ns).List(ctx, metav1.ListOptions{LabelSelector: labelSel, FieldSelector: fieldSel})
	if err != nil {
		return nil, err
	}
	return l.Items, nil
}

// Env describes what the cluster and host provide.
type Env struct {
	Context       string
	Server        string
	ServerVersion string
	Nodes         int
	Has           map[string]bool
	Err           error
}

// Probe inspects the cluster for features challenges may require.
func (c *Client) Probe(ctx context.Context) Env {
	env := Env{Context: c.Context, Server: c.Server, Has: map[string]bool{}}
	v, err := c.Typed.Discovery().ServerVersion()
	if err != nil {
		env.Err = err
		return env
	}
	env.ServerVersion = v.GitVersion
	// The internet check can take its whole timeout offline: run it alongside the API calls.
	internet := make(chan bool, 1)
	go func() { internet <- hasInternet(ctx) }()
	groups, _ := c.disc.ServerGroups()
	if groups != nil {
		for _, g := range groups.Groups {
			switch g.Name {
			case "cilium.io":
				env.Has[challenge.ReqCilium] = true
			case "metrics.k8s.io":
				env.Has[challenge.ReqMetrics] = true
			}
		}
	}
	if nodes, err := c.Typed.CoreV1().Nodes().List(ctx, metav1.ListOptions{}); err == nil {
		env.Nodes = len(nodes.Items)
		// Node challenges break nodes on purpose: only on disposable kind
		// clusters, whose nodes are Docker containers, unless forced.
		kind := len(nodes.Items) > 0
		workers := 0
		for _, n := range nodes.Items {
			if !strings.HasPrefix(n.Spec.ProviderID, "kind://") {
				kind = false
			}
			if _, cp := n.Labels["node-role.kubernetes.io/control-plane"]; !cp {
				workers++
			}
		}
		_, dockerErr := exec.LookPath("docker")
		env.Has[challenge.ReqNodeAccess] = c.AllowNodeAccess || (kind && dockerErr == nil)
		// Labels, taints and full nodes only reach the API, so Docker isn't needed.
		env.Has[challenge.ReqNodeChanges] = c.AllowNodeAccess || kind
		env.Has[challenge.ReqMultiWorker] = workers >= 2
	}
	if ics, err := c.Typed.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{}); err == nil && len(ics.Items) > 0 {
		env.Has[challenge.ReqIngress] = true
	}
	if scs, err := c.Typed.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); err == nil {
		for _, sc := range scs.Items {
			if sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" ||
				sc.Annotations["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
				env.Has[challenge.ReqDefaultStorage] = true
			}
		}
	}
	if _, err := exec.LookPath("helm"); err == nil {
		env.Has[challenge.ReqHelm] = true
	}
	env.Has[challenge.ReqGatewayAPI] = c.hasAcceptedGatewayClass(ctx)
	env.Has[challenge.ReqServiceTopology] = c.hasServiceTopology(ctx, env.Has[challenge.ReqCilium])
	env.Has[challenge.ReqInternet] = <-internet
	return env
}

// hasServiceTopology reports whether Services honour trafficDistribution:
// Cilium's kube-proxy replacement only does with enable-service-topology,
// kube-proxy always does.
func (c *Client) hasServiceTopology(ctx context.Context, cilium bool) bool {
	if cilium {
		cm, err := c.Typed.CoreV1().ConfigMaps("kube-system").Get(ctx, "cilium-config", metav1.GetOptions{})
		return err == nil && cm.Data["enable-service-topology"] == "true"
	}
	_, err := c.Typed.AppsV1().DaemonSets("kube-system").Get(ctx, "kube-proxy", metav1.GetOptions{})
	return err == nil
}

// hasInternet reports whether this machine reaches a public site. Any HTTP
// answer counts: only a network error or the timeout means offline.
func hasInternet(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://example.com", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// hasAcceptedGatewayClass reports whether the Gateway API is installed and a
// controller accepted at least one GatewayClass, so Gateways can work.
func (c *Client) hasAcceptedGatewayClass(ctx context.Context) bool {
	gvr := schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}
	list, err := c.Dynamic.Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return false
	}
	for _, gc := range list.Items {
		conditions, _, _ := unstructured.NestedSlice(gc.Object, "status", "conditions")
		for _, cond := range conditions {
			m, _ := cond.(map[string]any)
			if m["type"] == "Accepted" && m["status"] == "True" {
				return true
			}
		}
	}
	return false
}

// Missing returns the requirements not satisfied by env.
func (e Env) Missing(reqs []string) []string {
	var out []string
	for _, r := range reqs {
		if !e.Has[r] {
			out = append(out, r)
		}
	}
	return out
}

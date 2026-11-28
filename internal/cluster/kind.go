// Package cluster manages the local kind cluster kubecracked runs on by
// default: 1 control plane + workers, Cilium as CNI (kube-proxy replacement
// and ingress controller) and metrics-server, all installed with Helm.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/m0r4a/kubecracked/internal/kube"
)

const (
	// DefaultName is the kind cluster's name when the config sets none.
	DefaultName      = "kubecracked"
	ciliumRepo       = "https://helm.cilium.io"
	metricsRepo      = "https://kubernetes-sigs.github.io/metrics-server/"
	defaultWorkers   = 2
	addonWaitTimeout = "10m"

	// gatewayAPIVersion is the newest Gateway API release the installed Cilium
	// supports (Cilium 1.20 supports v1.6.3, see its Gateway API docs). Newer
	// CRDs can break its Gateway controller.
	gatewayAPIVersion = "v1.6.3"
	gatewayAPICRDs    = "https://github.com/kubernetes-sigs/gateway-api/releases/download/" + gatewayAPIVersion + "/standard-install.yaml"

	// DefaultNodeImage is the newest Kubernetes the installed Cilium supports
	// (see its Kubernetes compatibility matrix), built for kind v0.33. kind's
	// own default (v1.37) is newer than Cilium 1.20 supports.
	DefaultNodeImage = "kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed"
)

// gatewayPool gives LoadBalancer IPs to the Services Cilium creates for
// Gateways, and only to those, so Gateways get an address and become
// Programmed. The IPs are only reachable from inside the cluster.
const gatewayPool = `apiVersion: cilium.io/v2
kind: CiliumLoadBalancerIPPool
metadata:
  name: kubecracked-gateways
spec:
  blocks:
    - cidr: 10.250.251.0/26
  serviceSelector:
    matchExpressions:
      - {key: io.cilium.gateway/owning-gateway, operator: Exists}
`

// Options describe the cluster to create.
type Options struct {
	Name string
	// Kubeconfig is where the cluster's kubeconfig is written.
	Kubeconfig string
	// NodeImage is the kindest/node image; empty uses DefaultNodeImage.
	NodeImage string
	// CiliumVersion pins the Cilium chart; empty installs the latest.
	CiliumVersion string
	Workers       int
	Log           func(format string, args ...any)
}

// KubeconfigPath is where kc keeps the kubeconfig of a managed cluster.
func KubeconfigPath(name string) string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "kubecracked", "kind-"+name+".kubeconfig")
}

// Context is the kubeconfig context kind creates for a cluster.
func Context(name string) string { return "kind-" + name }

// MissingTools lists required binaries that aren't on PATH.
func MissingTools() []string {
	var out []string
	for _, t := range []string{"docker", "kind", "kubectl", "helm"} {
		if _, err := exec.LookPath(t); err != nil {
			out = append(out, t)
		}
	}
	return out
}

// Exists reports whether kind knows a cluster with this name.
func Exists(ctx context.Context, name string) (bool, error) {
	r := kube.Run(ctx, "", nil, "", "kind", "get", "clusters")
	if r.ExitCode != 0 {
		return false, fmt.Errorf("kind get clusters: %s", r.Output())
	}
	return slices.Contains(strings.Fields(r.Stdout), name), nil
}

func (o *Options) defaults() {
	if o.Name == "" {
		o.Name = DefaultName
	}
	if o.Kubeconfig == "" {
		o.Kubeconfig = KubeconfigPath(o.Name)
	}
	if o.Workers <= 0 {
		o.Workers = defaultWorkers
	}
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
}

func kindConfig(workers int) string {
	var b strings.Builder
	b.WriteString(`kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  disableDefaultCNI: true
  kubeProxyMode: none
nodes:
  - role: control-plane
`)
	for range workers {
		b.WriteString("  - role: worker\n")
	}
	return b.String()
}

// Up creates the cluster if needed and installs/updates the add-ons. It is
// idempotent: running it on an existing cluster refreshes the kubeconfig and
// upgrades Cilium and metrics-server.
func Up(ctx context.Context, o Options) error {
	o.defaults()
	if miss := MissingTools(); len(miss) > 0 {
		return fmt.Errorf("missing tools: %s", strings.Join(miss, ", "))
	}
	if r := kube.Run(ctx, "", nil, "", "docker", "info", "--format", "{{.ServerVersion}}"); r.ExitCode != 0 {
		return fmt.Errorf("docker is not running: %s", r.Output())
	}
	if err := os.MkdirAll(filepath.Dir(o.Kubeconfig), 0o755); err != nil {
		return err
	}

	exists, err := Exists(ctx, o.Name)
	if err != nil {
		return err
	}
	if exists {
		o.Log("cluster %s already exists, refreshing kubeconfig", o.Name)
		if r := kube.Run(ctx, "", nil, "", "kind", "export", "kubeconfig", "--name", o.Name, "--kubeconfig", o.Kubeconfig); r.ExitCode != 0 {
			return fmt.Errorf("kind export kubeconfig: %s", r.Output())
		}
	} else {
		o.Log("creating kind cluster %s (1 control plane + %d workers)", o.Name, o.Workers)
		image := o.NodeImage
		if image == "" {
			image = DefaultNodeImage
		}
		args := []string{"create", "cluster", "--name", o.Name, "--kubeconfig", o.Kubeconfig, "--config", "-", "--image", image}
		if r := kube.Run(ctx, kindConfig(o.Workers), nil, "", "kind", args...); r.ExitCode != 0 {
			return fmt.Errorf("kind create cluster: %s", r.Output())
		}
	}

	kc := []string{"--kubeconfig", o.Kubeconfig, "--kube-context", Context(o.Name)}
	helm := func(args ...string) error {
		r := kube.Run(ctx, "", nil, "", "helm", append(args, kc...)...)
		if r.ExitCode != 0 {
			return errors.New(r.Output())
		}
		return nil
	}

	kubectl := func(stdin string, args ...string) error {
		args = append([]string{"--kubeconfig", o.Kubeconfig, "--context", Context(o.Name)}, args...)
		if r := kube.Run(ctx, stdin, nil, "", "kubectl", args...); r.ExitCode != 0 {
			return errors.New(r.Output())
		}
		return nil
	}

	// Cilium only starts its Gateway controller when the CRDs already exist.
	o.Log("installing the Gateway API %s CRDs", gatewayAPIVersion)
	if err := kubectl("", "apply", "--server-side", "-f", gatewayAPICRDs); err != nil {
		return fmt.Errorf("installing the Gateway API CRDs: %w", err)
	}

	o.Log("installing Cilium (CNI, kube-proxy replacement, ingress and Gateway API controller)")
	cilium := []string{"upgrade", "--install", "cilium", "cilium", "--repo", ciliumRepo, "-n", "kube-system",
		"--set", "kubeProxyReplacement=true",
		"--set", "k8sServiceHost=" + o.Name + "-control-plane",
		"--set", "k8sServicePort=6443",
		"--set", "ipam.mode=kubernetes",
		"--set", "operator.replicas=1",
		"--set", "ingressController.enabled=true",
		"--set", "ingressController.loadbalancerMode=shared",
		"--set", "gatewayAPI.enabled=true",
		"--wait", "--timeout", addonWaitTimeout}
	if o.CiliumVersion != "" {
		cilium = append(cilium, "--version", o.CiliumVersion)
	}
	if err := helm(cilium...); err != nil {
		return fmt.Errorf("installing cilium: %w", err)
	}

	// helm upgrade doesn't restart Cilium when only its config changed (on an
	// existing cluster), so restart it to pick up the Gateway API settings.
	o.Log("restarting Cilium")
	if err := kubectl("", "-n", "kube-system", "rollout", "restart", "deployment/cilium-operator", "daemonset/cilium"); err != nil {
		return fmt.Errorf("restarting cilium: %w", err)
	}
	for _, w := range []string{"deployment/cilium-operator", "daemonset/cilium"} {
		if err := kubectl("", "-n", "kube-system", "rollout", "status", w, "--timeout=5m"); err != nil {
			return fmt.Errorf("waiting for %s: %w", w, err)
		}
	}

	o.Log("waiting for nodes to be Ready")
	if err := kubectl("", "wait", "--for=condition=Ready", "nodes", "--all", "--timeout=5m"); err != nil {
		return fmt.Errorf("nodes not ready: %w", err)
	}

	o.Log("creating the LoadBalancer IP pool for Gateways")
	if err := kubectl(gatewayPool, "apply", "-f", "-"); err != nil {
		return fmt.Errorf("creating the Gateway IP pool: %w", err)
	}

	o.Log("installing metrics-server")
	if err := helm("upgrade", "--install", "metrics-server", "metrics-server", "--repo", metricsRepo, "-n", "kube-system",
		"--set", "args={--kubelet-insecure-tls}", "--wait", "--timeout", addonWaitTimeout); err != nil {
		return fmt.Errorf("installing metrics-server: %w", err)
	}
	return nil
}

// Down deletes the cluster and its kubeconfig file.
func Down(ctx context.Context, name, kubeconfig string) error {
	if name == "" {
		name = DefaultName
	}
	if kubeconfig == "" {
		kubeconfig = KubeconfigPath(name)
	}
	if r := kube.Run(ctx, "", nil, "", "kind", "delete", "cluster", "--name", name); r.ExitCode != 0 {
		return fmt.Errorf("kind delete cluster: %s", r.Output())
	}
	if err := os.Remove(kubeconfig); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

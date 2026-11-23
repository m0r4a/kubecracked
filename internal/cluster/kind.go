// Package cluster manages the local kind cluster kubecracked runs on by
// default: 1 control plane + workers, Cilium as CNI (kube-proxy replacement
// and ingress controller) and metrics-server, all installed with Helm.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/m0r4a/kubecracked/internal/kube"
)

const (
	DefaultName      = "kubecracked"
	ciliumRepo       = "https://helm.cilium.io"
	metricsRepo      = "https://kubernetes-sigs.github.io/metrics-server/"
	defaultWorkers   = 2
	addonWaitTimeout = "10m"
)

// Options describe the cluster to create.
type Options struct {
	Name string
	// Kubeconfig is where the cluster's kubeconfig is written.
	Kubeconfig string
	// NodeImage pins the kindest/node image; empty uses kind's default.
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
		args := []string{"create", "cluster", "--name", o.Name, "--kubeconfig", o.Kubeconfig, "--config", "-"}
		if o.NodeImage != "" {
			args = append(args, "--image", o.NodeImage)
		}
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

	o.Log("installing Cilium (CNI, kube-proxy replacement, ingress controller)")
	cilium := []string{"upgrade", "--install", "cilium", "cilium", "--repo", ciliumRepo, "-n", "kube-system",
		"--set", "kubeProxyReplacement=true",
		"--set", "k8sServiceHost=" + o.Name + "-control-plane",
		"--set", "k8sServicePort=6443",
		"--set", "ipam.mode=kubernetes",
		"--set", "operator.replicas=1",
		"--set", "ingressController.enabled=true",
		"--set", "ingressController.loadbalancerMode=shared",
		"--wait", "--timeout", addonWaitTimeout}
	if o.CiliumVersion != "" {
		cilium = append(cilium, "--version", o.CiliumVersion)
	}
	if err := helm(cilium...); err != nil {
		return fmt.Errorf("installing cilium: %w", err)
	}

	o.Log("waiting for nodes to be Ready")
	if r := kube.Run(ctx, "", nil, "", "kubectl", "--kubeconfig", o.Kubeconfig, "--context", Context(o.Name),
		"wait", "--for=condition=Ready", "nodes", "--all", "--timeout=5m"); r.ExitCode != 0 {
		return fmt.Errorf("nodes not ready: %s", r.Output())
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
	if err := os.Remove(kubeconfig); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Package config loads ~/.config/kubecracked/config.yaml.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

// Config is the content of config.yaml. Every field is optional.
type Config struct {
	// Cluster selects where challenges run: a kind cluster managed by kc
	// (default) or an existing cluster.
	Cluster Cluster `json:"cluster,omitzero"`
	// Kubeconfig path for mode "existing"; empty uses $KUBECONFIG / ~/.kube/config.
	Kubeconfig string `json:"kubeconfig,omitempty"`
	// Context overrides the kubeconfig's current-context (mode "existing").
	Context string `json:"context,omitempty"`
	// Workspace root where challenge files are written.
	Workspace string `json:"workspace,omitempty"`
	// Database path for progress.
	Database string `json:"database,omitempty"`
	// ChallengesDir loads challenges from disk instead of the embedded set.
	ChallengesDir string `json:"challengesDir,omitempty"`
	// Editor opened by kc config edit; defaults to $VISUAL, $EDITOR, then vi.
	Editor string `json:"editor,omitempty"`
	// Locks hides challenges behind their prereqs until those are completed.
	Locks *bool `json:"locks,omitempty"`
	// NodeChallenges allows challenges that break or change nodes on clusters
	// that aren't kind clusters. Off by default: those challenges run on kind only.
	NodeChallenges bool `json:"nodeChallenges,omitempty"`
	// Filters decides which challenges show up.
	Filters Filters `json:"filters,omitzero"`
}

// Cluster modes.
const (
	ModeKind     = "kind"
	ModeExisting = "existing"
)

// Cluster selects and describes the cluster challenges run on.
type Cluster struct {
	// Mode is "kind" (default) or "existing".
	Mode string `json:"mode,omitempty"`
	// Name of the kind cluster (default "kubecracked").
	Name string `json:"name,omitempty"`
	// NodeImage pins kindest/node; empty uses cluster.DefaultNodeImage.
	NodeImage string `json:"nodeImage,omitempty"`
	// CiliumVersion pins the Cilium Helm chart; empty installs the latest.
	CiliumVersion string `json:"ciliumVersion,omitempty"`
	// Workers is the number of worker nodes (default 2).
	Workers int `json:"workers,omitempty"`
}

// KindMode reports whether kc manages a kind cluster.
func (c Config) KindMode() bool { return c.Cluster.Mode == "" || c.Cluster.Mode == ModeKind }

// Filters decide which challenges the TUI and kc list show.
type Filters struct {
	MinDifficulty     int      `json:"minDifficulty,omitempty"`
	MaxDifficulty     int      `json:"maxDifficulty,omitempty"`
	Types             []string `json:"types,omitempty"`
	ExcludeTypes      []string `json:"excludeTypes,omitempty"`
	Categories        []string `json:"categories,omitempty"`
	ExcludeCategories []string `json:"excludeCategories,omitempty"`
	HideCompleted     bool     `json:"hideCompleted,omitempty"`
	// HideUnavailable hides challenges whose requirements the cluster lacks.
	HideUnavailable bool `json:"hideUnavailable,omitempty"`
}

// LocksEnabled reports whether prereqs lock challenges. It defaults to true.
func (c Config) LocksEnabled() bool { return c.Locks == nil || *c.Locks }

// Allows reports whether ch passes the static filters (difficulty, type,
// category). Completion/availability are checked by the caller.
func (f Filters) Allows(ch *challenge.Challenge) bool {
	if f.MinDifficulty > 0 && ch.Difficulty < f.MinDifficulty {
		return false
	}
	if f.MaxDifficulty > 0 && ch.Difficulty > f.MaxDifficulty {
		return false
	}
	if len(f.Types) > 0 && !slices.Contains(f.Types, ch.Type) {
		return false
	}
	if slices.Contains(f.ExcludeTypes, ch.Type) {
		return false
	}
	if len(f.Categories) > 0 && !slices.Contains(f.Categories, ch.Category) {
		return false
	}
	return !slices.Contains(f.ExcludeCategories, ch.Category)
}

// Active reports whether any filter is set.
func (f Filters) Active() bool {
	return f.MinDifficulty > 0 || f.MaxDifficulty > 0 || len(f.Types) > 0 || len(f.ExcludeTypes) > 0 ||
		len(f.Categories) > 0 || len(f.ExcludeCategories) > 0 || f.HideCompleted || f.HideUnavailable
}

// Path is the config file location: $KC_CONFIG, else under $XDG_CONFIG_HOME.
func Path() string {
	if p := os.Getenv("KC_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "config.yaml")
}

// DataDir is where kc keeps its data (progress, kind kubeconfigs):
// $XDG_DATA_HOME/kubecracked, by default ~/.local/share/kubecracked.
func DataDir() string { return xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share")) }

// xdgDir is kc's directory under the XDG base directory named by env, or
// under fallback in the home directory when env isn't set.
func xdgDir(env, fallback string) string {
	base := os.Getenv(env)
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(base, "kubecracked")
}

// Load reads the config file; a missing file yields the zero config.
func Load(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := yaml.UnmarshalStrict(b, &c); err != nil {
		return c, err
	}
	if m := c.Cluster.Mode; m != "" && m != ModeKind && m != ModeExisting {
		return c, fmt.Errorf("cluster.mode must be %q or %q, got %q", ModeKind, ModeExisting, m)
	}
	c.Kubeconfig = Expand(c.Kubeconfig)
	c.Workspace = Expand(c.Workspace)
	c.Database = Expand(c.Database)
	c.ChallengesDir = Expand(c.ChallengesDir)
	return c, nil
}

// Expand resolves ~ and environment variables.
func Expand(p string) string {
	if p == "" {
		return p
	}
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// Template is written by `kc config init`.
const Template = `# kubecracked configuration
# Every field is optional. Flags and env vars (KC_*) take precedence.

# Where challenges run.
#   kind:     kc creates and manages a local kind cluster (Cilium, metrics-server).
#             Create it with "kc cluster up", delete it with "kc cluster down".
#   existing: use a cluster you already have (set kubeconfig/context below).
cluster:
  mode: kind
  name: kubecracked
  workers: 2
  # nodeImage: kindest/node:v1.36.4   # empty = the newest Kubernetes kc's Cilium supports
  # ciliumVersion: 1.20.5             # empty = latest chart

# Only for cluster.mode: existing.
# kubeconfig: the file to read. Empty = same as kubectl ($KUBECONFIG, else ~/.kube/config).
# context:    the context NAME inside that file (not a path). Empty = the file's current-context.
#             If your kubeconfig has no current-context, you must set it here.
#             List them with: kubectl config get-contexts --kubeconfig <file>
kubeconfig: ""
context: ""
# context: kubernetes-admin@homelab

# Where challenge workspaces are created.
workspace: ~/kubecracked/workspace

# Progress database (SQLite).
# database: ~/.local/share/kubecracked/progress.db

# Load challenges from a directory instead of the ones built into kc
# (handy when writing your own).
# challengesDir: ~/src/kubecracked/challenges

# Editor used by kc config edit (defaults to $VISUAL, $EDITOR, vi).
# editor: nvim

# Lock challenges until their prerequisites are completed.
locks: true

# Node challenges break kubelet, containerd and the control plane on purpose (then
# you fix them). They only run on kind clusters (kc's own or any other kind cluster)
# and stay hidden on every other cluster. Uncomment to force them on a cluster that
# isn't kind. They run commands as root on its nodes through privileged Pods.
# It also allows the challenges that label, taint or fill real nodes while active.
# NEVER on a cluster you care about.
# nodeChallenges: true

# Which challenges show up in the TUI and in "kc list".
filters:
  minDifficulty: 1        # 1..10
  maxDifficulty: 10
  # Only these types (empty = all):
  # build, fix, troubleshoot, incident, imperative, rbac, network, rollback, helm, cleanup
  types: []
  excludeTypes: []
  # Only these categories (empty = all):
  # workloads, config, networking, storage, security, policy, scheduling,
  # autoscaling, helm, cilium, extensibility, operations, cluster, capstone
  categories: []
  excludeCategories: []
  hideCompleted: false
  # Hide challenges whose requirements (cilium, helm, metrics, ...) your cluster lacks.
  hideUnavailable: true
`

// Visible applies every filter, including completion and availability.
// missing lists requirements the cluster lacks.
func (f Filters) Visible(ch *challenge.Challenge, done bool, missing []string) bool {
	if !f.Allows(ch) {
		return false
	}
	if f.HideCompleted && done {
		return false
	}
	if f.HideUnavailable && len(missing) > 0 {
		return false
	}
	return true
}

// EditorCmd resolves the editor: config, $VISUAL, $EDITOR, vi. It may carry
// arguments ("code --wait").
func (c Config) EditorCmd() []string {
	for _, e := range []string{c.Editor, os.Getenv("VISUAL"), os.Getenv("EDITOR")} {
		if f := strings.Fields(e); len(f) > 0 {
			return f
		}
	}
	return []string{"vi"}
}

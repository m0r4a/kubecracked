// Package cli implements the kc command.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/m0r4a/kubecracked/challenges"
	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/cluster"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
)

// App bundles everything a command needs. The Kubernetes client is created
// lazily so offline commands (list, show, stats, lint) work without a cluster.
type App struct {
	Config config.Config
	// KindName is the managed kind cluster's name; empty in "existing" mode.
	KindName string
	Catalog  *challenge.Catalog
	Store    *store.Store
	WSRoot   string
	// Kube says which kubeconfig and context kc, kubectl, helm and scripts use.
	KubeSettings kube.Settings
	kube         *kube.Client
	runner       *runner.Runner
}

type options struct {
	configPath    string
	challengesDir string
	dbPath        string
	wsRoot        string
	kubeconfig    string
	context       string
}

// first returns the first non-empty value: flag, env, config, default.
func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func newApp(o options) (*App, error) {
	cfgPath := first(o.configPath, config.Path())
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", cfgPath, err)
	}
	// --kubeconfig / --context on the command line always mean "use this
	// existing cluster", whatever the config says.
	kindName := ""
	var ks kube.Settings
	switch {
	case cfg.KindMode() && o.kubeconfig == "" && o.context == "":
		kindName = first(cfg.Cluster.Name, cluster.DefaultName)
		ks = kube.Settings{Kubeconfig: cluster.KubeconfigPath(kindName), Context: cluster.Context(kindName)}
	case o.kubeconfig != "":
		// The config's context belongs to the config's kubeconfig, not to
		// the file given on the command line.
		ks = kube.Settings{Kubeconfig: o.kubeconfig, Context: o.context}
	default:
		ks = kube.Settings{Kubeconfig: cfg.Kubeconfig, Context: first(o.context, cfg.Context)}
	}
	// Scripts and the TUI shell run in the workspace, where a relative path
	// (--kubeconfig ./x) would point somewhere else.
	if ks.Kubeconfig != "" {
		if abs, err := filepath.Abs(ks.Kubeconfig); err == nil {
			ks.Kubeconfig = abs
		}
	}

	var fsys fs.FS = challenges.FS
	if dir := first(o.challengesDir, os.Getenv("KC_CHALLENGES"), cfg.ChallengesDir); dir != "" {
		fsys = os.DirFS(dir)
	}
	cat, err := challenge.Load(fsys)
	if err != nil {
		return nil, fmt.Errorf("loading challenges: %w", err)
	}
	st, err := store.Open(first(o.dbPath, os.Getenv("KC_DB"), cfg.Database, store.DefaultPath()))
	if err != nil {
		return nil, err
	}
	ws := first(o.wsRoot, os.Getenv("KC_WORKSPACE"), cfg.Workspace, runner.DefaultWorkspaceRoot())
	return &App{Config: cfg, KindName: kindName, Catalog: cat, Store: st, WSRoot: ws, KubeSettings: ks}, nil
}

// ErrNoCluster means kc is in kind mode but the managed cluster doesn't exist.
var ErrNoCluster = errors.New("the kubecracked kind cluster doesn't exist yet")

// Kube returns the cluster client, creating it on first use.
func (a *App) Kube() (*kube.Client, error) {
	if a.kube == nil {
		if a.KindName != "" {
			if err := a.checkKind(); err != nil {
				return nil, err
			}
		}
		k, err := kube.New(a.KubeSettings)
		if err != nil {
			return nil, err
		}
		k.AllowNodeAccess = a.Config.NodeChallenges
		a.kube = k
	}
	return a.kube, nil
}

func (a *App) checkKind() error {
	hint := `create it with "kc cluster up", or set "cluster: {mode: existing}" in the config to use your own cluster`
	if _, err := exec.LookPath("kind"); err != nil {
		return fmt.Errorf("kind is not installed (%s)", hint)
	}
	ok, err := cluster.Exists(context.Background(), a.KindName)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(a.KubeSettings.Kubeconfig); !ok || statErr != nil {
		return fmt.Errorf("%w: %s", ErrNoCluster, hint)
	}
	return nil
}

// Runner returns the challenge runner, creating it on first use.
func (a *App) Runner() (*runner.Runner, error) {
	if a.runner == nil {
		k, err := a.Kube()
		if err != nil {
			return nil, err
		}
		a.runner = runner.New(a.Catalog, k, a.Store, a.WSRoot)
	}
	return a.runner, nil
}

// Challenge returns the challenge with the given id, or an error that
// suggests kc list.
func (a *App) Challenge(id string) (*challenge.Challenge, error) {
	ch, ok := a.Catalog.Get(id)
	if !ok {
		return nil, fmt.Errorf("unknown challenge %q (try `kc list`)", id)
	}
	return ch, nil
}

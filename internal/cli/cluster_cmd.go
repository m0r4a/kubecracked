package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/cluster"
	"github.com/m0r4a/kubecracked/internal/theme"
)

func clusterCmd(app **App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cluster",
		Short: "Manage the local kind cluster kc runs challenges on",
		Long: "By default kc runs challenges on a kind cluster it manages (Cilium + metrics-server).\n" +
			"Set `cluster: {mode: existing}` in the config (or pass --kubeconfig/--context) to use your own cluster.",
	}

	var o cluster.Options
	up := &cobra.Command{
		Use:   "up",
		Short: "Create the kind cluster (or refresh it) and install the add-ons",
		RunE: func(*cobra.Command, []string) error {
			return clusterUp(*app, o)
		},
	}
	up.Flags().StringVar(&o.Name, "name", "", "cluster name (default from config, else kubecracked)")
	up.Flags().StringVar(&o.Kubeconfig, "write-kubeconfig", "", "where to write the kubeconfig (default ~/.local/share/kubecracked/kind-<name>.kubeconfig)")
	up.Flags().IntVar(&o.Workers, "workers", 0, "worker nodes (default from config, else 2)")
	up.Flags().StringVar(&o.NodeImage, "node-image", "", "kindest/node image (default from config, else "+cluster.DefaultNodeImage+")")
	up.Flags().StringVar(&o.CiliumVersion, "cilium-version", "", "Cilium chart version (default from config, else latest)")

	var name string
	var yes bool
	down := &cobra.Command{
		Use:   "down",
		Short: "Delete the kind cluster (your progress is kept)",
		RunE: func(*cobra.Command, []string) error {
			n := first(name, (*app).Config.Cluster.Name, cluster.DefaultName)
			if !yes && !confirm(fmt.Sprintf("Delete kind cluster %q and everything in it?", n)) {
				return errors.New("aborted")
			}
			ctx, cancel := signalCtx(5 * time.Minute)
			defer cancel()
			if err := cluster.Down(ctx, n, ""); err != nil {
				return err
			}
			lipgloss.Println(theme.Ok.Render(theme.IconPass+" deleted ") + n)
			return nil
		},
	}
	down.Flags().StringVar(&name, "name", "", "cluster name")
	down.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")

	status := &cobra.Command{
		Use:   "status",
		Short: "Show which cluster kc uses and whether it's up",
		RunE: func(*cobra.Command, []string) error {
			a := *app
			if a.KindName == "" {
				lipgloss.Println(theme.Accent.Render("mode") + " existing cluster")
				return nil
			}
			lipgloss.Println(theme.Accent.Render("mode") + " kind (managed by kc)")
			lipgloss.Println(theme.Accent.Render("name") + " " + a.KindName)
			lipgloss.Println(theme.Accent.Render("kubeconfig") + " " + cluster.KubeconfigPath(a.KindName))
			if miss := cluster.MissingTools(); len(miss) > 0 {
				lipgloss.Println(theme.Bad.Render("missing tools: ") + strings.Join(miss, ", "))
				return nil
			}
			ctx, cancel := signalCtx(15 * time.Second)
			defer cancel()
			ok, err := cluster.Exists(ctx, a.KindName)
			if err != nil {
				return err
			}
			if ok {
				lipgloss.Println(theme.Ok.Render(theme.IconPass+" running") + theme.Dim.Render("  (kc doctor for details)"))
			} else {
				lipgloss.Println(theme.Bad.Render(theme.IconFail+" not created") + theme.Dim.Render("  (kc cluster up)"))
			}
			return nil
		},
	}

	env := &cobra.Command{
		Use:   "env",
		Short: "Print the shell export to use the cluster with kubectl: eval \"$(kc cluster env)\"",
		RunE: func(*cobra.Command, []string) error {
			a := *app
			if a.KindName == "" {
				return errors.New("kc is configured to use an existing cluster; your kubectl already points at it")
			}
			fmt.Printf("export KUBECONFIG=%q\n", cluster.KubeconfigPath(a.KindName))
			return nil
		},
	}

	repair := &cobra.Command{
		Use:   "repair",
		Short: "Undo whatever the node challenges broke (kubelet, containerd, static Pods, node files)",
		Long: "Runs the reset of every node challenge: it restores the files they changed on every node, restarts\n" +
			"the services they stopped and deletes their namespaces. Your progress is kept. If the cluster is still\n" +
			"broken after this, recreate it with kc cluster down and kc cluster up.",
		RunE: func(*cobra.Command, []string) error {
			return repairNodes(*app)
		},
	}

	cmd.AddCommand(up, down, status, env, repair)
	return cmd
}

// repairNodes resets every challenge that breaks nodes. Their cleanup scripts
// repair all nodes, whatever was broken and whichever challenge was active.
func repairNodes(a *App) error {
	r, err := a.Runner()
	if err != nil {
		return err
	}
	ctx, cancel := signalCtx(20 * time.Minute)
	defer cancel()
	if env := r.Kube.Probe(ctx); env.Err == nil && !env.Has[challenge.ReqNodeAccess] {
		lipgloss.Println(theme.Dim.Render("node challenges can't run on this cluster, so they broke nothing: nothing to repair"))
		return nil
	}
	var failed []string
	for _, ch := range a.Catalog.Challenges {
		if !slices.Contains(ch.Requires, challenge.ReqNodeAccess) {
			continue
		}
		lipgloss.Println(theme.Accent.Render("repairing what " + ch.ID + " breaks"))
		if err := r.Reset(ctx, ch, false, stepLog); err != nil {
			lipgloss.Println(theme.Bad.Render("  " + theme.IconFail + " " + oneLine(err.Error())))
			failed = append(failed, ch.ID)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not fully reset %s; if the cluster is still broken, run kc cluster down and kc cluster up",
			strings.Join(failed, ", "))
	}
	lipgloss.Println(theme.Ok.Render(theme.IconPass + " nodes repaired"))
	return nil
}

// oneLine joins a multi-line error into one line of at most 160 characters.
func oneLine(s string) string {
	return ansi.Truncate(strings.Join(strings.Fields(s), " "), 160, "...")
}

// clusterUp fills unset options from the config and creates the cluster.
func clusterUp(a *App, o cluster.Options) error {
	c := a.Config.Cluster
	o.Name = first(o.Name, c.Name, cluster.DefaultName)
	o.NodeImage = first(o.NodeImage, c.NodeImage)
	o.CiliumVersion = first(o.CiliumVersion, c.CiliumVersion)
	if o.Workers == 0 {
		o.Workers = c.Workers
	}
	start := time.Now()
	o.Log = func(f string, args ...any) {
		lipgloss.Println(theme.Dim.Render(fmt.Sprintf("  "+theme.IconItem+" [%s] ", time.Since(start).Round(time.Second))) + fmt.Sprintf(f, args...))
	}
	lipgloss.Println(theme.Accent.Render("Setting up kind cluster ") + o.Name + theme.Dim.Render(" (takes a few minutes)"))
	ctx, cancel := signalCtx(20 * time.Minute)
	defer cancel()
	if err := cluster.Up(ctx, o); err != nil {
		return err
	}
	kcfg := first(o.Kubeconfig, cluster.KubeconfigPath(o.Name))
	lipgloss.Println(theme.Ok.Render(theme.IconPass+" cluster ready") + theme.Dim.Render(fmt.Sprintf(" in %s", time.Since(start).Round(time.Second))))
	lipgloss.Println(theme.Dim.Render("  use it from your shell: ") + fmt.Sprintf("export KUBECONFIG=%s", kcfg))
	return nil
}

// confirm asks a yes/no question on the terminal; non-interactive means no.
func confirm(q string) bool {
	if !term.IsTerminal(os.Stdin.Fd()) {
		return false
	}
	fmt.Print(q + " [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y")
}

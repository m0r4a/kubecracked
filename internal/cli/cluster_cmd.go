package cli

import (
	"bufio"
	"context"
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
	"github.com/m0r4a/kubecracked/internal/runner"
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

	var force bool
	repair := &cobra.Command{
		Use:   "repair",
		Short: "Undo whatever the node challenges broke (kubelet, containerd, static Pods, node files)",
		Long: "Looks for what node challenges break (API server not ready, nodes not Ready, kubelet or containerd\n" +
			"stopped, backups of node files they changed, their namespaces) and, if it finds anything, runs the reset\n" +
			"of every node challenge: it restores the files on every node, restarts the services and deletes the\n" +
			"namespaces. Your progress is kept. If the cluster is still broken after this, recreate it with\n" +
			"kc cluster down and kc cluster up.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return repairNodes(*app, force)
		},
	}
	repair.Flags().BoolVar(&force, "force", false, "run every reset even when nothing looks broken")

	cmd.AddCommand(up, down, status, env, repair)
	return cmd
}

// repairNodes resets every challenge that breaks nodes, when something
// looks broken (or force). Their cleanup scripts repair all nodes, whatever
// was broken and whichever challenge was active.
func repairNodes(a *App, force bool) error {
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
	var nodeChallenges []*challenge.Challenge
	for _, ch := range a.Catalog.Challenges {
		if slices.Contains(ch.Requires, challenge.ReqNodeAccess) {
			nodeChallenges = append(nodeChallenges, ch)
		}
	}
	broken := brokenByNodeChallenges(ctx, r, nodeChallenges)
	if len(broken) == 0 && !force {
		lipgloss.Println(theme.Ok.Render(theme.IconPass+" nothing to repair") +
			theme.Dim.Render(": the API server is ready, every node is Ready with kubelet and containerd running, and no node challenge left files or namespaces (--force resets them anyway)"))
		return nil
	}
	for _, b := range broken {
		lipgloss.Println(theme.Warning.Render("  " + theme.IconItem + " " + b))
	}
	lipgloss.Println(theme.Accent.Render(fmt.Sprintf("resetting the %d node challenges...", len(nodeChallenges))))
	var failed []string
	for _, ch := range nodeChallenges {
		if err := r.Reset(ctx, ch, false, nil); err != nil {
			lipgloss.Println(theme.Bad.Render("  " + theme.IconFail + " " + ch.ID + ": " + oneLine(err.Error())))
			failed = append(failed, ch.ID)
		}
	}
	left := brokenByNodeChallenges(ctx, r, nodeChallenges)
	for _, b := range left {
		lipgloss.Println(theme.Bad.Render("  " + theme.IconFail + " still: " + b))
	}
	if len(failed) > 0 || len(left) > 0 {
		return errors.New("the cluster isn't fully repaired; if it stays broken, run kc cluster down and kc cluster up")
	}
	lipgloss.Println(theme.Ok.Render(theme.IconPass + " nodes repaired"))
	return nil
}

// nodeCheck lists, one line per problem, the backups node challenges leave
// (<file>.kc-orig) and kubelet or containerd not running, on every node.
const nodeCheck = `for n in $(kubectl get nodes -o jsonpath='{.items[*].metadata.name}'); do
  kc_node "$n" 'find /etc /var/lib/kubelet -maxdepth 4 -name "*.kc-orig" 2>/dev/null | sed "s|^|$(hostname): backup |"; for s in kubelet containerd; do systemctl is-active --quiet $s || echo "$(hostname): $s is not running"; done'
done
kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' |
  while read -r name ready; do [ "$ready" = True ] || echo "$name: not Ready"; done
`

// brokenByNodeChallenges lists what looks broken by node challenges: the API
// server not ready, nodes not Ready, services stopped, backups of node files
// and the challenges' namespaces.
func brokenByNodeChallenges(ctx context.Context, r *runner.Runner, chs []*challenge.Challenge) []string {
	if err := r.Kube.Healthy(ctx); err != nil {
		// Nothing else can be checked through the API.
		return []string{oneLine(err.Error())}
	}
	var out []string
	res := r.Kube.Settings.Bash(ctx, nodeCheck, nil, "")
	for _, l := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	if res.ExitCode != 0 {
		out = append(out, "checking the nodes failed: "+oneLine(res.Output()))
	}
	existing := r.Kube.Settings.Kubectl(ctx, "", "get", "namespaces", "-o", "jsonpath={.items[*].metadata.name}")
	nsList := strings.Fields(existing.Stdout)
	for _, ch := range chs {
		nss := ch.Cleanup.Namespaces
		if ch.NS() != "" {
			nss = append([]string{ch.NS()}, nss...)
		}
		for _, ns := range nss {
			if slices.Contains(nsList, ns) {
				out = append(out, ch.ID+" left namespace "+ns)
			}
		}
	}
	return out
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

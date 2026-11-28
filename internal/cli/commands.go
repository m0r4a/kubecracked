package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/cluster"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/tui"
	"github.com/m0r4a/kubecracked/internal/verify"
)

var version = "dev"

// Execute runs the kc command line.
func Execute() error {
	var o options
	// app is created by PersistentPreRunE, after the flags are parsed. The
	// commands get a pointer to it because it doesn't exist yet when they're
	// built.
	var app *App

	root := &cobra.Command{
		Use:           "kc",
		Short:         "Learn Kubernetes by doing",
		Long:          "kubecracked, hands-on Kubernetes challenges verified against your real cluster.\nRun without arguments to open the TUI.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			var err error
			app, err = newApp(o)
			return err
		},
		RunE: func(*cobra.Command, []string) error {
			return openTUI(app, tui.Options{})
		},
	}
	// Not a PersistentPostRun: cobra skips it when a command fails.
	defer func() {
		if app != nil && app.Store != nil {
			app.Store.Close()
		}
	}()
	root.PersistentFlags().StringVar(&o.configPath, "config", "", "config file (env KC_CONFIG, default ~/.config/kubecracked/config.yaml)")
	root.PersistentFlags().StringVar(&o.kubeconfig, "kubeconfig", "", "kubeconfig file (overrides config)")
	root.PersistentFlags().StringVar(&o.context, "context", "", "kubeconfig context (overrides config)")
	root.PersistentFlags().StringVar(&o.challengesDir, "challenges", "", "load challenges from this directory instead of the embedded catalog (env KC_CHALLENGES)")
	root.PersistentFlags().StringVar(&o.dbPath, "db", "", "progress database path (env KC_DB)")
	root.PersistentFlags().StringVar(&o.wsRoot, "workspace", "", "workspace root (env KC_WORKSPACE, default ~/kubecracked/workspace)")

	root.AddCommand(
		configCmd(&app, &o), clusterCmd(&app),
		listCmd(&app), showCmd(&app), startCmd(&app), verifyCmd(&app), hintCmd(&app), solutionCmd(&app),
		resetCmd(&app), cleanedCmd(&app), pathCmd(&app), forgetCmd(&app), statsCmd(&app), doctorCmd(&app), lintCmd(&app),
		nextCmd(&app), dailyCmd(&app), examCmd(&app), gcCmd(&app), devCmd(&app), openCmd(&app), statusCmd(&app),
	)
	return root.Execute()
}

// openTUI is plain `kc`: it offers to create the kind cluster on the first
// run, then opens the TUI.
func openTUI(a *App, o tui.Options) error {
	r, err := a.Runner()
	if errors.Is(err, ErrNoCluster) && confirm("No kubecracked cluster yet. Create it now with kind? (takes a few minutes)") {
		if err := clusterUp(a, cluster.Options{}); err != nil {
			return err
		}
		r, err = a.Runner()
	}
	if err != nil {
		return err
	}
	return tui.Run(r, a.Config, o)
}

// openCmd is `kc open`: the TUI with a challenge's shell already open.
func openCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:   "open [id]",
		Short: "Open the TUI in the shell of a challenge (default: the one in progress)",
		Args:  cobra.MaximumNArgs(1),
		RunE: withChallenge(app, func(a *App, ch *challenge.Challenge) error {
			return openTUI(a, tui.Options{Select: ch.ID, Shell: true})
		}),
	}
}

// listCmd is `kc list`: the catalog, filtered by the config and the flags.
func listCmd(app **App) *cobra.Command {
	var category, status, typ string
	var minD, maxD int
	var all bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List challenges",
		Example: `  kc list                        # what your config's filters show
  kc list -c networking          # one category (a wrong name lists the valid ones)
  kc list -t troubleshoot        # one type: ` + strings.Join(challenge.KnownTypes, ", ") + `
  kc list -s todo --min 3 --max 5
  kc list --all                  # ignore the config's filters`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			a := *app
			if err := checkListFlags(a.Catalog, category, typ, status); err != nil {
				return err
			}
			prog, err := a.Store.All()
			if err != nil {
				return err
			}
			f := a.Config.Filters
			if all {
				f = config.Filters{}
			}
			if minD > 0 {
				f.MinDifficulty = minD
			}
			if maxD > 0 {
				f.MaxDifficulty = maxD
			}
			active, err := a.Store.Active()
			if err != nil {
				return err
			}
			lastCat := ""
			shown := 0
			for _, ch := range a.Catalog.Challenges {
				p := prog[ch.ID]
				// Availability needs the cluster; list stays offline.
				if !f.Visible(ch, p.Done(), nil) {
					continue
				}
				if category != "" && ch.Category != category {
					continue
				}
				if typ != "" && ch.Type != typ {
					continue
				}
				if status == "done" && !p.Done() {
					continue
				}
				if status == "todo" && p.Done() {
					continue
				}
				if ch.Category != lastCat {
					lastCat = ch.Category
					lipgloss.Println("\n" + theme.Accent.Render(a.Catalog.CategoryTitle(ch.Category)))
				}
				shown++
				lipgloss.Printf("  %s %-26s %s %s %s\n", statusIcon(p, ch.ID == active), theme.Soft.Render(ch.ID), theme.Difficulty(ch.Difficulty),
					theme.Dim.Render(fmt.Sprintf("%-12s", ch.Type)), ch.Title)
			}
			hidden := len(a.Catalog.Challenges) - shown
			if hidden > 0 && f.Active() {
				lipgloss.Println(theme.Dim.Render(fmt.Sprintf("\n%d shown, %d hidden by filters (--all to show everything)", shown, hidden)))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&category, "category", "c", "", "only this category (workloads, networking, ...)")
	cmd.Flags().StringVarP(&status, "status", "s", "", "done or todo")
	cmd.Flags().StringVarP(&typ, "type", "t", "", "only this challenge type (build, fix, troubleshoot, ...)")
	cmd.Flags().IntVar(&minD, "min", 0, "minimum difficulty")
	cmd.Flags().IntVar(&maxD, "max", 0, "maximum difficulty")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "ignore filters from the config file")
	return cmd
}

// checkListFlags rejects a category, type or status kc list doesn't know,
// listing the valid values: an unknown one would just show nothing.
func checkListFlags(cat *challenge.Catalog, category, typ, status string) error {
	if category != "" {
		var ids []string
		for _, c := range cat.Index.Categories {
			ids = append(ids, c.ID)
		}
		if !slices.Contains(ids, category) {
			return fmt.Errorf("unknown category %q (categories: %s)", category, strings.Join(ids, ", "))
		}
	}
	if typ != "" && !slices.Contains(challenge.KnownTypes, typ) {
		return fmt.Errorf("unknown type %q (types: %s)", typ, strings.Join(challenge.KnownTypes, ", "))
	}
	if status != "" && status != "done" && status != "todo" {
		return fmt.Errorf("unknown status %q (done or todo)", status)
	}
	return nil
}

// showCmd is `kc show`: a challenge's description, with the hints and docs
// already revealed.
func showCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:   "show [id]",
		Short: "Show a challenge description (default: the one in progress)",
		Args:  cobra.MaximumNArgs(1),
		RunE: withChallenge(app, func(a *App, ch *challenge.Challenge) error {
			p, err := a.Store.Get(ch.ID)
			if err != nil {
				return err
			}
			task := p.Task
			if p.Done() {
				task = len(ch.Tasks)
			}
			md := ch.Markdown(challenge.Reveal{Hints: p.HintsUsed, Task: task}) + "\n" + ch.DocsMarkdown(ch.DocsVisible(p.HintsUsed, p.Done()))
			lipgloss.Println(theme.Markdown(md, termWidth()))
			lipgloss.Println("\n" + theme.Dim.Render("difficulty ") + theme.Difficulty(ch.Difficulty) + theme.Dim.Render(fmt.Sprintf("  %d pts", ch.Points())))
			return nil
		}),
	}
}

// startCmd is `kc start`.
func startCmd(app **App) *cobra.Command {
	var giveUp bool
	cmd := &cobra.Command{
		Use:   "start <id>",
		Short: "Set up a challenge in the cluster and create its workspace",
		Args:  exactArgs(1),
		RunE: withChallenge(app, func(a *App, ch *challenge.Challenge) error {
			r, err := a.Runner()
			if err != nil {
				return err
			}
			return startChallenge(r, ch, giveUp)
		}),
	}
	cmd.Flags().BoolVar(&giveUp, "give-up", false, "reset the challenge in progress (even this one) before starting")
	return cmd
}

// verifyCmd is `kc verify`: it runs the checks (of the current task) and
// records the attempt.
func verifyCmd(app **App) *cobra.Command {
	var wait time.Duration
	cmd := &cobra.Command{
		Use:     "verify [id]",
		Aliases: []string{"v", "check"},
		Short:   "Verify the challenge in progress against the cluster",
		Args:    cobra.MaximumNArgs(1),
		RunE: withInProgress(app, "verify", func(a *App, ch *challenge.Challenge) error {
			r, err := a.Runner()
			if err != nil {
				return err
			}
			ctx, cancel := signalCtx(0)
			defer cancel()
			res, err := r.Verify(ctx, ch, verify.Options{MinTimeout: wait, NoWait: wait == 0})
			if err != nil {
				return err
			}
			printReport(res.Report)
			if n := res.Unlocked; n > 0 {
				t := ch.Tasks[n-1]
				lipgloss.Println(theme.Ok.Render(fmt.Sprintf("\n%s task %d done", theme.IconPass, n-1)))
				md := fmt.Sprintf("## Task %d of %d: %s\n\n%s\n", n, len(ch.Tasks), t.Title, strings.TrimSpace(t.Description))
				lipgloss.Println(theme.Markdown(md, termWidth()))
				return nil
			}
			if res.Tip != "" {
				lipgloss.Println(theme.Warning.Render("\n" + theme.IconTip + " " + res.Tip))
			}
			if !res.Report.Passed() {
				return errors.New("not there yet")
			}
			if res.JustCompleted {
				lipgloss.Println(theme.Ok.Render(fmt.Sprintf("\n"+theme.IconComplete+" challenge complete! +%d pts", res.Points)))
				lipgloss.Println(theme.Dim.Render("  now clean up yourself and run `kc cleaned " + ch.ID + "` for a bonus, or `kc reset " + ch.ID + "` to let kc do it"))
			}
			return nil
		}),
	}
	cmd.Flags().DurationVarP(&wait, "wait", "w", 0, "retry each check for up to this long")
	return cmd
}

// hintCmd is `kc hint`: it shows the hints already revealed, and reveals the
// next one with --yes (it costs points).
func hintCmd(app **App) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "hint [id]",
		Short: "Reveal the next hint of the challenge in progress (costs points)",
		Args:  cobra.MaximumNArgs(1),
		RunE: withInProgress(app, "hint", func(a *App, ch *challenge.Challenge) error {
			p, err := a.Store.Get(ch.ID)
			if err != nil {
				return err
			}
			if len(ch.Hints) == 0 {
				lipgloss.Println(theme.Dim.Render("this challenge has no hints"))
				return nil
			}
			n := min(p.HintsUsed+1, len(ch.Hints))
			var costErr error
			if n > p.HintsUsed && !p.Done() && !yes {
				// Show the hints already paid for, and what the next one costs.
				next := p
				next.HintsUsed = n
				costErr = fmt.Errorf("hint %d lowers the points for this challenge to %d of %d; re-run with --yes",
					n, runner.Points(ch, next), ch.Points())
				n = p.HintsUsed
			}
			if err := a.Store.UseHint(ch.ID, n); err != nil {
				return err
			}
			for i := range n {
				lipgloss.Println(theme.Accent.Render(fmt.Sprintf("hint %d/%d ", i+1, len(ch.Hints))) + ch.Hints[i])
			}
			return costErr
		}),
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "I know it costs points")
	return cmd
}

// solutionCmd is `kc solution`: the reference solution, with --yes before
// completion (it costs points).
func solutionCmd(app **App) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "solution [id]",
		Short: "Show the reference solution (reduces points; default: the challenge in progress)",
		Args:  cobra.MaximumNArgs(1),
		RunE: withChallenge(app, func(a *App, ch *challenge.Challenge) error {
			p, err := a.Store.Get(ch.ID)
			if err != nil {
				return err
			}
			if !yes && !p.Done() {
				return errors.New("this lowers the points for this challenge to 20%; re-run with --yes")
			}
			if !p.Done() {
				if err := a.Store.ViewSolution(ch.ID); err != nil {
					return err
				}
			}
			lipgloss.Println(theme.Markdown(ch.SolutionMarkdown(), termWidth()))
			return nil
		}),
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "I know it costs points")
	return cmd
}

// resetCmd is `kc reset`: it starts the challenge in progress over. With
// nothing in progress, it deletes what a challenge left.
func resetCmd(app **App) *cobra.Command {
	var wipe bool
	cmd := &cobra.Command{
		Use:   "reset [id]",
		Short: "Start the challenge in progress over",
		Long: "reset deletes everything the challenge in progress created and sets it up again: same challenge,\n" +
			"fresh start (your files stay). With no challenge in progress, it only deletes what the given one\n" +
			"left (namespace, cluster objects, releases); kc gc finds every challenge that left something.",
		Args: cobra.MaximumNArgs(1),
		RunE: withChallenge(app, func(a *App, ch *challenge.Challenge) error {
			ids, err := a.inProgress()
			if err != nil {
				return err
			}
			current := slices.Contains(ids, ch.ID)
			if len(ids) > 0 && !current {
				return a.notInProgress("reset", ch)
			}
			r, err := a.Runner()
			if err != nil {
				return err
			}
			ctx, cancel := signalCtx(10 * time.Minute)
			defer cancel()
			if !current {
				if err := r.Reset(ctx, ch, wipe, stepLog); err != nil {
					return err
				}
				lipgloss.Println(theme.Ok.Render(theme.IconPass + " reset"))
				return nil
			}
			if wipe {
				if err := r.Reset(ctx, ch, true, stepLog); err != nil {
					return err
				}
			}
			if err := r.StartOver(ctx, ch, stepLog); err != nil {
				return err
			}
			lipgloss.Println(theme.Ok.Render(theme.IconPass+" started over") + "  workspace: " + theme.Soft.Render(r.Workspace(ch)))
			return nil
		}),
	}
	cmd.Flags().BoolVar(&wipe, "wipe-workspace", false, "also delete the workspace directory")
	return cmd
}

// cleanedCmd is `kc cleaned`: it checks the cleanup and awards its bonus.
func cleanedCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:     "cleaned [id]",
		Aliases: []string{"clean-check"},
		Short:   "Verify you cleaned up after a completed challenge (bonus points; default: the last one completed)",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			a := *app
			ch, err := a.cleanTarget(args)
			if err != nil {
				return err
			}
			p, err := a.Store.Get(ch.ID)
			if err != nil {
				return err
			}
			if !p.Done() {
				return fmt.Errorf("%s isn't completed: the cleanup bonus comes after completing it (kc reset deletes what it left)", ch.ID)
			}
			if p.CleanedByKC && p.CleanedAt == nil {
				return fmt.Errorf("kc already deleted what %s left (reset or gc), so there's no cleanup bonus", ch.ID)
			}
			r, err := a.Runner()
			if err != nil {
				return err
			}
			ctx, cancel := signalCtx(time.Minute)
			defer cancel()
			rep, awarded, err := r.VerifyCleanup(ctx, ch)
			if err != nil {
				return err
			}
			printReport(rep)
			if awarded {
				lipgloss.Println(theme.Ok.Render(fmt.Sprintf("\n"+theme.IconCleaned+" spotless! +%d cleanup pts", runner.CleanupBonus(ch))))
			} else if rep.Passed() {
				lipgloss.Println(theme.Dim.Render("\nclean (bonus only counts once, after completing the challenge)"))
			}
			if !rep.Passed() {
				return errors.New("there are leftovers")
			}
			return nil
		},
	}
}

// cleanTarget returns the challenge named by args or, without one, the last
// completed challenge whose cleanup bonus is still to earn.
func (a *App) cleanTarget(args []string) (*challenge.Challenge, error) {
	if len(args) > 0 {
		return a.Challenge(args[0])
	}
	st, err := a.Store.Stats()
	if err != nil {
		return nil, err
	}
	for _, p := range st.Recent {
		if p.CleanedAt == nil && !p.CleanedByKC {
			if ch, ok := a.Catalog.Get(p.ChallengeID); ok {
				return ch, nil
			}
		}
	}
	return nil, errors.New("no completed challenge is waiting for its cleanup bonus: pass an id")
}

// pathCmd is `kc path`: the workspace directory, for cd $(kc path).
func pathCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:   "path [id]",
		Short: "Print the workspace directory of a challenge (default: the one in progress; cd $(kc path))",
		Args:  cobra.MaximumNArgs(1),
		RunE: withChallenge(app, func(a *App, ch *challenge.Challenge) error {
			fmt.Println(filepath.Join(a.WSRoot, ch.ID))
			return nil
		}),
	}
}

// forgetCmd is `kc forget`: it erases a challenge's progress, or everyone's
// with --all.
func forgetCmd(app **App) *cobra.Command {
	var all, yes bool
	cmd := &cobra.Command{
		Use:   "forget <id> | --all",
		Short: "Erase recorded progress for a challenge (--all: for every challenge)",
		Long: "forget erases the recorded progress (attempts, completion, hints, points) of a challenge.\n" +
			"With --all it erases every challenge's progress, the exams and the streaks: a fresh start.\n" +
			"It doesn't touch the cluster or your workspace files. Run kc gc first, while kc still knows\n" +
			"which challenges you started, so nothing is left behind in the cluster.",
		Example: `  kc forget pods-013
  kc gc && kc forget --all`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !all {
				if err := exactArgs(1)(cmd, args); err != nil {
					return err
				}
				return withChallenge(app, func(a *App, ch *challenge.Challenge) error {
					return a.Store.ResetProgress(ch.ID)
				})(cmd, args)
			}
			if len(args) > 0 {
				return errors.New("--all takes no challenge id")
			}
			a := *app
			if !yes && !confirm("Erase the progress of every challenge, the exams and the streaks? (run kc gc first)") {
				return nil
			}
			if err := a.Store.ResetAllProgress(); err != nil {
				return err
			}
			lipgloss.Println(theme.Ok.Render(theme.IconPass + " all progress erased"))
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "erase the progress of every challenge")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

// statsCmd is `kc stats`: the progress dashboard, or JSON with --json.
func statsCmd(app **App) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Show your progress (--json for scripts)",
		RunE: func(*cobra.Command, []string) error {
			a := *app
			prog, err := a.Store.All()
			if err != nil {
				return err
			}
			st, err := a.Store.Stats()
			if err != nil {
				return err
			}
			if asJSON {
				notes, err := a.Store.Notes()
				if err != nil {
					return err
				}
				return printStatsJSON(a.Catalog, prog, notes, st)
			}
			lipgloss.Println(tui.RenderStats(a.Catalog, prog, st, termWidth()))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print progress as JSON")
	return cmd
}

// doctorCmd is `kc doctor`: the cluster, and which requirements it meets.
func doctorCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check what your cluster and machine support, and which challenges that leaves out",
		Long: "doctor connects to the cluster kc uses (mode, context, version, nodes) and probes every feature a\n" +
			"challenge can require: Cilium, helm, metrics-server, an IngressClass, a default StorageClass, Gateway API,\n" +
			"2+ workers, internet access, node changes and node access. For each one it says how many challenges need it\n" +
			"and, when it's missing, how to get it. Challenges that need a missing feature can't start.",
		RunE: func(*cobra.Command, []string) error {
			a := *app
			k, err := a.Kube()
			if err != nil {
				return err
			}
			ctx, cancel := signalCtx(30 * time.Second)
			defer cancel()
			env := k.Probe(ctx)
			if env.Err != nil {
				return fmt.Errorf("cluster unreachable: %w", env.Err)
			}
			mode := "existing cluster"
			if a.KindName != "" {
				mode = "kind cluster " + a.KindName + " (managed by kc)"
			}
			lipgloss.Printf("%s %s\n", theme.Accent.Render("mode"), mode)
			lipgloss.Printf("%s %s  %s\n", theme.Accent.Render("context"), env.Context, theme.Dim.Render(env.Server))
			lipgloss.Printf("%s %s  (%d nodes)\n", theme.Accent.Render("version"), env.ServerVersion, env.Nodes)
			for _, req := range challenge.KnownRequirements {
				icon := theme.Bad.Render(theme.IconFail)
				if env.Has[req] {
					icon = theme.Ok.Render(theme.IconPass)
				}
				n := 0
				for _, ch := range a.Catalog.Challenges {
					if slices.Contains(ch.Requires, req) {
						n++
					}
				}
				lipgloss.Printf("  %s %-16s %s\n", icon, req, theme.Dim.Render(fmt.Sprintf("needed by %d challenges", n)))
				if hint := challenge.RequirementHints[req]; hint != "" && !env.Has[req] {
					lipgloss.Println(theme.Dim.Render(lipgloss.NewStyle().Width(min(termWidth(), 100)).PaddingLeft(4).Render(hint)))
				}
			}
			return nil
		},
	}
}

// lintCmd is `kc lint`: it validates the catalog.
func lintCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:   "lint",
		Short: "Validate the challenge catalog",
		RunE: func(*cobra.Command, []string) error {
			a := *app
			errs := a.Catalog.Lint()
			for _, e := range errs {
				lipgloss.Println(theme.Bad.Render(theme.IconFail+" ") + e.Error())
			}
			byType := map[string]int{}
			for _, ch := range a.Catalog.Challenges {
				byType[ch.Type]++
			}
			lipgloss.Printf("%d challenges, %d problems\n", len(a.Catalog.Challenges), len(errs))
			for _, t := range challenge.KnownTypes {
				lipgloss.Printf("  %-13s %d\n", t, byType[t])
			}
			if len(errs) > 0 {
				return errors.New("lint failed")
			}
			return nil
		},
	}
}

func statusIcon(p store.Progress, active bool) string {
	switch {
	case p.Done():
		return theme.Ok.Render(theme.IconPass)
	case active:
		return theme.Accent.Render(theme.IconStarted)
	case p.Started():
		return theme.Dim.Render(theme.IconAttempted)
	}
	return theme.Dim.Render(theme.IconNew)
}

// giveUpActive enforces one challenge in progress at a time. If a challenge
// is active, starting ch needs giveUp, which resets the active one first.
// That includes ch itself: running its setup again over the user's work
// would silently undo their fixes. Attempts and progress are kept; only the
// cluster objects go.
func giveUpActive(ctx context.Context, r *runner.Runner, ch *challenge.Challenge, giveUp bool) error {
	active, err := r.Store.Active()
	if err != nil || active == "" {
		return err
	}
	if !giveUp {
		if active == ch.ID {
			return fmt.Errorf("you're already doing %s (kc verify %s). To start over: kc reset %s, then kc start %s", ch.ID, ch.ID, ch.ID, ch.ID)
		}
		return fmt.Errorf("%s is in progress. Finish it, or give up on it (it gets reset) with: kc start %s --give-up", active, ch.ID)
	}
	prev, ok := r.Catalog.Get(active)
	if !ok { // no longer in the catalog
		return r.Store.ClearActive(active)
	}
	lipgloss.Println(theme.Dim.Render("giving up on " + active + ": resetting it"))
	return r.Reset(ctx, prev, false, stepLog)
}

// startChallenge sets up ch (kc start) and prints how to solve it.
func startChallenge(r *runner.Runner, ch *challenge.Challenge, giveUp bool) error {
	ctx, cancel := signalCtx(5 * time.Minute)
	defer cancel()
	if err := checkRequirements(ctx, r, ch); err != nil {
		return err
	}
	if err := giveUpActive(ctx, r, ch, giveUp); err != nil {
		return err
	}
	if err := r.Start(ctx, ch, stepLog); err != nil {
		return err
	}
	lipgloss.Println(theme.Ok.Render(theme.IconPass+" ready") + "  workspace: " + theme.Soft.Render(r.Workspace(ch)))
	lipgloss.Println(theme.Accent.Render("\nHow to solve"))
	lipgloss.Println("  cd " + r.Workspace(ch))
	for _, st := range r.Steps(ch) {
		text := st.Text
		switch st.Key {
		case "t":
			// Already in the workspace after the cd above.
			text = strings.Replace(text, "open a shell in the workspace and ", "", 1)
			text = strings.Replace(text, "open a shell in the workspace, ", "", 1)
		case "v":
			text = "kc verify " + ch.ID
		}
		lipgloss.Println("  " + theme.Soft.Render(theme.IconItem+" ") + text)
	}
	return nil
}

func stepLog(format string, args ...any) {
	lipgloss.Println(theme.Dim.Render("  " + theme.IconItem + " " + fmt.Sprintf(format, args...)))
}

func printReport(rep verify.Report) {
	for _, r := range rep.Results {
		if r.Passed {
			lipgloss.Println(theme.Ok.Render("  "+theme.IconPass+" ") + r.Name)
		} else {
			lipgloss.Println(theme.Bad.Render("  "+theme.IconFail+" ") + r.Name)
			lipgloss.Println("    " + theme.Dim.Render(r.Message))
		}
	}
}

func checkRequirements(ctx context.Context, r *runner.Runner, ch *challenge.Challenge) error {
	if len(ch.Requires) == 0 {
		return nil
	}
	env := r.Kube.Probe(ctx)
	if env.Err != nil {
		return env.Err
	}
	if miss := env.Missing(ch.Requires); len(miss) > 0 {
		msg := fmt.Sprintf("this challenge needs: %s (see `kc doctor`)", strings.Join(miss, ", "))
		for _, r := range miss {
			if hint := challenge.RequirementHints[r]; hint != "" {
				msg += "\n" + hint
			}
		}
		return errors.New(msg)
	}
	return nil
}

func signalCtx(timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	if timeout == 0 {
		return ctx, stop
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	return tctx, func() { cancel(); stop() }
}

// termWidth is the width for rendered markdown: the terminal's, up to 110.
func termWidth() int {
	if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 0 {
		return min(w, 110)
	}
	return 100
}

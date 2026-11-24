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
	var app *App
	load := func(cmd *cobra.Command, _ []string) error {
		var err error
		app, err = newApp(o)
		return err
	}

	root := &cobra.Command{
		Use:               "kc",
		Short:             "Learn Kubernetes by doing",
		Long:              "kubecracked, hands-on Kubernetes challenges verified against your real cluster.\nRun without arguments to open the TUI.",
		Version:           version,
		SilenceUsage:      true,
		SilenceErrors:     true,
		PersistentPreRunE: load,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := app.Runner()
			if errors.Is(err, ErrNoCluster) && confirm("No kubecracked cluster yet. Create it now with kind? (takes a few minutes)") {
				if err := clusterUp(app, cluster.Options{}); err != nil {
					return err
				}
				r, err = app.Runner()
			}
			if err != nil {
				return err
			}
			return tui.Run(r, app.Config)
		},
	}
	root.PersistentFlags().StringVar(&o.configPath, "config", "", "config file (env KC_CONFIG, default ~/.config/kubecracked/config.yaml)")
	root.PersistentFlags().StringVar(&o.kubeconfig, "kubeconfig", "", "kubeconfig file (overrides config)")
	root.PersistentFlags().StringVar(&o.context, "context", "", "kubeconfig context (overrides config)")
	root.PersistentFlags().StringVar(&o.challengesDir, "challenges", "", "load challenges from this directory instead of the embedded catalog (env KC_CHALLENGES)")
	root.PersistentFlags().StringVar(&o.dbPath, "db", "", "progress database path (env KC_DB)")
	root.PersistentFlags().StringVar(&o.wsRoot, "workspace", "", "workspace root (env KC_WORKSPACE, default ~/kubecracked/workspace)")
	root.PersistentPostRun = func(*cobra.Command, []string) {
		if app != nil && app.Store != nil {
			app.Store.Close()
		}
	}

	withChallenge := func(fn func(ch *challenge.Challenge, args []string) error) func(*cobra.Command, []string) error {
		return func(_ *cobra.Command, args []string) error {
			ch, err := app.Challenge(args[0])
			if err != nil {
				return err
			}
			return fn(ch, args[1:])
		}
	}

	// list
	var listCat, listStatus, listType string
	var listMin, listMax int
	var listAll bool
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List challenges",
		RunE: func(*cobra.Command, []string) error {
			prog, err := app.Store.All()
			if err != nil {
				return err
			}
			f := app.Config.Filters
			if listAll {
				f = config.Filters{}
			}
			if listMin > 0 {
				f.MinDifficulty = listMin
			}
			if listMax > 0 {
				f.MaxDifficulty = listMax
			}
			active, err := app.Store.Active()
			if err != nil {
				return err
			}
			lastCat := ""
			shown := 0
			for _, ch := range app.Catalog.Challenges {
				p := prog[ch.ID]
				// Availability needs the cluster; list stays offline.
				if !f.Visible(ch, p.Done(), nil) {
					continue
				}
				if listCat != "" && ch.Category != listCat {
					continue
				}
				if listType != "" && ch.Type != listType {
					continue
				}
				switch listStatus {
				case "done":
					if !p.Done() {
						continue
					}
				case "todo":
					if p.Done() {
						continue
					}
				}
				if ch.Category != lastCat {
					lastCat = ch.Category
					lipgloss.Println("\n" + theme.Accent.Render(app.Catalog.CategoryTitle(ch.Category)))
				}
				shown++
				lipgloss.Printf("  %s %-26s %s %s %s\n", statusIcon(p, ch.ID == active), theme.Soft.Render(ch.ID), theme.Difficulty(ch.Difficulty),
					theme.Dim.Render(fmt.Sprintf("%-12s", ch.Type)), ch.Title)
			}
			hidden := len(app.Catalog.Challenges) - shown
			if hidden > 0 && f.Active() {
				lipgloss.Println(theme.Dim.Render(fmt.Sprintf("\n%d shown, %d hidden by filters (--all to show everything)", shown, hidden)))
			}
			return nil
		},
	}
	list.Flags().StringVarP(&listCat, "category", "c", "", "filter by category")
	list.Flags().StringVarP(&listStatus, "status", "s", "", "done | todo")
	list.Flags().StringVarP(&listType, "type", "t", "", "filter by challenge type")
	list.Flags().IntVar(&listMin, "min", 0, "minimum difficulty")
	list.Flags().IntVar(&listMax, "max", 0, "maximum difficulty")
	list.Flags().BoolVarP(&listAll, "all", "a", false, "ignore filters from the config file")

	show := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a challenge description",
		Args:  cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			p, _ := app.Store.Get(ch.ID)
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

	var giveUp bool
	start := &cobra.Command{
		Use:   "start <id>",
		Short: "Set up a challenge in the cluster and create its workspace",
		Args:  cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			r, err := app.Runner()
			if err != nil {
				return err
			}
			return startChallenge(r, ch, giveUp)
		}),
	}

	var wait time.Duration
	verifyCmd := &cobra.Command{
		Use:     "verify <id>",
		Aliases: []string{"v", "check"},
		Short:   "Verify a challenge against the cluster",
		Args:    cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			r, err := app.Runner()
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
	verifyCmd.Flags().DurationVarP(&wait, "wait", "w", 0, "retry each check for up to this long")

	var hintYes bool
	hint := &cobra.Command{
		Use:   "hint <id>",
		Short: "Reveal the next hint (costs points)",
		Args:  cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			p, err := app.Store.Get(ch.ID)
			if err != nil {
				return err
			}
			if len(ch.Hints) == 0 {
				lipgloss.Println(theme.Dim.Render("this challenge has no hints"))
				return nil
			}
			n := min(p.HintsUsed+1, len(ch.Hints))
			var costErr error
			if n > p.HintsUsed && !p.Done() && !hintYes {
				// Show the hints already paid for, and what the next one costs.
				next := p
				next.HintsUsed = n
				costErr = fmt.Errorf("hint %d lowers the points for this challenge to %d of %d; re-run with --yes",
					n, runner.Points(ch, next), ch.Points())
				n = p.HintsUsed
			}
			if err := app.Store.UseHint(ch.ID, n); err != nil {
				return err
			}
			for i := range n {
				lipgloss.Println(theme.Accent.Render(fmt.Sprintf("hint %d/%d ", i+1, len(ch.Hints))) + ch.Hints[i])
			}
			return costErr
		}),
	}

	hint.Flags().BoolVarP(&hintYes, "yes", "y", false, "I know it costs points")

	var yes bool
	solution := &cobra.Command{
		Use:   "solution <id>",
		Short: "Show the reference solution (reduces points)",
		Args:  cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			p, _ := app.Store.Get(ch.ID)
			if !yes && !p.Done() {
				return errors.New("this lowers the points for this challenge to 20%; re-run with --yes")
			}
			if !p.Done() {
				if err := app.Store.ViewSolution(ch.ID); err != nil {
					return err
				}
			}
			lipgloss.Println(theme.Markdown(ch.SolutionMarkdown(), termWidth()))
			return nil
		}),
	}
	solution.Flags().BoolVarP(&yes, "yes", "y", false, "I know it costs points")

	var wipe bool
	reset := &cobra.Command{
		Use:   "reset <id>",
		Short: "Start the challenge in progress over, or delete what another one left",
		Long: "On the challenge in progress, reset deletes everything it created and sets it up again: same challenge,\n" +
			"fresh start. On any other challenge it only deletes what it created (namespace, cluster objects, releases).",
		Args: cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			r, err := app.Runner()
			if err != nil {
				return err
			}
			active, err := app.Store.Active()
			if err != nil {
				return err
			}
			ctx, cancel := signalCtx(10 * time.Minute)
			defer cancel()
			if err := r.Reset(ctx, ch, wipe, stepLog); err != nil {
				return err
			}
			if active != ch.ID {
				lipgloss.Println(theme.Ok.Render(theme.IconPass + " reset"))
				return nil
			}
			if err := r.Start(ctx, ch, stepLog); err != nil {
				return err
			}
			lipgloss.Println(theme.Ok.Render(theme.IconPass+" started over") + "  workspace: " + theme.Soft.Render(r.Workspace(ch)))
			return nil
		}),
	}
	reset.Flags().BoolVar(&wipe, "wipe-workspace", false, "also delete the workspace directory")

	cleaned := &cobra.Command{
		Use:     "cleaned <id>",
		Aliases: []string{"clean-check"},
		Short:   "Verify you cleaned up after a completed challenge (bonus points)",
		Args:    cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			r, err := app.Runner()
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
		}),
	}

	path := &cobra.Command{
		Use:   "path <id>",
		Short: "Print the workspace directory of a challenge (cd $(kc path <id>))",
		Args:  cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			fmt.Println(filepath.Join(app.WSRoot, ch.ID))
			return nil
		}),
	}

	forget := &cobra.Command{
		Use:   "forget <id>",
		Short: "Erase recorded progress for a challenge",
		Args:  cobra.ExactArgs(1),
		RunE: withChallenge(func(ch *challenge.Challenge, _ []string) error {
			return app.Store.ResetProgress(ch.ID)
		}),
	}

	var statsJSON bool
	stats := &cobra.Command{
		Use:   "stats",
		Short: "Show your progress (--json for scripts)",
		RunE: func(*cobra.Command, []string) error {
			prog, err := app.Store.All()
			if err != nil {
				return err
			}
			st, err := app.Store.Stats()
			if err != nil {
				return err
			}
			if statsJSON {
				return printStatsJSON(app.Catalog, prog, st)
			}
			lipgloss.Println(tui.RenderStats(app.Catalog, prog, st, termWidth()))
			return nil
		},
	}
	stats.Flags().BoolVar(&statsJSON, "json", false, "print progress as JSON")

	doctor := &cobra.Command{
		Use:   "doctor",
		Short: "Check the cluster and tools",
		RunE: func(*cobra.Command, []string) error {
			k, err := app.Kube()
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
			if app.KindName != "" {
				mode = "kind cluster " + app.KindName + " (managed by kc)"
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
				for _, ch := range app.Catalog.Challenges {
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

	lint := &cobra.Command{
		Use:   "lint",
		Short: "Validate the challenge catalog",
		RunE: func(*cobra.Command, []string) error {
			errs := app.Catalog.Lint()
			for _, e := range errs {
				lipgloss.Println(theme.Bad.Render(theme.IconFail+" ") + e.Error())
			}
			byType := map[string]int{}
			for _, ch := range app.Catalog.Challenges {
				byType[ch.Type]++
			}
			lipgloss.Printf("%d challenges, %d problems\n", len(app.Catalog.Challenges), len(errs))
			for _, t := range challenge.KnownTypes {
				lipgloss.Printf("  %-13s %d\n", t, byType[t])
			}
			if len(errs) > 0 {
				return errors.New("lint failed")
			}
			return nil
		},
	}

	start.Flags().BoolVar(&giveUp, "give-up", false, "reset the challenge in progress (even this one) before starting")

	root.AddCommand(configCmd(&app, &o), clusterCmd(&app), list, show, start, verifyCmd, hint, solution, reset, cleaned, path, forget, stats, doctor, lint,
		nextCmd(&app), dailyCmd(&app), examCmd(&app), gcCmd(&app), devCmd(&app))
	return root.Execute()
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
			text = strings.Replace(text, "open a shell in the workspace and ", "", 1)
		case "v":
			text = "kc verify " + ch.ID
		case "e":
			text = "$EDITOR " + filepath.Base(r.MainFile(ch)) + ", " + text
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

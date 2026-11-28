package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/verify"
)

// devTestOptions are the flags of `kc dev test`.
type devTestOptions struct {
	all, keep, negative, sabotage bool
	parallel                      int
	category, skip                string
}

// devCmd holds authoring tools. `kc dev test` applies each reference solution
// to the cluster and runs the checks, using a throwaway workspace and DB so
// your real progress is untouched.
func devCmd(app **App) *cobra.Command {
	dev := &cobra.Command{Use: "dev", Short: "Tools for challenge authors", Hidden: true}
	var o devTestOptions
	test := &cobra.Command{
		Use:   "test [id...]",
		Short: "Apply reference solutions and verify them (creates and deletes resources!)",
		RunE: func(_ *cobra.Command, args []string) error {
			return runDevTest(*app, args, o)
		},
	}
	test.Flags().BoolVar(&o.all, "all", false, "test every challenge")
	test.Flags().StringVarP(&o.category, "category", "c", "", "test categories (comma separated)")
	test.Flags().BoolVar(&o.keep, "keep", false, "don't reset after testing")
	test.Flags().BoolVar(&o.negative, "negative", false, "don't apply the solution; expect verification to fail")
	test.Flags().BoolVar(&o.sabotage, "sabotage", false, "cleanup challenges only: delete everything instead of cleaning up; expect verification to fail")
	test.Flags().IntVarP(&o.parallel, "parallel", "p", 4, "challenges tested concurrently")
	test.Flags().StringVar(&o.skip, "skip", "", "skip challenges with these requirements (comma separated)")
	dev.AddCommand(test, devDocsCmd(app))
	return dev
}

// runDevTest tests the challenges named by args and the options, in a
// throwaway workspace and DB.
func runDevTest(a *App, args []string, o devTestOptions) error {
	targets, err := devTargets(a, args, o.all, o.category)
	if err != nil {
		return err
	}
	mode, err := o.mode()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "kc-devtest-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	st, err := store.Open(tmp + "/test.db")
	if err != nil {
		return err
	}
	defer st.Close()
	k, err := a.Kube()
	if err != nil {
		return err
	}
	ctx, cancel := signalCtx(0)
	defer cancel()
	if err := k.Healthy(ctx); err != nil {
		return fmt.Errorf("the cluster can't run challenges: %w", err)
	}
	t := &devTest{
		r:    runner.New(a.Catalog, k, st, tmp+"/ws"),
		k:    k,
		mode: mode,
		keep: o.keep,
	}
	env := k.Probe(ctx)
	skip := strings.Split(o.skip, ",")
	sem := make(chan struct{}, max(o.parallel, 1))
	var wg sync.WaitGroup
	for _, ch := range targets {
		if mode == runner.TestSabotage && ch.Type != challenge.TypeCleanup {
			continue
		}
		miss := env.Missing(ch.Requires)
		for _, req := range ch.Requires {
			if slices.Contains(skip, req) {
				miss = append(miss, req)
			}
		}
		if len(miss) > 0 {
			lipgloss.Printf("%s %-28s %s\n", theme.Warning.Render("-"), ch.ID, theme.Dim.Render("skipped, needs "+strings.Join(miss, ",")))
			continue
		}
		sem <- struct{}{}
		if t.skipBroken(ch) {
			<-sem
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			t.test(ctx, ch)
		}()
	}
	wg.Wait()
	if len(t.failed) > 0 {
		return fmt.Errorf("%d failed: %s", len(t.failed), strings.Join(t.failed, " "))
	}
	return nil
}

// devTargets lists the challenges to test: every one (all), those of the
// comma-separated categories, and the ids in args.
func devTargets(a *App, args []string, all bool, category string) ([]*challenge.Challenge, error) {
	var targets []*challenge.Challenge
	if all || category != "" {
		categories := strings.Split(category, ",")
		for _, ch := range a.Catalog.Challenges {
			if category == "" || slices.Contains(categories, ch.Category) {
				targets = append(targets, ch)
			}
		}
	}
	for _, id := range args {
		ch, err := a.Challenge(id)
		if err != nil {
			return nil, err
		}
		targets = append(targets, ch)
	}
	if len(targets) == 0 {
		return nil, errors.New("pass challenge ids, --category or --all")
	}
	return targets, nil
}

// mode returns the test mode the flags ask for.
func (o devTestOptions) mode() (runner.TestMode, error) {
	switch {
	case o.negative && o.sabotage:
		return 0, errors.New("use --negative or --sabotage, not both")
	case o.negative:
		return runner.TestNegative, nil
	case o.sabotage:
		return runner.TestSabotage, nil
	}
	return runner.TestSolve, nil
}

// devTest is one run of `kc dev test`, shared by the goroutines testing
// challenges concurrently.
type devTest struct {
	r    *runner.Runner
	k    *kube.Client
	mode runner.TestMode
	keep bool

	mu     sync.Mutex // guards the fields below and the output
	failed []string
	// broken names the challenge after which the cluster stopped being
	// healthy: the rest are skipped instead of failing one by one.
	broken string
}

// skipBroken reports, and counts as failed, a challenge that won't run
// because the cluster broke earlier.
func (t *devTest) skipBroken(ch *challenge.Challenge) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.broken == "" {
		return false
	}
	t.failed = append(t.failed, ch.ID)
	lipgloss.Printf("%s %-28s %s\n", theme.Bad.Render(theme.IconFail), ch.ID, theme.Dim.Render("not run, the cluster broke after "+t.broken))
	return true
}

// test runs ch's self test, waits for the cluster to be healthy again and
// prints the result.
func (t *devTest) test(ctx context.Context, ch *challenge.Challenge) {
	var logs []string
	log := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	start := time.Now()
	rep, err := t.r.SelfTest(cctx, ch, t.mode, t.keep, log)
	if err == nil {
		err = checkExplains(cctx, t.k.Settings, ch)
	}
	healthErr := waitHealthy(ctx, t.k, 3*time.Minute)

	t.mu.Lock()
	defer t.mu.Unlock()
	if healthErr != nil && t.broken == "" {
		t.broken = ch.ID
		lipgloss.Printf("%s %s\n", theme.Bad.Render(theme.IconFail), theme.Bad.Render(fmt.Sprintf("the cluster is broken after %s (%v): stopping", ch.ID, healthErr)))
	}
	dur := theme.Dim.Render(time.Since(start).Round(time.Second).String())
	ok, why := testOutcome(t.mode, rep, err)
	mark := theme.Ok.Render(theme.IconPass)
	if !ok {
		mark = theme.Bad.Render(theme.IconFail)
		t.failed = append(t.failed, ch.ID)
	}
	line := fmt.Sprintf("%s %-28s %s", mark, ch.ID, dur)
	if why != "" {
		line += " " + why
	}
	lipgloss.Println(line)
	if err == nil && !ok && t.mode == runner.TestSolve {
		printReport(rep)
	}
	for _, l := range logs {
		if strings.HasPrefix(l, "cleanup incomplete") || strings.HasPrefix(l, "post-reset") {
			lipgloss.Println("    " + theme.Warning.Render(l))
		}
	}
}

// testOutcome says whether a self test passed in mode, and why if that's
// worth a word. Negative and sabotage tests pass when verification fails.
func testOutcome(mode runner.TestMode, rep verify.Report, err error) (ok bool, why string) {
	switch {
	case err != nil:
		return false, err.Error()
	case mode == runner.TestNegative && rep.Passed():
		return false, "passes without doing anything!"
	case mode == runner.TestSabotage && rep.Passed():
		return false, "passes after deleting everything!"
	case mode != runner.TestSolve:
		return true, theme.Dim.Render(fmt.Sprintf("%d/%d checks fail unsolved", rep.Failed(), len(rep.Results)))
	}
	return rep.Passed(), ""
}

// waitHealthy waits until the cluster is healthy again (a node challenge's
// reset restarts the API server), for up to timeout.
func waitHealthy(ctx context.Context, k *kube.Client, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := k.Healthy(hctx)
		cancel()
		if err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// checkExplains runs the kubectl explain path of every doc, so a typo or a
// field the cluster doesn't have fails the test.
func checkExplains(ctx context.Context, ks kube.Settings, ch *challenge.Challenge) error {
	for _, d := range ch.Docs {
		if d.Explain == "" {
			continue
		}
		if res := ks.Kubectl(ctx, "", "explain", d.Explain); res.ExitCode != 0 {
			return fmt.Errorf("doc %q: kubectl explain %s: %s", d.Title, d.Explain, res.Output())
		}
	}
	return nil
}

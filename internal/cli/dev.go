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
)

// devCmd holds authoring tools. `kc dev test` applies each reference solution
// to the cluster and runs the checks, using a throwaway workspace and DB so
// your real progress is untouched.
func devCmd(app **App) *cobra.Command {
	dev := &cobra.Command{Use: "dev", Short: "Tools for challenge authors", Hidden: true}
	var all, keep, negative, sabotage bool
	var parallel int
	var category, skipReq string
	test := &cobra.Command{
		Use:   "test [id...]",
		Short: "Apply reference solutions and verify them (creates and deletes resources!)",
		RunE: func(_ *cobra.Command, args []string) error {
			a := *app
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
					return err
				}
				targets = append(targets, ch)
			}
			if len(targets) == 0 {
				return errors.New("pass challenge ids, --category or --all")
			}
			mode := runner.TestSolve
			switch {
			case negative && sabotage:
				return errors.New("use --negative or --sabotage, not both")
			case negative:
				mode = runner.TestNegative
			case sabotage:
				mode = runner.TestSabotage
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
			r := runner.New(a.Catalog, k, st, tmp+"/ws")
			ctx, cancel := signalCtx(0)
			defer cancel()
			env := k.Probe(ctx)
			skip := map[string]bool{}
			for _, s := range strings.Split(skipReq, ",") {
				if s != "" {
					skip[s] = true
				}
			}

			var mu sync.Mutex
			var failed []string
			sem := make(chan struct{}, max(parallel, 1))
			var wg sync.WaitGroup
			for _, ch := range targets {
				miss := env.Missing(ch.Requires)
				for _, req := range ch.Requires {
					if skip[req] {
						miss = append(miss, req)
					}
				}
				if sabotage && ch.Type != "cleanup" {
					continue
				}
				if len(miss) > 0 {
					lipgloss.Printf("%s %-28s %s\n", theme.Warning.Render("-"), ch.ID, theme.Dim.Render("skipped, needs "+strings.Join(miss, ",")))
					continue
				}
				wg.Add(1)
				sem <- struct{}{}
				go func(ch *challenge.Challenge) {
					defer wg.Done()
					defer func() { <-sem }()
					var logs []string
					log := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
					cctx, ccancel := context.WithTimeout(ctx, 10*time.Minute)
					defer ccancel()
					start := time.Now()
					rep, err := r.SelfTest(cctx, ch, mode, keep, log)
					if err == nil {
						err = checkExplains(cctx, k.Settings, ch)
					}
					mu.Lock()
					defer mu.Unlock()
					dur := theme.Dim.Render(time.Since(start).Round(time.Second).String())
					switch {
					case err != nil:
						failed = append(failed, ch.ID)
						lipgloss.Printf("%s %-28s %s %s\n", theme.Bad.Render(theme.IconFail), ch.ID, dur, err)
					case negative && rep.Passed():
						failed = append(failed, ch.ID)
						lipgloss.Printf("%s %-28s %s %s\n", theme.Bad.Render(theme.IconFail), ch.ID, dur, "passes without doing anything!")
					case sabotage && rep.Passed():
						failed = append(failed, ch.ID)
						lipgloss.Printf("%s %-28s %s %s\n", theme.Bad.Render(theme.IconFail), ch.ID, dur, "passes after deleting everything!")
					case negative || sabotage:
						lipgloss.Printf("%s %-28s %s %s\n", theme.Ok.Render(theme.IconPass), ch.ID, dur, theme.Dim.Render(fmt.Sprintf("%d/%d checks fail unsolved", rep.Failed(), len(rep.Results))))
					case !rep.Passed():
						failed = append(failed, ch.ID)
						lipgloss.Printf("%s %-28s %s\n", theme.Bad.Render(theme.IconFail), ch.ID, dur)
						printReport(rep)
					default:
						lipgloss.Printf("%s %-28s %s\n", theme.Ok.Render(theme.IconPass), ch.ID, dur)
					}
					for _, l := range logs {
						if strings.HasPrefix(l, "cleanup incomplete") || strings.HasPrefix(l, "post-reset") {
							lipgloss.Println("    " + theme.Warning.Render(l))
						}
					}
				}(ch)
			}
			wg.Wait()
			if len(failed) > 0 {
				return fmt.Errorf("%d failed: %s", len(failed), strings.Join(failed, " "))
			}
			return nil
		},
	}
	test.Flags().BoolVar(&all, "all", false, "test every challenge")
	test.Flags().StringVarP(&category, "category", "c", "", "test categories (comma separated)")
	test.Flags().BoolVar(&keep, "keep", false, "don't reset after testing")
	test.Flags().BoolVar(&negative, "negative", false, "don't apply the solution; expect verification to fail")
	test.Flags().BoolVar(&sabotage, "sabotage", false, "cleanup challenges only: delete everything instead of cleaning up; expect verification to fail")
	test.Flags().IntVarP(&parallel, "parallel", "p", 4, "challenges tested concurrently")
	test.Flags().StringVar(&skipReq, "skip", "", "skip challenges with these requirements (comma separated)")
	dev.AddCommand(test, devDocsCmd(app))
	return dev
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

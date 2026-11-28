package cli

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/verify"
)

// gcCmd is `kc gc`: find what challenges left in the cluster (abandoned
// without a reset) and reset them. It runs the cleanup check, the one behind
// `kc cleaned`, of the challenges that can have left something (gcCandidates)
// and resets the ones that aren't clean. The challenge in progress is left
// alone.
func gcCmd(app **App) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "gc",
		Short: "Find and reset leftovers of challenges you didn't reset",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			a := *app
			r, err := a.Runner()
			if err != nil {
				return err
			}
			active, err := a.Store.Active()
			if err != nil {
				return err
			}
			ctx, cancel := signalCtx(0)
			defer cancel()

			prog, err := a.Store.All()
			if err != nil {
				return err
			}
			candidates, err := gcCandidates(ctx, r, prog, active)
			if err != nil {
				return err
			}
			lipgloss.Println(theme.Dim.Render(fmt.Sprintf("checking the %d challenges you started or whose namespace exists…", len(candidates))))
			dirty := leftovers(ctx, r, candidates)
			orphans, err := orphanNamespaces(ctx, r)
			if err != nil {
				return err
			}
			if len(dirty) == 0 && len(orphans) == 0 {
				lipgloss.Println(theme.Ok.Render(theme.IconCleaned + " nothing left behind"))
				return nil
			}
			for _, d := range dirty {
				lipgloss.Println(theme.Warning.Render("  "+theme.IconItem+" ") + d.ch.ID + theme.Dim.Render(": "+strings.Join(d.left, ", ")))
			}
			for _, ns := range orphans {
				lipgloss.Println(theme.Warning.Render("  "+theme.IconItem+" ") + "namespace " + ns + theme.Dim.Render(": its challenge is no longer in the catalog"))
			}
			if active != "" {
				lipgloss.Println(theme.Dim.Render("  (" + active + " is in progress and isn't touched)"))
			}
			if !yes && !confirm(fmt.Sprintf("Reset these %d challenges and delete %d namespaces?", len(dirty), len(orphans))) {
				return nil
			}
			for _, d := range dirty {
				lipgloss.Println(theme.Accent.Render("resetting " + d.ch.ID))
				if err := r.Reset(ctx, d.ch, false, stepLog); err != nil {
					lipgloss.Println(theme.Bad.Render("  " + theme.IconFail + " " + err.Error()))
				}
			}
			for _, ns := range orphans {
				if res := r.Kube.Settings.Kubectl(ctx, "", "delete", "namespace", ns, "--wait=false"); res.ExitCode != 0 {
					lipgloss.Println(theme.Bad.Render("  " + theme.IconFail + " " + res.Output()))
				}
			}
			lipgloss.Println(theme.Ok.Render(theme.IconCleaned + " done"))
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

type leftover struct {
	ch   *challenge.Challenge
	left []string // names of the failed cleanup checks
}

// gcCandidates lists the challenges, but active, that can have left
// something in the cluster: the ones started (in this progress database) and
// the ones whose namespace exists. A challenge never started has nothing to
// clean, so the full cleanup check (helm, scripts) runs only for these.
func gcCandidates(ctx context.Context, r *runner.Runner, prog map[string]store.Progress, active string) ([]*challenge.Challenge, error) {
	list, err := r.Kube.Typed.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	exists := map[string]bool{}
	for _, ns := range list.Items {
		exists[ns.Name] = true
	}
	var out []*challenge.Challenge
	for _, ch := range r.Catalog.Challenges {
		if ch.ID == active {
			continue
		}
		left := prog[ch.ID].Started() || exists[ch.NS()]
		for _, ns := range ch.Cleanup.Namespaces {
			left = left || exists[ns]
		}
		if left {
			out = append(out, ch)
		}
	}
	return out, nil
}

// leftovers runs the cleanup check of chs, 8 at a time, and returns the ones
// that aren't clean, in order.
func leftovers(ctx context.Context, r *runner.Runner, chs []*challenge.Challenge) []leftover {
	found := make([]*leftover, len(chs))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, ch := range chs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			rep := r.Engine.VerifyCleanup(cctx, ch, verify.Options{NoWait: true})
			if rep.Passed() {
				return
			}
			l := &leftover{ch: ch}
			for _, res := range rep.Results {
				if !res.Passed {
					l.left = append(l.left, verify.LeftoverName(res))
				}
			}
			found[i] = l
		}()
	}
	wg.Wait()
	var out []leftover
	for _, l := range found {
		if l != nil {
			out = append(out, *l)
		}
	}
	return out
}

// orphanNamespaces lists namespaces kc created for challenges that are no
// longer in the catalog (renamed or removed), so no reset knows about them.
func orphanNamespaces(ctx context.Context, r *runner.Runner) ([]string, error) {
	list, err := r.Kube.Typed.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: runner.ChallengeLabel})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, ns := range list.Items {
		if _, ok := r.Catalog.Get(ns.Labels[runner.ChallengeLabel]); !ok && ns.DeletionTimestamp == nil {
			out = append(out, ns.Name)
		}
	}
	return out, nil
}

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
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/verify"
)

// gcCmd is `kc gc`: find what challenges left in the cluster (abandoned
// without a reset) and reset them. It runs each challenge's cleanup check, the
// one behind `kc cleaned`, and resets the ones that aren't clean. The
// challenge in progress is left alone.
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

			lipgloss.Println(theme.Dim.Render(fmt.Sprintf("checking %d challenges…", len(a.Catalog.Challenges))))
			dirty := leftovers(ctx, r, active)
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

// leftovers runs the cleanup check of every challenge but active, 8 at a
// time, and returns the ones that aren't clean, in catalog order.
func leftovers(ctx context.Context, r *runner.Runner, active string) []leftover {
	found := make([]*leftover, len(r.Catalog.Challenges))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, ch := range r.Catalog.Challenges {
		if ch.ID == active {
			continue
		}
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
					// Built-in checks are named "<object> deleted": name the object.
					name := strings.TrimSuffix(strings.TrimSuffix(res.Name, " deleted"), " uninstalled")
					l.left = append(l.left, name)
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

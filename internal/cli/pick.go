package cli

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// startable lists the challenges you can start now (runner.Startable).
func (a *App) startable(prog map[string]store.Progress, env kube.Env) []*challenge.Challenge {
	return runner.Startable(a.Catalog, a.Config, prog, env)
}

// probe returns what the cluster offers, for picking challenges that can run.
func probe(r *runner.Runner) (kube.Env, error) {
	ctx, cancel := signalCtx(30 * time.Second)
	defer cancel()
	env := r.Kube.Probe(ctx)
	if env.Err != nil {
		return env, fmt.Errorf("cluster unreachable: %w", env.Err)
	}
	return env, nil
}

// printPick shows a suggested challenge: why it was picked, and how to start it.
func printPick(ch *challenge.Challenge, p store.Progress, why string) {
	line := theme.Title.Render(ch.Title) + "  " + theme.Soft.Render(ch.ID) + "  " + theme.Difficulty(ch.Difficulty) +
		theme.Dim.Render(fmt.Sprintf("  lv%d - %s", ch.Difficulty, ch.Type))
	if len(ch.Tags) > 0 {
		line += theme.Dim.Render(" - " + strings.ToUpper(strings.Join(ch.Tags, " ")))
	}
	lipgloss.Println(line)
	if why != "" {
		lipgloss.Println(theme.Dim.Render("  " + why))
	}
	if p.Done() {
		lipgloss.Println(theme.Ok.Render("  " + theme.IconPass + " done"))
	}
}

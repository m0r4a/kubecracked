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

// lockedBy returns the prereqs of ch that aren't completed yet, or nil when
// locks are off in the config. A challenge already started (bypassing the
// lock) or completed isn't locked any more.
func (a *App) lockedBy(ch *challenge.Challenge, prog map[string]store.Progress) []string {
	if p := prog[ch.ID]; !a.Config.LocksEnabled() || p.Started() || p.Done() {
		return nil
	}
	var out []string
	for _, p := range ch.Prereqs {
		if !prog[p].Done() {
			out = append(out, p)
		}
	}
	return out
}

// startable lists the challenges you can start now, in catalog order: not
// completed, not locked, shown by the config filters and available on the
// cluster.
func (a *App) startable(prog map[string]store.Progress, env kube.Env) []*challenge.Challenge {
	var out []*challenge.Challenge
	for _, ch := range a.Catalog.Challenges {
		p := prog[ch.ID]
		if p.Done() || len(a.lockedBy(ch, prog)) > 0 || !a.Config.Filters.Visible(ch, false, env.Missing(ch.Requires)) {
			continue
		}
		out = append(out, ch)
	}
	return out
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

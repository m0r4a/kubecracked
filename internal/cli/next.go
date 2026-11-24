package cli

import (
	"cmp"
	"slices"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// nextCmd is `kc next`: the challenge to do now. It continues the resource
// of the last completed challenge when there's one at about the same level,
// else it suggests the easiest one you can start.
func nextCmd(app **App) *cobra.Command {
	var start bool
	cmd := &cobra.Command{
		Use:   "next",
		Short: "Suggest the next challenge (--start to start it)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			a := *app
			r, err := a.Runner()
			if err != nil {
				return err
			}
			if active, err := a.Store.Active(); err != nil {
				return err
			} else if ch, ok := a.Catalog.Get(active); ok {
				lipgloss.Println(theme.Dim.Render("in progress, finish it first:"))
				printPick(ch, store.Progress{}, "kc verify "+ch.ID)
				return nil
			}
			prog, err := a.Store.All()
			if err != nil {
				return err
			}
			st, err := a.Store.Stats()
			if err != nil {
				return err
			}
			env, err := probe(r)
			if err != nil {
				return err
			}
			ch, why := pickNext(a.Catalog, a.startable(prog, env), st.Recent)
			if ch == nil {
				lipgloss.Println(theme.Ok.Render(theme.IconComplete + " nothing left to start with your filters and this cluster"))
				return nil
			}
			printPick(ch, prog[ch.ID], why)
			if !start {
				lipgloss.Println(theme.Dim.Render("  kc start " + ch.ID + "   (or kc next --start)"))
				return nil
			}
			return startChallenge(r, ch, false)
		},
	}
	cmd.Flags().BoolVar(&start, "start", false, "start the suggested challenge")
	return cmd
}

// pickNext chooses among candidates (catalog order). recent is the completed
// challenges, newest first.
func pickNext(cat *challenge.Catalog, candidates []*challenge.Challenge, recent []store.Progress) (*challenge.Challenge, string) {
	if len(candidates) == 0 {
		return nil, ""
	}
	easiest := func(chs []*challenge.Challenge) *challenge.Challenge {
		return slices.MinFunc(chs, func(a, b *challenge.Challenge) int { return cmp.Compare(a.Difficulty, b.Difficulty) })
	}
	if len(recent) > 0 {
		if last, ok := cat.Get(recent[0].ChallengeID); ok {
			var same []*challenge.Challenge
			for _, ch := range candidates {
				if ch.Resource == last.Resource && ch.Difficulty <= last.Difficulty+1 {
					same = append(same, ch)
				}
			}
			if len(same) > 0 {
				return easiest(same), "continues " + last.Resource + " after " + last.ID
			}
		}
	}
	return easiest(candidates), "the easiest challenge you can start"
}

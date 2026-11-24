package cli

import (
	"hash/fnv"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// dailyCmd is `kc daily`: one challenge a day, picked from the ones you can
// start at about your level, the same all day long. While a challenge is in
// progress, that one is today's.
func dailyCmd(app **App) *cobra.Command {
	var start bool
	cmd := &cobra.Command{
		Use:   "daily",
		Short: "Today's challenge (--start to start it)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			a := *app
			r, err := a.Runner()
			if err != nil {
				return err
			}
			prog, err := a.Store.All()
			if err != nil {
				return err
			}
			today := time.Now().Format(time.DateOnly)
			id, err := a.Store.Daily(today)
			if err != nil {
				return err
			}
			active, err := a.Store.Active()
			if err != nil {
				return err
			}
			why := "today's challenge, " + today
			ch, ok := a.Catalog.Get(id)
			if !ok {
				// A challenge in progress becomes today's: no new one while it's pending.
				if cur, ok := a.Catalog.Get(active); ok && !prog[active].Done() {
					if err := a.Store.SetDaily(today, cur.ID); err != nil {
						return err
					}
					printPick(cur, prog[cur.ID], why+", the one you have in progress")
					lipgloss.Println(theme.Dim.Render("  kc verify " + cur.ID))
					return nil
				}
				env, err := probe(r)
				if err != nil {
					return err
				}
				ch = pickDaily(a.Catalog, a.startable(prog, env), prog, today)
				if ch == nil {
					lipgloss.Println(theme.Ok.Render(theme.IconComplete + " nothing left to start with your filters and this cluster"))
					return nil
				}
				if err := a.Store.SetDaily(today, ch.ID); err != nil {
					return err
				}
			}
			p := prog[ch.ID]
			if ch.ID == active {
				why += ", in progress"
			}
			printPick(ch, p, why)
			if p.Done() {
				return nil
			}
			if ch.ID == active {
				lipgloss.Println(theme.Dim.Render("  kc verify " + ch.ID))
				return nil
			}
			if active != "" {
				lipgloss.Println(theme.Dim.Render("  finish " + active + " first, it's in progress"))
				return nil
			}
			if !start {
				lipgloss.Println(theme.Dim.Render("  kc start " + ch.ID + "   (or kc daily --start)"))
				return nil
			}
			return startChallenge(r, ch, false)
		},
	}
	cmd.Flags().BoolVar(&start, "start", false, "start today's challenge")
	return cmd
}

// pickDaily picks a candidate around your level (one below to one above the
// hardest challenge you completed, from level 2), the same for everyone with
// the same candidates on the same date.
func pickDaily(cat *challenge.Catalog, candidates []*challenge.Challenge, prog map[string]store.Progress, date string) *challenge.Challenge {
	level := 2
	for id, p := range prog {
		if ch, ok := cat.Get(id); ok && p.Done() {
			level = max(level, ch.Difficulty)
		}
	}
	var near []*challenge.Challenge
	for _, ch := range candidates {
		if ch.Difficulty >= level-1 && ch.Difficulty <= level+1 {
			near = append(near, ch)
		}
	}
	if len(near) == 0 {
		near = candidates
	}
	if len(near) == 0 {
		return nil
	}
	h := fnv.New32a()
	h.Write([]byte(date))
	return near[int(h.Sum32()%uint32(len(near)))]
}

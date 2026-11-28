package cli

import (
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// dailyCmd is `kc daily`: one challenge a day, picked from the ones you can
// start at about your level, the same all day long (runner.Daily). While a
// challenge is in progress, that one is today's.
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
			today := time.Now().Format(time.DateOnly)
			// The cluster is probed only when a new pick needs it.
			picked, err := a.Store.Daily(today)
			if err != nil {
				return err
			}
			var env kube.Env
			if _, ok := a.Catalog.Get(picked); !ok {
				if env, err = probe(r); err != nil {
					return err
				}
			}
			ch, err := r.Daily(today, a.Config, env)
			if err != nil {
				return err
			}
			if ch == nil {
				lipgloss.Println(theme.Ok.Render(theme.IconComplete + " nothing left to start with your filters and this cluster"))
				return nil
			}
			active, err := a.Store.Active()
			if err != nil {
				return err
			}
			p, err := a.Store.Get(ch.ID)
			if err != nil {
				return err
			}
			why := "today's challenge, " + today
			if ch.ID == active {
				why += ", in progress"
			}
			printPick(ch, p, why)
			switch {
			case p.Done():
			case ch.ID == active:
				lipgloss.Println(theme.Dim.Render("  kc verify " + ch.ID))
			case active != "":
				lipgloss.Println(theme.Dim.Render("  finish " + active + " first, it's in progress"))
			case !start:
				lipgloss.Println(theme.Dim.Render("  kc start " + ch.ID + "   (or kc daily --start)"))
			default:
				return startChallenge(r, ch, false)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&start, "start", false, "start today's challenge")
	return cmd
}

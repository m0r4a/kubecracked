package cli

import (
	"fmt"
	"path/filepath"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/theme"
)

// statusCmd is `kc status`: what you're working on, and what's left to do
// about the last challenge you completed.
func statusCmd(app **App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the challenge in progress (or the running exam) and the cleanup still to do",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			a := *app
			if _, running, err := a.Store.CurrentExam(); err != nil {
				return err
			} else if running {
				return examStatus(a)
			}
			active, err := a.Store.Active()
			if err != nil {
				return err
			}
			if ch, ok := a.Catalog.Get(active); ok {
				p, err := a.Store.Get(ch.ID)
				if err != nil {
					return err
				}
				lipgloss.Println(theme.Accent.Render(theme.IconStarted+" in progress: ") + theme.Title.Render(ch.Title) + "  " + theme.Soft.Render(ch.ID))
				if len(ch.Tasks) > 0 {
					lipgloss.Println(theme.Dim.Render(fmt.Sprintf("  task %d of %d: %s", p.Task+1, len(ch.Tasks), ch.Tasks[p.Task].Title)))
				}
				if p.StartedAt != nil {
					line := "  started " + p.StartedAt.Format("2006-01-02 15:04") + fmt.Sprintf(", %d verify attempts", p.Attempts)
					if p.SecondsSpent > 0 {
						line += ", " + theme.Spent(p.SecondsSpent) + " in its shell"
					}
					lipgloss.Println(theme.Dim.Render(line))
				}
				lipgloss.Println(theme.Dim.Render("  workspace: " + filepath.Join(a.WSRoot, ch.ID)))
				lipgloss.Println(theme.Dim.Render("  kc open (shell), kc show, kc verify, kc hint"))
			} else {
				lipgloss.Println(theme.Dim.Render("no challenge in progress: kc next suggests one"))
			}
			if ch, err := a.cleanTarget(nil); err == nil {
				p, err := a.Store.Get(ch.ID)
				if err != nil {
					return err
				}
				ago := time.Since(*p.CompletedAt).Round(time.Minute)
				lipgloss.Println("\n" + theme.Dim.Render(fmt.Sprintf("completed %s ago, cleanup bonus still open: ", ago)) + theme.Soft.Render(ch.ID) +
					theme.Dim.Render(" (clean up, then kc cleaned)"))
			}
			return nil
		},
	}
}

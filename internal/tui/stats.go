package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// RenderStats draws the progress dashboard.
func RenderStats(cat *challenge.Catalog, prog map[string]store.Progress, st store.Stats, width int) string {
	width = max(width, 60)
	total := len(cat.Challenges)
	maxPts := 0
	for _, ch := range cat.Challenges {
		maxPts += ch.Points()
	}
	pct := 0
	if total > 0 {
		pct = st.Completed * 100 / total
	}

	card := func(label, value string) string {
		return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(theme.Faint).Padding(0, 2).Render(
			theme.Dim.Render(label) + "\n" + theme.Title.Render(value))
	}
	cards := lipgloss.JoinHorizontal(lipgloss.Top,
		card("completed", fmt.Sprintf("%d/%d  %d%%", st.Completed, total, pct)), " ",
		card("points", fmt.Sprintf("%d / %d", st.Points, maxPts)), " ",
		card("streak", fmt.Sprintf("%d days", st.Streak)), " ",
		card("best streak", fmt.Sprintf("%d days", st.BestStreak)), " ",
		card("attempts", fmt.Sprint(st.Attempts)),
	)

	var b strings.Builder
	b.WriteString(cards + "\n\n")

	section := func(s string) { b.WriteString(theme.Accent.Render(s) + "\n") }

	// Per category.
	section("By category")
	type agg struct{ done, total int }
	byCat := map[string]*agg{}
	var catOrder []string
	byType := map[string]*agg{}
	var byDiff [11]agg
	for _, ch := range cat.Challenges {
		if byCat[ch.Category] == nil {
			byCat[ch.Category] = &agg{}
			catOrder = append(catOrder, ch.Category)
		}
		if byType[ch.Type] == nil {
			byType[ch.Type] = &agg{}
		}
		done := prog[ch.ID].Done()
		for _, a := range []*agg{byCat[ch.Category], byType[ch.Type], &byDiff[ch.Difficulty]} {
			a.total++
			if done {
				a.done++
			}
		}
	}
	barW := min(40, width-40)
	for _, c := range catOrder {
		a := byCat[c]
		fmt.Fprintf(&b, "  %-22s %s %s\n", cat.CategoryTitle(c), theme.Bar(a.done, a.total, barW), theme.Dim.Render(fmt.Sprintf("%d/%d", a.done, a.total)))
	}

	// Per difficulty: a vertical-ish compact row.
	b.WriteString("\n")
	section("By difficulty")
	var top, bottom strings.Builder
	for d := 1; d <= 10; d++ {
		a := byDiff[d]
		top.WriteString(fmt.Sprintf("%7s", fmt.Sprintf("%d/%d", a.done, a.total)))
		bottom.WriteString(fmt.Sprintf("%7s", fmt.Sprintf("lv%d", d)))
	}
	b.WriteString(theme.Soft.Render(top.String()) + "\n" + theme.Dim.Render(bottom.String()) + "\n\n")

	section("By type")
	for _, t := range challenge.KnownTypes {
		a := byType[t]
		if a == nil {
			continue
		}
		fmt.Fprintf(&b, "  %-14s %s %s\n", t, theme.Bar(a.done, a.total, min(20, barW)), theme.Dim.Render(fmt.Sprintf("%d/%d", a.done, a.total)))
	}

	// Activity heatmap: columns are weeks, rows weekdays.
	b.WriteString("\n")
	section("Activity")
	weeks := min(26, (width-8)/2)
	today := time.Now()
	start := today.AddDate(0, 0, -int(today.Weekday())-7*(weeks-1))
	days := []string{"Sun", "", "Tue", "", "Thu", "", "Sat"}
	for wd := 0; wd < 7; wd++ {
		fmt.Fprintf(&b, "  %s ", theme.Dim.Render(fmt.Sprintf("%-3s", days[wd])))
		for w := 0; w < weeks; w++ {
			d := start.AddDate(0, 0, w*7+wd)
			if d.After(today) {
				b.WriteString("  ")
				continue
			}
			b.WriteString(theme.Heat(st.PerDay[d.Format(time.DateOnly)]) + " ")
		}
		b.WriteString("\n")
	}
	b.WriteString("      " + theme.Dim.Render("less ") + theme.Heat(0) + " " + theme.Heat(1) + " " + theme.Heat(2) + " " + theme.Heat(3) + " " + theme.Heat(4) + theme.Dim.Render(" more") + "\n\n")

	// Completion history.
	section("Completed")
	if len(st.Recent) == 0 {
		b.WriteString(theme.Dim.Render("  nothing yet — pick a challenge and press s to start") + "\n")
	}
	for _, p := range st.Recent {
		ch, ok := cat.Get(p.ChallengeID)
		title := p.ChallengeID
		if ok {
			title = ch.Title
		}
		extra := ""
		if p.HintsUsed > 0 {
			extra += fmt.Sprintf(" %d hint(s)", p.HintsUsed)
		}
		if p.SolutionViewed {
			extra += " solution"
		}
		if p.CleanedAt != nil {
			extra += " " + theme.IconCleaned + " cleaned"
		}
		pts := fmt.Sprintf("+%d", p.Points+p.CleanupPoints)
		line := fmt.Sprintf("  %s  %-24s %-6s %s", theme.Soft.Render(p.CompletedAt.Format("2006-01-02 15:04")),
			p.ChallengeID, theme.Ok.Render(pts), truncate(title, max(10, width-60)))
		b.WriteString(line + theme.Dim.Render(fmt.Sprintf("  %d attempts%s", p.Attempts, extra)) + "\n")
	}
	return b.String()
}

func truncate(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

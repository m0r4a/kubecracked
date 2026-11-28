package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// statsTwoColumns is the width from which the dashboard puts its sections
// side by side instead of in one column.
const statsTwoColumns = 130

// RenderStats draws the progress dashboard: summary cards, progress by
// category, difficulty and type, an activity heatmap and the completion
// history. On a wide screen the middle sections go in two columns.
func RenderStats(cat *challenge.Catalog, prog map[string]store.Progress, st store.Stats, width int) string {
	width = max(width, 60)
	agg := aggregate(cat, prog)
	leftW, rightW := width, width
	if width >= statsTwoColumns {
		leftW = width / 2
		rightW = width - leftW - 2
	}
	left := statsCategories(cat, agg, leftW) + "\n" + statsDifficulty(agg)
	right := statsTypes(agg) + "\n" + statsActivity(st, rightW)
	middle := left + "\n" + right
	if width >= statsTwoColumns {
		middle = lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(leftW).Render(left), "  ", right)
	}
	return statsCards(cat, st) + "\n\n" + middle + "\n" + statsCompleted(cat, st, width)
}

// counts is done out of total.
type counts struct{ done, total int }

// statsAgg is the progress grouped by category (in catalog order), type and
// difficulty.
type statsAgg struct {
	catOrder []string
	byCat    map[string]*counts
	byType   map[string]*counts
	byDiff   [11]counts
}

func aggregate(cat *challenge.Catalog, prog map[string]store.Progress) statsAgg {
	a := statsAgg{byCat: map[string]*counts{}, byType: map[string]*counts{}}
	for _, ch := range cat.Challenges {
		if a.byCat[ch.Category] == nil {
			a.byCat[ch.Category] = &counts{}
			a.catOrder = append(a.catOrder, ch.Category)
		}
		if a.byType[ch.Type] == nil {
			a.byType[ch.Type] = &counts{}
		}
		done := prog[ch.ID].Done()
		for _, c := range []*counts{a.byCat[ch.Category], a.byType[ch.Type], &a.byDiff[ch.Difficulty]} {
			c.total++
			if done {
				c.done++
			}
		}
	}
	return a
}

func section(title string) string { return theme.Accent.Render(title) + "\n" }

func statsCards(cat *challenge.Catalog, st store.Stats) string {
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
	return lipgloss.JoinHorizontal(lipgloss.Top,
		card("completed", fmt.Sprintf("%d/%d  %d%%", st.Completed, total, pct)), " ",
		card("points", fmt.Sprintf("%d / %d", st.Points, maxPts)), " ",
		card("streak", plural(st.Streak, "day")), " ",
		card("best streak", plural(st.BestStreak, "day")), " ",
		card("attempts", fmt.Sprint(st.Attempts)), " ",
		card("time spent", theme.Spent(st.Seconds)),
	)
}

func statsCategories(cat *challenge.Catalog, a statsAgg, width int) string {
	var b strings.Builder
	b.WriteString(section("By category"))
	barW := max(10, min(40, width-40))
	for _, c := range a.catOrder {
		n := a.byCat[c]
		fmt.Fprintf(&b, "  %-22s %s %s\n", cat.CategoryTitle(c), theme.Bar(n.done, n.total, barW), theme.Dim.Render(fmt.Sprintf("%d/%d", n.done, n.total)))
	}
	return b.String()
}

// statsDifficulty is a compact row per level.
func statsDifficulty(a statsAgg) string {
	var top, bottom strings.Builder
	for d := 1; d <= 10; d++ {
		n := a.byDiff[d]
		fmt.Fprintf(&top, "%7s", fmt.Sprintf("%d/%d", n.done, n.total))
		fmt.Fprintf(&bottom, "%7s", fmt.Sprintf("lv%d", d))
	}
	return section("By difficulty") + theme.Soft.Render(top.String()) + "\n" + theme.Dim.Render(bottom.String()) + "\n"
}

func statsTypes(a statsAgg) string {
	var b strings.Builder
	b.WriteString(section("By type"))
	for _, t := range challenge.KnownTypes {
		n := a.byType[t]
		if n == nil {
			continue
		}
		fmt.Fprintf(&b, "  %-14s %s %s\n", t, theme.Bar(n.done, n.total, 20), theme.Dim.Render(fmt.Sprintf("%d/%d", n.done, n.total)))
	}
	return b.String()
}

// statsActivity is a heatmap: columns are weeks, rows weekdays.
func statsActivity(st store.Stats, width int) string {
	var b strings.Builder
	b.WriteString(section("Activity"))
	weeks := max(4, min(52, (width-8)/2)) // up to a year, as wide as it fits
	today := time.Now()
	start := today.AddDate(0, 0, -int(today.Weekday())-7*(weeks-1))
	days := []string{"Sun", "", "Tue", "", "Thu", "", "Sat"}
	for wd := range 7 {
		fmt.Fprintf(&b, "  %s ", theme.Dim.Render(fmt.Sprintf("%-3s", days[wd])))
		for w := range weeks {
			d := start.AddDate(0, 0, w*7+wd)
			if d.After(today) {
				b.WriteString("  ")
				continue
			}
			b.WriteString(theme.Heat(st.PerDay[d.Format(time.DateOnly)]) + " ")
		}
		b.WriteString("\n")
	}
	b.WriteString("      " + theme.Dim.Render("less ") + theme.Heat(0) + " " + theme.Heat(1) + " " + theme.Heat(2) + " " + theme.Heat(3) + " " + theme.Heat(4) + theme.Dim.Render(" more") + "\n")
	return b.String()
}

// statsCompleted is the completion history, newest first.
func statsCompleted(cat *challenge.Catalog, st store.Stats, width int) string {
	var b strings.Builder
	b.WriteString(section("Completed"))
	if len(st.Recent) == 0 {
		b.WriteString(theme.Dim.Render("  nothing yet, pick a challenge and press s to start") + "\n")
	}
	for _, p := range st.Recent {
		ch, ok := cat.Get(p.ChallengeID)
		title := p.ChallengeID
		if ok {
			title = ch.Title
		}
		extra := ""
		if p.HintsUsed > 0 {
			extra += " " + plural(p.HintsUsed, "hint")
		}
		if p.SolutionViewed {
			extra += " solution"
		}
		if p.CleanedAt != nil {
			extra += " " + theme.IconCleaned + " cleaned"
		}
		if p.SecondsSpent > 0 {
			extra += " " + theme.IconTime + " " + theme.Spent(p.SecondsSpent)
		}
		pts := fmt.Sprintf("+%d", p.Points+p.CleanupPoints)
		line := fmt.Sprintf("  %s  %-24s %-6s %s", theme.Soft.Render(p.CompletedAt.Format("2006-01-02 15:04")),
			p.ChallengeID, theme.Ok.Render(pts), truncate(title, max(10, width-60)))
		b.WriteString(line + theme.Dim.Render("  "+plural(p.Attempts, "attempt")+extra) + "\n")
	}
	return b.String()
}

// truncate cuts s to w cells with an ellipsis. It keeps whole characters and
// closes any styles s has.
func truncate(s string, w int) string {
	return ansi.Truncate(s, w, "…")
}

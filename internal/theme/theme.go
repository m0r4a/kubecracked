// Package theme holds the violet/indigo palette shared by the CLI and TUI.
package theme

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

var (
	Violet   = lipgloss.Color("#8B5CF6")
	Purple   = lipgloss.Color("#A855F7")
	Indigo   = lipgloss.Color("#6366F1")
	Lavender = lipgloss.Color("#C4B5FD")
	Lilac    = lipgloss.Color("#E9D5FF")
	Deep     = lipgloss.Color("#2E1065")
	Muted    = lipgloss.Color("#7C7A99")
	Faint    = lipgloss.Color("#4B4870")
	Shade    = lipgloss.Color("#15122A") // solid background of floating windows
	Pass     = lipgloss.Color("#4ADE80")
	Fail     = lipgloss.Color("#F472B6")
	Warn     = lipgloss.Color("#FBBF24")
	White    = lipgloss.Color("#F5F3FF")
)

var (
	Title   = lipgloss.NewStyle().Foreground(Lilac).Bold(true)
	Accent  = lipgloss.NewStyle().Foreground(Violet).Bold(true)
	Soft    = lipgloss.NewStyle().Foreground(Lavender)
	Dim     = lipgloss.NewStyle().Foreground(Muted)
	Ok      = lipgloss.NewStyle().Foreground(Pass).Bold(true)
	Bad     = lipgloss.NewStyle().Foreground(Fail).Bold(true)
	Warning = lipgloss.NewStyle().Foreground(Warn)
	Badge   = lipgloss.NewStyle().Foreground(White).Background(Indigo).Padding(0, 1)
	Logo    = lipgloss.NewStyle().Foreground(White).Background(Violet).Bold(true).Padding(0, 1)
)

// Difficulty renders a 10-step bar, shading from indigo to purple.
func Difficulty(d int) string {
	d = min(max(d, 0), 10)
	color := Purple
	switch {
	case d <= 3:
		color = Indigo
	case d <= 6:
		color = Violet
	}
	on := lipgloss.NewStyle().Foreground(color).Render(strings.Repeat("▰", d))
	off := lipgloss.NewStyle().Foreground(Faint).Render(strings.Repeat("▱", 10-d))
	return on + off
}

// Bar renders a progress bar of the given width.
func Bar(done, total, width int) string {
	if total <= 0 || width <= 0 {
		return ""
	}
	filled := done * width / total
	return lipgloss.NewStyle().Foreground(Violet).Render(strings.Repeat("█", filled)) +
		lipgloss.NewStyle().Foreground(Faint).Render(strings.Repeat("░", width-filled))
}

// Heat maps a count to a violet intensity cell.
func Heat(n int) string {
	colors := []string{"#24203f", "#4C1D95", "#6D28D9", "#8B5CF6", "#C4B5FD"}
	i := min(n, len(colors)-1)
	return lipgloss.NewStyle().Foreground(lipgloss.Color(colors[i])).Render("■")
}

// Spent formats a time spent on challenges: "45s", "12m", "1h 05m".
func Spent(seconds int) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm", seconds/60)
	}
	return fmt.Sprintf("%dh %02dm", seconds/3600, seconds%3600/60)
}

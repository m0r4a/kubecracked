// Package theme holds the violet/indigo palette shared by the CLI and TUI.
package theme

import (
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
	DeepAlt  = lipgloss.Color("#1E1B4B")
	Muted    = lipgloss.Color("#7C7A99")
	Faint    = lipgloss.Color("#4B4870")
	Shade    = lipgloss.Color("#15122A") // solid background of floating windows
	Pass     = lipgloss.Color("#4ADE80")
	Fail     = lipgloss.Color("#F472B6")
	Warn     = lipgloss.Color("#FBBF24")
	White    = lipgloss.Color("#F5F3FF")
)

var (
	Title    = lipgloss.NewStyle().Foreground(Lilac).Bold(true)
	Accent   = lipgloss.NewStyle().Foreground(Violet).Bold(true)
	Soft     = lipgloss.NewStyle().Foreground(Lavender)
	Dim      = lipgloss.NewStyle().Foreground(Muted)
	Ok       = lipgloss.NewStyle().Foreground(Pass).Bold(true)
	Bad      = lipgloss.NewStyle().Foreground(Fail).Bold(true)
	Warning  = lipgloss.NewStyle().Foreground(Warn)
	Badge    = lipgloss.NewStyle().Foreground(White).Background(Indigo).Padding(0, 1)
	BadgeAlt = lipgloss.NewStyle().Foreground(White).Background(Deep).Padding(0, 1)
	Logo     = lipgloss.NewStyle().Foreground(White).Background(Violet).Bold(true).Padding(0, 1)
)

// Difficulty renders a 10-step bar, shading from indigo to purple.
func Difficulty(d int) string {
	var b strings.Builder
	for i := 1; i <= 10; i++ {
		switch {
		case i > d:
			b.WriteString(lipgloss.NewStyle().Foreground(Faint).Render("▱"))
		case d <= 3:
			b.WriteString(lipgloss.NewStyle().Foreground(Indigo).Render("▰"))
		case d <= 6:
			b.WriteString(lipgloss.NewStyle().Foreground(Violet).Render("▰"))
		default:
			b.WriteString(lipgloss.NewStyle().Foreground(Purple).Render("▰"))
		}
	}
	return b.String()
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

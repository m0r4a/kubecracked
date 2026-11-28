package tui

import (
	"testing"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTruncate(t *testing.T) {
	styled := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff00ff")).Render("kind-kubecracked")
	cases := []struct {
		name string
		in   string
		w    int
		want string // plain text of the result
	}{
		{"fits", "short", 10, "short"},
		{"cut", "kubecracked", 6, "kubec…"},
		{"non-ascii", "pañuelo ñandú", 6, "pañue…"},
		{"styled", styled, 10, "kind-kube…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := truncate(c.in, c.w)
			if plain := ansi.Strip(got); plain != c.want {
				t.Errorf("truncate(%q, %d) = %q; want %q", c.in, c.w, plain, c.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("truncate(%q, %d) = %q; not valid UTF-8", c.in, c.w, got)
			}
			if lipgloss.Width(got) > c.w {
				t.Errorf("truncate(%q, %d) is %d cells wide", c.in, c.w, lipgloss.Width(got))
			}
		})
	}
}

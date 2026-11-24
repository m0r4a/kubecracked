package tui

import (
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

// TestClampScrollKeepsCursorVisible walks the list both ways and checks that
// the cursor is always on screen, never under the sticky header.
func TestClampScrollKeepsCursorVisible(t *testing.T) {
	m := &model{height: 12} // listHeight() == 5
	for _, cat := range []string{"Workloads", "Networking"} {
		m.rows = append(m.rows, row{header: cat})
		for range 8 {
			m.rows = append(m.rows, row{ch: &challenge.Challenge{}})
		}
	}
	check := func() {
		t.Helper()
		if m.cursor < m.offset || m.cursor >= m.offset+m.visibleRows() {
			t.Fatalf("cursor %d hidden: offset %d, %d visible rows", m.cursor, m.offset, m.visibleRows())
		}
	}
	for i, r := range m.rows {
		if r.ch != nil {
			m.cursor = i
			m.clampScroll()
			check()
		}
	}
	for i := len(m.rows) - 1; i >= 0; i-- {
		if m.rows[i].ch != nil {
			m.cursor = i
			m.clampScroll()
			check()
		}
	}
	// Scrolling up to a category's first item shows its header as a normal row.
	m.offset, m.cursor = 13, 10
	m.clampScroll()
	if m.offset != 9 {
		t.Errorf("offset = %d; want 9 (the Networking header)", m.offset)
	}
}

func TestCompact(t *testing.T) {
	in := "First paragraph.\n\n\nSecond paragraph.\n\n• item one\n• item two\n\n## Heading\n\nText after heading.\n\n1. step\n\nEnd."
	want := "First paragraph.\n\nSecond paragraph.\n• item one\n• item two\n## Heading\nText after heading.\n1. step\nEnd."
	if got := compact(in); got != want {
		t.Errorf("compact() =\n%s\nwant\n%s", got, want)
	}
}

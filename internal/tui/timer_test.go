package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// TestTimer counts only while the shell is on screen with no window over
// it, and skips gaps too long to be real work (the machine asleep).
func TestTimer(t *testing.T) {
	m := newLockTestModel(t)
	m.term, m.termShown = &term{id: "pods-003"}, true
	t0 := time.Now().Add(-time.Hour)
	at := func(secs int) { m.countTime(t0.Add(time.Duration(secs) * time.Second)) }

	at(0)
	at(10)
	at(25) // 25s in the shell
	m.docs = &docsPanel{}
	at(26) // 1s more, then the docs window stops the timer
	at(100)
	m.docs = nil
	at(101)
	at(200) // a 99s gap: not counted
	at(205) // 5s
	m.stopTimer()

	p, err := m.r.Store.Get("pods-003")
	if err != nil {
		t.Fatal(err)
	}
	if p.SecondsSpent != 31 {
		t.Errorf("SecondsSpent = %d; want 31 (26 before the docs window, 5 after the gap)", p.SecondsSpent)
	}
	if got := m.spent("pods-003"); got != 31 {
		t.Errorf("spent() = %d; want 31", got)
	}
}

// TestNotes writes notes with m, saves them with esc and deletes them by
// emptying the text.
func TestNotes(t *testing.T) {
	m := newLockTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m.selectID("pods-001")
	press := func(keys ...string) {
		for _, k := range keys {
			msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
			switch k {
			case "esc":
				msg = tea.KeyPressMsg{Code: tea.KeyEscape}
			case "backspace":
				msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
			}
			m.Update(msg)
		}
	}

	press("m") // no notes yet: opens straight into the editor
	if m.notes == nil || !m.notes.editing {
		t.Fatal("m on a challenge without notes didn't open the editor")
	}
	press("h", "i", "esc")
	if got, _ := m.r.Store.Notes(); got["pods-001"] != "hi" {
		t.Fatalf("notes after typing hi and esc = %v; want pods-001: hi", got)
	}
	if m.notes == nil || m.notes.editing {
		t.Fatal("esc while editing should save and show the rendered notes")
	}
	press("e", "backspace", "backspace", "esc")
	if got, _ := m.r.Store.Notes(); len(got) != 0 {
		t.Errorf("notes after deleting the text = %v; want none", got)
	}
	if m.notes != nil {
		t.Error("the window stayed open with no notes to show")
	}
}

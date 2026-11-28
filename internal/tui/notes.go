package tui

// The notes window: m (alt+m in the shell) opens your notes on a challenge,
// Markdown rendered with glamour. e edits them in a text area, esc saves.
// They're kept in the database, shown in the detail pane and exported by
// kc stats --json.

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// notesPanel is the open notes window.
type notesPanel struct {
	ch      *challenge.Challenge
	editing bool
	editor  textarea.Model
	view    viewport.Model // the rendered notes, when not editing
}

// openNotes opens the notes window for ch. Without notes it starts editing.
func (m *model) openNotes(ch *challenge.Challenge) tea.Cmd {
	ed := textarea.New()
	ed.ShowLineNumbers = false
	ed.MaxHeight = 0 // no limit on the number of lines
	ed.Placeholder = "What you tried, what worked, what to remember. Markdown works."
	ed.Prompt = ""
	st := textarea.DefaultDarkStyles()
	st.Focused.Text = lipgloss.NewStyle().Foreground(theme.Lilac)
	st.Focused.CursorLine = lipgloss.NewStyle()
	st.Focused.Placeholder = lipgloss.NewStyle().Foreground(theme.Muted)
	st.Cursor.Color = theme.Violet
	ed.SetStyles(st)
	ed.SetValue(m.notesText[ch.ID])
	m.notes = &notesPanel{ch: ch, editor: ed, view: viewport.New()}
	m.layoutNotes()
	if m.notesText[ch.ID] == "" {
		return m.editNotes()
	}
	return nil
}

// editNotes switches the notes window to the text area.
func (m *model) editNotes() tea.Cmd {
	n := m.notes
	n.editing = true
	m.setMsg(msgInfo, "editing notes for %s - esc saves, %s saves and closes", n.ch.ID, termKeyNotes)
	return n.editor.Focus()
}

// saveNotes stores what's in the text area and goes back to the rendered view.
func (m *model) saveNotes() {
	n := m.notes
	n.editing = false
	n.editor.Blur()
	text := strings.TrimRight(n.editor.Value(), " \n")
	if text == m.notesText[n.ch.ID] {
		m.setMsg(msgInfo, "notes unchanged")
		return
	}
	if err := m.r.Store.SetNote(n.ch.ID, text); err != nil {
		m.setMsg(msgError, "%v", err)
		return
	}
	if text == "" {
		delete(m.notesText, n.ch.ID)
		m.setMsg(msgOK, "notes for %s deleted", n.ch.ID)
	} else {
		m.notesText[n.ch.ID] = text
		m.setMsg(msgOK, "notes for %s saved", n.ch.ID)
	}
	m.layoutNotes()
	m.refreshDetail(false)
}

func (m *model) notesKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	n := m.notes
	key := msg.String()
	if n.editing {
		switch key {
		case "esc":
			m.saveNotes()
			if m.notesText[n.ch.ID] == "" {
				m.notes = nil // nothing to show
			}
			return m, nil
		case termKeyNotes:
			m.saveNotes()
			m.notes = nil
			return m, nil
		}
		var cmd tea.Cmd
		n.editor, cmd = n.editor.Update(msg)
		return m, cmd
	}
	switch key {
	case "esc", "q", "m", termKeyNotes:
		m.notes = nil
	case "e", "i", "enter":
		return m, m.editNotes()
	case "j", "down":
		n.view.ScrollDown(1)
	case "k", "up":
		n.view.ScrollUp(1)
	case "J", "pgdown", "ctrl+d":
		n.view.HalfPageDown()
	case "K", "pgup", "ctrl+u":
		n.view.HalfPageUp()
	}
	return m, nil
}

// notesUpdate passes the messages that aren't keys (paste, cursor blink) to
// the text area while editing. It reports whether it took the message.
func (m *model) notesUpdate(msg tea.Msg) (tea.Cmd, bool) {
	if m.notes == nil || !m.notes.editing {
		return nil, false
	}
	var cmd tea.Cmd
	m.notes.editor, cmd = m.notes.editor.Update(msg)
	return cmd, true
}

// layoutNotes sizes the window's text area and rendered view, and renders
// the notes.
func (m *model) layoutNotes() {
	n := m.notes
	if n == nil {
		return
	}
	w, h := m.docsSize()
	inner := w - 4           // border and padding
	bodyH := max(h-2-2-2, 3) // border, the title and blank lines, the keys
	n.editor.SetWidth(inner)
	n.editor.SetHeight(bodyH)
	n.view.SetWidth(inner - 2) // the scrollbar
	n.view.SetHeight(bodyH)
	n.view.SetContent(theme.Markdown(m.notesText[n.ch.ID], inner-2))
}

// viewNotes renders the notes window.
func (m *model) viewNotes() string {
	n := m.notes
	w, h := m.docsSize()
	lines := []string{theme.Accent.Render("Notes") + theme.Dim.Render(" - "+n.ch.Title+" - "+n.ch.ID), ""}
	var keys string
	if n.editing {
		lines = append(lines, n.editor.View())
		keys = keyHints("esc", "save", termKeyNotes, "save and close")
	} else {
		lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, n.view.View(), " ", scrollbar(&n.view)))
		keys = keyHints("e", "edit", "j/k", "scroll", "esc", "close")
	}
	return window(lines, keys, w, h)
}

// notesSection shows the notes under the description, when there are some.
func (m *model) notesSection(ch *challenge.Challenge, w int) string {
	text := m.notesText[ch.ID]
	if text == "" {
		return ""
	}
	key, gap := "m", "\n"
	if m.termOpen() {
		key, gap = termKeyNotes, ""
	}
	cacheKey := fmt.Sprintf("notes/%d/%s", w, text)
	md, ok := m.mdCache[cacheKey]
	if !ok {
		md = strings.TrimRight(theme.Markdown(text, w), "\n")
		m.mdCache[cacheKey] = md
	}
	return gap + sectionTitle("Notes", w) + "\n" + md + "\n" + theme.Dim.Render("  press "+key+" to edit them") + "\n"
}

package tui

// Embedded terminal: t runs a shell in a PTY, feeds its output to a
// virtual terminal emulator and draws that screen below the challenge
// description, so the text stays visible while you type commands.

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/charmbracelet/x/xpty"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// Keys handled by kc while the terminal has focus; everything else goes to the shell.
const (
	termKeyHide   = "ctrl+." // needs kitty keyboard protocol (kitty, ghostty, wezterm, foot…)
	termKeyHide2  = "alt+q"  // works everywhere
	termKeyGrow   = "alt+down"
	termKeyShrink = "alt+up"
	termKeyVerify = "alt+v"
	termKeyHint   = "alt+h"
	termKeyUp     = "shift+pgup"
	termKeyDown   = "shift+pgdown"
)

type term struct {
	id     string
	emu    *vt.SafeEmulator
	pty    xpty.Pty
	cmd    *exec.Cmd
	output chan struct{} // signals new output (buffered, size 1)
	done   chan error    // the shell exited
}

type (
	termOutputMsg struct{ id string }
	termExitMsg   struct {
		id  string
		err error
	}
)

func startTerm(ch *challenge.Challenge, dir string, env []string, w, h int) (*term, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "bash"
	}
	p, err := xpty.NewPty(w, h)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(shell)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), env...), "TERM=xterm-256color", "KC_EMBEDDED=1")
	setCtty(cmd)
	if err := p.Start(cmd); err != nil {
		p.Close()
		return nil, err
	}
	t := &term{
		id:     ch.ID,
		emu:    vt.NewSafeEmulator(w, h),
		pty:    p,
		cmd:    cmd,
		output: make(chan struct{}, 1),
		done:   make(chan error, 1),
	}
	// shell -> emulator
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := p.Read(buf)
			if n > 0 {
				t.emu.Write(buf[:n])
				select {
				case t.output <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// emulator (keys, query replies) -> shell
	go func() { _, _ = io.Copy(p, t.emu) }()
	go func() {
		err := xpty.WaitProcess(context.Background(), cmd)
		t.emu.Close()
		p.Close()
		t.done <- err
	}()
	return t, nil
}

// wait returns the next output or exit event as a message.
func (t *term) wait() tea.Cmd {
	return func() tea.Msg {
		select {
		case <-t.output:
			return termOutputMsg{t.id}
		case err := <-t.done:
			return termExitMsg{t.id, err}
		}
	}
}

func (t *term) resize(w, h int) {
	if w == t.emu.Width() && h == t.emu.Height() {
		return
	}
	t.emu.Resize(w, h)
	_ = t.pty.Resize(w, h)
}

func (t *term) kill() {
	if t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
}

func (t *term) sendKey(msg tea.KeyPressMsg) {
	t.emu.SendKey(vt.KeyPressEvent(uv.Key(msg)))
}

// view renders the emulator screen padded to exactly w×h cells.
func (t *term) view(w, h int) string {
	lines := strings.Split(t.emu.Render(), "\n")
	out := make([]string, h)
	for i := range out {
		l := ""
		if i < len(lines) {
			l = lines[i]
		}
		if pad := w - lipgloss.Width(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		out[i] = l
	}
	return strings.Join(out, "\n")
}

// ---------------------------------------------------------------- model glue

// termOpen reports whether the embedded terminal is on screen.
func (m *model) termOpen() bool { return m.term != nil && m.termShown && m.tab == tabChallenges }

// termBodyHeight is the screen height minus the status and key lines: the
// header and tabs are hidden in terminal mode (their keys go to the shell).
func (m *model) termBodyHeight() int { return max(m.height-2, 12) }

// descHeight is the height (with border) of the description pane in terminal
// mode: 2/5 of the screen unless resized with alt+up/down.
func (m *model) descHeight() int {
	h := m.termDescH
	if h == 0 {
		h = m.termBodyHeight() * 2 / 5
	}
	return min(max(h, 4), m.termBodyHeight()-5)
}

// termTitle is the one-line header of the description in terminal mode.
func (m *model) termTitle(ch *challenge.Challenge, p store.Progress) string {
	t := theme.Accent.Bold(true).Render(ch.Title) + theme.Dim.Render(" · "+ch.ID)
	if ch.NS() != "" {
		t += theme.Dim.Render(" · ns ") + theme.Soft.Render(ch.NS())
	}
	return t + "  " + m.metaLine(ch, p)
}

// compact drops the blank lines glamour puts between blocks.
func compact(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(ansi.Strip(l)) != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// termSize is the inner size of the terminal pane.
func (m *model) termSize() (int, int) {
	return max(m.width-4, 10), max(m.termBodyHeight()-m.descHeight()-2, 3)
}

func (m *model) openTerm(ch *challenge.Challenge) tea.Cmd {
	if m.term != nil && m.term.id == ch.ID {
		m.termShown = true
		m.termHelp()
		m.layout()
		return nil
	}
	if m.term != nil {
		m.term.kill()
		m.term = nil
	}
	w, h := m.termSize()
	t, err := startTerm(ch, m.r.Workspace(ch), append(kube.ToolEnv(), m.r.Env(ch)...), w, h)
	if err != nil {
		m.setMsg(2, "terminal: %v", err)
		return nil
	}
	m.term, m.termShown = t, true
	m.termHelp()
	m.layout()
	return t.wait()
}

func (m *model) termHelp() {
	m.setMsg(0, "%s or %s goes back to the list (the shell keeps running) · exit closes it", termKeyHide, termKeyHide2)
}

func (m *model) termKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case termKeyGrow, termKeyShrink:
		d := 2
		if msg.String() == termKeyShrink {
			d = -2
		}
		m.termDescH = m.descHeight() + d
		m.termDescH = m.descHeight() // clamp
		m.layout()
		return m, nil
	case termKeyHide, termKeyHide2:
		m.termShown = false
		m.setMsg(0, "terminal hidden · t brings it back")
		m.layout()
		return m, nil
	case termKeyVerify:
		if ch, ok := m.r.Catalog.Get(m.term.id); ok && m.busy == "" {
			return m, m.verify(ch, false)
		}
		return m, nil
	case termKeyHint:
		return m.handleKey(tea.KeyPressMsg{Code: 'h', Text: "h"})
	case termKeyUp:
		m.detail.HalfPageUp()
		return m, nil
	case termKeyDown:
		m.detail.HalfPageDown()
		return m, nil
	}
	m.term.sendKey(msg)
	return m, nil
}

func (m *model) viewTermBody() string {
	desc := box(m.detail.View(), m.width, m.descHeight(), false)
	w, h := m.termSize()
	pane := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(theme.Violet).
		Padding(0, 1).Render(m.term.view(w, h))
	return lipgloss.JoinVertical(lipgloss.Left, desc, pane)
}

// termCursor places the real cursor where the shell's cursor is.
func (m *model) termCursor() *tea.Cursor {
	if m.term.emu.CursorHidden() {
		return nil
	}
	pos := m.term.emu.CursorPosition()
	// description pane, then border + padding of the terminal pane.
	return tea.NewCursor(pos.X+2, pos.Y+m.descHeight()+1)
}

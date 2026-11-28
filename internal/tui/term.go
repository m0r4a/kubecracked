package tui

// Embedded terminal: t runs a shell in a PTY, feeds its output to a
// virtual terminal emulator and draws that screen below the challenge
// description, so the text stays visible while you type commands.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/charmbracelet/x/xpty"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// Keys handled by kc while the terminal has focus; everything else goes to the shell.
const (
	termKeyHide   = "alt+q"
	termKeyGrow   = "alt+down"
	termKeyShrink = "alt+up"
	termKeyVerify = "alt+v"
	termKeyHint   = "alt+h"
	termKeyClean  = "alt+l" // not alt+c: fzf's zsh widget uses it
	termKeyDocs   = "alt+d" // shadows zsh kill-word inside the embedded shell
	termKeyNodes  = "alt+n" // shadows zsh history-search-forward inside the embedded shell
	termKeyNotes  = "alt+m" // shadows zsh copy-prev-shell-word inside the embedded shell
)

type term struct {
	id        string
	context   string // kube context the shell's kubectl uses ("" = the file's current-context)
	namespace string // its default namespace (the challenge's)
	emu       *vt.SafeEmulator
	pty       xpty.Pty
	cmd       *exec.Cmd
	tmp       string        // rc files and the context kubeconfig, removed on exit
	output    chan struct{} // signals new output (buffered, size 1)
	done      chan error    // the shell exited
	input     chan func()   // keys and mouse events for the shell, sent in order by inputLoop
	exited    chan struct{} // closed when the shell exits
	scroll    int           // lines scrolled back into the scrollback (0 = live screen)
	mouse     atomic.Uint32 // mouse tracking modes the program enabled (bit i = mouseModes[i])
}

// mouseModes are the DEC modes a program sets to receive mouse events.
var mouseModes = []ansi.DECMode{
	ansi.ModeMouseX10, ansi.ModeMouseNormal, ansi.ModeMouseHighlight, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent,
}

// trackMouseMode runs in the emulator's write path (EnableMode/DisableMode
// callbacks); x/vt doesn't expose its mode state otherwise.
func (t *term) trackMouseMode(m ansi.Mode, on bool) {
	for i, mm := range mouseModes {
		if m == mm {
			if on {
				t.mouse.Or(1 << i)
			} else {
				t.mouse.And(^uint32(1 << i))
			}
		}
	}
}

// Shell messages carry their shell: a late message from a shell that was
// replaced, even by one for the same challenge, must not touch the new one.
type (
	termOutputMsg struct{ t *term }
	termExitMsg   struct {
		t   *term
		err error
	}
)

func startTerm(ch *challenge.Challenge, dir string, env []string, sk shellKube, w, h int) (*term, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "bash"
	}
	removeStaleShellDirs()
	tmp, err := os.MkdirTemp("", fmt.Sprintf("kc-shell-%d-", os.Getpid()))
	if err != nil {
		return nil, err
	}
	cmd, shellEnv, kctx, err := shellCommand(shell, tmp, sk)
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	p, err := xpty.NewPty(w, h)
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	cmd.Dir = dir
	cmd.Env = append(append(append(os.Environ(), env...), shellEnv...), "TERM=xterm-256color", "KC_EMBEDDED=1")
	setCtty(cmd)
	if err := p.Start(cmd); err != nil {
		p.Close()
		os.RemoveAll(tmp)
		return nil, err
	}
	t := &term{
		id:        ch.ID,
		context:   kctx,
		namespace: sk.namespace,
		emu:       vt.NewSafeEmulator(w, h),
		pty:       p,
		cmd:       cmd,
		tmp:       tmp,
		output:    make(chan struct{}, 1),
		done:      make(chan error, 1),
		input:     make(chan func(), 256),
		exited:    make(chan struct{}),
	}
	t.emu.SetCallbacks(vt.Callbacks{
		EnableMode:  func(m ansi.Mode) { t.trackMouseMode(m, true) },
		DisableMode: func(m ansi.Mode) { t.trackMouseMode(m, false) },
	})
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
	go t.inputLoop()
	go func() {
		err := xpty.WaitProcess(context.Background(), cmd)
		close(t.exited)
		t.emu.Close()
		p.Close()
		os.RemoveAll(tmp)
		t.done <- err
	}()
	return t, nil
}

// inputLoop hands keys and mouse events to the emulator. Sending them
// blocks while the shell isn't reading its input and the PTY buffer is full
// (a program stopped with ctrl+s, a paste into a busy command): doing it here
// keeps the TUI responsive.
func (t *term) inputLoop() {
	for {
		select {
		case send := <-t.input:
			send()
		case <-t.exited:
			return
		}
	}
}

// send queues an input event for the shell. Events are dropped when 256 are
// already waiting: the shell isn't reading them anyway.
func (t *term) send(f func()) {
	select {
	case t.input <- f:
	default:
	}
}

// removeStaleShellDirs removes the temp dirs of shells whose kc was killed
// (closing the terminal window sends SIGHUP, and kc never gets to clean up).
// Each dir is named after the pid of the kc that created it.
func removeStaleShellDirs() {
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "kc-shell-*-*"))
	for _, d := range dirs {
		pid, err := strconv.Atoi(strings.Split(filepath.Base(d), "-")[2])
		if err == nil && pid != os.Getpid() && !processAlive(pid) {
			os.RemoveAll(d)
		}
	}
}

// wait returns the next output or exit event as a message.
func (t *term) wait() tea.Cmd {
	return func() tea.Msg {
		select {
		case <-t.output:
			return termOutputMsg{t}
		case err := <-t.done:
			return termExitMsg{t, err}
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
	os.RemoveAll(t.tmp) // kc may exit before the wait goroutine gets to it
}

func (t *term) sendKey(msg tea.KeyPressMsg) {
	t.scroll = 0 // typing jumps back to the live screen, like a real terminal
	key := vt.KeyPressEvent(uv.Key(msg))
	t.send(func() { t.emu.SendKey(key) })
}

// wheel scrolls the shell pane. In full-screen programs (alt screen: vim,
// less, man, k9s) it goes to the program: as a mouse report if it asked for
// mouse input, else as arrow keys ("alternate scroll", what real terminals
// do). On the normal screen it moves through the scrollback.
func (t *term) wheel(msg tea.MouseWheelMsg, x, y int) {
	if t.emu.IsAltScreen() {
		if t.mouse.Load() != 0 {
			ev := vt.MouseWheel{X: x, Y: y, Button: uv.MouseButton(msg.Button)}
			t.send(func() { t.emu.SendMouse(ev) })
			return
		}
		key := vt.KeyPressEvent{Code: vt.KeyUp}
		if msg.Button == tea.MouseWheelDown {
			key.Code = vt.KeyDown
		}
		t.send(func() {
			for range 3 {
				t.emu.SendKey(key)
			}
		})
		return
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		t.scroll = min(t.scroll+3, t.emu.ScrollbackLen())
	case tea.MouseWheelDown:
		t.scroll = max(t.scroll-3, 0)
	}
}

// view renders the emulator screen padded to exactly w×h cells. When scrolled
// back, the top rows come from the scrollback.
func (t *term) view(w, h int) string {
	out := make([]string, h)
	if t.scroll == 0 {
		lines := strings.Split(t.emu.Render(), "\n")
		for i := range out {
			if i < len(lines) {
				out[i] = lines[i]
			}
		}
	} else {
		sb := t.emu.ScrollbackLen()
		top := sb - min(t.scroll, sb) // row index across scrollback + screen
		for i := range out {
			row, line := top+i, make(uv.Line, w)
			for x := range line {
				var c *uv.Cell
				if row < sb {
					c = t.emu.ScrollbackCellAt(x, row)
				} else {
					c = t.emu.CellAt(x, row-sb)
				}
				if c != nil {
					line[x] = *c
				} else {
					line[x] = uv.EmptyCell
				}
			}
			out[i] = line.Render()
		}
	}
	for i, l := range out {
		if pad := w - lipgloss.Width(l); pad > 0 {
			out[i] = l + strings.Repeat(" ", pad)
		}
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
// mode. By default it fits the content, up to 2/5 of the screen, so a short
// description leaves more room for the shell; alt+up/down fixes it by hand.
func (m *model) descHeight() int {
	h := m.termDescH
	if h == 0 {
		h = min(m.termBodyHeight()*2/5, m.detail.TotalLineCount()+3) // border and the title line
	}
	return m.clampDescHeight(h)
}

// clampDescHeight keeps the description pane between 4 rows and the screen
// height minus room for the shell.
func (m *model) clampDescHeight(h int) int {
	return min(max(h, 4), m.termBodyHeight()-5)
}

// fitTerm sizes the description pane and the shell after the description
// content changed (opening, a verify report, a revealed hint, a resize).
func (m *model) fitTerm() {
	m.detail.SetHeight(m.descHeight() - 3)
	m.term.resize(m.termSize())
}

// termTitle is the one-line header of the description in terminal mode.
func (m *model) termTitle(ch *challenge.Challenge, p store.Progress) string {
	t := theme.Accent.Bold(true).Render(ch.Title) + theme.Dim.Render(" - "+ch.ID)
	if ch.NS() != "" {
		t += theme.Dim.Render(" - ns ") + theme.Soft.Render(ch.NS())
	}
	return t + "  " + m.metaLine(ch, p)
}

// compact drops the blank lines glamour puts between blocks, except one
// between two paragraphs of text, so they don't read as one.
func compact(s string) string {
	var out []string
	blank := false
	for _, l := range strings.Split(s, "\n") {
		text := strings.TrimSpace(ansi.Strip(l))
		if text == "" {
			blank = true
			continue
		}
		if blank && len(out) > 0 && isProse(text) && isProse(strings.TrimSpace(ansi.Strip(out[len(out)-1]))) {
			out = append(out, "")
		}
		blank = false
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// orderedItem matches the start of a numbered list item ("1. ").
var orderedItem = regexp.MustCompile(`^\d+\. `)

// isProse reports whether a rendered line is paragraph text rather than a
// list item or a heading.
func isProse(text string) bool {
	return !strings.HasPrefix(text, "•") && !strings.HasPrefix(text, "#") && !orderedItem.MatchString(text)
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
	resolved := m.env.Context // what kc is connected to, when no context was configured
	ks := m.r.Kube.Settings
	sk := currentShellKube(ks, resolved, ch.NS())
	t, err := startTerm(ch, m.r.Workspace(ch), append(ks.Env(), m.r.Env(ch)...), sk, w, h)
	if err != nil {
		m.setMsg(msgError, "terminal: %v", err)
		return nil
	}
	m.term, m.termShown = t, true
	m.termHelp()
	m.layout()
	return t.wait()
}

func (m *model) termHelp() {
	ctx := ""
	if m.term.context != "" {
		ctx = "kubectl → " + m.term.context
		if m.term.namespace != "" {
			ctx += " (ns " + m.term.namespace + ")"
		}
		ctx += " - "
	}
	m.setMsg(msgInfo, "%s%s goes back to the list (the shell keeps running) - exit closes it", ctx, termKeyHide)
}

func (m *model) termKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case termKeyGrow, termKeyShrink:
		d := 2
		if msg.String() == termKeyShrink {
			d = -2
		}
		m.termDescH = m.clampDescHeight(m.descHeight() + d)
		m.layout()
		return m, nil
	case termKeyHide:
		m.termShown = false
		m.setMsg(msgInfo, "terminal hidden - t brings it back")
		m.layout()
		return m, nil
	case termKeyVerify:
		if ch, ok := m.r.Catalog.Get(m.term.id); ok && m.busy == "" {
			return m, m.verify(ch)
		}
		return m, nil
	case termKeyHint:
		return m.handleKey(tea.KeyPressMsg{Code: 'h', Text: "h"})
	case termKeyClean:
		return m.handleKey(tea.KeyPressMsg{Code: 'c', Text: "c"})
	case termKeyNodes:
		return m, m.openNodes()
	case termKeyDocs:
		if ch, ok := m.r.Catalog.Get(m.term.id); ok {
			m.openDocs(ch)
		}
		return m, nil
	case termKeyNotes:
		if ch, ok := m.r.Catalog.Get(m.term.id); ok {
			return m, m.openNotes(ch)
		}
		return m, nil
	}
	m.term.sendKey(msg)
	return m, nil
}

func (m *model) viewTermBody() string {
	// The title is drawn now, not in refreshDetail: the time spent in it ticks.
	title := m.detailTitle
	if ch, ok := m.r.Catalog.Get(m.term.id); ok {
		title = truncate(m.titleLine(ch, m.prog[ch.ID]), m.detail.Width())
	}
	desc := box(title+"\n"+m.detail.View(), m.width, m.descHeight(), false)
	w, h := m.termSize()
	pane := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(theme.Violet).
		Padding(0, 1).Render(m.term.view(w, h))
	return lipgloss.JoinVertical(lipgloss.Left, desc, pane)
}

// showReport scrolls the description to the verification/cleanup report that
// was just appended, so it's visible in the small terminal-mode pane.
func (m *model) showReport() {
	if m.termOpen() {
		m.detail.GotoBottom()
	}
}

// termCursor places the real cursor where the shell's cursor is.
func (m *model) termCursor() *tea.Cursor {
	if m.term.emu.CursorHidden() || m.term.scroll > 0 {
		return nil
	}
	pos := m.term.emu.CursorPosition()
	// description pane, then border + padding of the terminal pane.
	return tea.NewCursor(pos.X+2, pos.Y+m.descHeight()+1)
}

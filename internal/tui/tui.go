// Package tui is the interactive kubecracked interface.
package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/verify"
)

type tab int

const (
	tabChallenges tab = iota
	tabProgress
	tabHelp
)

var tabNames = []string{"Challenges", "Progress", "Help"}

type statusFilter int

const (
	showAll statusFilter = iota
	showTodo
	showStarted
	showAttempted
	showDone
)

var statusNames = []string{"all", "todo", "in progress", "attempted", "done"}

type row struct {
	header   string // category title when this is a header row
	done     int
	total    int
	ch       *challenge.Challenge
}

type model struct {
	r   *runner.Runner
	cfg config.Config

	width, height int
	tab           tab

	env       kube.Env
	envLoaded bool

	prog   map[string]store.Progress
	active string // the challenge in progress (store.Active); other started ones were given up
	stats store.Stats

	rows   []row
	cursor int
	offset int

	filter       textinput.Model
	filtering    bool
	status       statusFilter
	ignoreConfig bool

	detail   viewport.Model
	progress viewport.Model
	help     viewport.Model
	spin     spinner.Model

	busy     string
	busyID   string
	watching string
	confirm  string

	reports  map[string]verify.Report
	tips     map[string]string // runner.VerifyResult.Tip of the last verify
	cleanups map[string]verify.Report
	solution map[string]bool
	logs     map[string][]string

	msg     string
	msgKind int // 0 info, 1 ok, 2 error

	mdCache map[string]string

	term      *term // embedded shell (t), kept alive while hidden
	termShown bool
	termDescH int // description pane height in terminal mode, 0 = default
}

// Messages.
type (
	envMsg    kube.Env
	opMsg     struct{ op, id string; err error; logs []string }
	verifyMsg struct {
		id     string
		res    runner.VerifyResult
		err    error
		silent bool
	}
	cleanMsg struct {
		id      string
		rep     verify.Report
		awarded bool
		err     error
	}
	execDoneMsg struct{ err error }
	watchTick   struct{}
)

// Run starts the TUI.
func Run(r *runner.Runner, cfg config.Config) error {
	m := newModel(r, cfg)
	_, err := tea.NewProgram(m).Run()
	if m.term != nil {
		m.term.kill()
	}
	return err
}

func newModel(r *runner.Runner, cfg config.Config) *model {
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "filter by id, title, resource, type…"
	st := textinput.DefaultDarkStyles()
	st.Focused.Prompt = lipgloss.NewStyle().Foreground(theme.Violet).Bold(true)
	st.Focused.Text = lipgloss.NewStyle().Foreground(theme.Lilac)
	st.Blurred.Prompt = lipgloss.NewStyle().Foreground(theme.Muted)
	ti.SetStyles(st)

	m := &model{
		r:        r,
		cfg:      cfg,
		filter:   ti,
		detail:   viewport.New(),
		progress: viewport.New(),
		help:     viewport.New(),
		spin:     spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(lipgloss.NewStyle().Foreground(theme.Violet))),
		reports:  map[string]verify.Report{},
		tips:     map[string]string{},
		cleanups: map[string]verify.Report{},
		solution: map[string]bool{},
		logs:     map[string][]string{},
		mdCache:  map[string]string{},
	}
	m.reload()
	return m
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.probe(), m.spin.Tick)
}

func (m *model) probe() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return envMsg(m.r.Kube.Probe(ctx))
	}
}

// reload refreshes progress from the DB and rebuilds the list.
func (m *model) reload() {
	if p, err := m.r.Store.All(); err == nil {
		m.prog = p
	}
	if s, err := m.r.Store.Stats(); err == nil {
		m.stats = s
	}
	if a, err := m.r.Store.Active(); err == nil {
		m.active = a
	}
	m.rebuild()
}

func (m *model) selected() *challenge.Challenge {
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		return m.rows[m.cursor].ch
	}
	return nil
}

func (m *model) missing(ch *challenge.Challenge) []string {
	if !m.envLoaded {
		return nil
	}
	return m.env.Missing(ch.Requires)
}

func (m *model) locked(ch *challenge.Challenge) []string {
	if !m.cfg.LocksEnabled() {
		return nil
	}
	var out []string
	for _, p := range ch.Prereqs {
		if !m.prog[p].Done() {
			out = append(out, p)
		}
	}
	return out
}

func (m *model) rebuild() {
	var prevID string
	if ch := m.selected(); ch != nil {
		prevID = ch.ID
	}
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	f := m.cfg.Filters
	if m.ignoreConfig {
		f = config.Filters{}
	}
	var rows []row
	headerIdx := -1
	for _, ch := range m.r.Catalog.Challenges {
		p := m.prog[ch.ID]
		if !f.Visible(ch, p.Done(), m.missing(ch)) {
			continue
		}
		switch m.status {
		case showTodo:
			if p.Done() {
				continue
			}
		case showStarted:
			if ch.ID != m.active {
				continue
			}
		case showAttempted:
			if !p.Started() || p.Done() || ch.ID == m.active {
				continue
			}
		case showDone:
			if !p.Done() {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(strings.Join(append([]string{ch.ID, ch.Title, ch.Category, ch.Resource, ch.Type, fmt.Sprintf("lv%d", ch.Difficulty)}, ch.Resources...), " "))
			ok := true
			for _, w := range strings.Fields(q) {
				if !strings.Contains(hay, w) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		title := m.r.Catalog.CategoryTitle(ch.Category)
		if headerIdx < 0 || rows[headerIdx].header != title {
			rows = append(rows, row{header: title})
			headerIdx = len(rows) - 1
		}
		rows[headerIdx].total++
		if p.Done() {
			rows[headerIdx].done++
		}
		rows = append(rows, row{ch: ch})
	}
	m.rows = rows
	m.cursor = -1
	for i, r := range rows {
		if r.ch != nil && (m.cursor < 0 || r.ch.ID == prevID) {
			m.cursor = i
			if r.ch.ID == prevID {
				break
			}
		}
	}
	m.clampScroll()
	m.refreshDetail(true)
}

func (m *model) move(delta int) {
	if len(m.rows) == 0 {
		return
	}
	i := m.cursor
	for {
		i += delta
		if i < 0 || i >= len(m.rows) {
			return
		}
		if m.rows[i].ch != nil {
			break
		}
	}
	m.cursor = i
	m.confirm = ""
	m.clampScroll()
	m.refreshDetail(true)
}

func (m *model) jump(toEnd bool) {
	for i := range m.rows {
		j := i
		if toEnd {
			j = len(m.rows) - 1 - i
		}
		if m.rows[j].ch != nil {
			m.cursor = j
			break
		}
	}
	m.clampScroll()
	m.refreshDetail(true)
}

func (m *model) bodyHeight() int { return max(m.height-5, 5) }

func (m *model) listHeight() int {
	h := m.bodyHeight() - 2 // border
	if m.filtering || m.filter.Value() != "" {
		h--
	}
	return max(h, 1)
}

func (m *model) clampScroll() {
	h := m.listHeight()
	c := m.cursor
	// Keep the category header visible when scrolling up to its first item.
	if c > 0 && m.rows[c-1].header != "" {
		c--
	}
	if c < m.offset {
		m.offset = c
	}
	if m.cursor >= m.offset+h {
		m.offset = m.cursor - h + 1
	}
	m.offset = max(0, min(m.offset, max(0, len(m.rows)-h)))
}

func (m *model) leftWidth() int  { return min(max(m.width*2/5, 40), 64) }
func (m *model) rightWidth() int { return max(m.width-m.leftWidth()-1, 30) }

func (m *model) setMsg(kind int, f string, a ...any) {
	m.msg = fmt.Sprintf(f, a...)
	m.msgKind = kind
}

func (m *model) layout() {
	rw := m.rightWidth() - 4
	m.detail.SetWidth(rw)
	m.detail.SetHeight(m.bodyHeight() - 2)
	if m.termOpen() {
		m.detail.SetWidth(m.width - 4) // heights are set by refreshDetail → fitTerm
	}
	m.progress.SetWidth(m.width - 4)
	m.progress.SetHeight(m.bodyHeight() - 2)
	m.help.SetWidth(m.width - 4)
	m.help.SetHeight(m.bodyHeight() - 2)
	m.filter.SetWidth(m.leftWidth() - 6)
	m.progress.SetContent(RenderStats(m.r.Catalog, m.prog, m.stats, m.width-4))
	m.help.SetContent(theme.Markdown(helpText, m.width-6))
	m.clampScroll()
	m.refreshDetail(false)
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.mdCache = map[string]string{}
		m.layout()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case envMsg:
		m.env = kube.Env(msg)
		m.envLoaded = m.env.Err == nil
		if m.env.Err != nil {
			m.setMsg(2, "cluster unreachable: %v", m.env.Err)
		}
		m.rebuild()
		return m, nil

	case opMsg:
		m.busy, m.busyID = "", ""
		m.logs[msg.id] = msg.logs
		if msg.err != nil {
			m.setMsg(2, "%s failed: %v", msg.op, oneLine(msg.err.Error()))
		} else {
			switch msg.op {
			case "start":
				m.setMsg(1, "ready · follow How to solve (t opens a shell, v verifies)")
			case "reset":
				m.setMsg(1, "reset done · press c to confirm it's clean")
				delete(m.reports, msg.id)
				delete(m.tips, msg.id)
			}
		}
		m.reload()
		m.layout()
		return m, nil

	case verifyMsg:
		if !msg.silent || m.busyID == msg.id {
			m.busy, m.busyID = "", ""
		}
		if msg.err != nil {
			m.setMsg(2, "verify: %v", msg.err)
			return m, nil
		}
		m.reports[msg.id] = msg.res.Report
		m.tips[msg.id] = msg.res.Tip
		rep := msg.res.Report
		switch {
		case msg.res.JustCompleted:
			m.watching = ""
			m.setMsg(1, theme.IconComplete+" %s complete! +%d pts — clean up yourself and press c for a bonus, or r to let kc do it", msg.id, msg.res.Points)
		case rep.Passed():
			m.watching = ""
			m.setMsg(1, theme.IconPass+" all %d checks pass", len(rep.Results))
		case !msg.silent:
			m.setMsg(2, "%d of %d checks failing", rep.Failed(), len(rep.Results))
		}
		m.reload()
		m.layout()
		m.showReport()
		return m, nil

	case cleanMsg:
		m.busy, m.busyID = "", ""
		if msg.err != nil {
			m.setMsg(2, "cleanup check: %v", msg.err)
			return m, nil
		}
		m.cleanups[msg.id] = msg.rep
		switch {
		case msg.awarded:
			ch, _ := m.r.Catalog.Get(msg.id)
			m.setMsg(1, theme.IconCleaned+" spotless! +%d cleanup pts", runner.CleanupBonus(ch))
		case msg.rep.Passed():
			m.setMsg(1, "clean (the bonus counts once, after completing)")
		default:
			m.setMsg(2, "there are leftovers: %d", msg.rep.Failed())
		}
		m.reload()
		m.layout()
		m.showReport()
		return m, nil

	case execDoneMsg:
		if msg.err != nil {
			m.setMsg(2, "%v", msg.err)
		}
		return m, nil

	case watchTick:
		ch := m.selectedWatch()
		if ch == nil {
			return m, nil
		}
		next := tea.Tick(5*time.Second, func(time.Time) tea.Msg { return watchTick{} })
		if m.busy != "" {
			return m, next
		}
		return m, tea.Batch(next, m.verify(ch, true))

	case termOutputMsg:
		if m.term == nil || m.term.id != msg.id {
			return m, nil
		}
		return m, m.term.wait()

	case termExitMsg:
		if m.term != nil && m.term.id == msg.id {
			m.term, m.termShown = nil, false
			m.setMsg(0, "shell exited")
			m.layout()
		}
		return m, nil

	case tea.PasteMsg:
		if m.termOpen() {
			m.term.scroll = 0
			m.term.emu.Paste(msg.Content)
			return m, nil
		}

	case tea.KeyPressMsg:
		if m.termOpen() && !m.filtering {
			return m.termKey(msg)
		}
		if m.filtering {
			return m.updateFilter(msg)
		}
		return m.handleKey(msg)

	case tea.MouseWheelMsg:
		if m.termOpen() {
			// The list isn't on screen: the wheel scrolls the pane under the pointer.
			mouse := msg.Mouse()
			if mouse.Y < m.descHeight() {
				m.detail, _ = m.detail.Update(msg)
			} else {
				// Inside the shell pane: left border + padding, top border.
				m.term.wheel(msg, mouse.X-2, mouse.Y-m.descHeight()-1)
			}
			return m, nil
		}
		if m.tab == tabChallenges {
			if msg.Mouse().X < m.leftWidth() {
				if msg.Button == tea.MouseWheelUp {
					m.move(-1)
				} else if msg.Button == tea.MouseWheelDown {
					m.move(1)
				}
				return m, nil
			}
		}
	}

	switch m.tab {
	case tabChallenges:
		var cmd tea.Cmd
		m.detail, cmd = m.detail.Update(msg)
		cmds = append(cmds, cmd)
	case tabProgress:
		var cmd tea.Cmd
		m.progress, cmd = m.progress.Update(msg)
		cmds = append(cmds, cmd)
	case tabHelp:
		var cmd tea.Cmd
		m.help, cmd = m.help.Update(msg)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m *model) selectedWatch() *challenge.Challenge {
	if m.watching == "" {
		return nil
	}
	ch, ok := m.r.Catalog.Get(m.watching)
	if !ok {
		return nil
	}
	return ch
}

func (m *model) updateFilter(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.filtering = false
		m.filter.Blur()
		m.filter.SetValue("")
		m.rebuild()
		return m, nil
	case "enter", "down", "up":
		m.filtering = false
		m.filter.Blur()
		m.clampScroll()
		return m, nil
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	m.rebuild()
	return m, cmd
}

func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	confirm := m.confirm
	m.confirm = ""

	switch key {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "tab":
		m.tab = (m.tab + 1) % 3
		return m, nil
	case "shift+tab":
		m.tab = (m.tab + 2) % 3
		return m, nil
	case "1", "2", "3":
		m.tab = tab(key[0] - '1')
		return m, nil
	}
	if m.tab != tabChallenges {
		var cmd tea.Cmd
		if m.tab == tabProgress {
			m.progress, cmd = m.progress.Update(msg)
		} else {
			m.help, cmd = m.help.Update(msg)
		}
		return m, cmd
	}

	ch := m.selected()
	switch key {
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "g", "home":
		m.jump(false)
	case "G", "end":
		m.jump(true)
	case "]", "}":
		m.nextCategory(1)
	case "[", "{":
		m.nextCategory(-1)
	case "J", "pgdown", "ctrl+d":
		m.detail.HalfPageDown()
	case "K", "pgup", "ctrl+u":
		m.detail.HalfPageUp()
	case "/":
		m.filtering = true
		return m, m.filter.Focus()
	case "esc":
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.rebuild()
		}
		m.watching = ""
	case "f":
		m.status = (m.status + 1) % 4
		m.rebuild()
		m.setMsg(0, "showing: %s", statusNames[m.status])
	case "F":
		m.ignoreConfig = !m.ignoreConfig
		m.rebuild()
		if m.ignoreConfig {
			m.setMsg(0, "config filters off — showing every challenge")
		} else {
			m.setMsg(0, "config filters on")
		}
	}
	if ch == nil {
		return m, nil
	}

	switch key {
	case "enter", "s":
		if m.busy != "" {
			return m, nil
		}
		if miss := m.missing(ch); len(miss) > 0 {
			m.setMsg(2, "your cluster lacks: %s (kc doctor)", strings.Join(miss, ", "))
			return m, nil
		}
		if lk := m.locked(ch); len(lk) > 0 && confirm != "!"+ch.ID {
			m.setMsg(2, "locked — complete %s first (press ! then s to start anyway)", strings.Join(lk, ", "))
			return m, nil
		}
		// One challenge in progress at a time: starting another means giving up
		// on the active one, which resets it (its attempts stay in the history).
		if active, _ := m.r.Store.Active(); active != "" && active != ch.ID {
			if confirm != "s"+ch.ID {
				m.confirm = "s" + ch.ID
				m.setMsg(2, "%s is in progress — press s again to give up on it (reset) and start %s", active, ch.ID)
				return m, nil
			}
			if prev, ok := m.r.Catalog.Get(active); ok {
				return m, m.giveUpAndStart(prev, ch)
			}
			_ = m.r.Store.ClearActive(active)
		}
		return m, m.start(ch)
	case "!":
		if lk := m.locked(ch); len(lk) > 0 {
			m.confirm = "!" + ch.ID
			m.setMsg(0, "lock bypassed for %s, press s to start", ch.ID)
		}
	case "v":
		if m.busy != "" {
			return m, nil
		}
		return m, m.verify(ch, false)
	case "w":
		if m.watching == ch.ID {
			m.watching = ""
			m.setMsg(0, "watch off")
			return m, nil
		}
		m.watching = ch.ID
		m.setMsg(0, "watching %s — re-verifying every 5s (w or esc to stop)", ch.ID)
		return m, func() tea.Msg { return watchTick{} }
	case "e":
		if !runner.HasMainFile(ch) {
			m.setMsg(0, "no file to edit here: only the cluster is checked, use the shell (t)")
			return m, nil
		}
		if !m.hasWorkspace(ch) {
			m.setMsg(2, "start the challenge first (s)")
			return m, nil
		}
		args := append(m.cfg.EditorCmd(), m.r.MainFile(ch))
		c := exec.Command(args[0], args[1:]...)
		c.Dir = m.r.Workspace(ch)
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return execDoneMsg{err} })
	case "t":
		if !m.hasWorkspace(ch) {
			m.setMsg(2, "start the challenge first (s)")
			return m, nil
		}
		return m, m.openTerm(ch)
	case "h":
		if len(ch.Hints) == 0 {
			m.setMsg(0, "no hints for this one")
			return m, nil
		}
		p := m.prog[ch.ID]
		if p.HintsUsed >= len(ch.Hints) {
			m.setMsg(0, "all hints revealed")
			return m, nil
		}
		if !p.Done() && confirm != "h"+ch.ID {
			m.confirm = "h" + ch.ID
			hk := "h"
			if m.termOpen() {
				hk = termKeyHint
			}
			m.setMsg(0, "a hint costs 15%% of the points — press %s again to reveal", hk)
			return m, nil
		}
		_ = m.r.Store.UseHint(ch.ID, p.HintsUsed+1)
		m.reload()
		m.refreshDetail(false)
		m.detail.GotoBottom()
	case "S":
		if m.solution[ch.ID] {
			m.solution[ch.ID] = false
			m.refreshDetail(false)
			return m, nil
		}
		p := m.prog[ch.ID]
		if !p.Done() && confirm != "S"+ch.ID {
			m.confirm = "S" + ch.ID
			m.setMsg(2, "the solution drops this challenge to 20%% of the points — press S again")
			return m, nil
		}
		if !p.Done() {
			_ = m.r.Store.ViewSolution(ch.ID)
		}
		m.solution[ch.ID] = true
		m.reload()
		m.refreshDetail(false)
		m.detail.GotoBottom()
	case "r":
		if m.busy != "" {
			return m, nil
		}
		if confirm != "r"+ch.ID {
			m.confirm = "r" + ch.ID
			m.setMsg(2, "reset deletes namespace %s and everything the challenge created — press r again", orDash(ch.NS()))
			return m, nil
		}
		return m, m.reset(ch)
	case "c":
		if m.busy != "" {
			return m, nil
		}
		return m, m.cleanCheck(ch)
	case "L":
		m.logs[ch.ID] = nil
		m.refreshDetail(false)
	}
	return m, nil
}

func (m *model) nextCategory(dir int) {
	i := m.cursor
	for {
		i += dir
		if i < 0 || i >= len(m.rows) {
			return
		}
		if m.rows[i].header != "" {
			if dir < 0 {
				// Go to the previous category's first item.
				for j := i - 1; j >= 0; j-- {
					if m.rows[j].header != "" {
						i = j
						break
					}
					if j == 0 {
						i = -1
					}
				}
				if i < 0 {
					m.jump(false)
					return
				}
			}
			if i+1 < len(m.rows) {
				m.cursor = i + 1
				m.clampScroll()
				m.refreshDetail(true)
			}
			return
		}
	}
}

func (m *model) hasWorkspace(ch *challenge.Challenge) bool {
	_, err := os.Stat(m.r.Workspace(ch))
	return err == nil
}

// giveUpAndStart resets prev (the active challenge) and starts ch.
func (m *model) giveUpAndStart(prev, ch *challenge.Challenge) tea.Cmd {
	m.busy, m.busyID = "giving up on "+prev.ID+", setting up "+ch.ID, ch.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		logs := []string{"giving up on " + prev.ID + ": resetting it"}
		log := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		if err := m.r.Reset(ctx, prev, false, log); err != nil {
			return opMsg{op: "start", id: ch.ID, err: fmt.Errorf("giving up on %s: %w", prev.ID, err), logs: logs}
		}
		err := m.r.Start(ctx, ch, log)
		return opMsg{op: "start", id: ch.ID, err: err, logs: logs}
	}
}

func (m *model) start(ch *challenge.Challenge) tea.Cmd {
	m.busy, m.busyID = "setting up "+ch.ID, ch.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var logs []string
		err := m.r.Start(ctx, ch, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
		return opMsg{op: "start", id: ch.ID, err: err, logs: logs}
	}
}

func (m *model) reset(ch *challenge.Challenge) tea.Cmd {
	m.busy, m.busyID = "resetting "+ch.ID, ch.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var logs []string
		err := m.r.Reset(ctx, ch, false, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
		return opMsg{op: "reset", id: ch.ID, err: err, logs: logs}
	}
}

func (m *model) verify(ch *challenge.Challenge, silent bool) tea.Cmd {
	if !silent {
		m.busy, m.busyID = "verifying "+ch.ID, ch.ID
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		res, err := m.r.Verify(ctx, ch, verify.Options{NoWait: true})
		return verifyMsg{id: ch.ID, res: res, err: err, silent: silent}
	}
}

func (m *model) cleanCheck(ch *challenge.Challenge) tea.Cmd {
	m.busy, m.busyID = "checking cleanup of "+ch.ID, ch.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		rep, awarded, err := m.r.VerifyCleanup(ctx, ch)
		return cleanMsg{id: ch.ID, rep: rep, awarded: awarded, err: err}
	}
}

// refreshDetail re-renders the detail pane; top scrolls back to the start.
func (m *model) refreshDetail(top bool) {
	ch := m.selected()
	if m.termOpen() {
		ch, _ = m.r.Catalog.Get(m.term.id)
	}
	if ch == nil {
		m.detail.SetContent(theme.Dim.Render("\n  no challenges match the current filters\n  (F toggles config filters, f cycles status, esc clears search)"))
		return
	}
	w := m.detail.Width()
	if w <= 0 {
		return
	}
	p := m.prog[ch.ID]
	key := fmt.Sprintf("%s/%d/%v/%d/%v", ch.ID, p.HintsUsed, m.solution[ch.ID], w, m.termOpen())
	md, ok := m.mdCache[key]
	if !ok {
		if m.termOpen() {
			body := strings.Replace(ch.BodyMarkdown(p.HintsUsed, m.solution[ch.ID]), "Press `h`", "Press `"+termKeyHint+"`", 1)
			md = compact(theme.Markdown(body, w))
		} else {
			md = theme.Markdown(ch.Markdown(p.HintsUsed, m.solution[ch.ID]), w)
		}
		m.mdCache[key] = md
	}

	var b strings.Builder
	if m.termOpen() {
		b.WriteString(m.termTitle(ch, p) + "\n")
	} else {
		b.WriteString(m.metaLine(ch, p) + "\n")
	}
	if miss := m.missing(ch); len(miss) > 0 {
		b.WriteString(theme.Warning.Render(theme.IconMissing+" needs "+strings.Join(miss, ", ")+" — not available on this cluster") + "\n")
	}
	if lk := m.locked(ch); len(lk) > 0 {
		b.WriteString(theme.Warning.Render(theme.IconLocked+" complete first: "+strings.Join(lk, ", ")) + "\n")
	}
	if m.termOpen() { // the shell is already open: the key bar is enough
		b.WriteString(md + "\n")
	} else {
		b.WriteString("\n" + m.guide(ch, p, w))
		b.WriteString("\n" + md + "\n")
	}

	if rep, ok := m.reports[ch.ID]; ok {
		b.WriteString("\n" + sectionTitle("Verification", w) + "\n")
		b.WriteString(renderReport(rep, w))
		if tip := m.tips[ch.ID]; tip != "" {
			b.WriteString(theme.Warning.Render(lipgloss.NewStyle().Width(w).Render(theme.IconTip+" "+tip)) + "\n")
		}
	}
	if rep, ok := m.cleanups[ch.ID]; ok {
		b.WriteString("\n" + sectionTitle("Cleanup", w) + "\n")
		b.WriteString(renderReport(rep, w))
	}
	if logs := m.logs[ch.ID]; len(logs) > 0 {
		b.WriteString("\n" + sectionTitle("Log", w) + "\n")
		for _, l := range logs {
			b.WriteString(theme.Dim.Render("  "+theme.IconItem+" "+truncate(l, w-4)) + "\n")
		}
	}
	if m.termOpen() {
		// No trailing blank lines: the pane height follows the content.
		m.detail.SetContent(strings.TrimRight(b.String(), "\n"))
		m.fitTerm()
	} else {
		m.detail.SetContent(b.String())
	}
	if top {
		m.detail.GotoTop()
	}
}

// guide tells the user what to do next: start the challenge, or the
// edit/apply/verify steps once it's started.
func (m *model) guide(ch *challenge.Challenge, p store.Progress, w int) string {
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(theme.Indigo).
		Padding(0, 1).Width(max(w-2, 20))
	key := func(k string) string { return theme.Badge.Render(k) }
	// A given-up challenge keeps its workspace but its namespace is gone: offer to start it again.
	if (ch.ID != m.active && !p.Done()) || !m.hasWorkspace(ch) {
		where := "your workspace"
		if ch.NS() != "" {
			where = "namespace " + ch.NS() + " and your workspace"
		}
		return box.Render(key("s") + " " + theme.Soft.Render("start: sets up "+where)) + "\n"
	}
	var lines []string
	lines = append(lines, theme.Accent.Render("How to solve"))
	for _, st := range m.r.Steps(ch) {
		lines = append(lines, key(st.Key)+" "+theme.Soft.Render(st.Text))
	}
	lines = append(lines, theme.Dim.Render("workspace: "+m.r.Workspace(ch)))
	return box.Render(strings.Join(lines, "\n")) + "\n"
}

func (m *model) metaLine(ch *challenge.Challenge, p store.Progress) string {
	parts := []string{theme.Difficulty(ch.Difficulty), theme.Dim.Render(fmt.Sprintf("lv%d", ch.Difficulty))}
	switch {
	case p.Done():
		pts := p.Points + p.CleanupPoints
		parts = append(parts, theme.Ok.Render(fmt.Sprintf(theme.IconPass+" %d pts", pts)), theme.Dim.Render("done "+p.CompletedAt.Format("2006-01-02")))
		if p.CleanedAt != nil {
			parts = append(parts, theme.Soft.Render(theme.IconCleaned+" cleaned"))
		}
	default:
		parts = append(parts, theme.Soft.Render(fmt.Sprintf("%d pts", runner.Points(ch, p))))
		if ch.ID == m.active {
			parts = append(parts, theme.Accent.Render(theme.IconStarted+" in progress"))
		} else if p.Started() {
			parts = append(parts, theme.Dim.Render(theme.IconAttempted+" attempted"))
		}
	}
	if p.Attempts > 0 {
		parts = append(parts, theme.Dim.Render(fmt.Sprintf("%d attempts", p.Attempts)))
	}
	if m.watching == ch.ID {
		parts = append(parts, theme.Badge.Render("watching"))
	}
	return strings.Join(parts, "  ")
}

func sectionTitle(s string, w int) string {
	line := strings.Repeat("─", max(0, w-lipgloss.Width(s)-3))
	return theme.Accent.Render(s+" ") + lipgloss.NewStyle().Foreground(theme.Faint).Render(line)
}

func renderReport(rep verify.Report, w int) string {
	var b strings.Builder
	for _, r := range rep.Results {
		if r.Passed {
			b.WriteString(theme.Ok.Render("  "+theme.IconPass+" ") + theme.Soft.Render(truncate(r.Name, w-4)) + "\n")
			continue
		}
		b.WriteString(theme.Bad.Render("  "+theme.IconFail+" ") + truncate(r.Name, w-4) + "\n")
		for _, l := range wrap(r.Message, w-6) {
			b.WriteString(theme.Dim.Render("    "+l) + "\n")
		}
	}
	b.WriteString(theme.Dim.Render(fmt.Sprintf("  %d/%d passed in %s", len(rep.Results)-rep.Failed(), len(rep.Results), rep.Duration.Round(10*time.Millisecond))) + "\n")
	return b.String()
}

func wrap(s string, w int) []string {
	return strings.Split(lipgloss.NewStyle().Width(max(w, 10)).Render(s), "\n")
}

func oneLine(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	return truncate(s, 140)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// ---------------------------------------------------------------- view

func (m *model) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "kubecracked"
	if m.width == 0 {
		v.SetContent("loading…")
		return v
	}
	var body string
	switch m.tab {
	case tabChallenges:
		if m.termOpen() {
			v.SetContent(lipgloss.JoinVertical(lipgloss.Left, m.viewTermBody(), m.viewStatus(), m.viewKeys()))
			v.Cursor = m.termCursor()
			return v
		}
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.viewList(), " ", m.viewDetail())
	case tabProgress:
		body = box(m.progress.View(), m.width, m.bodyHeight(), true)
	case tabHelp:
		body = box(m.help.View(), m.width, m.bodyHeight(), true)
	}
	v.SetContent(lipgloss.JoinVertical(lipgloss.Left, m.viewHeader(), m.viewTabs(), body, m.viewStatus(), m.viewKeys()))
	return v
}

func box(content string, w, h int, focused bool) string {
	c := theme.Faint
	if focused {
		c = theme.Violet
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c).
		Width(w).Height(h).Padding(0, 1).Render(content)
}

func (m *model) viewHeader() string {
	logo := theme.Logo.Render(theme.IconLogo + " kubecracked")
	cluster := theme.Dim.Render(" connecting…")
	if m.envLoaded {
		var feats []string
		for _, r := range challenge.KnownRequirements {
			if m.env.Has[r] {
				feats = append(feats, theme.Ok.Render(theme.IconPass+" ")+theme.Dim.Render(r))
			} else {
				feats = append(feats, theme.Dim.Render(theme.IconFail+" "+r))
			}
		}
		cluster = " " + theme.Soft.Render(m.env.Context) + theme.Dim.Render(" "+m.env.ServerVersion+fmt.Sprintf(" · %d nodes  ", m.env.Nodes)) + strings.Join(feats, " ")
	} else if m.env.Err != nil {
		cluster = " " + theme.Bad.Render("cluster unreachable")
	}
	total := len(m.r.Catalog.Challenges)
	right := theme.Accent.Render(fmt.Sprintf("%d pts", m.stats.Points)) + theme.Dim.Render(" · ") +
		theme.Soft.Render(fmt.Sprintf(theme.IconStreak+" %d", m.stats.Streak)) + theme.Dim.Render(" · ") +
		theme.Soft.Render(fmt.Sprintf("%d/%d", m.stats.Completed, total))
	gap := m.width - lipgloss.Width(logo) - lipgloss.Width(cluster) - lipgloss.Width(right)
	if gap < 1 {
		cluster = truncate(cluster, max(0, lipgloss.Width(cluster)+gap-1))
		gap = 1
	}
	return logo + cluster + strings.Repeat(" ", gap) + right
}

func (m *model) viewTabs() string {
	var parts []string
	for i, name := range tabNames {
		label := fmt.Sprintf("%d %s", i+1, name)
		if tab(i) == m.tab {
			parts = append(parts, theme.Badge.Render(label))
		} else {
			parts = append(parts, lipgloss.NewStyle().Foreground(theme.Muted).Padding(0, 1).Render(label))
		}
	}
	extra := ""
	if m.tab == tabChallenges {
		var tags []string
		if m.status != showAll {
			tags = append(tags, "status: "+statusNames[m.status])
		}
		f := m.cfg.Filters
		if f.Active() && !m.ignoreConfig {
			tags = append(tags, describeFilters(f))
		}
		if m.ignoreConfig && f.Active() {
			tags = append(tags, "config filters off")
		}
		if len(tags) > 0 {
			extra = "  " + theme.Dim.Render(strings.Join(tags, " · "))
		}
	}
	return strings.Join(parts, " ") + extra
}

func describeFilters(f config.Filters) string {
	var s []string
	if f.MinDifficulty > 0 || f.MaxDifficulty > 0 {
		lo, hi := max(f.MinDifficulty, 1), f.MaxDifficulty
		if hi == 0 {
			hi = 10
		}
		s = append(s, fmt.Sprintf("lv%d-%d", lo, hi))
	}
	if len(f.Types) > 0 {
		s = append(s, strings.Join(f.Types, ","))
	}
	if len(f.ExcludeTypes) > 0 {
		s = append(s, "-"+strings.Join(f.ExcludeTypes, ",-"))
	}
	if len(f.Categories) > 0 {
		s = append(s, strings.Join(f.Categories, ","))
	}
	if len(f.ExcludeCategories) > 0 {
		s = append(s, "-"+strings.Join(f.ExcludeCategories, ",-"))
	}
	if f.HideCompleted {
		s = append(s, "hide done")
	}
	if f.HideUnavailable {
		s = append(s, "hide unavailable")
	}
	return "filters: " + strings.Join(s, " ")
}

var typeIcons = map[string]string{
	challenge.TypeBuild:        "build",
	challenge.TypeFix:          "fix",
	challenge.TypeTroubleshoot: "debug",
	challenge.TypeImperative:   "cli",
	challenge.TypeRBAC:         "rbac",
	challenge.TypeNetwork:      "net",
	challenge.TypeRollback:     "undo",
	challenge.TypeHelm:         "helm",
	challenge.TypeCleanup:      "clean",
}

func diffColor(d int) lipgloss.Style {
	switch {
	case d <= 3:
		return lipgloss.NewStyle().Foreground(theme.Indigo)
	case d <= 6:
		return lipgloss.NewStyle().Foreground(theme.Violet)
	case d <= 8:
		return lipgloss.NewStyle().Foreground(theme.Purple)
	}
	return lipgloss.NewStyle().Foreground(theme.Fail)
}

func (m *model) viewList() string {
	w := m.leftWidth() - 4
	h := m.listHeight()
	var lines []string
	if m.filtering || m.filter.Value() != "" {
		lines = append(lines, m.filter.View())
	}
	end := min(len(m.rows), m.offset+h)
	for i := m.offset; i < end; i++ {
		r := m.rows[i]
		if r.header != "" {
			count := theme.Dim.Render(fmt.Sprintf("%d/%d", r.done, r.total))
			title := theme.Accent.Render(strings.ToUpper(r.header))
			pad := max(1, w-lipgloss.Width(title)-lipgloss.Width(count))
			lines = append(lines, title+strings.Repeat(" ", pad)+count)
			continue
		}
		lines = append(lines, m.listRow(r.ch, i == m.cursor, w))
	}
	if len(m.rows) == 0 {
		lines = append(lines, theme.Dim.Render("nothing here"))
	}
	for len(lines) < h+boolInt(m.filtering || m.filter.Value() != "") {
		lines = append(lines, "")
	}
	return box(strings.Join(lines, "\n"), m.leftWidth(), m.bodyHeight(), true)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (m *model) listRow(ch *challenge.Challenge, sel bool, w int) string {
	p := m.prog[ch.ID]
	icon := theme.Dim.Render(theme.IconNew)
	switch {
	case p.Done():
		icon = theme.Ok.Render(theme.IconPass)
	case len(m.missing(ch)) > 0:
		icon = theme.Dim.Render(theme.IconMissing)
	case len(m.locked(ch)) > 0:
		icon = theme.Dim.Render(theme.IconLocked)
	case ch.ID == m.active:
		icon = theme.Accent.Render(theme.IconStarted)
	case p.Started():
		icon = theme.Dim.Render(theme.IconAttempted)
	}
	if m.busyID == ch.ID {
		icon = m.spin.View()
	} else if m.watching == ch.ID {
		icon = theme.Accent.Render(theme.IconWatching)
	}
	diff := diffColor(ch.Difficulty).Render(fmt.Sprintf("%2d", ch.Difficulty))
	typ := theme.Dim.Render(fmt.Sprintf("%-5s", typeIcons[ch.Type]))
	fixed := 2 + 1 + 6 + 3
	title := truncate(ch.Title, max(5, w-fixed-1))
	titleStyle := lipgloss.NewStyle().Foreground(theme.Lilac)
	if p.Done() {
		titleStyle = lipgloss.NewStyle().Foreground(theme.Muted)
	}
	if sel {
		titleStyle = titleStyle.Foreground(theme.White).Bold(true)
	}
	left := icon + " " + typ + " " + titleStyle.Render(title)
	pad := max(1, w-lipgloss.Width(left)-lipgloss.Width(diff))
	line := left + strings.Repeat(" ", pad) + diff
	if sel {
		return lipgloss.NewStyle().Background(theme.Deep).Render(line)
	}
	return line
}

func (m *model) viewDetail() string {
	return box(m.detail.View(), m.rightWidth(), m.bodyHeight(), false)
}

func (m *model) viewStatus() string {
	if m.busy != "" {
		return " " + m.spin.View() + " " + theme.Soft.Render(m.busy+"…")
	}
	if m.msg == "" {
		return ""
	}
	style := theme.Soft
	switch m.msgKind {
	case 1:
		style = theme.Ok
	case 2:
		style = theme.Bad
	}
	return " " + style.Render(truncate(m.msg, m.width-2))
}

func (m *model) viewKeys() string {
	type kb struct{ k, d string }
	var keys []kb
	switch {
	case m.filtering:
		keys = []kb{{"enter", "apply"}, {"esc", "clear"}}
	case m.termOpen():
		keys = []kb{{termKeyHide + "/" + termKeyHide2, "back to list"}, {termKeyVerify, "verify"}, {termKeyHint, "hint"}, {termKeyClean, "cleaned?"}, {"alt+↑↓", "resize"}, {"shift+pgup/pgdn", "scroll"}}
	case m.tab == tabChallenges:
		keys = []kb{{"s", "start"}}
		if ch := m.selected(); ch != nil && runner.HasMainFile(ch) {
			keys = append(keys, kb{"e", filepath.Base(m.r.MainFile(ch))})
		}
		keys = append(keys, []kb{{"t", "shell"}, {"v", "verify"}, {"w", "watch"}, {"h", "hint"}, {"r", "reset"}, {"c", "cleaned?"}, {"S", "solution"}, {"/", "search"}, {"f/F", "filter"}, {"tab", "view"}, {"q", "quit"}}...)
	default:
		keys = []kb{{"↑↓", "scroll"}, {"tab", "view"}, {"q", "quit"}}
	}
	var parts []string
	for _, k := range keys {
		parts = append(parts, theme.Accent.Render(k.k)+" "+theme.Dim.Render(k.d))
	}
	out := " "
	for _, p := range parts {
		if lipgloss.Width(out)+lipgloss.Width(p)+2 > m.width {
			break
		}
		out += p + "  "
	}
	return out
}

const helpText = `# How it works

Every challenge lives in its own **namespace** (` + "`kc-<id>`" + `) on the cluster your kubeconfig points to.
You solve it with the tools you'd use for real (kubectl, helm, YAML) and kubecracked checks the **live state** of the cluster.

1. Pick a challenge and press **s**: kubecracked creates the namespace, applies any broken/starting resources and writes a workspace under ` + "`~/kubecracked/workspace/<id>`" + `.
2. Follow the **How to solve** box in the detail pane. Usually **t** opens a shell in the workspace below the description (` + "`$KC_NS`" + ` holds the namespace) where you create what the challenge asks with kubectl/helm: only the live cluster is checked, so whether you write manifests (and how you name them) is up to you. When the challenge gives you a file to fill in (` + "`answer.txt`" + ` or a starter file), **e** opens it. Inside the shell: **alt+v** verifies, **alt+h** reveals a hint, **alt+l** checks your cleanup, **alt+↑/↓** resize the description, **ctrl+.** or **alt+q** go back to the list (the shell keeps running), ` + "`exit`" + ` closes it.
3. Apply your work with kubectl/helm, then press **v** to verify — or **w** to keep verifying every 5 seconds while you work.
4. When it passes, clean up after yourself (delete what you created) and press **c**: a verified cleanup earns bonus points. **r** resets everything for you (no bonus).

## Keys

| key | action |
|---|---|
| j/k, ↑/↓ | move · **[ ]** jump category · **g/G** top/bottom |
| J/K, pgup/pgdn | scroll the description |
| s / enter | start (set up) the challenge · **!** then **s** bypasses a lock |
| e | open the challenge's file in $EDITOR (only when it has one: answer.txt or a starter file) |
| t | shell in the workspace, under the description (see above for its keys) |
| v | verify now · **w** toggle watch mode |
| h | reveal the next hint (−15% points each) |
| S | show the reference solution (points drop to 20%) |
| r | reset: delete namespace + everything the challenge created |
| c | check that you cleaned up (bonus once completed) |
| / | search · **f** cycle status (all, todo, in progress, attempted, done) · **F** toggle config filters |
| tab, 1-3 | switch views · **q** quit |

## Scoring

Points = difficulty × 10, minus 15% per hint (min 40%), or 20% if you looked at the solution. A verified cleanup adds difficulty × 2.

## Configuration

` + "`kc config init`" + ` writes ` + "`~/.config/kubecracked/config.yaml`" + ` where you can set the kubeconfig/context, workspace, editor and **filters**: difficulty range, challenge types, categories, hide completed or hide challenges your cluster can't run.

## CLI

` + "`kc list`, `kc start <id>`, `kc verify <id> --watch`, `kc hint <id>`, `kc reset <id>`, `kc cleaned <id>`, `kc stats`, `kc doctor`" + `
`

// Package tui is the interactive kubecracked interface.
package tui

import (
	"context"
	"fmt"
	"slices"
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
	header string // category title when this is a header row
	done   int
	total  int
	ch     *challenge.Challenge
}

// msgKind is the style of the status line message.
type msgKind int

const (
	msgInfo msgKind = iota
	msgOK
	msgError
)

type model struct {
	r   *runner.Runner
	cfg config.Config

	width, height int
	tab           tab

	env       kube.Env
	envLoaded bool

	prog   map[string]store.Progress
	active string // the challenge in progress (store.Active); other started ones were given up
	stats  store.Stats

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

	busy    string // label of the running operation, "" when idle
	busyID  string // challenge the running operation is about
	confirm string // key and id waiting for a second press, e.g. "rpods-001"

	// Watch mode verifies the watched challenge every 5s. Each start or stop
	// bumps watchGen, and ticks from an older chain are dropped.
	watching     string
	watchGen     int
	watchRunning bool // a watch verification is in flight

	reports  map[string]verify.Report
	tips     map[string]string // runner.VerifyResult.Tip of the last verify
	cleanups map[string]verify.Report
	solution map[string]bool
	logs     map[string][]string

	msg     string
	msgKind msgKind

	mdCache map[string]string

	docs  *docsPanel  // docs window (d), nil when closed
	nodes *nodesPanel // nodes window (n), nil when closed

	term      *term // embedded shell (t), kept alive while hidden
	termShown bool
	termDescH int // description pane height in terminal mode, 0 = default
}

// Messages.
type (
	envMsg kube.Env
	opMsg  struct {
		op, id string
		err    error
		logs   []string
	}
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
	watchTick   struct{ gen int }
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
	return m.probe()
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
		if !f.Visible(ch, p.Done(), m.missing(ch)) || !m.matchesStatus(ch, p) || !matchesQuery(ch, q) {
			continue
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
	// Keep the selected challenge if it's still listed, else select the first one.
	m.cursor = slices.IndexFunc(rows, func(r row) bool { return r.ch != nil && r.ch.ID == prevID })
	if m.cursor < 0 {
		m.cursor = slices.IndexFunc(rows, func(r row) bool { return r.ch != nil })
	}
	m.clampScroll()
	newID := ""
	if ch := m.selected(); ch != nil {
		newID = ch.ID
	}
	// Keep the scroll position unless the selection changed, so a verify
	// report stays in view.
	m.refreshDetail(newID != prevID)
}

// matchesStatus applies the status filter (f).
func (m *model) matchesStatus(ch *challenge.Challenge, p store.Progress) bool {
	switch m.status {
	case showTodo:
		return !p.Done()
	case showStarted:
		return ch.ID == m.active
	case showAttempted:
		return p.Started() && !p.Done() && ch.ID != m.active
	case showDone:
		return p.Done()
	}
	return true
}

// matchesQuery reports whether every word of the search query q appears in
// the challenge's id, title, category, resources, type or level.
func matchesQuery(ch *challenge.Challenge, q string) bool {
	fields := append([]string{ch.ID, ch.Title, ch.Category, ch.Resource, ch.Type, fmt.Sprintf("lv%d", ch.Difficulty)}, ch.Resources...)
	fields = append(fields, ch.Tags...)
	hay := strings.ToLower(strings.Join(fields, " "))
	for _, w := range strings.Fields(q) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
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

// clampScroll moves the list's offset so the cursor is visible.
func (m *model) clampScroll() {
	if len(m.rows) == 0 {
		m.offset = 0
		return
	}
	// Don't leave empty space at the bottom when the list got shorter.
	m.offset = max(0, min(m.offset, len(m.rows)-m.listHeight()))
	// Scrolling up: show the cursor, and its category header when it's the
	// first item of the category.
	top := m.cursor
	if top > 0 && m.rows[top-1].header != "" {
		top--
	}
	if top < m.offset {
		m.offset = top
	}
	// Scrolling down: move until the cursor fits under the sticky header.
	for m.cursor >= m.offset+m.visibleRows() {
		m.offset++
	}
}

// visibleRows is how many rows fit in the list from the current offset. When
// the first one is a challenge, its category header is pinned on top
// (viewList) and takes one line.
func (m *model) visibleRows() int {
	if m.offset < len(m.rows) && m.rows[m.offset].header == "" {
		return m.listHeight() - 1
	}
	return m.listHeight()
}

// headerOf returns the index of the category header above row i.
func (m *model) headerOf(i int) int {
	for i > 0 && m.rows[i].header == "" {
		i--
	}
	return i
}

func (m *model) leftWidth() int  { return min(max(m.width*2/5, 40), 64) }
func (m *model) rightWidth() int { return max(m.width-m.leftWidth()-1, 30) }

func (m *model) setMsg(kind msgKind, f string, a ...any) {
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
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.mdCache = map[string]string{}
		m.layout()
		m.layoutDocs()
		return m, nil

	case spinner.TickMsg:
		if m.busy == "" {
			return m, nil // idle: stop ticking until runOp starts it again
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case envMsg:
		m.env = kube.Env(msg)
		m.envLoaded = m.env.Err == nil
		if m.env.Err != nil {
			m.setMsg(msgError, "cluster unreachable: %v", m.env.Err)
		}
		m.rebuild()
		return m, nil

	case opMsg:
		m.busy, m.busyID = "", ""
		m.logs[msg.id] = msg.logs
		if msg.err != nil {
			m.setMsg(msgError, "%s failed: %v", msg.op, oneLine(msg.err.Error()))
		} else {
			switch msg.op {
			case "start":
				m.setMsg(msgOK, "ready - follow How to solve (t opens a shell, v verifies)")
			case "reset":
				m.setMsg(msgOK, "reset done - press c to confirm it's clean")
				delete(m.reports, msg.id)
				delete(m.tips, msg.id)
				delete(m.cleanups, msg.id)
			}
		}
		m.reload()
		m.layout()
		return m, nil

	case verifyMsg:
		if msg.silent {
			m.watchRunning = false
		} else {
			m.busy, m.busyID = "", ""
		}
		if msg.err != nil {
			m.setMsg(msgError, "verify: %v", msg.err)
			return m, nil
		}
		m.reports[msg.id] = msg.res.Report
		m.tips[msg.id] = msg.res.Tip
		rep := msg.res.Report
		switch {
		case msg.res.JustCompleted:
			m.setWatching("")
			m.setMsg(msgOK, theme.IconComplete+" %s complete! +%d pts. Clean up and press c for a bonus, or r to let kc do it", msg.id, msg.res.Points)
		case rep.Passed():
			m.setWatching("")
			m.setMsg(msgOK, theme.IconPass+" all %d checks pass", len(rep.Results))
		case !msg.silent:
			m.setMsg(msgError, "%d of %d checks failing", rep.Failed(), len(rep.Results))
		}
		m.reload()
		m.layout()
		m.showReport()
		return m, nil

	case cleanMsg:
		m.busy, m.busyID = "", ""
		if msg.err != nil {
			m.setMsg(msgError, "cleanup check: %v", msg.err)
			return m, nil
		}
		m.cleanups[msg.id] = msg.rep
		switch {
		case msg.awarded:
			ch, _ := m.r.Catalog.Get(msg.id)
			m.setMsg(msgOK, theme.IconCleaned+" spotless! +%d cleanup pts", runner.CleanupBonus(ch))
		case msg.rep.Passed():
			m.setMsg(msgOK, "clean (the bonus counts once, after completing)")
		default:
			m.setMsg(msgError, "%s found, see the Cleanup report", plural(msg.rep.Failed(), "leftover"))
		}
		m.reload()
		m.layout()
		m.showReport()
		return m, nil

	case nodesMsg:
		if m.nodes != nil {
			m.nodes.nodes, m.nodes.note, m.nodes.loading = msg.nodes, msg.note, false
			m.nodes.cursor = min(m.nodes.cursor, max(len(msg.nodes)-1, 0))
		}
		return m, nil

	case explainMsg:
		if m.docs != nil {
			m.docs.ran = msg.path
			m.docs.explain.SetContent(msg.out)
			m.docs.explain.GotoTop()
			m.setMsg(msgInfo, "kubectl explain %s, J/K scroll it", msg.path)
		}
		return m, nil

	case execDoneMsg:
		if msg.err != nil {
			m.setMsg(msgError, "%v", msg.err)
		}
		return m, nil

	case watchTick:
		if msg.gen != m.watchGen {
			return m, nil // from a watch that was stopped or restarted
		}
		ch, ok := m.r.Catalog.Get(m.watching)
		if !ok {
			return m, nil
		}
		next := m.watchTick(5 * time.Second)
		if m.busy != "" || m.watchRunning {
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
			m.setMsg(msgInfo, "shell exited")
			m.layout()
		}
		return m, nil

	case tea.PasteMsg:
		if m.termOpen() {
			m.term.scroll = 0
			t, text := m.term, msg.Content
			t.send(func() { t.emu.Paste(text) })
			return m, nil
		}

	case tea.KeyPressMsg:
		if m.docs != nil {
			return m.docsKey(msg)
		}
		if m.nodes != nil {
			return m.nodesKey(msg)
		}
		if m.termOpen() && !m.filtering {
			return m.termKey(msg)
		}
		if m.filtering {
			return m.updateFilter(msg)
		}
		return m.handleKey(msg)

	case tea.MouseWheelMsg:
		if m.docs != nil {
			m.docs.explain, _ = m.docs.explain.Update(msg)
			return m, nil
		}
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
				switch msg.Button {
				case tea.MouseWheelUp:
					m.move(-1)
				case tea.MouseWheelDown:
					m.move(1)
				}
				return m, nil
			}
		}
	}

	var cmd tea.Cmd
	switch m.tab {
	case tabChallenges:
		m.detail, cmd = m.detail.Update(msg)
	case tabProgress:
		m.progress, cmd = m.progress.Update(msg)
	case tabHelp:
		m.help, cmd = m.help.Update(msg)
	}
	return m, cmd
}

// watchTick schedules the next tick of the current watch chain.
func (m *model) watchTick(after time.Duration) tea.Cmd {
	gen := m.watchGen
	return tea.Tick(after, func(time.Time) tea.Msg { return watchTick{gen} })
}

// setWatching starts watch mode on id, or stops it when id is "".
func (m *model) setWatching(id string) tea.Cmd {
	m.watching = id
	m.watchGen++
	m.refreshDetail(false)
	if id == "" {
		return nil
	}
	return m.watchTick(0)
}

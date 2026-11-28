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

type row struct {
	header string // category title when this is a header row
	done   int
	total  int
	ch     *challenge.Challenge
	// task is the task number (1-based) of a task row, shown under the
	// selected challenge (ch). 0 for a challenge row.
	task int
	// daily marks the rows of the Daily category on top: today's challenge,
	// which is also listed in its own category.
	daily bool
}

// dailyTitle is the title of the category that lists today's challenge.
const dailyTitle = "Daily"

// selectable reports whether the cursor can stop on the row: a challenge,
// or a task of the challenge in progress that isn't done yet (the current
// one or a locked one). Category headers and the tasks of a challenge not
// started or completed are skipped.
func (m *model) selectable(r row) bool {
	if r.ch == nil {
		return false
	}
	if r.task == 0 {
		return true
	}
	return r.ch.ID == m.active && r.task > tasksDone(r.ch, m.prog[r.ch.ID])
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
	// hideBlocked hides challenges locked by their prereqs (filters window).
	hideBlocked bool
	// exam is the running exam (kc exam start), when examOn: the list shows
	// only its challenges and the tab row counts down to its deadline.
	exam   store.Exam
	examOn bool
	// shellPending opens the shell (kc open) once the window size and the
	// cluster's context are known.
	shellPending bool
	stats        store.Stats

	rows   []row
	cursor int
	offset int

	filter       textinput.Model
	filtering    bool
	picks        map[string]bool // options checked in the filters window, "group:value"
	ignoreConfig bool

	detail   viewport.Model
	progress viewport.Model
	help     viewport.Model
	spin     spinner.Model

	busy    string  // label of the running operation, "" when idle
	busyID  string  // challenge the running operation is about
	confirm pending // key waiting for a second press

	reports  map[string]verify.Report
	tips     map[string]string // runner.VerifyResult.Tip of the last verify
	cleanups map[string]verify.Report
	solution map[string]bool
	logs     map[string][]string

	msg     string
	msgKind msgKind

	mdCache map[string]string

	docs    *docsPanel   // docs window (d), nil when closed
	nodes   *nodesPanel  // nodes window (n), nil when closed
	filters *filterPanel // filters window (f), nil when closed
	notes   *notesPanel  // notes window (m), nil when closed
	// notesText is the notes of every challenge that has some.
	notesText map[string]string
	// filterCursor is where the filters window was left, to reopen it there.
	filterCursor int
	// detailTitle is the detail pane's line that doesn't scroll (titleLine).
	detailTitle string

	term      *term // embedded shell (t), kept alive while hidden
	termShown bool
	termDescH int // description pane height in terminal mode, 0 = default

	timer timer // time spent in the shell (timer.go)

	// daily is today's challenge (runner.Daily), listed first in the Daily
	// category once the cluster is probed; dailyDate is the day it was
	// picked for.
	daily     *challenge.Challenge
	dailyDate string
	// now is the clock that dates the daily pick (time.Now; tests fix it).
	now func() time.Time
}

// Messages.
type (
	envMsg kube.Env
	opMsg  struct {
		op   opKind
		id   string
		err  error
		logs []string
	}
	verifyMsg struct {
		id  string
		res runner.VerifyResult
		err error
	}
	cleanMsg struct {
		id      string
		rep     verify.Report
		awarded bool
		err     error
	}
)

// Run starts the TUI.
// Options choose where the TUI opens.
type Options struct {
	// Select is the challenge to put the cursor on. Empty means the one in
	// progress, if it's listed.
	Select string
	// Shell opens the embedded shell of the selected challenge right away.
	Shell bool
}

// Run opens the TUI and returns when the user quits.
func Run(r *runner.Runner, cfg config.Config, o Options) error {
	m := newModel(r, cfg)
	id := o.Select
	if id == "" {
		id = m.active
	}
	m.selectID(id)
	m.shellPending = o.Shell
	_, err := tea.NewProgram(m).Run()
	m.stopTimer()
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
		picks:    map[string]bool{},

		notesText: map[string]string{},
		now:       time.Now,
	}
	m.loadFilters()
	m.reload()
	return m
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.probe(), m.tick())
}

// tickMsg redraws the clocks (exam countdown, time spent), and
// notices an exam started or ended in another terminal and a new day.
type tickMsg struct{}

// tick ticks every second during an exam or while the time of a challenge
// counts, every 10 otherwise.
func (m *model) tick() tea.Cmd {
	d := 10 * time.Second
	if m.examOn || m.timer.id != "" {
		d = time.Second
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{} })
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
	if e, on, err := m.r.Store.CurrentExam(); err == nil {
		m.exam, m.examOn = e, on
	}
	if n, err := m.r.Store.Notes(); err == nil {
		m.notesText = n
	}
	m.rebuild()
}

// pickDaily finds today's challenge, once a day, after the cluster was probed
// (the pick needs to know what it can run).
func (m *model) pickDaily() {
	today := m.now().Format(time.DateOnly)
	if !m.envLoaded || m.dailyDate == today {
		return
	}
	ch, err := m.r.Daily(today, m.cfg, m.env)
	if err != nil {
		m.setMsg(msgError, "picking today's challenge: %v", err)
		return
	}
	m.daily, m.dailyDate = ch, today
	m.rebuild()
}

// inProgress reports whether challenge id is being worked on: the active
// one, or one of the running exam's.
func (m *model) inProgress(id string) bool { return id == m.active || m.inExam(id) }

// inExam reports whether challenge id is part of the running exam.
func (m *model) inExam(id string) bool {
	return m.examOn && slices.Contains(m.exam.Challenges, id)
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

// locked returns the prereqs of ch that aren't done yet (runner.LockedBy).
func (m *model) locked(ch *challenge.Challenge) []string {
	return runner.LockedBy(ch, m.prog, m.cfg.LocksEnabled())
}

func (m *model) rebuild() {
	var prevID string
	prevDaily := false
	if ch := m.selected(); ch != nil {
		prevID, prevDaily = ch.ID, m.rows[m.cursor].daily
	}
	prevTask := m.selectedTask()
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	f := m.cfg.Filters
	if m.ignoreConfig {
		f = config.Filters{}
	}
	var rows []row
	visible := func(ch *challenge.Challenge) bool {
		p := m.prog[ch.ID]
		switch {
		case m.examOn:
			// An exam shows its challenges and nothing else, whatever the filters.
			return m.inExam(ch.ID) && matchesQuery(ch, q)
		case !f.Visible(ch, p.Done(), m.missing(ch)) || !m.matchesPicks(ch, p) || !matchesQuery(ch, q):
			return false
		case m.hideBlocked && len(m.locked(ch)) > 0:
			return false
		}
		return true
	}
	// Today's challenge first, in a category of its own (not during an exam).
	if ch := m.daily; ch != nil && !m.examOn && visible(ch) {
		h := row{header: dailyTitle, total: 1}
		if m.prog[ch.ID].Done() {
			h.done = 1
		}
		rows = append(rows, h, row{ch: ch, daily: true})
	}
	headerIdx := -1
	for _, ch := range m.r.Catalog.Challenges {
		if !visible(ch) {
			continue
		}
		p := m.prog[ch.ID]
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
	m.cursor = slices.IndexFunc(rows, func(r row) bool { return r.ch != nil && r.ch.ID == prevID && r.daily == prevDaily })
	if m.cursor < 0 { // a daily row that went away (a new day): the same challenge in its category
		m.cursor = slices.IndexFunc(rows, func(r row) bool { return r.ch != nil && r.ch.ID == prevID })
	}
	if m.cursor < 0 {
		m.cursor = slices.IndexFunc(rows, func(r row) bool { return r.ch != nil })
	}
	m.showTasks(prevTask)
	m.clampScroll()
	newID := ""
	if ch := m.selected(); ch != nil {
		newID = ch.ID
	}
	// Keep the scroll position unless the selection changed, so a verify
	// report stays in view.
	m.refreshDetail(newID != prevID)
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
		if m.selectable(m.rows[i]) {
			break
		}
	}
	m.selectRow(i)
}

// selectID moves the cursor to challenge id, if it's listed.
func (m *model) selectID(id string) {
	if i := slices.IndexFunc(m.rows, func(r row) bool { return r.ch != nil && r.ch.ID == id && r.task == 0 }); i >= 0 {
		m.selectRow(i)
	}
}

// openPendingShell opens the shell kc open asked for, once there's a window
// to size it and the probe said which context kc uses.
func (m *model) openPendingShell() tea.Cmd {
	if !m.shellPending || m.width == 0 || (!m.envLoaded && m.env.Err == nil) {
		return nil
	}
	m.shellPending = false
	ch := m.selected()
	if ch == nil || !m.hasWorkspace(ch) {
		m.setMsg(msgError, "start the challenge first (s), then t opens its shell")
		return nil
	}
	return m.openTerm(ch)
}

// selectRow moves the cursor to row i, a challenge or one of its tasks, and
// shows the tasks of that challenge.
func (m *model) selectRow(i int) {
	m.cursor = i
	m.confirm = pending{}
	m.showTasks(m.rows[i].task)
	m.clampScroll()
	m.refreshDetail(true)
}

// selectedTask is the task (1-based) under the cursor, or 0 on a challenge.
func (m *model) selectedTask() int {
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		return m.rows[m.cursor].task
	}
	return 0
}

// showTasks puts the task rows of the selected challenge under it, and
// removes the ones of the challenge selected before. The cursor stays on the
// same challenge, on its task row number task when that's not 0.
func (m *model) showTasks(task int) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return
	}
	sel, selDaily := m.rows[m.cursor].ch, m.rows[m.cursor].daily
	rows := make([]row, 0, len(m.rows)+len(sel.Tasks))
	for _, r := range m.rows {
		if r.task > 0 {
			continue
		}
		rows = append(rows, r)
		if r.ch == sel && r.daily == selDaily {
			m.cursor = len(rows) - 1
			for t := range sel.Tasks {
				rows = append(rows, row{ch: sel, task: t + 1, daily: selDaily})
			}
			// Back on the task, unless it can't be selected any more (just
			// completed): then on the challenge.
			if task > 0 && task <= len(sel.Tasks) && m.selectable(rows[m.cursor+task]) {
				m.cursor += task
			}
		}
	}
	m.rows = rows
}

func (m *model) jump(toEnd bool) {
	for i := range m.rows {
		j := i
		if toEnd {
			j = len(m.rows) - 1 - i
		}
		if m.rows[j].ch != nil && m.rows[j].task == 0 {
			m.selectRow(j)
			return
		}
	}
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
	// Scrolling down: move until the cursor, and the task rows under it, fit
	// under the sticky header. The cursor itself always wins.
	last := m.cursor
	for last+1 < len(m.rows) && m.rows[last+1].task > 0 {
		last++
	}
	for last >= m.offset+m.visibleRows() && m.offset < m.cursor {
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
	m.detail.SetHeight(m.bodyHeight() - 3) // border and the title line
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

// Update handles a message, and counts the time spent in a challenge's
// shell up to it and from it (timer.go).
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.countTime(time.Now())
	defer func() { m.countTime(time.Now()) }()
	return m.update(msg)
}

// update routes each message to its handler. Messages nobody handles go to
// the viewport of the current tab (scrolling keys, mouse).
func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.mdCache = map[string]string{}
		m.layout()
		m.layoutDocs()
		m.layoutNotes()
		return m, m.openPendingShell()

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
		m.pickDaily()
		m.rebuild()
		return m, m.openPendingShell()

	case opMsg:
		m.opDone(msg)
		return m, nil

	case verifyMsg:
		m.verified(msg)
		return m, nil

	case cleanMsg:
		m.cleanChecked(msg)
		return m, nil

	case tickMsg:
		// An exam may start or end in another terminal.
		if e, on, err := m.r.Store.CurrentExam(); err == nil && on != m.examOn {
			m.exam, m.examOn = e, on
			m.rebuild()
		}
		m.pickDaily() // a new day
		return m, m.tick()

	case examDoneMsg:
		m.busy, m.busyID = "", ""
		if msg.err != nil {
			m.setMsg(msgError, "ending the exam: %v", msg.err)
		} else {
			m.setMsg(msgOK, theme.IconComplete+" exam over: %s - its challenges were reset", msg.score)
		}
		m.reports, m.tips = map[string]verify.Report{}, map[string]string{}
		m.reload()
		m.layout()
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

	case termOutputMsg:
		if m.term != msg.t {
			return m, nil
		}
		return m, m.term.wait()

	case termExitMsg:
		if m.term == msg.t {
			m.term, m.termShown = nil, false
			m.setMsg(msgInfo, "shell exited")
			m.layout()
		}
		return m, nil

	case tea.PasteMsg:
		if cmd, ok := m.notesUpdate(msg); ok {
			return m, cmd
		}
		if m.termOpen() {
			m.term.scroll = 0
			t, text := m.term, msg.Content
			t.send(func() { t.emu.Paste(text) })
			return m, nil
		}

	case tea.KeyPressMsg:
		return m.routeKey(msg)

	case tea.MouseWheelMsg:
		if m.wheel(msg) {
			return m, nil
		}
	}

	if cmd, ok := m.notesUpdate(msg); ok { // the cursor's blink
		return m, cmd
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

// opDone shows how a start, start over or reset went.
func (m *model) opDone(msg opMsg) {
	m.busy, m.busyID = "", ""
	m.logs[msg.id] = msg.logs
	if msg.err != nil {
		m.setMsg(msgError, "%s failed: %v", msg.op, oneLine(msg.err.Error()))
	} else {
		switch msg.op {
		case opStart:
			m.setMsg(msgOK, "ready - follow How to solve (t opens a shell, v verifies)")
		case opStartOver:
			m.setMsg(msgOK, "started over - everything is as it was at the start")
			delete(m.reports, msg.id)
			delete(m.tips, msg.id)
		case opReset:
			m.setMsg(msgOK, "reset done")
			delete(m.reports, msg.id)
			delete(m.tips, msg.id)
			delete(m.cleanups, msg.id)
		}
	}
	m.reload()
	m.layout()
}

// verified shows a verify report, or the next task when one was unlocked.
func (m *model) verified(msg verifyMsg) {
	m.busy, m.busyID = "", ""
	if msg.err != nil {
		m.setMsg(msgError, "verify: %v", msg.err)
		return
	}
	if n := msg.res.Unlocked; n > 0 {
		// The passed task's report would only clutter the new one.
		delete(m.reports, msg.id)
		delete(m.tips, msg.id)
		ch, _ := m.r.Catalog.Get(msg.id)
		m.setMsg(msgOK, theme.IconPass+" task %d done. Task %d of %d: %s", n-1, n, len(ch.Tasks), ch.Tasks[n-1].Title)
		m.reload()
		m.layout()
		m.refreshDetail(true)
		return
	}
	m.reports[msg.id] = msg.res.Report
	m.tips[msg.id] = msg.res.Tip
	rep := msg.res.Report
	switch {
	case msg.res.JustCompleted:
		m.setMsg(msgOK, theme.IconComplete+" %s complete! +%d pts. Clean up and press c for a bonus, or r to let kc do it", msg.id, msg.res.Points)
	case rep.Passed():
		m.setMsg(msgOK, theme.IconPass+" all %d checks pass", len(rep.Results))
	default:
		m.setMsg(msgError, "%d of %d checks failing", rep.Failed(), len(rep.Results))
	}
	m.reload()
	m.layout()
	m.showReport()
}

// cleanChecked shows a cleanup report and the bonus, if it was awarded.
func (m *model) cleanChecked(msg cleanMsg) {
	m.busy, m.busyID = "", ""
	if msg.err != nil {
		m.setMsg(msgError, "cleanup check: %v", msg.err)
		return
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
}

// routeKey sends a key to whatever has focus: an open window, the shell,
// the search box, or the list.
func (m *model) routeKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case m.docs != nil:
		return m.docsKey(msg)
	case m.nodes != nil:
		return m.nodesKey(msg)
	case m.filters != nil:
		return m.filtersKey(msg)
	case m.notes != nil:
		return m.notesKey(msg)
	case m.filtering:
		return m.updateFilter(msg)
	case m.termOpen():
		return m.termKey(msg)
	}
	return m.handleKey(msg)
}

// wheel scrolls what's under the pointer. It reports whether it handled the
// event; if not, the current tab's viewport scrolls.
func (m *model) wheel(msg tea.MouseWheelMsg) bool {
	if m.docs != nil {
		m.docs.explain, _ = m.docs.explain.Update(msg)
		return true
	}
	if m.notes != nil {
		if !m.notes.editing {
			m.notes.view, _ = m.notes.view.Update(msg)
		}
		return true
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
		return true
	}
	if m.tab != tabChallenges || msg.Mouse().X >= m.leftWidth() {
		return false
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		m.move(-1)
	case tea.MouseWheelDown:
		m.move(1)
	}
	return true
}

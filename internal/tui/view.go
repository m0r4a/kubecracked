package tui

// Rendering: the header, tabs, list, detail pane, status and key bars.

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/verify"
)

// reveal says how much of ch the detail pane shows.
func (m *model) reveal(ch *challenge.Challenge, p store.Progress) challenge.Reveal {
	r := challenge.Reveal{
		Hints:    p.HintsUsed,
		Solution: m.solution[ch.ID],
		Task:     p.Task,
	}
	if p.Done() {
		r.Task = len(ch.Tasks)
	}
	if rep, ok := m.reports[ch.ID]; ok && len(ch.Tasks) > 0 {
		r.Checked = map[string]bool{}
		for _, res := range rep.Results {
			r.Checked[res.Name] = res.Passed
		}
	}
	return r
}

// refreshDetail re-renders the detail pane; top scrolls back to the start.
func (m *model) refreshDetail(top bool) {
	ch := m.selected()
	if m.termOpen() {
		ch, _ = m.r.Catalog.Get(m.term.id)
	}
	if ch == nil {
		m.detailTitle = ""
		m.detail.SetContent(theme.Dim.Render("\n  no challenges match the current filters\n  (f opens the filters, F toggles the config's, esc clears search)"))
		return
	}
	w := m.detail.Width()
	if w <= 0 {
		return
	}
	p := m.prog[ch.ID]
	reveal := m.reveal(ch, p)
	task := 0
	if !m.termOpen() {
		task = m.selectedTask()
	}
	key := fmt.Sprintf("%s/%+v/%d/%v/%d", ch.ID, reveal, w, m.termOpen(), task)
	md, ok := m.mdCache[key]
	if !ok {
		switch {
		case task > 0:
			md = theme.Markdown(ch.TaskMarkdown(task-1, reveal), w)
		case m.termOpen():
			body := ch.BodyMarkdown(reveal)
			body = strings.Replace(body, "Press `h`", "Press `"+termKeyHint+"`", 1)
			md = compact(theme.Markdown(body, w))
		default:
			md = theme.Markdown(ch.UntitledMarkdown(reveal), w)
		}
		m.mdCache[key] = md
	}

	// The title stays on top while the rest scrolls (viewDetail, viewTermBody).
	m.detailTitle = truncate(m.titleLine(ch, p), w)
	var b strings.Builder
	if !m.termOpen() {
		b.WriteString(m.metaLine(ch, p) + "\n")
	}
	if miss := m.missing(ch); len(miss) > 0 {
		b.WriteString(theme.Warning.Render(theme.IconMissing+" needs "+strings.Join(miss, ", ")+", not available on this cluster") + "\n")
		for _, r := range miss {
			if hint := challenge.RequirementHints[r]; hint != "" {
				b.WriteString(theme.Dim.Render(lipgloss.NewStyle().Width(w).Render(hint)) + "\n")
			}
		}
	}
	if lk := m.locked(ch); len(lk) > 0 {
		b.WriteString(theme.Warning.Render(theme.IconLocked+" complete first: "+strings.Join(lk, ", ")) + "\n")
	}
	switch {
	case m.termOpen(): // the shell is already open: the key bar is enough
		b.WriteString(md + "\n")
	case task > 0: // a task: its own text, no how-to box
		b.WriteString("\n" + md + "\n")
	default:
		b.WriteString("\n" + m.guide(ch, p, w))
		b.WriteString("\n" + md + "\n")
	}
	b.WriteString(m.docsSection(ch, p, w))
	b.WriteString(m.notesSection(ch, w))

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
	if (!m.inProgress(ch.ID) && !p.Done()) || !m.hasWorkspace(ch) {
		where := "your workspace"
		if ch.NS() != "" {
			where = "namespace " + ch.NS() + " and your workspace"
		}
		return box.Render(key("s")+" "+theme.Soft.Render("start the challenge, it sets up "+where)) + "\n"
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
		if m.inProgress(ch.ID) {
			parts = append(parts, theme.Accent.Render(theme.IconStarted+" in progress"))
		} else if p.Started() {
			parts = append(parts, theme.Dim.Render(theme.IconAttempted+" attempted"))
		}
	}
	if p.Attempts > 0 {
		parts = append(parts, theme.Dim.Render(plural(p.Attempts, "attempt")))
	}
	if secs := m.spent(ch.ID); secs > 0 {
		parts = append(parts, theme.Dim.Render(theme.IconTime+" "+theme.Spent(secs)))
	}
	if m.daily == ch {
		parts = append(parts, theme.Soft.Render(theme.IconDaily+" daily"))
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

// resetTarget names what a reset deletes, for the confirmation message.
func resetTarget(ch *challenge.Challenge) string {
	if ch.NS() == "" {
		return "the challenge's cluster objects"
	}
	return "namespace " + ch.NS()
}

// plural returns "1 attempt" or "2 attempts".
func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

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
			v.SetContent(m.withOverlay(lipgloss.JoinVertical(lipgloss.Left, m.viewTermBody(), m.viewStatus(), m.viewKeys())))
			if m.docs == nil && m.nodes == nil {
				v.Cursor = m.termCursor()
			}
			return v
		}
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.viewList(), " ", m.viewDetail())
	case tabProgress:
		body = box(m.progress.View(), m.width, m.bodyHeight(), true)
	case tabHelp:
		body = box(m.help.View(), m.width, m.bodyHeight(), true)
	}
	v.SetContent(m.withOverlay(lipgloss.JoinVertical(lipgloss.Left, m.viewHeader(), m.viewTabs(), body, m.viewStatus(), m.viewKeys())))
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
		// Only what the cluster lacks: those challenges can't run here (kc doctor lists everything).
		var missing []string
		for _, r := range challenge.KnownRequirements {
			if !m.env.Has[r] {
				missing = append(missing, theme.Bad.Render(theme.IconFail+" "+r))
			}
		}
		cluster = " " + theme.Soft.Render(m.env.Context) + theme.Dim.Render(" "+m.env.ServerVersion+fmt.Sprintf(" - %d nodes  ", m.env.Nodes)) + strings.Join(missing, " ")
	} else if m.env.Err != nil {
		cluster = " " + theme.Bad.Render("cluster unreachable")
	}
	total := len(m.r.Catalog.Challenges)
	right := theme.Accent.Render(fmt.Sprintf("%d pts", m.stats.Points)) + theme.Dim.Render(" - ") +
		theme.Soft.Render(fmt.Sprintf(theme.IconStreak+" %d", m.stats.Streak)) + theme.Dim.Render(" - ") +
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
	switch {
	case m.examOn:
		extra = "  " + m.examStatus()
	case m.active != "":
		extra = "  " + theme.Accent.Render(theme.IconStarted+" in progress: "+m.active)
	}
	if !m.examOn {
		extra += m.dailyStatus()
	}
	if m.tab == tabChallenges && !m.examOn {
		var tags []string
		if picks := m.describePicks(); picks != "" {
			tags = append(tags, picks)
		}
		if m.hideBlocked {
			tags = append(tags, "blocked hidden")
		}
		f := m.cfg.Filters
		if f.Active() && !m.ignoreConfig {
			tags = append(tags, describeFilters(f))
		}
		if m.ignoreConfig && f.Active() {
			tags = append(tags, "config filters off")
		}
		if len(tags) > 0 {
			extra += "  " + theme.Dim.Render(strings.Join(tags, " - "))
		}
	}
	return truncate(strings.Join(parts, " ")+extra, m.width)
}

// examStatus is the tab row's exam line: time left and how many of its
// challenges passed their last verify in this session.
func (m *model) examStatus() string {
	passing := 0
	for _, id := range m.exam.Challenges {
		if rep, ok := m.reports[id]; ok && rep.Passed() {
			passing++
		}
	}
	count := theme.Dim.Render(fmt.Sprintf(" - %d of %d passing - E ends it", passing, len(m.exam.Challenges)))
	left := time.Until(m.exam.Deadline).Truncate(time.Second)
	switch {
	case left <= 0:
		return theme.Bad.Render("exam: time's up") + count
	case left < 5*time.Minute:
		return theme.Warning.Render(fmt.Sprintf("exam: %s left", clock(left))) + count
	}
	return theme.Accent.Render(fmt.Sprintf("exam: %s left", clock(left))) + count
}

// dailyStatus is the tab row's daily line: today's challenge and the time
// left until midnight, or that it's done. Empty when there's no pick.
func (m *model) dailyStatus() string {
	ch := m.daily
	if ch == nil {
		return ""
	}
	label := theme.IconDaily + " daily " + ch.ID
	if m.prog[ch.ID].Done() {
		return "  " + theme.Dim.Render(label+" ") + theme.Ok.Render(theme.IconPass)
	}
	now := m.now()
	y, mo, d := now.Date()
	left := time.Date(y, mo, d+1, 0, 0, 0, 0, now.Location()).Sub(now)
	return "  " + theme.Soft.Render(label) + theme.Dim.Render(fmt.Sprintf(" %dh %02dm left", int(left.Hours()), int(left.Minutes())%60))
}

// clock formats d as h:mm:ss or m:ss.
func clock(d time.Duration) string {
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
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

// typeLabels are the short type names shown in the list.
var typeLabels = map[string]string{
	challenge.TypeBuild:        "build",
	challenge.TypeFix:          "fix",
	challenge.TypeTroubleshoot: "debug",
	challenge.TypeIncident:     "fire",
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
	var lines []string
	if m.filtering || m.filter.Value() != "" {
		lines = append(lines, m.filter.View())
	}
	// Sticky header: when the list starts in the middle of a category, that
	// category's header stays on top until its last challenge scrolls away.
	if m.offset < len(m.rows) && m.rows[m.offset].header == "" {
		lines = append(lines, headerLine(m.rows[m.headerOf(m.offset)], w))
	}
	end := min(len(m.rows), m.offset+m.visibleRows())
	for i := m.offset; i < end; i++ {
		r := m.rows[i]
		switch {
		case r.header != "":
			lines = append(lines, headerLine(r, w))
		case r.task > 0:
			lines = append(lines, m.taskRow(r, i == m.cursor, w))
		default:
			lines = append(lines, m.listRow(r.ch, i == m.cursor, w))
		}
	}
	if len(m.rows) == 0 {
		lines = append(lines, theme.Dim.Render("nothing here"))
	}
	return box(strings.Join(lines, "\n"), m.leftWidth(), m.bodyHeight(), true)
}

// headerLine renders a category header row: its title and how many of its
// challenges are done.
func headerLine(r row, w int) string {
	count := theme.Dim.Render(fmt.Sprintf("%d/%d", r.done, r.total))
	title := theme.Accent.Render(strings.ToUpper(r.header))
	pad := max(1, w-lipgloss.Width(title)-lipgloss.Width(count))
	return title + strings.Repeat(" ", pad) + count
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
	case m.inProgress(ch.ID):
		icon = theme.Accent.Render(theme.IconStarted)
	case p.Started():
		icon = theme.Dim.Render(theme.IconAttempted)
	}
	if m.busyID == ch.ID {
		icon = m.spin.View()
	}
	diff := diffColor(ch.Difficulty).Render(fmt.Sprintf("%2d", ch.Difficulty))
	if len(ch.Tasks) > 0 {
		// Tasks done out of all: the challenge goes by tasks.
		diff = theme.Dim.Render(fmt.Sprintf("%d/%d ", tasksDone(ch, p), len(ch.Tasks))) + diff
	}
	typ := theme.Dim.Render(fmt.Sprintf("%-5s", typeLabels[ch.Type]))
	fixed := lipgloss.Width(diff) + 1 + 6 + 3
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
		return fillBackground(line, theme.Deep)
	}
	return line
}

// fillBackground gives bg to every cell of s that has no background of its
// own. A Background on an outer lipgloss style isn't enough: each reset in the
// styled text inside it clears the background for the rest of the line.
func fillBackground(s string, bg color.Color) string {
	w, h := lipgloss.Width(s), lipgloss.Height(s)
	canvas := lipgloss.NewCanvas(w, h)
	canvas.Compose(lipgloss.NewLayer(s))
	for y := range h {
		for x := range w {
			if c := canvas.CellAt(x, y); c != nil && c.Style.Bg == nil {
				c.Style.Bg = bg
			}
		}
	}
	return canvas.Render()
}

func (m *model) viewDetail() string {
	return box(m.detailTitle+"\n"+m.detail.View(), m.rightWidth(), m.bodyHeight(), false)
}

// titleLine is the line on top of the detail pane: the title, the id and,
// in the shell, the namespace and the status. It doesn't scroll.
func (m *model) titleLine(ch *challenge.Challenge, p store.Progress) string {
	if m.termOpen() {
		return m.termTitle(ch, p)
	}
	t := theme.Accent.Bold(true).Render(ch.Title) + theme.Dim.Render(" - "+ch.ID)
	switch {
	case len(ch.Tasks) == 0 || p.Done():
	case m.inProgress(ch.ID):
		t += theme.Dim.Render(fmt.Sprintf(" - task %d of %d", p.Task+1, len(ch.Tasks)))
	default:
		t += theme.Dim.Render(fmt.Sprintf(" - %d tasks", len(ch.Tasks)))
	}
	return t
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
	case msgOK:
		style = theme.Ok
	case msgError:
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
		keys = []kb{{termKeyHide, "back to list"}, {termKeyVerify, "verify"}, {termKeyHint, "hint"}, {termKeyDocs, "docs"}, {termKeyNotes, "notes"}, {termKeyNodes, "nodes"}, {termKeyClean, "cleaned?"}, {"alt+↑↓", "resize"}}
	case m.tab == tabChallenges:
		keys = []kb{{"s", "start"}}
		if m.examOn {
			keys = []kb{{"E", "end exam"}}
		}
		keys = append(keys, []kb{{"t", "shell"}, {"v", "verify"}, {"h", "hint"}, {"d", "docs"}, {"m", "notes"}, {"n", "nodes"}, {"[ ]", "category"}, {"a", "random"}, {"D", "daily"}, {"r", "reset"}, {"c", "cleaned?"}, {"S", "solution"}, {"/", "search"}, {"f", "filters"}, {"tab", "view"}, {"q", "quit"}}...)
	default:
		keys = []kb{{"↑↓", "scroll"}, {"tab", "view"}, {"q", "quit"}}
	}
	// As many keys as fit on one line.
	out := " "
	for _, k := range keys {
		p := theme.Accent.Render(k.k) + " " + theme.Dim.Render(k.d)
		if lipgloss.Width(out)+lipgloss.Width(p)+2 > m.width {
			break
		}
		out += p + "  "
	}
	return out
}

// tasksDone is how many tasks of ch are done.
func tasksDone(ch *challenge.Challenge, p store.Progress) int {
	if p.Done() {
		return len(ch.Tasks)
	}
	return p.Task
}

// taskRow renders a task under the selected challenge, drawn as a branch of
// it. Done tasks, and every task of a challenge not in progress, are dimmed:
// the cursor skips them. The current task and the locked ones can be
// selected, to read them.
func (m *model) taskRow(r row, sel bool, w int) string {
	p := m.prog[r.ch.ID]
	branch := "├ "
	if r.task == len(r.ch.Tasks) {
		branch = "╰ "
	}
	icon := " "
	style := theme.Dim
	switch done := tasksDone(r.ch, p); {
	case r.task <= done:
		icon = theme.Ok.Render(theme.IconPass)
	case r.ch.ID != m.active:
	case r.task == done+1:
		icon = theme.Accent.Render(theme.IconStarted)
		style = theme.Soft
	default:
		icon = theme.Dim.Render(theme.IconLocked)
		style = lipgloss.NewStyle().Foreground(theme.Lilac)
	}
	title := truncate(fmt.Sprintf("Task %d: %s", r.task, r.ch.Tasks[r.task-1].Title), max(5, w-10))
	if sel {
		style = lipgloss.NewStyle().Foreground(theme.White).Bold(true)
	}
	line := "  " + lipgloss.NewStyle().Foreground(theme.Faint).Render(branch) + icon + " " + style.Render(title)
	if sel {
		return fillBackground(lipgloss.NewStyle().Width(w).Render(line), theme.Deep)
	}
	return line
}

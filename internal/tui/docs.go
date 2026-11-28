package tui

// The docs panel: d (alt+d in the shell) opens a window over the screen that
// lists the challenge's docs. From there you can open a doc in the browser,
// copy its kubectl explain command or run it and read the output.

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// docsPanel is the open docs window.
type docsPanel struct {
	ch      *challenge.Challenge
	cursor  int
	explain viewport.Model // output of the last kubectl explain
	ran     string         // explain path whose output is shown, "" if none
}

// explainMsg carries the output of kubectl explain.
type explainMsg struct {
	path string
	out  string
}

// openDocs opens the docs panel for ch, unless its docs are hidden or empty.
func (m *model) openDocs(ch *challenge.Challenge) {
	p := m.prog[ch.ID]
	switch {
	case len(ch.Docs) == 0:
		m.setMsg(msgInfo, "no docs for this challenge yet")
	case !ch.DocsVisible(p.HintsUsed, p.Done()):
		m.setMsg(msgInfo, "the docs unlock with the first hint, since they can give the cause away")
	default:
		m.docs = &docsPanel{ch: ch, explain: viewport.New()}
		m.layoutDocs()
	}
}

func (m *model) docsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	d := m.docs
	doc := d.ch.Docs[d.cursor]
	switch msg.String() {
	case "esc", "q", "d", termKeyDocs:
		m.docs = nil
	case "j", "down":
		d.cursor = min(d.cursor+1, len(d.ch.Docs)-1)
	case "k", "up":
		d.cursor = max(d.cursor-1, 0)
	case "enter", "o":
		if err := openURL(doc.URL); err != nil {
			m.setMsg(msgError, "opening the browser: %v", err)
		} else {
			m.setMsg(msgInfo, "opened %s", doc.URL)
		}
	case "c":
		text := doc.URL
		if doc.Explain != "" {
			text = "kubectl explain " + doc.Explain
		}
		m.setMsg(msgInfo, "copied %s", text)
		return m, tea.SetClipboard(text)
	case "u":
		m.setMsg(msgInfo, "copied %s", doc.URL)
		return m, tea.SetClipboard(doc.URL)
	case "x":
		if doc.Explain == "" {
			m.setMsg(msgInfo, "this doc has no kubectl explain command")
			return m, nil
		}
		m.setMsg(msgInfo, "running kubectl explain %s", doc.Explain)
		return m, runExplain(m.r.Kube.Settings, doc.Explain)
	case "J", "pgdown", "ctrl+d":
		d.explain.HalfPageDown()
	case "K", "pgup", "ctrl+u":
		d.explain.HalfPageUp()
	}
	return m, nil
}

// runExplain runs kubectl explain in the background. It talks to kc's
// cluster, so the output matches its Kubernetes version.
func runExplain(ks kube.Settings, path string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return explainMsg{path: path, out: ks.Kubectl(ctx, "", "explain", path).Output()}
	}
}

// openURL opens url in the default browser without waiting for it.
func openURL(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // reap it, or it stays a zombie until kc exits
	return nil
}

// docsSection lists the doc titles under the description. Each title is a
// terminal hyperlink to the doc, so the URLs don't take up room.
func (m *model) docsSection(ch *challenge.Challenge, p store.Progress, w int) string {
	if len(ch.Docs) == 0 {
		return ""
	}
	// The shell's description pane is compact: no blank line before the title.
	key, gap := "d", "\n"
	if m.termOpen() {
		key, gap = termKeyDocs, ""
	}
	var b strings.Builder
	b.WriteString(gap + sectionTitle("Docs", w) + "\n")
	if !ch.DocsVisible(p.HintsUsed, p.Done()) {
		b.WriteString(theme.Dim.Render("  they unlock with the first hint, since they can give the cause away") + "\n")
		return b.String()
	}
	link := lipgloss.NewStyle().Foreground(theme.Lavender).Underline(true)
	for _, d := range ch.Docs {
		b.WriteString("  " + theme.Dim.Render(theme.IconItem) + " " + link.Hyperlink(d.URL).Render(d.Title) + "\n")
	}
	b.WriteString(theme.Dim.Render("  press "+key+" to browse them, open them or run kubectl explain") + "\n")
	return b.String()
}

// docsSize is the outer size of the docs window. It starts on row 2 and
// leaves the status and key lines visible.
func (m *model) docsSize() (int, int) {
	return min(m.width-4, 100), max(m.height-5, 10)
}

// docsList renders the header and the list of docs, inner cells wide.
func (d *docsPanel) docsList(inner int) []string {
	lines := []string{theme.Accent.Render("Docs") + theme.Dim.Render(" - "+d.ch.Title), ""}
	for i, doc := range d.ch.Docs {
		title := lipgloss.NewStyle().Foreground(theme.Lilac).Render(truncate(doc.Title, inner))
		if i == d.cursor {
			title = lipgloss.NewStyle().Foreground(theme.White).Background(theme.Deep).Bold(true).Render(truncate(doc.Title, inner))
		}
		lines = append(lines, title)
		if doc.Summary != "" {
			lines = append(lines, theme.Soft.Render("  "+truncate(doc.Summary, inner-2)))
		}
		if doc.Explain != "" {
			lines = append(lines, theme.Dim.Render("  kubectl explain "+doc.Explain))
		}
	}
	return lines
}

// layoutDocs sizes the explain output to the room left under the list. One
// column on the right is kept for the scrollbar.
func (m *model) layoutDocs() {
	if m.docs == nil {
		return
	}
	w, h := m.docsSize()
	inner := w - 4                                  // border and padding
	used := 2 + len(m.docs.docsList(inner)) + 2 + 2 // border, list, title of the output, keys
	m.docs.explain.SetWidth(inner - 2)
	m.docs.explain.SetHeight(max(h-used, 3))
}

// scrollbar draws a one column scrollbar for vp, or "" when everything fits.
func scrollbar(vp *viewport.Model) string {
	h, total := vp.Height(), vp.TotalLineCount()
	if total <= h {
		return ""
	}
	thumb := max(1, h*h/total)
	top := vp.YOffset() * (h - thumb) / (total - h)
	track := lipgloss.NewStyle().Foreground(theme.Faint)
	bar := lipgloss.NewStyle().Foreground(theme.Violet)
	rows := make([]string, h)
	for i := range rows {
		if i >= top && i < top+thumb {
			rows[i] = bar.Render("┃")
		} else {
			rows[i] = track.Render("│")
		}
	}
	return strings.Join(rows, "\n")
}

// viewDocs renders the docs window.
func (m *model) viewDocs() string {
	d := m.docs
	w, h := m.docsSize()
	inner := w - 4
	lines := d.docsList(inner)
	if d.ran != "" {
		output := lipgloss.JoinHorizontal(lipgloss.Top, d.explain.View(), " ", scrollbar(&d.explain))
		lines = append(lines, "", sectionTitle("kubectl explain "+d.ran, inner), output)
	}
	// Ordered by use: read the doc, then the copy actions.
	keys := keyHints("enter", "open", "u", "copy url", "x", "explain", "c", "copy command", "J/K", "scroll", "esc", "close")
	return window(lines, keys, w, h)
}

// window frames a floating window (docs, nodes) of outer size w×h: lines on
// top, cut to fit, and the key hints at the bottom.
func window(lines []string, keys string, w, h int) string {
	bodyH := h - 2 - 2 // border, then the keys line and the blank line above it
	body := lipgloss.NewStyle().Height(bodyH).MaxHeight(bodyH).Render(strings.Join(lines, "\n"))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(theme.Violet).
		Padding(0, 1).Width(w).Render(body + "\n\n" + keys)
}

// keyHints renders key/description pairs: keyHints("enter", "open", "esc", "close").
func keyHints(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, theme.Accent.Render(pairs[i])+theme.Dim.Render(" "+pairs[i+1]))
	}
	return strings.Join(parts, theme.Dim.Render("  "))
}

// withOverlay draws the open window (docs, nodes, filters or notes) over screen. The rows
// behind the window are dimmed, so the status and key lines stay readable,
// and the window gets a solid background so it reads well over a transparent
// terminal.
func (m *model) withOverlay(screen string) string {
	var panel string
	switch {
	case m.docs != nil:
		panel = m.viewDocs()
	case m.nodes != nil:
		panel = m.viewNodes()
	case m.filters != nil:
		panel = m.viewFilters()
	case m.notes != nil:
		panel = m.viewNotes()
	default:
		return screen
	}
	panel = fillBackground(panel, theme.Shade)
	w, h := lipgloss.Width(panel), lipgloss.Height(panel)
	left, top := (m.width-w)/2, 2

	canvas := lipgloss.NewCanvas(m.width, m.height)
	canvas.Compose(lipgloss.NewLayer(screen))
	for y := range top + h {
		for x := range m.width {
			if c := canvas.CellAt(x, y); c != nil {
				c.Style.Fg, c.Style.Bg = theme.Faint, nil
			}
		}
	}
	// A Layer's X and Y are only honoured by a Compositor.
	canvas.Compose(lipgloss.NewCompositor(lipgloss.NewLayer(panel).X(left).Y(top)))
	return canvas.Render()
}

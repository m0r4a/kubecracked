package tui

// The filters window: f opens the filter options grouped by status, level,
// type, tag and category, laid out in columns. Space toggles the option under
// the cursor and the list behind the window updates right away. Inside a
// group any checked option matches (none checked means all); every group
// must match. The choice is saved in the progress database, so it survives a
// restart.

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// Filter groups.
const (
	groupStatus   = "status"
	groupLevel    = "level"
	groupType     = "type"
	groupTag      = "tag"
	groupCategory = "category"
	groupShow     = "show"   // one option, on by default: list challenges locked by their prereqs
	groupConfig   = "config" // one option: apply the config file's filters
)

// filterSetting is the store.Setting key that keeps the filters window's choice.
const filterSetting = "tui.filters"

// filterOption is one checkbox of the filters window.
type filterOption struct {
	group string
	value string
	label string
}

// filterPanel is the open filters window.
type filterPanel struct {
	options []filterOption
	cursor  int // index in options
}

// statusValues are the options of the status group.
var statusValues = []string{"todo", "in progress", "attempted", "done"}

// levelBands are the options of the level group.
var levelBands = []string{"1-2", "3-4", "5-6", "7-8", "9-10"}

// openFilters opens the filters window where it was left.
func (m *model) openFilters() {
	var opts []filterOption
	add := func(group, value, label string) {
		opts = append(opts, filterOption{group: group, value: value, label: label})
	}
	for _, s := range statusValues {
		add(groupStatus, s, s)
	}
	for _, b := range levelBands {
		add(groupLevel, b, "lv"+b)
	}
	for _, t := range challenge.KnownTypes {
		add(groupType, t, t)
	}
	for _, t := range challenge.KnownTags {
		add(groupTag, t, strings.ToUpper(t))
	}
	for _, c := range m.r.Catalog.Index.Categories {
		add(groupCategory, c.ID, c.Title)
	}
	add(groupShow, "blocked", "blocked")
	add(groupConfig, "on", "config file filters")
	m.filters = &filterPanel{options: opts, cursor: min(m.filterCursor, len(opts)-1)}
}

// loadFilters restores the filters window's choice from the last run.
func (m *model) loadFilters() {
	saved, err := m.r.Store.Setting(filterSetting)
	if err != nil {
		return
	}
	for _, key := range strings.Fields(saved) {
		switch key {
		case "config:off":
			m.ignoreConfig = true
		case "blocked:off":
			m.hideBlocked = true
		default:
			m.picks[key] = true
		}
	}
}

// saveFilters keeps the filters window's choice for the next run.
func (m *model) saveFilters() {
	keys := make([]string, 0, len(m.picks)+1)
	for key := range m.picks {
		keys = append(keys, key)
	}
	if m.ignoreConfig {
		keys = append(keys, "config:off")
	}
	if m.hideBlocked {
		keys = append(keys, "blocked:off")
	}
	slices.Sort(keys)
	if err := m.r.Store.SetSetting(filterSetting, strings.Join(keys, " ")); err != nil {
		m.setMsg(msgError, "saving filters: %v", err)
	}
}

// pickKey is the key of an option in m.picks. It has no spaces ("in
// progress" becomes "in_progress"), since saved keys are joined with spaces.
func pickKey(group, value string) string {
	return group + ":" + strings.ReplaceAll(value, " ", "_")
}

// picked reports whether an option is checked.
func (m *model) picked(o filterOption) bool {
	switch o.group {
	case groupConfig:
		return !m.ignoreConfig
	case groupShow:
		return !m.hideBlocked
	}
	return m.picks[pickKey(o.group, o.value)]
}

func (m *model) filtersKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.filters
	switch msg.String() {
	case "esc", "q", "f", "enter":
		m.filterCursor = p.cursor
		m.filters = nil
	case "j", "down":
		p.cursor = m.filterColumns().step(p.cursor, 1)
	case "k", "up":
		p.cursor = m.filterColumns().step(p.cursor, -1)
	case "l", "right":
		p.cursor = m.filterColumns().beside(p.cursor, 1)
	case "h", "left":
		p.cursor = m.filterColumns().beside(p.cursor, -1)
	case "space":
		o := p.options[p.cursor]
		if o.group == groupConfig {
			m.ignoreConfig = !m.ignoreConfig
		} else if o.group == groupShow {
			m.hideBlocked = !m.hideBlocked
		} else if key := pickKey(o.group, o.value); m.picks[key] {
			delete(m.picks, key)
		} else {
			m.picks[key] = true
		}
		m.saveFilters()
		m.rebuild()
	case "x":
		clear(m.picks)
		m.saveFilters()
		m.rebuild()
	}
	return m, nil
}

// matchesPicks applies the filters window: every group with a checked
// option must match one of them.
func (m *model) matchesPicks(ch *challenge.Challenge, p store.Progress) bool {
	values := map[string][]string{
		groupStatus:   m.statusesOf(ch, p),
		groupLevel:    {levelBand(ch.Difficulty)},
		groupType:     {ch.Type},
		groupTag:      ch.Tags,
		groupCategory: {ch.Category},
	}
	for group, have := range values {
		checked := false
		for key := range m.picks {
			if strings.HasPrefix(key, group+":") {
				checked = true
				break
			}
		}
		if !checked {
			continue
		}
		hit := false
		for _, v := range have {
			hit = hit || m.picks[pickKey(group, v)]
		}
		if !hit {
			return false
		}
	}
	return true
}

// statusesOf lists the status options a challenge matches. "todo" is any
// challenge not done yet, so it includes the one in progress.
func (m *model) statusesOf(ch *challenge.Challenge, p store.Progress) []string {
	switch {
	case p.Done():
		return []string{"done"}
	case m.inProgress(ch.ID):
		return []string{"todo", "in progress"}
	case p.Started():
		return []string{"todo", "attempted"}
	}
	return []string{"todo"}
}

// levelBand is the level option a difficulty falls in, e.g. "3-4".
func levelBand(d int) string {
	lo := d - (d+1)%2 // 1,2 -> 1; 3,4 -> 3
	return fmt.Sprintf("%d-%d", lo, lo+1)
}

// describePicks summarizes the checked options for the tabs line.
func (m *model) describePicks() string {
	var parts []string
	for _, group := range []string{groupStatus, groupLevel, groupType, groupTag, groupCategory} {
		var vals []string
		for key := range m.picks {
			if g, v, _ := strings.Cut(key, ":"); g == group {
				vals = append(vals, strings.ReplaceAll(v, "_", " "))
			}
		}
		if len(vals) > 0 {
			slices.Sort(vals)
			parts = append(parts, group+" "+strings.Join(vals, ","))
		}
	}
	return strings.Join(parts, " - ")
}

// filterCell is one line of a column: a group title, a blank line, or an
// option (its index in the panel's options).
type filterCell struct {
	title  string
	option int // -1 for a title or a blank line
}

// filterGrid is the window's options laid out in columns.
type filterGrid [][]filterCell

// filterColumnWidth is about the width of a column of the filters window.
const filterColumnWidth = 30

// filterColumns lays the groups out in as many columns as fit the window.
// A group is never split: its title and every option stay in one column.
// Groups are spread so the columns have about the same height.
func (m *model) filterColumns() filterGrid {
	type group struct {
		title   string
		options []int
	}
	var groups []group
	for i, o := range m.filters.options {
		if len(groups) == 0 || groups[len(groups)-1].title != o.group {
			groups = append(groups, group{title: o.group})
		}
		groups[len(groups)-1].options = append(groups[len(groups)-1].options, i)
	}
	w, _ := m.docsSize()
	cols := min(max((w-4)/filterColumnWidth, 1), len(groups))

	// Biggest group first, each one into the column that is shortest so far.
	// A group takes its title, its options and a blank line before it when
	// the column already has something.
	bySize := make([]int, len(groups))
	for i := range groups {
		bySize[i] = i
	}
	slices.SortStableFunc(bySize, func(a, b int) int { return len(groups[b].options) - len(groups[a].options) })
	column := make([]int, len(groups)) // column of each group
	heights := make([]int, cols)
	for _, i := range bySize {
		c := slices.Index(heights, slices.Min(heights))
		if heights[c] > 0 {
			heights[c]++
		}
		heights[c] += 1 + len(groups[i].options)
		column[i] = c
	}

	// Inside a column, groups keep their order.
	grid := make(filterGrid, cols)
	for i, g := range groups {
		col := &grid[column[i]]
		if len(*col) > 0 {
			*col = append(*col, filterCell{option: -1}) // a blank line between groups
		}
		*col = append(*col, filterCell{title: strings.ToUpper(g.title[:1]) + g.title[1:], option: -1})
		for _, o := range g.options {
			*col = append(*col, filterCell{option: o})
		}
	}
	grid = slices.DeleteFunc(grid, func(c []filterCell) bool { return len(c) == 0 })
	// Columns in the order of their first group: cell 0 is its title, cell 1
	// its first option.
	slices.SortFunc(grid, func(a, b []filterCell) int { return a[1].option - b[1].option })
	return grid
}

// order lists the options top to bottom, column by column: the order j/k
// walk them in.
func (g filterGrid) order() []int {
	var out []int
	for _, cells := range g {
		for _, cell := range cells {
			if cell.option >= 0 {
				out = append(out, cell.option)
			}
		}
	}
	return out
}

// step moves the cursor delta options along order(), stopping at the ends.
func (g filterGrid) step(cur, delta int) int {
	order := g.order()
	i := slices.Index(order, cur)
	return order[min(max(i+delta, 0), len(order)-1)]
}

// beside returns the option in the next (dir 1) or previous (dir -1) column
// closest to the row of option cur, or cur when there's no such column.
func (g filterGrid) beside(cur, dir int) int {
	col, row := -1, 0
	for c, cells := range g {
		for r, cell := range cells {
			if cell.option == cur {
				col, row = c, r
			}
		}
	}
	next := col + dir
	if col < 0 || next < 0 || next >= len(g) {
		return cur
	}
	best, dist := cur, len(g[next])+1
	for r, cell := range g[next] {
		if d := max(r-row, row-r); cell.option >= 0 && d < dist {
			best, dist = cell.option, d
		}
	}
	return best
}

// viewFilters renders the filters window.
func (m *model) viewFilters() string {
	p := m.filters
	w, h := m.docsSize()
	grid := m.filterColumns()
	colW := max((w-4)/len(grid), filterColumnWidth-6)
	columns := make([]string, len(grid))
	cursorRow := 0
	for c, cells := range grid {
		lines := make([]string, len(cells))
		for r, cell := range cells {
			if cell.option < 0 {
				lines[r] = theme.Accent.Render(cell.title)
				continue
			}
			o := p.options[cell.option]
			box := theme.Dim.Render(theme.IconUnchecked)
			if m.picked(o) {
				box = theme.Ok.Render(theme.IconChecked)
			}
			label := truncate(o.label, colW-5)
			if cell.option == p.cursor {
				cursorRow = r
				line := " " + box + " " + lipgloss.NewStyle().Foreground(theme.White).Bold(true).Render(label)
				lines[r] = fillBackground(lipgloss.NewStyle().Width(colW-1).Render(line), theme.Deep)
			} else {
				lines[r] = " " + box + " " + lipgloss.NewStyle().Foreground(theme.Lilac).Render(label)
			}
		}
		columns[c] = lipgloss.NewStyle().Width(colW).Render(strings.Join(lines, "\n"))
	}
	title := theme.Accent.Render("Filters") + theme.Dim.Render(" - none checked in a group means all of it")
	keys := keyHints("space", "check", "x", "clear", "j/k", "move", "h/l", "column", "esc", "close")
	// On a short terminal the columns may not fit: show the rows around the cursor.
	rows := strings.Split(lipgloss.JoinHorizontal(lipgloss.Top, columns...), "\n")
	if visible := max(h-7, 3); len(rows) > visible {
		top := min(max(cursorRow-visible/2, 0), len(rows)-visible)
		rows = rows[top : top+visible]
	}
	return window(append([]string{title, ""}, rows...), keys, w, h)
}

package tui

// Key handling for the list, detail and filter.

import (
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/runner"
)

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

	tabs := tab(len(tabNames))
	switch key {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "tab":
		m.tab = (m.tab + 1) % tabs
		return m, nil
	case "shift+tab":
		m.tab = (m.tab + tabs - 1) % tabs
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
	case "a":
		m.randomPick()
	case "n":
		return m, m.openNodes()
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
	case "f":
		m.openFilters()
	case "F":
		m.ignoreConfig = !m.ignoreConfig
		m.rebuild()
		if m.ignoreConfig {
			m.setMsg(msgInfo, "config filters off, showing every challenge")
		} else {
			m.setMsg(msgInfo, "config filters on")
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
			m.setMsg(msgError, "your cluster lacks: %s (kc doctor)", strings.Join(miss, ", "))
			return m, nil
		}
		// The lock is bypassed by ! just before, or by the second s that
		// confirms giving up the active one (the first s got past this check).
		if lk := m.locked(ch); len(lk) > 0 && confirm != "!"+ch.ID && confirm != "s"+ch.ID {
			m.setMsg(msgError, "locked, complete %s first (or press ! then s to start anyway)", strings.Join(lk, ", "))
			return m, nil
		}
		// Only one challenge is in progress at a time. Starting another one
		// gives up on the active one, which resets it. The active one itself
		// is already set up: s only says so (r resets it to start over).
		active, err := m.r.Store.Active()
		if err != nil {
			m.setMsg(msgError, "%v", err)
			return m, nil
		}
		if active == "" {
			return m, m.start(ch, nil)
		}
		if active == ch.ID {
			m.setMsg(msgInfo, "you're already doing %s: t opens the shell, v verifies (r resets it to start over)", ch.ID)
			return m, nil
		}
		if confirm != "s"+ch.ID {
			m.confirm = "s" + ch.ID
			m.setMsg(msgError, "%s is in progress. Press s again to give up on it (reset) and start %s", active, ch.ID)
			return m, nil
		}
		prev, ok := m.r.Catalog.Get(active)
		if !ok { // no longer in the catalog
			if err := m.r.Store.ClearActive(active); err != nil {
				m.setMsg(msgError, "%v", err)
				return m, nil
			}
			prev = nil
		}
		return m, m.start(ch, prev)
	case "!":
		if lk := m.locked(ch); len(lk) > 0 {
			m.confirm = "!" + ch.ID
			m.setMsg(msgInfo, "lock bypassed for %s, press s to start", ch.ID)
		}
	case "v":
		if m.busy != "" {
			return m, nil
		}
		return m, m.verify(ch)
	case "e":
		if !runner.HasMainFile(ch) {
			m.setMsg(msgInfo, "no file to edit here, only the cluster is checked. Use the shell (t)")
			return m, nil
		}
		if !m.hasWorkspace(ch) {
			m.setMsg(msgError, "start the challenge first (s)")
			return m, nil
		}
		args := append(m.cfg.EditorCmd(), m.r.MainFile(ch))
		c := exec.Command(args[0], args[1:]...)
		c.Dir = m.r.Workspace(ch)
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return execDoneMsg{err} })
	case "t":
		if !m.hasWorkspace(ch) {
			m.setMsg(msgError, "start the challenge first (s)")
			return m, nil
		}
		return m, m.openTerm(ch)
	case "h":
		if len(ch.Hints) == 0 {
			m.setMsg(msgInfo, "no hints for this one")
			return m, nil
		}
		p := m.prog[ch.ID]
		if p.HintsUsed >= len(ch.Hints) {
			m.setMsg(msgInfo, "all hints revealed")
			return m, nil
		}
		if !p.Done() && confirm != "h"+ch.ID {
			m.confirm = "h" + ch.ID
			hk := "h"
			if m.termOpen() {
				hk = termKeyHint
			}
			m.setMsg(msgInfo, "a hint costs 15%% of the points. Press %s again to reveal it", hk)
			return m, nil
		}
		if err := m.r.Store.UseHint(ch.ID, p.HintsUsed+1); err != nil {
			m.setMsg(msgError, "%v", err)
			return m, nil
		}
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
			m.setMsg(msgError, "the solution drops this challenge to 20%% of the points. Press S again to see it")
			return m, nil
		}
		if !p.Done() {
			if err := m.r.Store.ViewSolution(ch.ID); err != nil {
				m.setMsg(msgError, "%v", err)
				return m, nil
			}
		}
		m.solution[ch.ID] = true
		m.reload()
		m.refreshDetail(false)
		m.detail.GotoBottom()
	case "r":
		if m.busy != "" {
			return m, nil
		}
		// On the challenge in progress, r starts it over. On any other one,
		// there's nothing to restart: r cleans up what it left.
		active, err := m.r.Store.Active()
		if err != nil {
			m.setMsg(msgError, "%v", err)
			return m, nil
		}
		if confirm != "r"+ch.ID {
			m.confirm = "r" + ch.ID
			if active == ch.ID {
				m.setMsg(msgError, "press r again to start %s over: what it created is deleted and set up again (your files stay)", ch.ID)
			} else {
				m.setMsg(msgError, "press r again to delete %s and everything the challenge created", resetTarget(ch))
			}
			return m, nil
		}
		if active == ch.ID {
			return m, m.startOver(ch)
		}
		return m, m.reset(ch)
	case "c":
		if m.busy != "" {
			return m, nil
		}
		if p := m.prog[ch.ID]; p.CleanedByKC && p.CleanedAt == nil {
			m.setMsg(msgInfo, "kc already deleted what %s left (reset or gc), so there's no cleanup bonus", ch.ID)
			return m, nil
		}
		return m, m.cleanCheck(ch)
	case "d":
		m.openDocs(ch)
	case "L":
		m.logs[ch.ID] = nil
		m.refreshDetail(false)
	}
	return m, nil
}

// nextCategory moves the cursor to the first challenge of the next (dir > 0)
// or previous (dir < 0) category.
func (m *model) nextCategory(dir int) {
	cur := m.headerOf(m.cursor)
	// Find the next header in the given direction.
	target := -1
	for i := cur + dir; i >= 0 && i < len(m.rows); i += dir {
		if m.rows[i].header != "" {
			target = i
			break
		}
	}
	if target < 0 {
		if dir < 0 {
			m.jump(false) // already in the first category: go to its top
		}
		return
	}
	if target+1 < len(m.rows) {
		m.selectRow(target + 1)
	}
}

func (m *model) hasWorkspace(ch *challenge.Challenge) bool {
	_, err := os.Stat(m.r.Workspace(ch))
	return err == nil
}

// randomPick moves the cursor to a random challenge in the list. It prefers
// the ones you can start now: not done, not locked and available on the
// cluster.
func (m *model) randomPick() {
	var ready, others []int
	for i, r := range m.rows {
		if r.ch == nil || r.task > 0 || i == m.cursor {
			continue
		}
		if !m.prog[r.ch.ID].Done() && len(m.locked(r.ch)) == 0 && len(m.missing(r.ch)) == 0 {
			ready = append(ready, i)
		} else {
			others = append(others, i)
		}
	}
	pool := ready
	if len(pool) == 0 {
		pool = others
	}
	if len(pool) == 0 {
		m.setMsg(msgInfo, "there's nothing else to pick in this list")
		return
	}
	m.selectRow(pool[rand.IntN(len(pool))])
	m.setMsg(msgInfo, "picked %s at random, press a again for another one", m.rows[m.cursor].ch.ID)
}

package tui

// Key handling for the list, detail and filter.

import (
	"math/rand/v2"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/theme"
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

// pending is a key waiting for a second press on a challenge, such as r
// twice to reset. The zero value means nothing is waiting.
type pending struct{ key, id string }

// handleKey routes a key press: tabs first, then the list, then the actions
// on the selected challenge.
func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	// A confirmation lasts one key press.
	prev := m.confirm
	m.confirm = pending{}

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
	if cmd, ok := m.listKey(key); ok {
		return m, cmd
	}
	ch := m.selected()
	if ch == nil {
		return m, nil
	}
	return m, m.challengeKey(key, ch, prev)
}

// listKey handles the keys that move around the list or change what it
// shows. It reports whether key was one of them.
func (m *model) listKey(key string) (tea.Cmd, bool) {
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
	case "D":
		m.dailyKey()
	case "n":
		return m.openNodes(), true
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
		return m.filter.Focus(), true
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
	default:
		return nil, false
	}
	return nil, true
}

// challengeKey handles the actions on the selected challenge ch. prev is the
// key that was waiting for a second press, if any.
func (m *model) challengeKey(key string, ch *challenge.Challenge, prev pending) tea.Cmd {
	// Operations that touch the cluster run one at a time.
	switch key {
	case "enter", "s", "v", "r", "c", "E":
		if m.busy != "" {
			return nil
		}
	}
	switch key {
	case "E":
		return m.endExamKey(prev)
	case "enter", "s":
		return m.startKey(ch, prev)
	case "!":
		if lk := m.locked(ch); len(lk) > 0 {
			m.confirm = pending{"!", ch.ID}
			m.setMsg(msgInfo, "lock bypassed for %s, press s to start", ch.ID)
		}
	case "v":
		return m.verify(ch)
	case "t":
		if !m.hasWorkspace(ch) {
			m.setMsg(msgError, "start the challenge first (s)")
			return nil
		}
		return m.openTerm(ch)
	case "h":
		m.hintKey(ch, prev)
	case "S":
		m.solutionKey(ch, prev)
	case "r":
		return m.resetKey(ch, prev)
	case "c":
		if p := m.prog[ch.ID]; p.CleanedByKC && p.CleanedAt == nil {
			m.setMsg(msgInfo, "kc already deleted what %s left (reset or gc), so there's no cleanup bonus", ch.ID)
			return nil
		}
		return m.cleanCheck(ch)
	case "d":
		m.openDocs(ch)
	case "m":
		return m.openNotes(ch)
	case "L":
		m.logs[ch.ID] = nil
		m.refreshDetail(false)
	}
	return nil
}

// startKey starts ch. Only one challenge is in progress at a time: starting
// another one gives up on the active one, which resets it, so that takes a
// second s. The active one itself is already set up: s only says so.
func (m *model) startKey(ch *challenge.Challenge, prev pending) tea.Cmd {
	if m.inExam(ch.ID) {
		m.setMsg(msgInfo, "%s is part of the exam and already set up: t opens its shell, v verifies, r starts it over", ch.ID)
		return nil
	}
	if miss := m.missing(ch); len(miss) > 0 {
		m.setMsg(msgError, "your cluster lacks: %s (kc doctor)", strings.Join(miss, ", "))
		return nil
	}
	// The lock is bypassed by ! just before, or by the second s that
	// confirms giving up the active one (the first s got past this check).
	bypassed := prev == pending{"!", ch.ID} || prev == pending{"s", ch.ID}
	if lk := m.locked(ch); len(lk) > 0 && !bypassed {
		m.setMsg(msgError, "locked, complete %s first (or press ! then s to start anyway)", strings.Join(lk, ", "))
		return nil
	}
	active, err := m.r.Store.Active()
	if err != nil {
		m.setMsg(msgError, "%v", err)
		return nil
	}
	if active == "" {
		return m.start(ch, nil)
	}
	if active == ch.ID {
		m.setMsg(msgInfo, "you're already doing %s: t opens the shell, v verifies (r resets it to start over)", ch.ID)
		return nil
	}
	if prev != (pending{"s", ch.ID}) {
		m.confirm = pending{"s", ch.ID}
		m.setMsg(msgError, "%s is in progress. Press s again to give up on it (reset) and start %s", active, ch.ID)
		return nil
	}
	activeCh, ok := m.r.Catalog.Get(active)
	if !ok { // no longer in the catalog
		if err := m.r.Store.ClearActive(active); err != nil {
			m.setMsg(msgError, "%v", err)
			return nil
		}
		activeCh = nil
	}
	return m.start(ch, activeCh)
}

// hintKey reveals the next hint. Before completion it costs points, so it
// takes a second press.
func (m *model) hintKey(ch *challenge.Challenge, prev pending) {
	if len(ch.Hints) == 0 {
		m.setMsg(msgInfo, "no hints for this one")
		return
	}
	p := m.prog[ch.ID]
	if p.HintsUsed >= len(ch.Hints) {
		m.setMsg(msgInfo, "all hints revealed")
		return
	}
	if !p.Done() && prev != (pending{"h", ch.ID}) {
		m.confirm = pending{"h", ch.ID}
		hk := "h"
		if m.termOpen() {
			hk = termKeyHint
		}
		m.setMsg(msgInfo, "a hint costs 15%% of the points. Press %s again to reveal it", hk)
		return
	}
	if err := m.r.Store.UseHint(ch.ID, p.HintsUsed+1); err != nil {
		m.setMsg(msgError, "%v", err)
		return
	}
	m.reload()
	m.refreshDetail(false)
	m.detail.GotoBottom()
}

// solutionKey shows or hides the solution. Before completion, showing it
// costs points, so it takes a second press.
func (m *model) solutionKey(ch *challenge.Challenge, prev pending) {
	if m.solution[ch.ID] {
		m.solution[ch.ID] = false
		m.refreshDetail(false)
		return
	}
	p := m.prog[ch.ID]
	if !p.Done() {
		if prev != (pending{"S", ch.ID}) {
			m.confirm = pending{"S", ch.ID}
			m.setMsg(msgError, "the solution drops this challenge to 20%% of the points. Press S again to see it")
			return
		}
		if err := m.r.Store.ViewSolution(ch.ID); err != nil {
			m.setMsg(msgError, "%v", err)
			return
		}
	}
	m.solution[ch.ID] = true
	m.reload()
	m.refreshDetail(false)
	m.detail.GotoBottom()
}

// resetKey asks for a second r, then starts the active challenge over or,
// on any other one, deletes what it left.
func (m *model) resetKey(ch *challenge.Challenge, prev pending) tea.Cmd {
	active, err := m.r.Store.Active()
	if err != nil {
		m.setMsg(msgError, "%v", err)
		return nil
	}
	current := active == ch.ID || m.inExam(ch.ID)
	if prev != (pending{"r", ch.ID}) {
		m.confirm = pending{"r", ch.ID}
		if current {
			m.setMsg(msgError, "press r again to start %s over: what it created is deleted and set up again (your files stay)", ch.ID)
		} else {
			m.setMsg(msgError, "press r again to delete %s and everything the challenge created", resetTarget(ch))
		}
		return nil
	}
	if current {
		return m.startOver(ch)
	}
	return m.reset(ch)
}

// endExamKey grades the running exam and resets its challenges, after a
// second E.
func (m *model) endExamKey(prev pending) tea.Cmd {
	if !m.examOn {
		m.setMsg(msgInfo, "no exam is running (kc exam start)")
		return nil
	}
	if prev != (pending{key: "E"}) {
		m.confirm = pending{key: "E"}
		m.setMsg(msgError, "press E again to grade the exam now and reset its %d challenges", len(m.exam.Challenges))
		return nil
	}
	return m.endExam()
}

// dailyKey moves the cursor to today's challenge.
func (m *model) dailyKey() {
	switch {
	case m.daily == nil && !m.envLoaded:
		m.setMsg(msgInfo, "today's challenge is picked once kc reaches the cluster")
	case m.daily == nil:
		m.setMsg(msgInfo, "nothing left to pick for today with your filters and this cluster")
	default:
		m.selectID(m.daily.ID)
		if ch := m.selected(); ch == nil || ch.ID != m.daily.ID {
			m.setMsg(msgInfo, "today's challenge, %s, is hidden by the filters or the search (F, esc)", m.daily.ID)
			return
		}
		m.setMsg(msgInfo, theme.IconDaily+" today's challenge: %s", m.daily.ID)
	}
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

package tui

// Time per challenge: kc counts the time a challenge's shell is on screen,
// with no window over it. Hidden shells, other tabs, open windows and time
// while kc isn't running don't count.

import (
	"time"
)

const (
	// timerFlush is how much counted time is kept in memory before it's
	// saved. Quitting saves the rest; a killed kc loses at most this much.
	timerFlush = 30 * time.Second
	// timerMaxGap is the longest gap between two updates that still counts.
	// The TUI ticks every second while counting, so a longer gap means the
	// machine was asleep or kc was stopped (ctrl+z).
	timerMaxGap = 30 * time.Second
)

// timer counts the time spent in a challenge's shell.
type timer struct {
	id      string        // challenge being timed, "" when nothing is
	last    time.Time     // when the time up to now was last counted
	pending time.Duration // counted and not saved yet
}

// timedID is the challenge whose time counts now: the one whose shell is on
// screen with no window over it, or "".
func (m *model) timedID() string {
	if !m.termOpen() || m.docs != nil || m.nodes != nil || m.filters != nil || m.notes != nil {
		return ""
	}
	return m.term.id
}

// countTime adds the time since the last call to the challenge being timed,
// then starts timing whatever is on screen now. Update calls it before and
// after handling each message.
func (m *model) countTime(now time.Time) {
	t := &m.timer
	if t.id != "" {
		if d := now.Sub(t.last); d > 0 && d <= timerMaxGap {
			t.pending += d
		}
	}
	id := m.timedID()
	if id != t.id || t.pending >= timerFlush {
		m.saveTime()
	}
	if id != t.id {
		t.pending = 0 // under a second left from the previous challenge
	}
	t.id, t.last = id, now
}

// saveTime stores the whole seconds counted so far.
func (m *model) saveTime() {
	t := &m.timer
	secs := int(t.pending / time.Second)
	if t.id == "" || secs == 0 {
		return
	}
	if err := m.r.Store.AddTime(t.id, secs); err != nil {
		m.setMsg(msgError, "%v", err)
		return
	}
	t.pending -= time.Duration(secs) * time.Second
	p := m.prog[t.id]
	p.ChallengeID = t.id
	p.SecondsSpent += secs
	m.prog[t.id] = p
}

// stopTimer saves the time counted so far, for when the TUI exits.
func (m *model) stopTimer() {
	m.countTime(time.Now())
	m.saveTime()
	m.timer = timer{}
}

// spent is the time spent on challenge id, counting what isn't saved yet.
func (m *model) spent(id string) int {
	secs := m.prog[id].SecondsSpent
	if m.timer.id == id {
		secs += int(m.timer.pending / time.Second)
	}
	return secs
}

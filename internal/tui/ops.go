package tui

// Long cluster operations, run in the background as tea.Cmds.

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/verify"
)

// runOp marks the model busy and runs op in the background. The spinner
// only ticks while an operation runs.
func (m *model) runOp(label, id string, op func() tea.Msg) tea.Cmd {
	m.busy, m.busyID = label, id
	return tea.Batch(m.spin.Tick, op)
}

// opKind names a long operation, in the "<op> failed" message too.
type opKind string

const (
	opStart     opKind = "start"
	opStartOver opKind = "start over"
	opReset     opKind = "reset"
)

// logTo returns a runner.Log that appends each line to logs.
func logTo(logs *[]string) runner.Log {
	return func(f string, a ...any) { *logs = append(*logs, fmt.Sprintf(f, a...)) }
}

// start sets up ch. If prev is not nil, it resets prev first. prev is the
// active challenge, which may be ch itself.
func (m *model) start(ch, prev *challenge.Challenge) tea.Cmd {
	label := "setting up " + ch.ID
	if prev != nil {
		label = "resetting " + prev.ID + ", then setting up " + ch.ID
	}
	return m.runOp(label, ch.ID, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var logs []string
		log := logTo(&logs)
		if prev != nil {
			log("resetting %s", prev.ID)
			if err := m.r.Reset(ctx, prev, false, log); err != nil {
				return opMsg{op: opStart, id: ch.ID, err: fmt.Errorf("resetting %s: %w", prev.ID, err), logs: logs}
			}
		}
		err := m.r.Start(ctx, ch, log)
		return opMsg{op: opStart, id: ch.ID, err: err, logs: logs}
	})
}

// startOver resets the challenge in progress and sets it up again: same
// challenge, fresh state.
func (m *model) startOver(ch *challenge.Challenge) tea.Cmd {
	return m.runOp("starting "+ch.ID+" over", ch.ID, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var logs []string
		log := logTo(&logs)
		err := m.r.StartOver(ctx, ch, log)
		return opMsg{op: opStartOver, id: ch.ID, err: err, logs: logs}
	})
}

func (m *model) reset(ch *challenge.Challenge) tea.Cmd {
	return m.runOp("resetting "+ch.ID, ch.ID, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var logs []string
		err := m.r.Reset(ctx, ch, false, logTo(&logs))
		return opMsg{op: opReset, id: ch.ID, err: err, logs: logs}
	})
}

// verify checks ch.
func (m *model) verify(ch *challenge.Challenge) tea.Cmd {
	return m.runOp("verifying "+ch.ID, ch.ID, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		res, err := m.r.Verify(ctx, ch, verify.Options{NoWait: true})
		return verifyMsg{id: ch.ID, res: res, err: err}
	})
}

func (m *model) cleanCheck(ch *challenge.Challenge) tea.Cmd {
	return m.runOp("checking cleanup of "+ch.ID, ch.ID, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		rep, awarded, err := m.r.VerifyCleanup(ctx, ch)
		return cleanMsg{id: ch.ID, rep: rep, awarded: awarded, err: err}
	})
}

// examDoneMsg is the end of the exam: its score line, or why grading failed.
type examDoneMsg struct {
	score string
	err   error
}

// endExam grades the running exam and resets its challenges.
func (m *model) endExam() tea.Cmd {
	e := m.exam
	return m.runOp("grading the exam, then resetting its challenges", "", func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		res, err := m.r.GradeExam(ctx, e)
		if err != nil {
			return examDoneMsg{err: err}
		}
		var errs []error
		for _, t := range res.Tasks {
			errs = append(errs, m.r.Reset(ctx, t.Challenge, false, nil))
		}
		pct := 0
		if res.MaxScore > 0 {
			pct = res.Score * 100 / res.MaxScore
		}
		score := fmt.Sprintf("score %d/%d (%d%%), %d of %d tasks", res.Score, res.MaxScore, pct, res.Passed, len(res.Tasks))
		return examDoneMsg{score: score, err: errors.Join(errs...)}
	})
}

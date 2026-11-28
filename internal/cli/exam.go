package cli

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/theme"
	"github.com/m0r4a/kubecracked/internal/tui"
)

// examOptions are the flags of `kc exam start`.
type examOptions struct {
	count, minD, maxD, minutes int
	tag                        string
	giveUp, noTUI              bool
}

// examCmd is `kc exam`: a set of random challenges, all set up at once like a
// certification exam, to solve before a deadline. `kc exam end` grades them.
func examCmd(app **App) *cobra.Command {
	exam := &cobra.Command{
		Use:   "exam",
		Short: "Timed exam: random challenges to solve before a deadline",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return examStatus(*app)
		},
	}

	var o examOptions
	start := &cobra.Command{
		Use:   "start",
		Short: "Set up a new exam",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return startExam(*app, o)
		},
	}
	start.Flags().IntVarP(&o.count, "count", "n", 5, "number of challenges")
	start.Flags().StringVar(&o.tag, "tag", "", "only challenges with this tag (cka, ckad, cks)")
	start.Flags().IntVar(&o.minD, "min", 1, "minimum difficulty")
	start.Flags().IntVar(&o.maxD, "max", 6, "maximum difficulty")
	start.Flags().IntVar(&o.minutes, "minutes", 0, "time limit (default 12 minutes per task)")
	start.Flags().BoolVar(&o.giveUp, "give-up", false, "reset the challenge in progress first")
	start.Flags().BoolVar(&o.noTUI, "no-tui", false, "don't open the TUI once the exam is set up")

	var keep bool
	end := &cobra.Command{
		Use:   "end",
		Short: "Grade the running exam and reset its challenges",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return endExam(*app, keep)
		},
	}
	end.Flags().BoolVar(&keep, "keep", false, "don't reset the exam's challenges")

	exam.AddCommand(start, end)
	return exam
}

// startExam picks the exam's challenges, sets them all up and starts the
// clock.
func startExam(a *App, o examOptions) error {
	if _, running, err := a.Store.CurrentExam(); err != nil {
		return err
	} else if running {
		return errors.New("an exam is already running: kc exam end grades it")
	}
	if o.tag != "" && !slices.Contains(challenge.KnownTags, o.tag) {
		return fmt.Errorf("unknown tag %q (known: %v)", o.tag, challenge.KnownTags)
	}
	r, err := a.Runner()
	if err != nil {
		return err
	}
	prog, err := a.Store.All()
	if err != nil {
		return err
	}
	env, err := probe(r)
	if err != nil {
		return err
	}
	minutes := o.minutes
	if minutes <= 0 {
		minutes = 12 * o.count
	}
	picked := pickExam(a.Catalog.Challenges, prog, env, o.tag, o.minD, o.maxD, o.count)
	if len(picked) < o.count {
		return fmt.Errorf("only %d challenges match (tag, levels and this cluster): lower --count or widen the range", len(picked))
	}
	ctx, cancel := signalCtx(15 * time.Minute)
	defer cancel()
	if err := giveUpActive(ctx, r, picked[0], o.giveUp); err != nil {
		return err
	}
	var ids []string
	for i, ch := range picked {
		lipgloss.Println(theme.Accent.Render(fmt.Sprintf("setting up %d/%d", i+1, len(picked))))
		if err := r.Reset(ctx, ch, false, nil); err != nil {
			return err
		}
		if err := r.Start(ctx, ch, stepLog); err != nil {
			return fmt.Errorf("%s: %w", ch.ID, err)
		}
		ids = append(ids, ch.ID)
	}
	// Every task is set up; none is "the" challenge in progress.
	if err := a.Store.ClearActive(ids[len(ids)-1]); err != nil {
		return err
	}
	if _, err := a.Store.StartExam(ids, time.Now().Add(time.Duration(minutes)*time.Minute)); err != nil {
		return err
	}
	lipgloss.Println(theme.Ok.Render(fmt.Sprintf("\n%s exam started: %d tasks, %d minutes", theme.IconPass, len(ids), minutes)))
	if o.noTUI || !term.IsTerminal(os.Stdout.Fd()) {
		return examStatus(a)
	}
	// The TUI lists only the exam's challenges, with the countdown.
	return openTUI(a, tui.Options{})
}

// endExam grades the running exam and, unless keep, resets its challenges.
func endExam(a *App, keep bool) error {
	e, running, err := a.Store.CurrentExam()
	if err != nil {
		return err
	}
	if !running {
		return errors.New("no exam is running: kc exam start")
	}
	r, err := a.Runner()
	if err != nil {
		return err
	}
	ctx, cancel := signalCtx(15 * time.Minute)
	defer cancel()
	over := time.Since(e.Deadline)
	res, err := r.GradeExam(ctx, e)
	for _, t := range res.Tasks {
		mark := theme.Bad.Render(theme.IconFail)
		if t.Passed {
			mark = theme.Ok.Render(theme.IconPass)
		}
		lipgloss.Printf("  %s %-14s %s %s\n", mark, t.Challenge.ID, theme.Difficulty(t.Challenge.Difficulty), t.Challenge.Title)
	}
	if err != nil {
		return err
	}
	lipgloss.Println(theme.Title.Render("\n" + examScore(res)))
	if over > 0 {
		lipgloss.Println(theme.Warning.Render(fmt.Sprintf("ended %s after the deadline", over.Round(time.Second))))
	}
	if keep {
		return nil
	}
	lipgloss.Println(theme.Dim.Render("\nresetting the exam's challenges (kc exam end --keep skips this)"))
	for i, id := range e.Challenges {
		ch, ok := a.Catalog.Get(id)
		if !ok {
			continue
		}
		lipgloss.Println(theme.Accent.Render(fmt.Sprintf("resetting %d/%d %s", i+1, len(e.Challenges), id)))
		if err := r.Reset(ctx, ch, false, nil); err != nil {
			lipgloss.Println(theme.Bad.Render("  " + theme.IconFail + " reset " + id + ": " + err.Error()))
		}
	}
	lipgloss.Println(theme.Dim.Render("the exam's challenges were reset"))
	return nil
}

// examScore is the one-line summary of a graded exam.
func examScore(res runner.ExamResult) string {
	pct := 0
	if res.MaxScore > 0 {
		pct = res.Score * 100 / res.MaxScore
	}
	return fmt.Sprintf("score %d/%d (%d%%), %d of %d tasks", res.Score, res.MaxScore, pct, res.Passed, len(res.Tasks))
}

// examStatus prints the running exam: time left and its tasks.
func examStatus(a *App) error {
	e, running, err := a.Store.CurrentExam()
	if err != nil {
		return err
	}
	if !running {
		lipgloss.Println(theme.Dim.Render("no exam is running: kc exam start [--count 5] [--tag cka] [--min 1] [--max 6] [--minutes 60]"))
		return nil
	}
	left := time.Until(e.Deadline).Round(time.Second)
	if left > 0 {
		lipgloss.Println(theme.Accent.Render(fmt.Sprintf("%s left", left)) + theme.Dim.Render(" (until "+e.Deadline.Format("15:04")+")"))
	} else {
		lipgloss.Println(theme.Warning.Render(fmt.Sprintf("time's up %s ago: kc exam end", (-left).Round(time.Minute))))
	}
	for i, id := range e.Challenges {
		ch, ok := a.Catalog.Get(id)
		if !ok {
			continue
		}
		lipgloss.Printf("  %d. %-14s %s %s  %s\n", i+1, id, theme.Difficulty(ch.Difficulty), ch.Title, theme.Dim.Render(fmt.Sprintf("%d pts", ch.Points())))
	}
	lipgloss.Println(theme.Dim.Render("\nkc opens the exam in the TUI (the list shows only its tasks, E ends it); or kc show <id>, kc verify <id>, kc exam end"))
	return nil
}

// pickExam picks count random challenges matching tag and the difficulty
// range that the cluster can run. Node challenges are left out (they break
// nodes and must run alone), and so are challenges with tasks (one verify
// can't grade them). Challenges you haven't completed come first.
func pickExam(all []*challenge.Challenge, prog map[string]store.Progress, env kube.Env, tag string, minD, maxD, count int) []*challenge.Challenge {
	var fresh, done []*challenge.Challenge
	for _, ch := range all {
		if tag != "" && !slices.Contains(ch.Tags, tag) {
			continue
		}
		if ch.Difficulty < minD || ch.Difficulty > maxD {
			continue
		}
		if len(env.Missing(ch.Requires)) > 0 {
			continue
		}
		if slices.Contains(ch.Requires, challenge.ReqNodeAccess) || slices.Contains(ch.Requires, challenge.ReqNodeChanges) {
			continue
		}
		// Grading verifies once, so a challenge with tasks would pass on its
		// first task alone (and set up the next one).
		if len(ch.Tasks) > 0 {
			continue
		}
		if prog[ch.ID].Done() {
			done = append(done, ch)
		} else {
			fresh = append(fresh, ch)
		}
	}
	rand.Shuffle(len(fresh), func(i, j int) { fresh[i], fresh[j] = fresh[j], fresh[i] })
	rand.Shuffle(len(done), func(i, j int) { done[i], done[j] = done[j], done[i] })
	return slices.Concat(fresh, done)[:min(count, len(fresh)+len(done))]
}

package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

// inProgress lists the challenges being worked on: the active one, or the
// running exam's challenges (an exam sets them all up, none is active).
func (a *App) inProgress() ([]string, error) {
	e, running, err := a.Store.CurrentExam()
	if err != nil {
		return nil, err
	}
	if running {
		return e.Challenges, nil
	}
	active, err := a.Store.Active()
	if err != nil || active == "" {
		return nil, err
	}
	return []string{active}, nil
}

// argOrActive returns the challenge named by args, or the one in progress
// when args is empty.
func (a *App) argOrActive(args []string) (*challenge.Challenge, error) {
	if len(args) > 0 {
		return a.Challenge(args[0])
	}
	ids, err := a.inProgress()
	if err != nil {
		return nil, err
	}
	switch len(ids) {
	case 0:
		return nil, errors.New("no challenge is in progress: pass an id, or start one with kc start <id>")
	case 1:
		return a.Challenge(ids[0])
	}
	return nil, fmt.Errorf("an exam is running: pass one of its ids (%s)", strings.Join(ids, " "))
}

// notInProgress explains why a command that works on the challenge in
// progress refuses ch, or returns nil when ch is in progress.
func (a *App) notInProgress(cmd string, ch *challenge.Challenge) error {
	ids, err := a.inProgress()
	if err != nil || slices.Contains(ids, ch.ID) {
		return err
	}
	switch len(ids) {
	case 0:
		return fmt.Errorf("%s isn't in progress: start it first (kc start %s)", ch.ID, ch.ID)
	case 1:
		return fmt.Errorf("%s isn't in progress, %s is: kc %s works on the challenge in progress (kc start %s --give-up switches)",
			ch.ID, ids[0], cmd, ch.ID)
	}
	return fmt.Errorf("%s isn't part of the running exam (%s)", ch.ID, strings.Join(ids, " "))
}

// withChallenge runs fn on the challenge named by the first argument, or on
// the one in progress when there's none.
func withChallenge(app **App, fn func(a *App, ch *challenge.Challenge) error) func(*cobra.Command, []string) error {
	return func(_ *cobra.Command, args []string) error {
		a := *app
		ch, err := a.argOrActive(args)
		if err != nil {
			return err
		}
		return fn(a, ch)
	}
}

// withInProgress is withChallenge for commands that only make sense on the
// challenge in progress (verify, hint): it refuses any other one.
func withInProgress(app **App, name string, fn func(a *App, ch *challenge.Challenge) error) func(*cobra.Command, []string) error {
	return withChallenge(app, func(a *App, ch *challenge.Challenge) error {
		if err := a.notInProgress(name, ch); err != nil {
			return err
		}
		return fn(a, ch)
	})
}

// exactArgs is cobra.ExactArgs, but the error shows the usage: "accepts 1
// arg(s), received 0" alone doesn't say what to pass.
func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return fmt.Errorf("%s needs %d argument(s)\n\n%s", cmd.CommandPath(), n, cmd.UsageString())
		}
		return nil
	}
}

package cli

import (
	"errors"
	"testing"

	"github.com/m0r4a/kubecracked/internal/runner"
	"github.com/m0r4a/kubecracked/internal/verify"
)

func TestTestOutcome(t *testing.T) {
	pass := verify.Report{Results: []verify.CheckResult{{Name: "a", Passed: true}}}
	fail := verify.Report{Results: []verify.CheckResult{{Name: "a"}}}
	cases := []struct {
		name string
		mode runner.TestMode
		rep  verify.Report
		err  error
		ok   bool
	}{
		{"solve passes", runner.TestSolve, pass, nil, true},
		{"solve fails", runner.TestSolve, fail, nil, false},
		{"setup error", runner.TestSolve, pass, errors.New("boom"), false},
		{"negative fails as it should", runner.TestNegative, fail, nil, true},
		{"negative passes unsolved", runner.TestNegative, pass, nil, false},
		{"sabotage fails as it should", runner.TestSabotage, fail, nil, true},
		{"sabotage passes", runner.TestSabotage, pass, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if ok, why := testOutcome(c.mode, c.rep, c.err); ok != c.ok {
				t.Errorf("testOutcome() = %v (%q); want %v", ok, why, c.ok)
			}
		})
	}
}

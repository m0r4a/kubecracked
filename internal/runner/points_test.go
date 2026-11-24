package runner

import (
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
)

func TestPoints(t *testing.T) {
	ch := &challenge.Challenge{Difficulty: 5} // 50 points
	cases := []struct {
		hints  int
		viewed bool
		want   int
	}{
		{0, false, 50},
		{1, false, 43}, // 85%
		{2, false, 35}, // 70%
		{4, false, 20}, // 40%, the floor
		{9, false, 20},
		{0, true, 10}, // 20% once the solution was viewed
		{3, true, 10},
	}
	for _, c := range cases {
		p := store.Progress{HintsUsed: c.hints, SolutionViewed: c.viewed}
		if got := Points(ch, p); got != c.want {
			t.Errorf("%d hints, solution viewed %v: Points() = %d; want %d", c.hints, c.viewed, got, c.want)
		}
	}
	if got := Points(&challenge.Challenge{Difficulty: 1}, store.Progress{SolutionViewed: true}); got != 2 {
		t.Errorf("difficulty 1 with the solution: Points() = %d; want 2", got)
	}
	if got := CleanupBonus(ch); got != 10 {
		t.Errorf("CleanupBonus() = %d; want 10", got)
	}
}

package runner

import (
	"testing"
	"time"

	"github.com/m0r4a/kubecracked/challenges"
	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
)

func TestPickDaily(t *testing.T) {
	cat, err := challenge.Load(challenges.FS)
	if err != nil {
		t.Fatal(err)
	}
	var hardest *challenge.Challenge // an L6 challenge, marked completed
	for _, ch := range cat.Challenges {
		if ch.Difficulty == 6 {
			hardest = ch
			break
		}
	}
	done := time.Now()
	prog := map[string]store.Progress{hardest.ID: {ChallengeID: hardest.ID, CompletedAt: &done}}

	got := PickDaily(cat, cat.Challenges, prog, "2026-11-27")
	if got == nil || got.Difficulty < 5 || got.Difficulty > 7 {
		t.Fatalf("PickDaily() = %v; want a level 5-7 challenge (around the hardest done, 6)", got)
	}
	if again := PickDaily(cat, cat.Challenges, prog, "2026-11-27"); again != got {
		t.Errorf("PickDaily() twice on one date = %s, then %s; want the same", got.ID, again.ID)
	}
	if fresh := PickDaily(cat, cat.Challenges, nil, "2026-11-27"); fresh.Difficulty > 3 {
		t.Errorf("PickDaily() with no progress = level %d; want 1-3", fresh.Difficulty)
	}
	if none := PickDaily(cat, nil, prog, "2026-11-27"); none != nil {
		t.Errorf("PickDaily() without candidates = %s; want nil", none.ID)
	}
}

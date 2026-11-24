package cli

import (
	"encoding/json"
	"os"
	"time"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/store"
)

// statsJSON is the output of `kc stats --json`.
type statsJSON struct {
	Completed  int             `json:"completed"`
	Total      int             `json:"total"`
	Points     int             `json:"points"`
	MaxPoints  int             `json:"maxPoints"`
	Attempts   int             `json:"attempts"`
	Streak     int             `json:"streak"`
	BestStreak int             `json:"bestStreak"`
	Challenges []challengeJSON `json:"challenges"`
}

// challengeJSON is one challenge and your progress on it.
type challengeJSON struct {
	ID             string     `json:"id"`
	Title          string     `json:"title"`
	Category       string     `json:"category"`
	Resource       string     `json:"resource"`
	Type           string     `json:"type"`
	Difficulty     int        `json:"difficulty"`
	Tags           []string   `json:"tags,omitempty"`
	StartedAt      *time.Time `json:"startedAt,omitempty"`
	CompletedAt    *time.Time `json:"completedAt,omitempty"`
	CleanedAt      *time.Time `json:"cleanedAt,omitempty"`
	HintsUsed      int        `json:"hintsUsed"`
	SolutionViewed bool       `json:"solutionViewed"`
	Points         int        `json:"points"`
	CleanupPoints  int        `json:"cleanupPoints"`
	Attempts       int        `json:"attempts"`
}

func printStatsJSON(cat *challenge.Catalog, prog map[string]store.Progress, st store.Stats) error {
	out := statsJSON{
		Completed: st.Completed, Total: len(cat.Challenges), Points: st.Points,
		Attempts: st.Attempts, Streak: st.Streak, BestStreak: st.BestStreak,
	}
	for _, ch := range cat.Challenges {
		out.MaxPoints += ch.Points()
		p := prog[ch.ID]
		out.Challenges = append(out.Challenges, challengeJSON{
			ID: ch.ID, Title: ch.Title, Category: ch.Category, Resource: ch.Resource, Type: ch.Type,
			Difficulty: ch.Difficulty, Tags: ch.Tags,
			StartedAt: p.StartedAt, CompletedAt: p.CompletedAt, CleanedAt: p.CleanedAt,
			HintsUsed: p.HintsUsed, SolutionViewed: p.SolutionViewed,
			Points: p.Points, CleanupPoints: p.CleanupPoints, Attempts: p.Attempts,
		})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

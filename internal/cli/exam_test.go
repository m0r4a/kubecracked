package cli

import (
	"testing"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/store"
)

func TestPickExam(t *testing.T) {
	all := []*challenge.Challenge{
		{ID: "ok", Difficulty: 3},
		{ID: "tasks", Difficulty: 3, Tasks: []challenge.Task{{Title: "one"}, {Title: "two"}}},
		{ID: "node", Difficulty: 3, Requires: []string{challenge.ReqNodeAccess}},
		{ID: "hard", Difficulty: 9},
		{ID: "missing", Difficulty: 3, Requires: []string{challenge.ReqCilium}},
	}
	env := kube.Env{Has: map[string]bool{challenge.ReqNodeAccess: true}}
	got := pickExam(all, map[string]store.Progress{}, env, "", 1, 6, 5)
	if len(got) != 1 || got[0].ID != "ok" {
		var ids []string
		for _, ch := range got {
			ids = append(ids, ch.ID)
		}
		t.Errorf("pickExam() = %v; want [ok]", ids)
	}
}

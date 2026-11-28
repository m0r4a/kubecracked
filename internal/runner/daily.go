package runner

import (
	"hash/fnv"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/store"
)

// Startable lists the challenges you can start now, in catalog order: not
// completed, not locked, shown by the config filters and available on the
// cluster.
func Startable(cat *challenge.Catalog, cfg config.Config, prog map[string]store.Progress, env kube.Env) []*challenge.Challenge {
	var out []*challenge.Challenge
	for _, ch := range cat.Challenges {
		p := prog[ch.ID]
		if p.Done() || len(LockedBy(ch, prog, cfg.LocksEnabled())) > 0 || !cfg.Filters.Visible(ch, false, env.Missing(ch.Requires)) {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// Daily returns today's challenge (date is YYYY-MM-DD), picking it when
// there's none yet: the challenge in progress if there is one, else a
// startable one around your level (PickDaily). The pick is stored, so it
// stays the same all day, even once it's done. It returns nil when there's
// nothing to pick.
func (r *Runner) Daily(date string, cfg config.Config, env kube.Env) (*challenge.Challenge, error) {
	id, err := r.Store.Daily(date)
	if err != nil {
		return nil, err
	}
	if ch, ok := r.Catalog.Get(id); ok {
		return ch, nil
	}
	prog, err := r.Store.All()
	if err != nil {
		return nil, err
	}
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	// A challenge in progress becomes today's: no new one while it's pending.
	ch, ok := r.Catalog.Get(active)
	if !ok || prog[active].Done() {
		ch = PickDaily(r.Catalog, Startable(r.Catalog, cfg, prog, env), prog, date)
	}
	if ch == nil {
		return nil, nil
	}
	return ch, r.Store.SetDaily(date, ch.ID)
}

// PickDaily picks a candidate around your level (one below to one above the
// hardest challenge you completed, from level 2), the same for everyone with
// the same candidates on the same date.
func PickDaily(cat *challenge.Catalog, candidates []*challenge.Challenge, prog map[string]store.Progress, date string) *challenge.Challenge {
	level := 2
	for id, p := range prog {
		if ch, ok := cat.Get(id); ok && p.Done() {
			level = max(level, ch.Difficulty)
		}
	}
	var near []*challenge.Challenge
	for _, ch := range candidates {
		if ch.Difficulty >= level-1 && ch.Difficulty <= level+1 {
			near = append(near, ch)
		}
	}
	if len(near) == 0 {
		near = candidates
	}
	if len(near) == 0 {
		return nil
	}
	h := fnv.New32a()
	h.Write([]byte(date))
	return near[int(h.Sum32()%uint32(len(near)))]
}

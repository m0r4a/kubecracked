# TODO

Findings from a full read of the code, ordered by priority. Each item says where, why it matters and a suggested fix.
Most are small and self-contained, so they make good first changes for getting to know the codebase.

Legend: 🐞 bug · 🎯 correctness risk · ✨ UX · 🧹 refactor · 🧪 tests/CI · 🔒 security

---

## P1: bugs

None known. The last QA pass (2026-11-23) fixed the cleanup check with nothing to clean, the detail pane
jumping to the top, multiplied watch loops, restarting a started challenge, `exec` checks with `fail: true` passing on
kubectl errors, non-atomic completion and the missing API timeout.

---

## P2: robustness and UX

### ✨ Embedded terminal (`t`): rough edges
`internal/tui/term.go`.
- Nerd Font glyphs (zsh prompts) make the pane's right border shift in kitty. Not reproduced in tmux on 2026-11-24:
  `x/vt` gives the prompt's glyphs (U+F303, U+E0B0, U+E0B4, U+E0B6, all East Asian Width "ambiguous") one cell, like
  lipgloss, and every row of the pane is exactly the screen width. So kitty probably draws them wider than one cell.
  Next step: in kitty, `printf` those glyphs followed by `|` outside kc and see whether the bar moves, before changing
  the renderer.
- Keybindings are provisional (the owner uses a Corne with a Spanish layout); `alt+h`/`alt+q`/`alt+l` shadow zsh
  run-help/push-line/down-case-word (`alt+c` was avoided: fzf's cd widget).

## P3: refactors

None pending. Done on 2026-11-24: versioned migrations (`store.migrations`, `PRAGMA user_version`), `kube.Settings`
instead of package globals, and per-check validation (`Check.problems`).

---

## Tests and CI

- 🧪 Unit tests now cover every package with logic (table in docs/testing.md), including a TUI golden snapshot
  (`internal/tui/testdata/initial.golden`, no cluster). Still thin: `verify/engine.go` check types (they need a
  cluster or a fake `kube.Client`) and TUI key handling beyond the first screen.
- 🧪 **`kc dev test --sabotage`** (done 2026-11-24): deletes a cleanup challenge's namespaces and cleanup
  resources and expects verification to fail. All 8 cleanup challenges pass it. It doesn't cover subtler shortcuts
  (recreating a protected object with the same name), which the UID guards handle per challenge.
- 🧪 **Full regression** (recipe in `docs/testing.md`): last run 2026-11-24 on 297 challenges, all green after
  fixing ops-012 (its setup waited for one CoreDNS replica to break, not both). Timing-sensitive ones to watch: `hpa-004` (metrics-server + HPA sync), `cnp-007` (Hubble ring buffer),
  `pods-027` (preStop timing), `cleanup-007` (long setup), `ops-018` (flapping node), `deploy-018`, `ds-006`,
  `deploy-006` and `deploy-007` (rollouts sampled inside the 30s check cap), `ing-005` (failed once in a parallel
  run, passed on every rerun), `cm-008` and `secret-007` (kubelet volume refresh, up to ~2 minutes).
- 🧪 **CI** (GitHub Actions): `go vet`, `go test`, `kc lint` on every push. Optionally a nightly job that runs
  `just kind-up` + `just dev-test` and `just dev-test-negative`. It takes ~15 minutes and catches API/image drift.

---

## 🔒 Security notes

- 🎯 **`internet` is probed from the host**, not from a Pod (`kube.hasInternet`: HEAD to example.com, 3s). That's
  exact for `helm-004` (the helm CLI downloads the chart on the host) but only a guess for `cnp-003`, whose Pods
  need egress to the internet: a cluster with an egress firewall passes the probe and the challenge still can't
  work. A Pod-based probe would be exact but slow for `kc doctor`; the owner chose to keep the host probe.
- Node safety on real clusters (done 2026-11-24): challenges that label, taint or fill nodes need `node-changes`
  (kind, or `nodeChallenges: true`), and those that assume 2+ workers need `multi-worker`, so neither starts on an
  `existing` cluster by accident.

kc trusts its catalog completely:

- Setup, solution, cleanup and `script` checks run **arbitrary bash** with the user's kubeconfig.

That's fine for the embedded catalog. `files:` paths that escape the workspace are rejected by `Validate`
(`filepath.IsLocal`, since 2026-11-24). If you ever load third-party challenge packs (`--challenges`, a future
"community challenges" feature), also show a warning before running scripts from catalogs you didn't build.

---

## Content

- 📚 **Docs links rot** (gateway-api.sigs.k8s.io moved every guide a day after they were added). `just docs-check`
  (`kc dev docs`) checks them all in seconds: 316 links OK on 2026-11-24. Run it now and then, or in CI.
- 📚 **Field-only challenges**: 27 challenges check no behaviour (no exec, script, can-i or status). Most are quizzes
  (`answer.txt`) or objects with nothing observable within the 30s cap (cj-003, pv-002, vac-001, lease-002,
  podtemplate-001, ns-001). ingclass-001 and sc-001 now dry-run an object without a class, and cj-001/cj-004 run a
  Job from the CronJob.

- 🖥️ **More node challenges**: kubeadm upgrade of a node, joining a node with a new token, a full `/var`
  (without filling the host disk: a small tmpfs), kubelet client certificate rotation. (Expired API server
  certificate, crash-looping CNI agent, etcd restore, CoreDNS, static Pods, crictl, NoExecute taints and Lease
  renewals were added on 2026-11-24 as ops-011..018.)
- 🖥️ **A rogue container found with crictl** doesn't work as a challenge: the kubelet kills any CRI sandbox it
  didn't create within ~100s. A container started with `ctr` in another containerd namespace would survive, but
  `crictl` can't see it either.

## Features (from the roadmap)

See "Gaps and next steps" in `CLAUDE.md` for coverage targets. Product ideas worth considering, roughly by effort:

1. `kc next`: the easiest unlocked, unfinished challenge (the catalog is already sorted by difficulty).
2. Persist the last verification report per challenge (JSON column in `attempts`) so the TUI shows it after a restart.
3. `kc gc`: list/delete every namespace labelled `kubecracked.dev/challenge` plus known `kc-*` cluster objects.
4. Daily challenge (deterministic pick by date) to feed streaks.
5. Learning paths (ordered lists in `categories.yaml`, a "Paths" tab).
6. Timed exam mode with a score report.
7. Personal notes per challenge (SQLite) shown in the detail pane.

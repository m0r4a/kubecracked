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

### ✨ `kc hint` doesn't warn about the cost
The TUI asks before revealing a hint on an unfinished challenge; the CLI reveals it straight away. Consider `--yes`
like `kc solution`.

---

### ✨ Embedded terminal (`t`): rough edges
`internal/tui/term.go`.
- Nerd Font glyphs (zsh prompts) make the pane's right border shift: `x/vt` and the outer terminal disagree on their
  width. Possible fix: draw the cells with `emu.Draw` into a fixed-size `uv` buffer instead of padding `Render()` lines.
- `kc-shell-*` temp dirs leak if kc is killed by a signal (e.g. closing the window) instead of exiting normally.
- `compact()` drops every blank line, which can glue long paragraphs together in long descriptions.
- Keybindings are provisional (the owner uses a Corne with a Spanish layout); `alt+h`/`alt+q`/`alt+l` shadow zsh
  run-help/push-line/down-case-word (`alt+c` was avoided: fzf's cd widget).
- Writing a key to the emulator blocks `Update` if the shell stops reading its input and the PTY buffer fills.

## P3: refactors

| item | where | suggestion |
|---|---|---|
| 🧹 Migrations | `store.Open` | `PRAGMA user_version` + an ordered list of migrations (sketch in docs/maintenance.md) |
| 🧹 Package globals in `kube` | `kube.Kubeconfig`, `kube.Context` | a `kube.Settings` struct passed to `New` and stored on the client; exec helpers become client methods |
| 🧹 Check struct is flat | `challenge.Check` | fine for YAML. If it grows, add a `Validate()` per check type to keep `Challenge.Validate` short |

---

## Tests and CI

- 🧪 **`store` tests**: completion once and the cleanup bonus are covered (`store_test.go`); still missing `streaks()`
  (gaps, today vs yesterday, DST boundary).
- 🧪 **`config` tests**: `Set` is covered (`set_test.go`); still missing `Filters.Allows/Visible` combinations, `Expand`,
  strict decoding errors in `Load`.
- 🧪 **`challenge` tests** with `fstest.MapFS`: duplicate ids, sort order from `categories.yaml`, `Validate` messages.
- 🧪 **`runner.Points`** table test.
- 🧪 **TUI**: `teatest` (v2) golden snapshot of the initial screen with a fake runner. Needs an interface between the
  TUI and `runner` (worth doing as part of the split).
- 🧪 **`kc dev test --sabotage`** for cleanup challenges: apply the solution, then delete and recreate the
  namespace, and expect verification to **fail**. Today nothing proves that the UID guards (`$KC_WORKSPACE/.keep`)
  reject the "delete the namespace" shortcut; a mistake there makes a cleanup challenge trivially solvable.
- 🧪 **Full regression** (recipe in `docs/testing.md`): last run 2026-11-24, all green after fixing pc-003 and
  ops-014. Timing-sensitive ones to watch: `hpa-004` (metrics-server + HPA sync), `cnp-007` (Hubble ring buffer),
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
- `files:` keys are joined to the workspace path without sanitising, so `../../.bashrc` would write outside it
  (`runner.writeWorkspace`).

That's fine for the embedded catalog. If you ever load third-party challenge packs (`--challenges`, a future "community
challenges" feature), at least reject `files:` paths that escape the workspace (`filepath.IsLocal`), and show a
warning before running scripts from catalogs you didn't build.

---

## Content

- 📚 **Docs links rot**: every challenge has `docs:` (checked on 2026-11-23: HTTP 200, anchors present,
  canonical kubernetes.io URLs from the sitemap, no redirect stubs; docs.cilium.io serves JavaScript redirects
  with HTTP 200, so a plain status check isn't enough). It already happened once: a day later every
  gateway-api.sigs.k8s.io guide had moved under `guides/user-guides/` (fixed on 2026-11-24). Nothing re-checks
  them yet. A `kc dev docs` command (or a CI job) that does the same checks would catch moved pages.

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

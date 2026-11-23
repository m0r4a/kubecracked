# TODO

Findings from a full read of the code, ordered by priority. Each item says where, why it matters and a suggested fix.
Most are small and self-contained, so they make good first changes for getting to know the codebase.

Legend: 🐞 bug · 🎯 correctness risk · ✨ UX · 🧹 refactor · 🧪 tests/CI · 🔒 security

---

## P1: bugs

### 🐞 Cleanup check can never pass for challenges with nothing to clean
`verify.Engine.VerifyCleanup` + `Report.Passed()`. A challenge with `namespace: ""` and no `cleanup:` block (`ssr-001`,
`apisvc-001`, `lease-001`, `fs-001`) produces **zero** cleanup checks, and `Report.Passed()` returns false for an empty
report. Pressing `c` says "there are leftovers: 0" and the bonus is unreachable.
**Fix:** in `VerifyCleanup`, if `checks` is empty, return a report with one passing result ("nothing to clean up").
Optionally hide `c` / skip the bonus for those challenges.

### 🐞 The detail pane jumps to the top after every verify (and every 5s in watch mode)
`tui.model.reload()` → `rebuild()` → `refreshDetail(true)` → `GotoTop()`. After verifying, the report is at the
bottom of the pane and the user has to scroll down. In watch mode the scroll position resets every tick while they read.
**Fix:** `rebuild()` should only scroll to the top when the selected challenge changed (compare `prevID` with the new
selection). After a non-silent verify, call `m.detail.GotoBottom()` so the report is visible.

### 🐞 Watch mode can multiply its tick loop
`handleKey` case `"w"` returns a command that emits `watchTick` immediately, and the `watchTick` handler schedules the
next one while `m.watching != ""`. Toggling `w` off and on within 5 seconds leaves the old chain alive plus a new one:
twice the verifications, running concurrently.
**Fix:** add `watchGen int` to the model, increment it on every toggle, carry it in `watchTick{gen}`, and ignore ticks
whose `gen` doesn't match.

### 🐞 Starting an already-started challenge silently undoes the user's work
`runner.Start` re-applies `setup.manifests` and re-runs `setup.script`. For `fix`/`troubleshoot` challenges that
**re-breaks** what the user fixed (e.g. `svc-004` re-applies the wrong selector). Easy to trigger with `enter`/`s` in
the TUI.
**Fix:** in the TUI, ask for confirmation when `Progress.Started()` and the namespace exists ("this re-runs the setup
and may revert your changes"). In the CLI, require `--force` in the same situation. Or split into "start"
(workspace + setup once) and "restart" (reset + start).

### 🎯 `exec` checks with `fail: true` pass on kubectl errors
`verify.Engine.checkExec`. "Must fail" checks (blocked traffic) only look at a non-zero exit code. If `kubectl exec`
itself fails (wrong container name, no exec permission, API hiccup, kubectl missing → exit -1), the check **passes**
even though no traffic test ran.
**Fix:** treat it as an infrastructure error when `r.ExitCode == -1`, or when stderr starts with `error:` /
`Error from server` (kubectl's own messages; busybox wget writes `wget: ...`). Return a failure like "could not run
the test: …" in that case.

### 🎯 Completing a challenge isn't atomic
`store.RecordAttempt` reads progress (`Get`) and then updates it. Two verifications finishing together (a manual `v`
during a silent watch verify; nothing prevents it, see below) can both report `JustCompleted`. The same pattern exists
in `MarkCleaned`.
**Fix:** `UPDATE progress SET completed_at=?, points=? WHERE challenge_id=? AND completed_at IS NULL` and use
`RowsAffected() == 1` as "just completed". Same for `cleaned_at IS NULL`.

### 🐞 An unreachable cluster can hang the TUI header and `kc doctor`
`kube.New` doesn't set `rest.Config.Timeout`, and `Probe` calls `Discovery().ServerVersion()`, which takes no context.
With a dead API server the request can hang for a long time, so the header stays at "connecting…".
**Fix:** `cfg.Timeout = 15 * time.Second` in `kube.New` (it also bounds List/Get calls that ignore context deadlines).

---

## P2: robustness and UX

### ✨ Silent (watch) verifications don't mark the model busy
`tui.model.verify(ch, silent=true)` leaves `busy` empty, so `v`, `r` or `s` can start while it runs. When the silent
one finishes, `verifyMsg` clears `busy` if the IDs match, removing the spinner of the manual operation that's still running.
**Fix:** track the in-flight silent verify separately (`watchInFlight bool`). Skip ticks while it's set, and don't let
it clear `busy`.

### 🎯 Namespace safety: reset deletes whatever `namespace:` says
`runner.Reset` deletes `ch.NS()` and every `cleanup.namespaces` entry. A challenge with `namespace: default` (or
`kube-system`) would delete it.
**Fix:** in `Challenge.Validate`, require namespaces to be `""` or start with `kc-`, and the same for
`cleanup.namespaces`. Consider also refusing to delete namespaces without the `kubecracked.dev/challenge` label.

### 🎯 Error messages from missing tools are useless
`kube.Run` returns `ExitCode: -1` with empty output when the binary doesn't exist. `checkHelm`/`checkExec` then report
`<empty>`.
**Fix:** include `r.Err` in `Result.Output()` when stdout/stderr are empty, or check `exec.LookPath` once at startup
and show a clear message.

### 🎯 Discovery invalidation on every miss
`kube.Client.Resolve` invalidates the whole discovery cache whenever a type isn't found. Watch mode on a challenge
that references a not-yet-existing CRD re-runs full discovery every 5 seconds.
**Fix:** rate-limit invalidation (e.g. at most once every 10s, keeping a `lastInvalidate time.Time`).

### ✨ `Probe` misses the beta default-StorageClass annotation
Only `storageclass.kubernetes.io/is-default-class` is checked. Some older provisioners still set
`storageclass.beta.kubernetes.io/is-default-class`.

### ✨ Clear stale cleanup reports on reset
`opMsg` for `reset` deletes `m.reports[id]` but not `m.cleanups[id]`.

### ✨ The spinner ticks forever
`spin.Tick` keeps waking the program ~10 times a second even when idle. Only start ticking when an operation begins.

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
| 🧹 Split the TUI | `internal/tui/tui.go` (~1,200 lines) | `model.go` (struct, newModel, reload/rebuild), `update.go`, `keys.go`, `commands.go` (async tea.Cmds), `list.go`, `detail.go`, `view.go`, `help.go` |
| 🧹 `store.Get` loads everything | `store.go` | a single-row query; keep `All()` for the dashboard |
| 🧹 Migrations | `store.Open` | `PRAGMA user_version` + an ordered list of migrations (sketch in docs/maintenance.md) |
| 🧹 Package globals in `kube` | `kube.Kubeconfig`, `kube.Context` | a `kube.Settings` struct passed to `New` and stored on the client; exec helpers become client methods |
| 🧹 Dead fields | `Challenge.Order`, `verify.Options.Progress` | remove them, or use `Progress` to stream results in `kc verify` |
| 🧹 Duplicated env | `runner.Env` and `verify.Engine.env` build the same `KC_*` list | one function, e.g. in `challenge` or passed into the engine |
| 🧹 `MainFile` is non-deterministic | `runner.MainFile` iterates a map | sort the keys before picking the "first" file |
| 🧹 Check struct is flat | `challenge.Check` | fine for YAML. If it grows, add a `Validate()` per check type to keep `Challenge.Validate` short |
| 🧹 Status messages use magic ints | `tui.model.msgKind` 0/1/2 | a small `type msgKind int` with named constants |

---

## Tests and CI

- 🧪 **Catalog test in `go test`**: load the *embedded* catalog and run `Lint()` in a unit test, so broken YAML fails
  CI without a cluster. Add a second test that compares the category directories on disk with what `challenges.FS`
  contains, to catch a category missing from `embed.go`.
- 🧪 **`store` tests** with a temp DB: completion is recorded once, points with hints/solution, `MarkCleaned` only after
  completion, `streaks()` (gaps, today vs yesterday, DST boundary).
- 🧪 **`config` tests**: `Set` is covered (`set_test.go`); still missing `Filters.Allows/Visible` combinations, `Expand`,
  strict decoding errors in `Load`.
- 🧪 **`challenge` tests** with `fstest.MapFS`: duplicate ids, sort order from `categories.yaml`, `Validate` messages.
- 🧪 **`runner.Points`** table test.
- 🧪 **TUI**: `teatest` (v2) golden snapshot of the initial screen with a fake runner. Needs an interface between the
  TUI and `runner` (worth doing as part of the split).
- 🧪 **CI** (GitHub Actions): `go vet`, `go test`, `kc lint` on every push. Optionally a nightly job that runs
  `just kind-up` + `just dev-test` and `just dev-test-negative`. It takes ~15 minutes and catches API/image drift.

---

## 🔒 Security notes

kc trusts its catalog completely:

- Setup, solution, cleanup and `script` checks run **arbitrary bash** with the user's kubeconfig.
- `files:` keys are joined to the workspace path without sanitising, so `../../.bashrc` would write outside it
  (`runner.writeWorkspace`).

That's fine for the embedded catalog. If you ever load third-party challenge packs (`--challenges`, a future "community
challenges" feature), at least reject `files:` paths that escape the workspace (`filepath.IsLocal`), and show a
warning before running scripts from catalogs you didn't build.

---

## Features (from the roadmap)

See "Gaps and next steps" in `CLAUDE.md` for coverage targets. Product ideas worth considering, roughly by effort:

1. `kc next`: the easiest unlocked, unfinished challenge (uses `Challenge.Order`).
2. Persist the last verification report per challenge (JSON column in `attempts`) so the TUI shows it after a restart.
3. `kc gc`: list/delete every namespace labelled `kubecracked.dev/challenge` plus known `kc-*` cluster objects.
4. Daily challenge (deterministic pick by date) to feed streaks.
5. Learning paths (ordered lists in `categories.yaml`, a "Paths" tab).
6. Timed exam mode with a score report.
7. Personal notes per challenge (SQLite) shown in the detail pane.

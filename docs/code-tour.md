# Code tour

A walk through the code in reading order, from the leaves (no internal dependencies) up to the front ends. For each
file: what it's for, the important functions, and the details that aren't obvious.

Suggested pace: one package per sitting. `challenge` → `kube` → `verify` → `store` → `runner` → `config` →
`cluster` → `cli` → `tui`.

---

## 1. `internal/challenge`: the data model

### `model.go`

Defines the YAML schema as Go structs. Field names map 1:1 to YAML keys through `json:` tags, because
`sigs.k8s.io/yaml` converts YAML to JSON and then uses `encoding/json`.

- **Constants** for challenge types (`TypeBuild`, `TypeFix`…), requirements (`ReqCilium`…) and check types
  (`CheckResource`, `CheckCanI`…), plus `Known*` slices used by validation.
- **`Challenge`**: one challenge. `Namespace` is a `*string` so we can tell "not set" (→ `kc-<id>`) apart from
  `""` (no namespace). `NS()` resolves it. `Dir` is filled by the loader, not by YAML (`json:"-"`). `Env(workspace)` builds the
  `KC_ID`/`KC_NS`/`KC_WORKSPACE` variables for scripts.
- **`Setup`, `Solution`, `Cleanup`, `ObjectRef`, `HelmRef`**: the optional blocks.
- **`Check`**: a single flat struct for *all* check types. Which fields matter depends on `Type` (empty means
  `resource`). Flat is uglier than one struct per type, but it keeps the YAML simple and the strict decoder still
  catches typos. Note `ObjName`: the object name is `objName` because `name` is the human description of the check.
- **`Assertion`**: path + exactly one operator. Operators are `any` (for `equals`, `contains`…) or pointers (for
  `exists`, `gt`…) so "unset" is distinguishable from `false`/`0`.
- **`NamespaceFor(override, ch)`**: check-level namespace override vs challenge namespace. `namespace: ""` on a
  check means "cluster scope".
- **`Validate()`**: structural lint for one challenge (required fields, known types, per-check-type required
  fields, parsable timeouts, solution present).

### `loader.go`

- **`Load(fsys)`** walks any `fs.FS` (the embedded FS or `os.DirFS`) looking for files named `challenge.yaml`, and
  decodes each with `yaml.UnmarshalStrict`. Strict matters: a typo like `objname:` fails loudly instead of being ignored.
  Duplicate IDs are an error.
- **`categories.yaml`** (the `Index`) gives category titles and the order of categories and resources.
  `sort()` orders challenges by category rank → resource rank → difficulty → id. Unknown categories/resources go last.
- **`Lint()`** = `Validate()` on everything + checks that `prereqs` point to existing IDs.
- **`ExtraFiles(ch)`** returns the challenge's `files/` subdirectory as an `fs.FS` if present (used for Helm charts).

### `markdown.go`

`Challenge.Markdown(hints, solution)` builds the markdown shown in the TUI detail pane and by `kc show`: title,
meta line, description, the first N hints, and optionally the solution. `BodyMarkdown` is the same without the title
and meta line; the TUI's terminal mode uses it under its own one-line header. `SolutionMarkdown` is the solution
section alone, which `kc solution` prints.

---

## 2. `internal/kube`: talking to the cluster

### `client.go`

- **`Settings`** (kubeconfig path and context) are worked out once by `cli.newApp` from flags/config and stored on
  the client (`Client.Settings`). Both client-go *and* the exec helpers use them: `Settings.Kubectl`, `.Helm` and
  `.Bash` add `--context` and export `KUBECONFIG`/`KC_CONTEXT`, so every tool talks to the same cluster.
- **`NewFromClients`** builds a client from existing clients and a fixed REST mapper; tests use it through
  `kube/kubetest` with client-go's fakes.
- **`New(settings)`** uses the standard kubeconfig loading rules (`$KUBECONFIG`, `~/.kube/config`) so kc talks to the same
  cluster as kubectl. It builds three clients: dynamic (for any resource), typed (SubjectAccessReview, discovery,
  nodes…) and a memory-cached discovery client feeding a `DeferredDiscoveryRESTMapper` wrapped in a
  `ShortcutExpander` (so `deploy`, `po`, `netpol` work).
- **`Resolve(resource)`** → `Mapping{GVR, Kind, Namespaced}`. Accepts `pods`, `po`, `deployments.apps`,
  `horizontalpodautoscalers.v2.autoscaling`, `ciliumnetworkpolicies.cilium.io`. On failure it invalidates discovery
  and retries (new CRDs), at most every 10 seconds. A mutex guards the mapper because the TUI may verify while
  probing.
- **`Get` / `List`**: thin wrappers that pick namespaced vs cluster scope from the mapping.
- **`Probe(ctx)`** → `Env`: server version, node count and capabilities. `cilium.io` group → cilium,
  `metrics.k8s.io` group → metrics, any IngressClass → ingress, a default StorageClass → default-storage, an
  Accepted GatewayClass → gateway-api, `helm` on PATH → helm, 2+ nodes without the control-plane label →
  multi-worker, a HEAD to https://example.com (3s, run in parallel) → internet, `enable-service-topology: "true"`
  in `cilium-config` (or a kube-proxy DaemonSet without Cilium) → service-topology, all nodes `kind://` (or
  `nodeChallenges: true`) → node-changes, plus Docker on PATH → node-access. `Env.Missing(reqs)` lists what a challenge needs but the cluster lacks.

### `exec.go`

- **`Run`** executes a command with stdin, extra env and an optional working directory (ignored if it doesn't
  exist; this matters after a reset deleted the workspace). It returns `Result{Stdout, Stderr, ExitCode}` and never
  an error type, so callers just look at the exit code.
- **`Kubectl` / `Helm`** prepend `--context` / `--kube-context` when a context override is set.
- **`Bash`** prepends `bashPrelude`: `set -euo pipefail`, plus `kubectl`/`helm` shell functions that add the context
  flag. That's how challenge scripts honour the override without knowing about it.

---

## 3. `internal/verify`: the engine

The heart of the project, and the piece most worth reading carefully. Full details in [verification.md](verification.md).

### `assert.go`

- **`Extract(obj, path)`** runs a kubectl-style JSONPath (`k8s.io/client-go/util/jsonpath`, with
  `AllowMissingKeys`) and flattens the results into `[]any`. Braces are optional.
- **`Evaluate(obj, a)`** = `Extract` + `EvaluateValues`.
- **`EvaluateValues(vals, a)`** drops nils, then handles `exists`, `each`, and finally delegates to `op`.
- **`op`** implements the operators. Values are compared through `str()` (so `int64(3)`, `float64(3)` and `"3"`
  are all `"3"`). Multiple results are aggregated by `agg()`: one value stays a scalar, several become a list,
  which `joined()` turns into a space-separated string for `equals`/`matches`, and `containsVal()` treats as a list.
- Every failure message starts with the path label so the user knows *what* is wrong. `Assertion.Message` replaces it.

### `engine.go`

- **`Engine{K, Workspace}`**: the kube client plus a function that maps a challenge to its workspace dir (provided
  by the runner, so the engine doesn't depend on runner).
- **`Verify`** runs `ch.Checks`. **`VerifyCleanup`** builds a list of "absent" checks on the fly (namespace,
  `cleanup.resources`, `cleanup.helm`) and appends `cleanup.checks`.
- **`run`** loops over the checks. Each check is retried every 2s until it passes or its timeout expires.
  `Options.MinTimeout` raises timeouts (used by self-tests), and `Options.NoWait` disables retries (interactive use).
  `StopOnFail` and `Progress` are optional.
- **`runOne`** dispatches on `Check.Kind()`, with a 30s context per attempt and a `recover()`, so a bug in one check
  can't crash the TUI.
- **One method per check type**: `checkResource`, `checkCanI`, `checkExec`, `checkHelm`, `checkScript`,
  `checkFile`, `checkAnswer`. Each returns `""` on success or a human-readable reason.

---

## 4. `internal/store`: progress in SQLite

### `store.go`

- Uses `modernc.org/sqlite`, a pure-Go SQLite driver, so the binary needs no CGO. The DB opens with WAL and a busy
  timeout.
- **Schema** (created with `CREATE TABLE IF NOT EXISTS` on every open): `attempts` (one row per verification) and
  `progress` (one row per challenge with started/completed/cleaned timestamps, hints, solution flag, points) and
  `state` (key/value; `active` = the challenge in progress).
  Details in [data-and-config.md](data-and-config.md).
- **`RecordAttempt(id, passed, failed, total, points)`** inserts the attempt. If it passed and the challenge wasn't
  done, it sets `completed_at` and stores the result of the `points` callback, which receives the current
  `Progress` (hints, solution flag). It returns `true` exactly once: when this attempt completed the challenge.
- **`MarkCleaned`** awards the cleanup bonus once, and only after completion, unless **`MarkCleanedByKC`** (called by
  `runner.Reset`) recorded that kc deleted the objects first.
- **`Active` / `SetActive` / `ClearActive`**: the one challenge in progress (`state` table). The runner sets it in
  `Start` and clears it in `Reset` and on a passing `Verify`; the TUI's `s` and `kc start` (`giveUpActive`, with
  `--give-up`) refuse to start another one until the user gives up on it, which resets it.
- **`Stats()`** aggregates totals, per-day completion counts (for the heatmap) and streaks. `streaks()` counts the
  current streak (ending today or yesterday) and the best one.

---

## 5. `internal/runner`: lifecycle and scoring

### `runner.go`

Glues catalog + kube + store + engine. Read this right after the engine.

- **`New`** creates the `verify.Engine` with `r.Workspace` as its workspace function.
- **`Start`** follows the order in [architecture.md](architecture.md#lifecycle-of-a-challenge). The namespace is
  created with `kubectl apply` (idempotent, so starting twice is fine) and labelled `kubecracked.dev/challenge=<id>`.
- **`writeWorkspace`** always rewrites `README.md`, but **never overwrites** existing starter files, so the user's
  work survives a restart.
- **`mainFile`**: the workspace file the guide names when one is part of the solution (`solution.yaml`,
  `answer.txt` or `values.yaml` if declared, else the first starter file by name, else `solution.yaml`).
- **`solutionHeader`** / **`answerHeader`**: the instructions written at the top of a generated `solution.yaml` or an
  empty `answer.txt`. `solution.yaml` is only generated when a `file` check reads it (`checksSolutionFile`).
  Cluster-only challenges get no generated file: the user names their own (`kubectl run ... -o yaml > pod.yaml`).
- **`Steps(ch)`** returns the "How to solve" guide (key + text) shown in the TUI detail pane and by `kc start`. It's
  derived, not configured: always `t` (shell) and `v`. When the challenge declares `files:` or has a `file` check
  on `solution.yaml`, the shell step names that file (it's in the workspace, where the shell opens); otherwise it
  carries a `--dry-run -o yaml` tip for building (troubleshoot and fix challenges say "find what's wrong and fix it"
  instead). To make a manifest mandatory, add a `file` check on `solution.yaml`, never a flag: it
  changes the guide and is actually verified.
- **`Reset`** follows the documented order and collects errors with `errors.Join` instead of stopping at the first.
- **`ApplySolution`** applies `solution.manifests` and runs `solution.script` (self-tests only).
- **`Points` / `CleanupBonus`** hold the scoring rules (see [data-and-config.md](data-and-config.md#scoring)).
- **`Verify`** = engine verify + `store.RecordAttempt`. On failure, `applyTip` adds `VerifyResult.Tip` when objects
  are "not found" but a top-level `.yaml`/`.yml` in the workspace has a `kind:` line (written, never applied); the
  CLI and the TUI print it. **`VerifyCleanup`** = engine cleanup verify + `MarkCleaned`.
- **`SelfTest`**: reset → start → apply solution → verify with long timeouts → reset → check the cleanup really
  cleaned. Its `TestMode` says what happens between start and verify: `TestSolve` applies the solution,
  `TestNegative` does nothing, and `TestSabotage` deletes the challenge's namespaces and cleanup resources (`deleteAll`,
  the part of `Reset` without the cleanup script) and recreates the empty namespace. The last two verify once with
  `NoWait` and expect a failure.
- **Tasks**: `Start` and each unlock run a task's setup through `startTask` (the same `runSetup` as the challenge's
  setup) and store the current task (`store.SetTask`). `Verify` checks only the current task
  (`ChecksFor`); when it passes and isn't the last, it records a non-completing attempt, unlocks the next one and
  returns `VerifyResult.Unlocked`. `solveAndVerify` (dev test) walks every task with its solution, and the report
  names each result "task N: ...". `Reset` goes back to the first task.

---

## 6. `internal/config`: the config file

### `config.go`

- **`Config`**: kubeconfig, context, workspace, database, challengesDir, editor (for `kc config edit`), locks, filters.
  `UnmarshalStrict` again, so typos in the user's config are reported.
- **`Path()`**: `$KC_CONFIG`, else `$XDG_CONFIG_HOME/kubecracked/config.yaml`, else `~/.config/...`.
  **`DataDir()`** is the same for `$XDG_DATA_HOME` (progress DB, kind kubeconfigs).
- **`Expand`** handles `~` and `$VARS` in paths.
- **`Filters.Allows`** (static: difficulty/type/category) and **`Filters.Visible`** (adds completion and
  availability). Both the TUI and `kc list` use them.
- **`EditorCmd`**: config → `$VISUAL` → `$EDITOR` → `vi`. Split on spaces, so `code --wait` works.
- **`Template`** is the commented file written by `kc config init`.

### `set.go`

- **`Keys`** maps every settable dotted key to its type. **A new config field needs an entry here** to be settable.
- **`Set(path, key, value)`**: parse the file (or the template) into a `yaml.Node`, `setPath` walks/creates the
  mappings and replaces the leaf (keeping its line comment), re-encode, `spaceSections`, validate with `Load` on a
  temp file, then atomically rename it over the original.
- `set_test.go` covers creation from the template, each value type, and that rejected values don't modify the file.

---

## 7. `internal/cluster`: the managed kind cluster

### `kind.go`

- **`Options`** (name, kubeconfig path, node image, Cilium version, workers) with `defaults()`.
- **`KubeconfigPath(name)`** → `~/.local/share/kubecracked/kind-<name>.kubeconfig`; **`Context(name)`** →
  `kind-<name>`.
- **`Up`**: tool checks, `kind create cluster --config -` (config generated by `kindConfig`) or `kind export
  kubeconfig`, then Cilium and metrics-server with `helm upgrade --install --repo …`. Every external call passes
  `--kubeconfig/--kube-context` explicitly, so it never depends on the user's current context.
- **`Down`**, **`Exists`** (`kind get clusters`), **`MissingTools`**.

---

## 8. `internal/theme`: look and feel

- **`theme.go`**: the palette (violet/indigo/lavender, green and pink for pass/fail) and reusable styles. `Difficulty(d)`
  draws the 10-cell bar, `Bar` a progress bar, `Heat(n)` one cell of the activity heatmap.
- **`icons.go`**: every icon kc prints, as Nerd Font glyphs (`IconPass`, `IconFail`, `IconLocked`, `IconLogo`…). Use
  these constants instead of literal symbols or emoji; add new ones here, written as `\uXXXX` escapes.
- **`markdown.go`**: a glamour style derived from Dracula with the accents moved to violet/indigo, and
  `Markdown(md, width)` to render.

---

## 9. `internal/cli`: commands

### `app.go`

`App` + `newApp` (described in [architecture.md](architecture.md#startup-and-wiring)). `first(...)` implements the
precedence "flag → env → config → default" in one line per setting.

### `commands.go`

`Execute()` builds the root command and registers the others. Every command has its own function,
`xxxCmd(app **App) *cobra.Command` (`listCmd`, `verifyCmd`, and `nextCmd`, `examCmd`... in their own files). They
get `**App` because the `App` is only built by `PersistentPreRunE`, after the flags are parsed. Patterns worth
knowing:

- `withChallenge(app, fn)` wraps commands taking `<id>`: it looks up the challenge and passes the `App` and the
  challenge to `fn`.
- `signalCtx(timeout)` gives a context cancelled by Ctrl+C (and optionally by a timeout).
- `verify --wait D` sets `MinTimeout` (each check retried for up to D), otherwise `NoWait`.
- `solution` requires `--yes` before completion, because it costs points.
- `doctor` prints `Probe()` results and how many challenges need each requirement.
- `lint` prints problems plus a count per type.
- `start` and the `--start` of `next`/`daily` share `startChallenge` (requirements, give up, setup, the how-to).
- `stats --json` prints `statsJSON` (`stats_json.go`): totals plus every challenge with its progress.

### `pick.go`, `next.go`, `daily.go`, `exam.go`, `gc.go`

- `pick.go`: `App.startable` (not done, not locked, shown by the filters, available on the cluster) and `printPick`.
- `kc next` (`pickNext`): the challenge in progress if there is one; else the easiest startable one of the
  resource you last completed, up to one level above it; else the easiest startable one.
- `kc daily` (`pickDaily`): picks among startable challenges from one level below to one above the hardest you
  completed (level 2 at first), by a hash of the date, and stores the pick (`state` key `daily:<date>`), so it
  doesn't change when you complete it or your filters change.
- `kc exam start` (`pickExam`): random challenges by tag and level, never node challenges (they break nodes and
  must run alone), uncompleted ones first. It resets and starts every task, so they're all set up at once like a
  real exam, then clears the active challenge and stores the exam (`exams` table). `kc exam` shows the time left,
  `kc exam end` verifies every task (a normal verify, so passing ones count as completed), stores the score and
  resets them (`--keep` doesn't).
- `kc gc`: runs the cleanup check (`Engine.VerifyCleanup`, 8 at a time, without awarding the bonus) of the
  challenges that can have left something (`gcCandidates`: started in the progress DB, or their namespace exists;
  a never-started challenge has nothing to clean), lists the dirty ones plus namespaces labelled for ids no longer in the catalog, and after a confirmation
  resets them. The challenge in progress is skipped.

### `config_cmd.go`

`kc config init|path|show|edit|set`. The group has its own `PersistentPreRunE` that only loads the config (leniently),
so it works without a cluster or DB and even with a broken config file. `cfgPath()` honours `--config`.

### `cluster_cmd.go`

`kc cluster up|down|status|env`. `clusterUp(app, opts)` merges flags with the `cluster:` config section and prints
timed progress; it's also called from the root command when the cluster is missing. `confirm()` asks y/N only on a
terminal (non-interactive means "no").

### `dev.go`

`kc dev test`, hidden from `--help`. It creates a **temporary workspace root and DB**, so self-tests never touch
your real progress, then runs `SelfTest` for each target with a semaphore for parallelism. Challenges whose
requirements are missing (or listed in `--skip`) are skipped. `--sabotage` only runs `type: cleanup` challenges.
After each challenge `waitHealthy` calls `kube.Client.Healthy` (API server ready, kc's user allowed `*` on `*`)
for up to 3 minutes; if the cluster stays broken, the remaining challenges aren't started.

`dev_docs.go` is `kc dev docs`: it fetches every `docs:` page once (in parallel), and fails on a status other than
200, a redirect stub (`http-equiv="refresh"`, docs.cilium.io's "You should have been redirected") or a missing
`#anchor` (`hasAnchor` accepts kubernetes.io's unquoted `id=name`). It doesn't need a cluster.

---

## 10. `internal/tui`: the interactive app

Covered in detail in [tui.md](tui.md). The files:

- **`tui.go`**: the model, `newModel`, list building (`rebuild`), layout and `Update`.
- **`keys.go`**: `handleKey` (routes to `listKey` and `challengeKey`, one method per action), the search box and
  category jumps.
- **`ops.go`**: the async operations (start, reset, verify, cleanup check), all through `runOp`.
- **`view.go`**: `View`, the detail pane (`refreshDetail`), the list rows, header, status and key bars.
- **`help.go`**: the help tab text.
- **`term.go`** (+ `term_unix.go`/`term_other.go`): the embedded shell behind `t` (PTY + terminal emulator,
  scrollback). **`term_shell.go`**: starts the user's shell so it uses kc's kubeconfig and context.
- **`stats.go`**: `RenderStats`, the progress dashboard. It's a plain function returning a string, so `kc stats`
  reuses it outside the TUI.

---

## 11. `challenges/` and `cmd/kc`

- **`challenges/embed.go`** embeds `categories.yaml` and every category directory with `//go:embed all:<dir>`.
  `all:` includes files starting with `.` or `_` (the helm chart's `_helpers.tpl` needs it). **A new top-level
  category directory must be added to this list**, or it won't be in the binary.
- **`cmd/kc/main.go`** calls `cli.Execute()` and prints errors in the theme's error style.

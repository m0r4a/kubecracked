# Data, scoring and configuration

## Files on disk

| what | default path | override |
|---|---|---|
| config | `~/.config/kubecracked/config.yaml` | `--config`, `$KC_CONFIG`, `$XDG_CONFIG_HOME` |
| progress DB | `~/.local/share/kubecracked/progress.db` | `--db`, `$KC_DB`, `database:` in config, `$XDG_DATA_HOME` |
| workspaces | `~/kubecracked/workspace/<id>/` | `--workspace`, `$KC_WORKSPACE`, `workspace:` in config |
| catalog | embedded in the binary | `--challenges`, `$KC_CHALLENGES`, `challengesDir:` in config |
| managed cluster kubeconfig | `~/.local/share/kubecracked/kind-<name>.kubeconfig` (kind mode) | `kc cluster up --write-kubeconfig` |
| kubeconfig (existing mode) | kubectl's rules (`$KUBECONFIG`, `~/.kube/config`) | `--kubeconfig`, `kubeconfig:` in config |
| context (existing mode) | kubeconfig's current-context | `--context`, `context:` in config |

**Cluster mode**: `cluster.mode: kind` (default) makes kc use its managed kind cluster and ignore `kubeconfig:` /
`context:`. Passing `--kubeconfig` or `--context` on the command line always switches to existing mode for that run.

**Precedence**: flag → environment variable → config file → default. It's implemented by `first(...)` in
`cli/app.go`.

## SQLite schema

```sql
CREATE TABLE attempts (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  challenge_id  TEXT NOT NULL,
  passed        INTEGER NOT NULL,      -- 0/1
  failed_checks INTEGER NOT NULL,
  total_checks  INTEGER NOT NULL,
  at            TIMESTAMP NOT NULL     -- UTC, second precision
);
CREATE INDEX attempts_challenge ON attempts(challenge_id);

CREATE TABLE progress (
  challenge_id    TEXT PRIMARY KEY,
  started_at      TIMESTAMP,           -- first `start`
  completed_at    TIMESTAMP,           -- first passing verify
  cleaned_at      TIMESTAMP,           -- first passing cleanup check after completion
  hints_used      INTEGER NOT NULL DEFAULT 0,   -- highest hint index revealed
  solution_viewed INTEGER NOT NULL DEFAULT 0,
  points          INTEGER NOT NULL DEFAULT 0,   -- frozen at completion
  cleanup_points  INTEGER NOT NULL DEFAULT 0,
  task            INTEGER NOT NULL DEFAULT 0,    -- migration 2: current task (0-based) of a challenge with tasks
  cleaned_by_kc   INTEGER NOT NULL DEFAULT 0,    -- migration 3: kc reset it after completion, before the bonus
  seconds_spent   INTEGER NOT NULL DEFAULT 0     -- migration 4: time its shell was on screen in the TUI
);

CREATE TABLE state (                   -- small key/value store
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
-- key 'active': the challenge in progress. Set by start; cleared by reset, by a passing
-- verify and by `kc forget`. Only one at a time: starting another one asks to give up
-- on it (TUI: press s twice; CLI: `kc start <id> --give-up`), which resets it.
-- key 'daily:YYYY-MM-DD': the challenge `kc daily` (or the TUI, runner.Daily) picked that day, so it
-- stays the same all day.
-- key 'setting:<name>': values kept between runs (store.Setting), e.g. 'setting:tui.filters', the options
-- checked in the TUI filters window ("status:todo tag:cka config:off").
-- `kc forget --all` (store.ResetAllProgress) empties progress, attempts and exams and every state key
-- except 'setting:*': preferences aren't progress. Notes stay too (they're the user's writing).

CREATE TABLE exams (                   -- migration 1: kc exam
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  started_at  TIMESTAMP NOT NULL,
  deadline    TIMESTAMP NOT NULL,
  ended_at    TIMESTAMP,               -- NULL while the exam runs (at most one does)
  challenges  TEXT NOT NULL,           -- ids, space separated
  passed      TEXT NOT NULL DEFAULT '',-- ids that passed at `kc exam end`
  score       INTEGER NOT NULL DEFAULT 0,
  max_score   INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE notes (                   -- migration 5: the TUI notes window (m)
  challenge_id TEXT PRIMARY KEY,
  body         TEXT NOT NULL,          -- Markdown; saving blank notes deletes the row
  updated_at   TIMESTAMP NOT NULL
);
```

- Timestamps are stored in UTC and converted to local time when read (`tp()`), so dates in the dashboard are local.
- `started_at` is never cleared, so "started and not completed" includes challenges the user gave up on; the
  `state.active` row is what says which one is in progress right now. The UI shows the active one as *in progress*
  and the other started, unfinished ones as *attempted* (TUI list and filter, `kc list`).
- Rows in `progress` are created lazily (`ensure`) by the first start, hint, solution view or passing attempt.
- Every verification adds an `attempts` row, passing or not. `Progress.Attempts` counts them.
- `seconds_spent` grows while the challenge's shell is on screen in the TUI with no window over it
  (`tui/timer.go`). The TUI keeps up to 30s in memory and saves on exit; gaps over 30s between updates (the
  machine asleep) don't count. `kc stats --json` exports it as `secondsSpent`, with the notes as `notes`.
- The schema is applied with `CREATE ... IF NOT EXISTS` on open, then the pending `migrations` (counted in
  `PRAGMA user_version`); see [maintenance.md](maintenance.md#changing-the-database-schema) before changing tables.

Inspect it any time:

```bash
sqlite3 ~/.local/share/kubecracked/progress.db \
  "select challenge_id, completed_at, points, hints_used from progress where completed_at is not null order by completed_at"
```

## Scoring

Defined in `runner.Points` and `runner.CleanupBonus`:

```
base    = difficulty × 10
factor  = max(1 − 0.15 × hints_used, 0.4)
factor  = 0.2                  if the solution was viewed before completing
points  = max(1, round(base × factor))       stored at completion, never recomputed

cleanup bonus = difficulty × 2  (once, only after completion, via `kc cleaned` / TUI "c")
```

The bonus rewards cleaning up yourself: a reset (`kc reset`, TUI `r`, `kc gc`, giving up, an exam) of a completed
challenge that wasn't cleaned yet sets `cleaned_by_kc`, and the bonus can't be earned after that.

Hints and solutions viewed **after** completion cost nothing (the TUI and CLI skip the confirmation then).

## Streaks

`store.streaks(perDay, today)`:

- **current**: consecutive days with at least one completion, counting back from today. If today has none yet, it
  counts from yesterday, so the streak doesn't drop to 0 in the morning.
- **best**: the longest run of consecutive days ever.

Only completions count, not attempts.

## The config file

Created with `kc config init` (template in `config.Template`), changed with `kc config set <key> <value>` or
`kc config edit`, printed with `kc config show`. `kc config` alone errors with the list of subcommands.

`kc config set` (`config.Set` in `internal/config/set.go`):

- Accepts the keys in `config.Keys` (dotted paths: `cluster.mode`, `filters.maxDifficulty`, …), each with a type:
  strings, ints, booleans (`true`/`false`), lists (comma-separated, `""` for empty).
- Edits the YAML **node tree** with `go.yaml.in/yaml/v3`, so comments in the file survive, then tidies blank lines
  (`spaceSections`).
- Validates the result with the same rules as `Load` (strict keys, `cluster.mode` values) **before** replacing the
  file; a rejected value leaves the file untouched.
- Creates the file from the template if it doesn't exist.

The `config` subcommands don't load the rest of the app (catalog, DB, cluster), so they work even when the config
file is invalid: that's how you fix it with `set` or `edit`. All of them honour `--config`.

```yaml
cluster:
  mode: kind                   # kind (default, managed by kc) | existing
  name: kubecracked
  workers: 2
  # nodeImage: kindest/node:v1.36.4   # empty = the newest Kubernetes kc's Cilium supports
  # ciliumVersion: 1.20.5             # empty = latest chart
kubeconfig: ""                 # existing mode only; empty = same as kubectl
context: ""
workspace: ~/kubecracked/workspace
# database: ~/.local/share/kubecracked/progress.db
# challengesDir: ~/src/kubecracked/challenges
# editor: nvim
locks: true                    # prereqs lock challenges (soft)
filters:
  minDifficulty: 1
  maxDifficulty: 10
  types: []                    # only these types
  excludeTypes: []
  categories: []               # only these categories
  excludeCategories: []
  hideCompleted: false
  hideUnavailable: true        # hide challenges needing things the cluster lacks
```

It's decoded with `UnmarshalStrict`, so unknown keys are errors. `~` and `$VARS` are expanded in path fields.

How filters apply:

- **TUI**: all of them, including availability (needs the cluster probe). `F` toggles them off; `f` adds a status
  filter on top.
- **`kc list`**: all except availability (it stays offline). `--min/--max` override the difficulty range, `--all`
  ignores the config.

## Context overrides and child processes

When `context:` (or `--context`) is set:

- client-go uses it through `ConfigOverrides`.
- `kube.Kubectl` / `kube.Helm` add `--context` / `--kube-context`.
- Scripts get `KC_CONTEXT`, and the bash prelude wraps `kubectl`/`helm` to pass it.
- The TUI's shell (`t`) uses the same kubeconfig **and** context as kc, with the challenge namespace as default (see "The embedded terminal" in
  [tui.md](tui.md)), even if the user's shell startup files export another `KUBECONFIG`. kc makes kubeconfig paths
  absolute at startup, because scripts and the shell run in the workspace directory.

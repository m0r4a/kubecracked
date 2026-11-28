# The TUI

Source: `internal/tui/`. `tui.go` holds the model and `Update`, `keys.go` the key handling, `ops.go` the async
operations, `view.go` the rendering, `help.go` the help text, `term*.go` the embedded shell and `stats.go` the
dashboard. Built on **Bubble Tea v2** (`charm.land/bubbletea/v2`),
Bubbles v2 (`viewport`, `textinput`, `spinner`), Lip Gloss v2 and Glamour v2.

## Bubble Tea in 60 seconds

The Elm architecture: a **model** holds all state; **`Update(msg)`** returns the new model plus an optional
**command** (a function run in a goroutine that returns another message); **`View()`** renders the model. Nothing
blocks `Update`: slow work happens in commands.

What changed in v2 compared to the many v1 tutorials online:

- `View()` returns a `tea.View`, not a string. Terminal features are fields on it (`AltScreen`, `MouseMode`,
  `WindowTitle`) instead of program options.
- Key presses are `tea.KeyPressMsg`; `msg.String()` gives `"ctrl+c"`, `"j"`, `"space"` (not `" "`).
- Mouse events are split by type (`tea.MouseWheelMsg`, `tea.MouseClickMsg`…).
- Bubbles components use setters (`viewport.SetWidth`, `textinput.SetStyles`) and `viewport.New()` without size args.

The upgrade guide in the module cache (`~/go/pkg/mod/charm.land/bubbletea/v2@*/UPGRADE_GUIDE_V2.md`) is the best
reference.

## The model

```go
type model struct {
    r   *runner.Runner      // everything cluster/progress related goes through here
    cfg config.Config

    width, height int
    tab           tab        // Challenges | Progress | Help

    env       kube.Env      // cluster probe result (requirements, version)
    envLoaded bool

    prog   map[string]store.Progress  // per-challenge progress, reloaded after every operation
    active string                     // store.Active(): the challenge in progress
    stats store.Stats

    rows   []row            // the visible list: category headers + challenges
    cursor int              // index into rows, always on a challenge row
    offset int              // first visible row (scrolling)

    filter       textinput.Model  // "/" search
    filtering    bool
    picks        map[string]bool  // f: options checked in the filters window, "group:value"
    ignoreConfig bool             // F (or the window's config option): ignore config filters

    detail, progress, help viewport.Model
    spin                   spinner.Model

    busy, busyID string     // label + challenge of the running operation (one at a time)
    confirm      pending    // pending confirmation, e.g. {"r", id} after the first "r"


    reports  map[string]verify.Report   // last verification per challenge (session only)
    tips     map[string]string          // runner.VerifyResult.Tip of that verification ("did you apply it?")
    cleanups map[string]verify.Report
    solution map[string]bool            // solution revealed in this session
    logs     map[string][]string        // setup/reset log lines

    msg     string          // status line
    msgKind msgKind         // msgInfo, msgOK or msgError

    mdCache map[string]string   // rendered markdown, keyed by id/hints/solution/width/terminal mode

    term      *term   // embedded shell (t), kept alive while hidden; see "The embedded terminal"
    termShown bool    // the shell is on screen (false after alt+q)
    termDescH int     // description height set with alt+up/down; 0 = fit the content

    notes     *notesPanel        // notes window (m), nil when closed
    notesText map[string]string  // store.Notes(), reloaded with the progress
    timer     timer              // time spent in the shell, see "Time per challenge"
    daily     *challenge.Challenge // runner.Daily, listed in the Daily category on top (picked again on a new day)
    now       func() time.Time   // clock that dates the daily pick (tests fix it)
}
```

The model is a pointer (`*model`), so methods mutate it directly and return `m`. That's simpler than the
value-receiver style with this much state.

## Messages

| message | produced by | handling |
|---|---|---|
| `tea.WindowSizeMsg` | terminal | store size, clear the markdown cache, `layout()` |
| `spinner.TickMsg` | spinner | advance the animation while busy; stop ticking when idle |
| `envMsg` | `probe()` at startup | store the cluster env, pick today's challenge, rebuild the list (availability may hide or flag rows) |
| `tickMsg` | `tick()`: every second during an exam or while time counts, else every 10s | notice an exam started or ended elsewhere, pick a new daily after midnight; the redraw updates the clocks |
| `opMsg{op, id, err, logs}` | `start()` / `reset()` | `opDone`: clear busy, store logs, status line, `reload()` |
| `verifyMsg{id, res, err}` | `verify()` | `verified`: store the report, celebrate completion or a task unlock |
| `cleanMsg` | `cleanCheck()` | `cleanChecked`: store the cleanup report, announce the bonus |
| `termOutputMsg{t}` | `term.wait()`: the shell printed something | re-issue `wait()` (the next `View` draws the new screen) |
| `termExitMsg{t, err}` | `term.wait()`: the shell exited | drop the terminal if `t` is still the current one (a replaced shell's late exit is ignored) |
| `tea.PasteMsg` | terminal paste | forwarded to the notes editor or the shell, whichever has focus |
| `tea.KeyPressMsg` | keyboard | `routeKey`: an open window, `updateFilter` while searching, `termKey` while the shell is shown, else `handleKey` |
| `tea.MouseWheelMsg` | mouse | scroll the list (left pane) or the viewport; in terminal mode the description or the shell (`term.wheel`) |

Messages not handled explicitly go to the notes editor while it's open (its cursor blinks), else fall through to the
active viewport, which gives scrolling for free.

`Update` itself only wraps `update`: it calls `countTime` before and after each message (see "Time per challenge").

## Async operations

Each operation (`ops.go`) goes through `runOp`, which marks the model busy and starts the spinner:

```go
func (m *model) reset(ch *challenge.Challenge) tea.Cmd {
    return m.runOp("resetting "+ch.ID, ch.ID, func() tea.Msg {   // runs in a goroutine
        ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
        defer cancel()
        var logs []string
        err := m.r.Reset(ctx, ch, false, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
        return opMsg{op: "reset", id: ch.ID, err: err, logs: logs}
    })
}
```

**Exam mode**: while an exam runs (`store.CurrentExam`, loaded by `reload`), `rebuild` lists only its challenges
(filters don't apply), `inProgress` counts them as in progress (the guide, `s` says they're set up, `r` starts one
over through `runner.StartOver`, which keeps them inactive), the tab row shows `examStatus` (countdown, how many
passed their last verify) and `E` twice runs `endExam` (`runner.GradeExam`, then a reset of each). `examTick`
redraws every second during an exam and checks every 10 seconds otherwise, so an exam started or ended in another
terminal shows up. `kc exam start` opens the TUI when stdout is a terminal (`--no-tui` doesn't).

The TUI opens with the cursor on the challenge in progress, which the tab row names (`in progress: <id>`).
`kc open [id]` passes `tui.Options{Select, Shell}`: the shell opens as soon as the window size and the probe's
context are known (`openPendingShell`).

Only one operation runs at a time: keys that start operations do nothing while `m.busy != ""`.

Pressing `s` on the active challenge only says it's already in progress: running the setup over the user's work
would silently undo their fixes. `s` on another challenge asks for a second `s`, then gives up on the active one
(resets it) and starts the new one; `kc start --give-up` does the same. `r` on the active challenge starts it over
(`startOver`: reset, then setup again, it stays active); on any other one it only deletes what it left (`reset`).

The CLI is stricter, since it has no list to point at: `kc verify`, `kc hint` and `kc reset` default to the
challenge in progress (or take one of the running exam's) and refuse any other one, naming the one in progress
(`cli/target.go`). `kc reset <id>` still deletes what a challenge left when nothing is in progress, and
`kc cleaned` defaults to the last completed challenge whose bonus is still to earn.

The returned closure captures `m` but only reads `m.r` (the runner), which is safe to use from another goroutine.
**Don't touch other model fields inside commands**; return them in the message instead.

## External programs

There's no editor key (removed 2026-11-27): files a challenge provides are in the workspace, where the embedded
shell opens, and the guide names them, so any editor in that shell works.

## The embedded terminal (`t`)

`t` doesn't suspend the TUI: it runs `$SHELL` inside it, below the challenge description, so the text stays visible
while you type commands (`term.go`). The pieces:

```
keys ──► tea.KeyPressMsg ──► input queue ──inputLoop──► emu.SendKey ──► emulator pipe ──io.Copy──► PTY ──► shell
shell ──► PTY ──read loop──► emu.Write (updates the virtual screen) ──► termOutputMsg ──► View redraws
```

- **PTY** (`charmbracelet/x/xpty`): a pseudo-terminal, so the shell believes it talks to a real terminal (prompt,
  colours, vim, ctrl+c). `term_unix.go` sets `Setsid`/`Setctty`: the shell becomes a session leader with the PTY as
  its controlling terminal. Without it ctrl+c reaches the shell as a byte but no SIGINT is sent.
- **Emulator** (`charmbracelet/x/vt`, `SafeEmulator`): parses the shell's escape sequences into a grid of cells.
  `View` draws `emu.Render()` padded to the pane size and puts the real cursor where the emulator's is
  (`tea.View.Cursor`). The emulator also *answers* terminal queries (cursor position, colours): those replies, and the
  keys encoded by `SendKey`, come out of `emu.Read`, which a goroutine copies into the PTY.
- **Messages**: the read loop signals new output on a 1-slot channel and the shell's exit on another; `term.wait()` is
  a Cmd that blocks on both and is re-issued after every `termOutputMsg`. Bursts of output collapse into one redraw.
- **Input queue**: keys, pastes and wheel events go through `term.send` into a 256-slot channel that `inputLoop`
  hands to the emulator. Sending blocks while the shell isn't reading (a program stopped with ctrl+s, a huge paste),
  and doing it outside `Update` keeps the TUI responsive; events beyond 256 are dropped.
- **Temp files**: each shell gets `kc-shell-<kc pid>-*` in the temp dir (rc files, the context kubeconfig). It's
  removed when the shell exits; if kc itself is killed (closing the window), the next `t` removes the dirs of kc
  processes that no longer exist (`removeStaleShellDirs`).
- **Resize**: `layout()` calls `term.resize`, which resizes both the emulator and the PTY (the shell gets SIGWINCH).

In terminal mode every key goes to the shell except the `termKey*` constants: `alt+q` back to the list (the
shell keeps running; `t` shows it again, `t` on another challenge kills it and starts a new one), `alt+v` verify,
`alt+h` hint, `alt+l` cleanup check (not `alt+c`: fzf's zsh widget uses it), `alt+d` docs, `alt+m` notes, `alt+n`
nodes, `alt+↑/↓` resize the description (by default it fits its content, up to 2/5 of the screen:
`descHeight`/`fitTerm`, re-run on every `refreshDetail`; a manual size sticks until kc exits; after a verify or cleanup check, `showReport` scrolls it to
the report); the mouse wheel scrolls it. The header and tabs are hidden (their
keys would never arrive), the description is pinned to the terminal's challenge and rendered compactly
(`termTitle` + `BodyMarkdown` + `compact()`, which drops glamour's blank lines but keeps one between two
paragraphs), and the mouse wheel scrolls the pane under the pointer (description or shell scrollback).

The shell gets `KC_NS`, `KC_ID`, `KC_WORKSPACE`, the kubeconfig env, `TERM=xterm-256color` and `KC_EMBEDDED=1`.
It's killed when kc exits.

**Same cluster as kc** (`term_shell.go`). Setting `KUBECONFIG` in the environment isn't enough: the user's rc files
run after it and may export their own. So `shellCommand` starts zsh with `ZDOTDIR` pointing at a temp dir whose
`.zshenv`/`.zshrc` restore `ZDOTDIR`, source the user's files and *then* export `KUBECONFIG`; bash gets
`--rcfile` with the same idea, fish gets `-C`. The context and the challenge namespace are pinned without copying
credentials: `kube.WriteContextOverride` writes a tiny `context.yaml` with `current-context:` plus a copy of that
context (cluster and user *names* only) whose `namespace:` is the challenge's, and it goes first in the `KUBECONFIG`
list (kubectl and helm take each value from the first file that sets it). So `kubectl run web …` without `-n`
lands in `kc-<id>`. The temp dir is removed when the shell exits. The status line
shows `kubectl → <context> (ns <namespace>)` when the shell opens.

**Scrollback.** The mouse wheel over the shell pane moves `term.scroll` lines into `x/vt`'s scrollback; `view` then
builds the top rows cell by cell from `ScrollbackCellAt` and the rest from the screen. Any key or paste jumps back to
the live screen, and the cursor is hidden while scrolled. In full-screen programs (alt screen) the wheel goes to the
program: as a mouse report if it enabled mouse tracking (nvim with `mouse=a`, k9s), otherwise as 3 arrow keys per
step ("alternate scroll", like real terminals), so less and man scroll too. `x/vt` doesn't expose its mode state, so
`term.trackMouseMode` follows the mouse DEC modes through the emulator's `EnableMode`/`DisableMode` callbacks.

## The list

`rebuild()` recomputes `rows` from the catalog every time something affecting visibility changes (progress,
filters, search, cluster env):

1. Config filters (`Filters.Visible`) unless `F` disabled them.
2. The filters window (`f`, `filters.go`, `matchesPicks`): options grouped by status, level band, type, tag and
   category; space checks one and the list updates at once. Inside a group any checked option matches (none
   checked means all), and every group must match. "todo" is any challenge not done, including the one in
   progress. `filterColumns` lays the groups out in as many columns about 30 cells wide as fit, never splitting a
   group: biggest group first, each one goes into the column that is shortest so far, and the columns are then
   ordered by their first group. `j/k` walk the options column by column, `h/l` jump to the nearest option in the next column, and on
   a short terminal the window scrolls with the cursor. The checked options are
   saved in the progress DB (`store.Setting`, key `tui.filters`) on every change and loaded at start, and the
   window reopens where its cursor was.
3. Search (`matchesQuery`): every word typed must appear in id/title/category/resource/type/`lvN`/tags.
4. A header row is inserted whenever the category changes, with done/total counters.
5. The cursor goes back to the same challenge ID if it's still visible.
6. `showTasks` puts the task rows of the selected challenge under it (`row.task`, drawn as a `├`/`╰` branch
   with done, current or locked icons) and removes the previous ones. Every cursor change goes through
   `selectRow`, and `clampScroll` keeps the task rows in view. `model.selectable` decides where the cursor stops:
   on a challenge in progress, its current and locked tasks can be selected and the detail pane shows that task
   (`Challenge.TaskMarkdown`: description and subtasks, or only the title while locked); done tasks, and every
   task of a challenge not in progress, are dimmed and skipped. Actions keys still act on the challenge. A
   challenge with tasks also shows "done/total" tasks next to its level.

The detail pane's first line (`titleLine`: title, id, task progress; in the shell also the namespace and the
status) is drawn outside the viewport, so it stays on top while the description scrolls.

`move()` skips header rows; `clampScroll()` keeps the cursor visible and shows the category header when scrolling up
to the first item. When the list starts in the middle of a category, `viewList` pins that category's header on the
first line (a sticky header), so `visibleRows()` is one less and `clampScroll` scrolls one row earlier. `a`
(`randomPick`) jumps to a random challenge you can start (not done, not locked, available), or any other one if none
is left.

The selected row is painted with `fillBackground`, which sets the background cell by cell on a lipgloss `Canvas`.
`Style.Background` on the whole line isn't enough, because the reset after each styled part (icon, type, title)
clears it. The docs window uses the same helper.

Row icons (Nerd Font glyphs from `theme/icons.go`): `IconPass` done, `IconStarted` in progress (only the active challenge), `IconAttempted` started before
and given up, `IconNew` new,
`IconLocked` locked (prereqs), `IconMissing` unavailable on this cluster, the spinner while busy.

## Layout and rendering

```
header      logo - context - version - nodes - missing requirements (red)      points - streak - done/total
tabs        1 Challenges  2 Progress  3 Help   [active filters]
body        ┌ list (40%, 40..64 cols) ┐ ┌ detail viewport ────────────────┐
            │                         │ │ meta line, warnings              │
            │                         │ │ glamour markdown                 │
            │                         │ │ Verification / Cleanup / Log     │
            └─────────────────────────┘ └─────────────────────────────────┘
status      spinner + operation, or the last message
keys        context-dependent key help, truncated to the width
```

- `bodyHeight() = height - 5` (header, tabs, status, keys, plus one line of margin).
- `box()` draws the rounded borders; the left box uses violet, the right one a faint colour.
- `guide()` draws the **How to solve** box at the top of the detail pane: "press s" before starting, then the
  `runner.Steps` list (shell, naming the workspace file when there's one, and verify) and the workspace path.
- `refreshDetail(top)` re-renders the detail pane. Markdown rendering is the expensive part, so it's cached per
  `id/hints/solution/width`. Verification reports and logs are appended uncached (they're cheap).
- `RenderStats` (stats.go) is a pure function, `(catalog, progress, stats, width) → string`, shared with `kc stats`.

## The docs window (`d`)

`docs.go`. `d` in the list, or `alt+d` in the shell, sets `m.docs` to a `docsPanel`. While it is set, every key goes
to `docsKey`, and `View` draws the window over the screen with a lipgloss `Compositor` (`withDocs`). `enter` opens
the URL with `xdg-open` (`open` on macOS), `c`/`u` copy with `tea.SetClipboard` (OSC 52, no external tool), and `x`
runs `kubectl explain` in a `tea.Cmd` that answers with `explainMsg`. The output goes to a viewport sized by
`layoutDocs`, never inside `View`.

`withDocs` composes the screen on a lipgloss `Canvas`: it dims the rows behind the window (foreground set to
`theme.Faint`), draws the window through a `Compositor` (a `Layer`'s X and Y are ignored by `Canvas.Compose`), then
gives every window cell without a background `theme.Shade`. Setting a background on the outer lipgloss style isn't
enough: every reset inside the styled text clears it. The explain output has a one column scrollbar (`scrollbar`).

The section under the description (`docsSection`) is drawn with lipgloss, not glamour: glamour always prints a
link's URL next to its text, while `Style.Hyperlink` keeps just the title, clickable in terminals with OSC 8.

## The nodes window (`n`)

`nodes.go`. `n` in the list, or `alt+n` in the shell, sets `m.nodes` and loads the nodes in a `tea.Cmd`
(`nodesMsg`). When the API server doesn't answer (a challenge broke it) and the context is a kind one, the nodes
come from `docker ps` with the `io.x-k8s.kind.cluster` label instead. `enter` types the node's shell command
(`docker exec -it <node> bash` on kind, `kubectl debug node/<node> ... chroot /host bash` elsewhere) into the
embedded shell with `emu.SendText`, opening the shell first if needed. Typing it, instead of running something
hidden, shows the user the real command. Both windows are drawn by `withOverlay`.

## The notes window (`m`)

`notes.go`. `m` in the list, or `alt+m` in the shell, sets `m.notes` to a `notesPanel` with a bubbles `textarea`
and a viewport. Without notes it opens straight into the editor. `esc` saves (`store.SetNote`; blank notes delete
the row) and shows the notes rendered with glamour; `alt+m` saves and closes. While editing, every key goes to the
text area, so `q` and `m` are just letters there. `notesSection` shows them under the description, also in the
shell's description pane.

## Time per challenge

`timer.go`. `timedID` is the challenge whose shell is on screen with no window over it (`termOpen()` and no docs,
nodes, filters or notes window), or "". `countTime(now)` runs before and after every message: it adds the time
since the last call to the challenge being timed, unless the gap is over 30s (`timerMaxGap`: the TUI ticks every
second while counting, so a longer gap means the machine slept or kc was stopped), then saves whole seconds with
`store.AddTime` when the timed challenge changes or 30s piled up (`timerFlush`). `Run` calls `stopTimer` after the
program exits. The shell's title line is drawn in `viewTermBody`, not cached in `refreshDetail`, so the time ticks.

## The daily challenge

`runner.Daily` (shared with `kc daily`) returns the stored pick of the day or makes one. The TUI calls it from
`pickDaily` once the cluster was probed and on the first tick of a new day. `rebuild` lists it first, under a
**Daily** header, as well as in its own category (unless the filters or the search hide it, or an exam runs). Its
rows have `row.daily` set, so keeping the selection and placing task rows (`showTasks`) tell the two copies apart.
The owner rejected a tab row countdown and a `D` key: the category is the only place it shows.

## Confirmations

Destructive or costly keys (`r` reset, `S` solution, `h` hint before completion) need a second press. The first
press stores `confirm = pending{key, id}` and shows a warning. `handleKey` clears `m.confirm` at the start of every
key press and passes the previous value on as `prev`, so any other key cancels the confirmation.

Locks work the same way: `!` sets `pending{"!", id}`, and the next `s` sees it and starts the locked challenge. The
second `s` that gives up the active challenge counts as a bypass too (the first `s` already got past the lock).

## Adding a key binding

1. Handle it in `listKey` (moving around the list) or `challengeKey` (an action on the selected challenge). If the
   action takes more than a few lines, give it its own method, like `hintKey`.
2. If it's slow, write a `tea.Cmd`-returning method like `verify()` and a message type, and handle that message in
   `Update`.
3. Add it to `viewKeys()` (bottom bar) and to `helpText` (Help tab).
4. If it must also work while the embedded terminal has focus, add a `termKey*` const in `term.go` and a case in
   `termKey` (every other key goes to the shell).
5. If it has a CLI equivalent, add a cobra command too, so the two front ends stay in sync.

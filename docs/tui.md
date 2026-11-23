# The TUI

Source: `internal/tui/tui.go`, `internal/tui/term.go` and `internal/tui/stats.go`. Built on **Bubble Tea v2** (`charm.land/bubbletea/v2`),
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

    prog  map[string]store.Progress   // per-challenge progress, reloaded after every operation
    stats store.Stats

    rows   []row            // the visible list: category headers + challenges
    cursor int              // index into rows, always on a challenge row
    offset int              // first visible row (scrolling)

    filter       textinput.Model  // "/" search
    filtering    bool
    status       statusFilter     // f: all / todo / in progress / done
    ignoreConfig bool             // F: ignore config filters

    detail, progress, help viewport.Model
    spin                   spinner.Model

    busy, busyID string     // label + challenge of the running operation (one at a time)
    watching     string     // challenge id in watch mode
    confirm      string     // pending confirmation, e.g. "r<id>" after the first "r"

    reports  map[string]verify.Report   // last verification per challenge (session only)
    cleanups map[string]verify.Report
    solution map[string]bool            // solution revealed in this session
    logs     map[string][]string        // setup/reset log lines

    msg     string          // status line
    msgKind int             // 0 info, 1 ok, 2 error

    mdCache map[string]string   // rendered markdown, keyed by id/hints/solution/width
}
```

The model is a pointer (`*model`), so methods mutate it directly and return `m`. That's simpler than the
value-receiver style with this much state.

## Messages

| message | produced by | handling |
|---|---|---|
| `tea.WindowSizeMsg` | terminal | store size, clear the markdown cache, `layout()` |
| `spinner.TickMsg` | spinner | advance the animation |
| `envMsg` | `probe()` at startup | store the cluster env, rebuild the list (availability may hide or flag rows) |
| `opMsg{op, id, err, logs}` | `start()` / `reset()` | clear busy, store logs, status line, `reload()` |
| `verifyMsg{id, res, err, silent}` | `verify()` | store the report, celebrate completion, stop watching on pass |
| `cleanMsg` | `cleanCheck()` | store the cleanup report, announce the bonus |
| `execDoneMsg` | returning from `$EDITOR` / `$SHELL` | show errors if any |
| `watchTick` | `tea.Tick` every 5s while watching | silent verify unless busy, schedule the next tick |
| `tea.KeyPressMsg` | keyboard | `updateFilter` while searching, else `handleKey` |
| `tea.MouseWheelMsg` | mouse | scroll the list (left pane) or the viewport |

Messages not handled explicitly fall through to the active viewport, which gives scrolling for free.

## Async operations

Each operation follows the same shape:

```go
func (m *model) verify(ch *challenge.Challenge, silent bool) tea.Cmd {
    if !silent {
        m.busy, m.busyID = "verifying "+ch.ID, ch.ID   // spinner + status line
    }
    return func() tea.Msg {                            // runs in a goroutine
        ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
        defer cancel()
        res, err := m.r.Verify(ctx, ch, verify.Options{NoWait: true})
        return verifyMsg{id: ch.ID, res: res, err: err, silent: silent}
    }
}
```

Only one operation runs at a time: keys that start operations do nothing while `m.busy != ""`. Watch mode skips a
tick if something else is running.

The returned closure captures `m` but only reads `m.r` (the runner), which is safe to use from another goroutine.
**Don't touch other model fields inside commands**; return them in the message instead.

## External programs

`e` (editor) uses `tea.ExecProcess`, which suspends the TUI, gives the terminal to the child process, and sends
`execDoneMsg` when it exits.

## The embedded terminal (`t`)

`t` doesn't suspend the TUI: it runs `$SHELL` inside it, below the challenge description, so the text stays visible
while you type commands (`term.go`). The pieces:

```
keys ──► tea.KeyPressMsg ──► emu.SendKey ──► emulator pipe ──io.Copy──► PTY ──► shell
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
- **Resize**: `layout()` calls `term.resize`, which resizes both the emulator and the PTY (the shell gets SIGWINCH).

In terminal mode every key goes to the shell except the `termKey*` constants: `ctrl+.`/`alt+q` back to the list (the
shell keeps running; `t` shows it again, `t` on another challenge kills it and starts a new one), `alt+v` verify,
`alt+h` hint, `alt+↑/↓` resize the description, `shift+pgup/pgdn` scroll it. The header and tabs are hidden (their
keys would never arrive), the description is pinned to the terminal's challenge and rendered compactly
(`termTitle` + `BodyMarkdown` + `compact()`), and the mouse wheel only scrolls the description.
`ctrl+.` needs the kitty keyboard protocol (Bubble Tea v2 always requests key disambiguation); `alt+q` works anywhere.

The shell gets `KC_NS`, `KC_ID`, `KC_WORKSPACE`, the kubeconfig env, `TERM=xterm-256color` and `KC_EMBEDDED=1`.
It's killed when kc exits.

## The list

`rebuild()` recomputes `rows` from the catalog every time something affecting visibility changes (progress,
filters, search, cluster env):

1. Config filters (`Filters.Visible`) unless `F` disabled them.
2. Status filter (`f`).
3. Search: every word typed must appear in id/title/category/resource/type/`lvN`.
4. A header row is inserted whenever the category changes, with done/total counters.
5. The cursor goes back to the same challenge ID if it's still visible.

`move()` skips header rows; `clampScroll()` keeps the cursor visible and shows the category header when scrolling up
to the first item.

Row icons: `✓` done, `●` started, `○` new, `◌` locked (prereqs), `⊘` unavailable on this cluster, spinner while
busy, `◉` watching.

## Layout and rendering

```
header      logo · context · version · nodes · requirements      points · streak · done/total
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
  `runner.Steps` list (edit / shell + apply / verify) and the workspace path. The `e` label in the key bar is the
  actual file name (`viewKeys` uses `runner.MainFile`).
- `refreshDetail(top)` re-renders the detail pane. Markdown rendering is the expensive part, so it's cached per
  `id/hints/solution/width`. Verification reports and logs are appended uncached (they're cheap).
- `RenderStats` (stats.go) is a pure function, `(catalog, progress, stats, width) → string`, shared with `kc stats`.

## Confirmations

Destructive or costly keys (`r` reset, `S` solution, `h` hint before completion) need a second press. The first
press stores `confirm = "<key><id>"` and shows a warning. `handleKey` clears `m.confirm` at the start of every key
press and keeps the previous value in a local variable, so any other key cancels the confirmation.

Locks work the same way: `!` sets `confirm = "!<id>"`, and the next `s` sees it and starts the locked challenge.

## Adding a key binding

1. Handle it in `handleKey` (the second `switch` if it needs a selected challenge).
2. If it's slow, write a `tea.Cmd`-returning method like `verify()` and a message type, and handle that message in
   `Update`.
3. Add it to `viewKeys()` (bottom bar) and to `helpText` (Help tab).
4. If it must also work while the embedded terminal has focus, add a `termKey*` const in `term.go` and a case in
   `termKey` (every other key goes to the shell).
5. If it has a CLI equivalent, add a cobra command too, so the two front ends stay in sync.

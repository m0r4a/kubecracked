package tui

const helpText = `# How it works

Every challenge lives in its own **namespace** (` + "`kc-<id>`" + `) on the cluster your kubeconfig points to.
You solve it with the tools you'd use for real (kubectl, helm, YAML) and kubecracked checks the **live state** of the cluster.

1. Pick a challenge and press **s**: kubecracked creates the namespace, applies any broken/starting resources and writes a workspace under ` + "`~/kubecracked/workspace/<id>`" + `.
2. Follow the **How to solve** box in the detail pane. Usually **t** opens a shell in the workspace below the description (` + "`$KC_NS`" + ` holds the namespace) where you create what the challenge asks with kubectl/helm: only the live cluster is checked, so whether you write manifests (and how you name them) is up to you. When the challenge gives you a file to fill in (` + "`answer.txt`" + ` or a starter file), it's in the workspace, where the shell opens: edit it with any editor. Inside the shell: **alt+v** verifies, **alt+h** reveals a hint, **alt+d** opens the docs, **alt+m** your notes, **alt+n** the nodes, **alt+l** checks your cleanup, **alt+↑/↓** resize the description, **alt+q** goes back to the list (the shell keeps running), ` + "`exit`" + ` closes it.
3. Apply your work with kubectl/helm, then press **v** to verify.
4. When it passes, clean up after yourself (delete what you created) and press **c**: a verified cleanup earns bonus points. **r** resets everything for you (no bonus).

## Keys

| key | action |
|---|---|
| j/k, ↑/↓ | move - **[ ]** jump category - **g/G** top/bottom - **a** a random challenge you can start |
| J/K, pgup/pgdn | scroll the description |
| s / enter | start (set up) the challenge - **!** then **s** bypasses a lock |
| t | shell in the workspace, under the description (see above for its keys) |
| v | verify |
| h | reveal the next hint (−15% points each) |
| n | nodes: a root shell on any node, for the node troubleshooting challenges |
| d | docs: official pages and ` + "`kubectl explain`" + ` for the challenge (in troubleshoot and fix challenges, after the first hint) |
| m | your notes on the challenge: Markdown, **e** edits, **esc** saves (shown under the description, exported by ` + "`kc stats --json`" + `) |
| S | show the reference solution (points drop to 20%) |
| r | on the challenge in progress: start it over (delete what it created, set it up again); on another one: delete what it left |
| c | check that you cleaned up (bonus once completed) |
| / | search - **f** filters window (space checks status, level, type, tag, category; uncheck **blocked** to hide locked challenges) - **F** toggle config filters |
| E | during an exam: grade it now and reset its challenges (press twice) |
| tab, 1-3 | switch views - **q** quit |

## Daily

The **Daily** category on top of the list holds today's challenge (the same one ` + "`kc daily`" + ` shows), picked around your level among the ones you can start. It's also listed in its own category.

## Exams

` + "`kc exam start`" + ` sets up a few random challenges at once and opens this screen in exam mode: the list shows only the exam's challenges, all already set up (**s** isn't needed, **r** starts one over), and the tab row counts down to the deadline. Verify each one with **v** as usual; **E** twice grades the exam and resets its challenges (or ` + "`kc exam end`" + ` from a terminal).

## Time spent

kc counts the time a challenge's shell (**t**) is on screen, with no window open over it: hidden shells, other tabs and time while kc isn't running don't count. It shows in the detail pane, the Progress tab, ` + "`kc status`" + ` and ` + "`kc stats --json`" + `.

## Scoring

Points = difficulty × 10, minus 15% per hint (min 40%), or 20% if you looked at the solution. A verified cleanup adds difficulty × 2.

## Configuration

` + "`kc config init`" + ` writes ` + "`~/.config/kubecracked/config.yaml`" + ` where you can set the kubeconfig/context, workspace and **filters**: difficulty range, challenge types, categories, hide completed or hide challenges your cluster can't run.

## CLI

` + "`kc list`, `kc start <id>`, then `kc verify`, `kc hint`, `kc reset` (they work on the challenge in progress), `kc cleaned`, `kc stats`, `kc doctor`" + `
`

# ⎈ kubecracked

Learn Kubernetes by doing. `kc` gives you hands-on challenges (with difficulty from 1 to 10), sets them up in a real
cluster (a local **kind** cluster it creates for you, or your own), and verifies the live state of the cluster automatically: resources, RBAC permissions (SubjectAccessReview),
traffic allowed or dropped between Pods, Helm releases, and more.

- 421 challenges across workloads, config, networking (Services, Ingress, Gateway API), storage, RBAC, policy,
  scheduling, autoscaling, Helm, Cilium, CRDs, nodes and the control plane, cluster internals, cleanup and capstones
- Types: build - fix - troubleshoot - incident - imperative - rbac - network - rollback - helm - cleanup
- TUI (Bubble Tea) + CLI, progress in SQLite with completion dates, streaks, an activity heatmap and points
- Hints (cost points), reference solutions, cleanup verification (bonus points)

## Install

```bash
just install      # builds ./kc and installs it to ~/.local/bin (PREFIX=... to change)
# or: go install github.com/m0r4a/kubecracked/cmd/kc@latest
```

Needs `docker`, `kind`, `kubectl` and `helm` on your PATH. That's it: kc builds its own cluster.

```bash
kc cluster up      # kind: 1 control plane + 2 workers, Cilium (CNI, ingress, LB IPAM), metrics-server (~3 min)
kc                 # or just run kc: it offers to create the cluster the first time
eval "$(kc cluster env)"   # point kubectl in your shell at it
kc cluster down    # delete it (your progress is kept)
```

Prefer your own cluster? Set `cluster: {mode: existing}` in the config (or pass `--kubeconfig/--context`). Network
challenges need a CNI that enforces NetworkPolicies, and Cilium challenges need Cilium.

## Use

```bash
kc                 # open the TUI
kc doctor          # what your cluster supports (cilium, helm, metrics, ingress, default storage)
kc list --min 3 --max 6
kc start pods-001  # creates kc-pods-001 and ~/kubecracked/workspace/pods-001
kc status          # what's in progress, and the cleanup bonus still open
kc open            # the TUI, straight into the shell of the challenge in progress
kc verify         # verify, hint, reset, show and path work on the challenge in progress
kc hint --yes      # each new hint costs points, without --yes it only says how many
kc reset           # start the challenge in progress over
kc cleaned         # did you clean up after the last challenge you completed? (bonus)
kc stats           # --json for scripts
kc next            # what to do now (--start to start it)
kc daily           # one challenge a day, the same all day (the TUI shows it too, D jumps to it)
kc exam start --count 5 --tag cka --max 6   # timed exam, opens the TUI in exam mode (E ends it, or kc exam end)
kc gc              # reset what abandoned challenges left in the cluster
```

After starting a challenge, the **How to solve** box in the detail pane tells you what to do. Usually you open a shell
(`t`) and create what the challenge asks with kubectl/helm (only the live cluster is checked, so writing a manifest is
up to you), then verify (`v`). When there's a file to fill in (`answer.txt` or a starter file), the guide names it:
it's in the workspace, where the shell opens.

TUI keys: `s` start - `t` shell in workspace (under the description; `alt+v` verify, `alt+q` back) - `v` verify - `h` hint - `S` solution -
`r` reset - `c` cleanup check - `m` your notes (Markdown) - `D` today's challenge - `/` search - `f` filters (space checks options) -
`F` toggle config filters - `tab` views. The TUI counts the time each challenge's shell is on screen (detail pane,
Progress tab, `kc status`, `kc stats --json`).

## Configure

Settings live in `~/.config/kubecracked/config.yaml`: cluster mode (managed kind cluster or an existing one),
kubeconfig and context, workspace, editor, prerequisite locks, and filters (difficulty range, types, categories, hide
completed, hide what your cluster can't run).

```bash
kc config set cluster.mode existing                 # use your own cluster instead of kind
kc config set kubeconfig ~/.kube/homelab.yaml
kc config set context kubernetes-admin@homelab      # a context NAME from that file
kc config set filters.maxDifficulty 4
kc config set filters.excludeTypes helm,cleanup
kc config set --help                                # every key
kc config show                                      # effective config
kc config edit                                      # open the (commented) file in your editor
```

`--kubeconfig` / `--context` / `--config` are global flags that apply to a single run; they don't change the file.

## Documentation

[docs/](docs/README.md) explains the architecture, walks through the code, and documents the challenge format,
the verification engine, the TUI, the data model, testing and maintenance.

## Contributing challenges

See [docs/challenges.md](docs/challenges.md) and [docs/testing.md](docs/testing.md)
(`just kind-up`, `just check`, `just dev-test` / `just dev-test-negative`).

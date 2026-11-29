# kubecracked

kubecracked is a terminal app for practicing Kubernetes on a real cluster. Its binary is called `kc`. Each challenge
prepares a scenario in the cluster, you solve it with `kubectl`, `helm` or YAML, and `kc` decides whether you got it
right by checking the live state of the cluster: objects and their status, RBAC permissions through
SubjectAccessReview, traffic that should pass or be dropped between Pods, Helm releases, and the output of commands
run inside Pods.

The catalog has 500 challenges rated from 1 to 10 in difficulty. 456 of them are tagged for the CKA, 329 for the CKAD
and 88 for the CKS. Your progress (attempts, completion dates, hints used, points, streaks) is stored locally in
SQLite.

## Requirements

You need `docker`, `kind`, `kubectl` and `helm` (v3 or v4) on your PATH, and Go 1.27 to build from source. kc creates
its own cluster, so you don't need one beforehand.

## Install

```bash
just install      # builds ./kc and installs it to ~/.local/bin (PREFIX=... to change it)
go install github.com/m0r4a/kubecracked/cmd/kc@latest
```

## Getting started

```bash
kc cluster up               # create the local cluster (about 3 minutes)
kc                          # open the TUI
eval "$(kc cluster env)"    # point kubectl in your own terminal at the cluster
kc cluster down             # delete the cluster, your progress stays
```

`kc cluster up` creates a kind cluster with one control plane and two workers. Cilium is the CNI and also provides
Ingress, Gateway API and LoadBalancer IPs, and metrics-server is installed for `kubectl top` and autoscaling. If you
run `kc` before creating the cluster, it offers to create it for you.

To use a cluster you already have, set `cluster.mode` to `existing` and give kc a kubeconfig and context (see
[Configuration](#configuration)). `kc doctor` reports what that cluster supports, and kc hides the challenges it
can't run there. NetworkPolicy challenges need a CNI that enforces policies, and Cilium challenges need Cilium.
Challenges that break nodes or the control plane only run on kind clusters, or when the config sets
`nodeChallenges: true`.

## Solving a challenge

Starting a challenge creates the namespace `kc-<id>` and a workspace in `~/kubecracked/workspace/<id>/` with a README
and any starter files. Troubleshooting challenges also break something on purpose during setup. The detail pane has
a How to solve box that tells you what to do. Usually you press `t` to open a shell below the description, which
starts in the workspace with the challenge namespace already selected, do the work there with kubectl or helm, and
press `v` to verify. When the challenge needs a file, such as `answer.txt` or a manifest, the box names it.

A challenge is worth ten times its difficulty in points. Each hint takes 15% off (never below 40%), and opening the
solution leaves 20%. Passing a challenge doesn't delete what you created, because cleaning up is part of the exercise:
press `c` (or run `kc cleaned`) once everything is gone to get a bonus.

Only one challenge is active at a time. Starting another one asks whether to give up the current one, which resets
it. Some challenges are split into tasks, and passing one task unlocks the next.

Each challenge has a type. `build` asks you to create something from a description, `fix` gives you a broken
manifest, `troubleshoot` asks you to find the root cause and fix it, and `incident` asks you to restore service now
with the least risky action. The other types are `imperative`, `rbac`, `network`, `rollback`, `helm` and `cleanup`.

## Catalog

```
Workloads               149
Networking               88
Security & RBAC          33
Nodes & Control Plane    32
Configuration            31
Policy & Limits          30
Storage                  26
Helm                     26
Capstone                 21
Scheduling & Nodes       17
Cluster                  15
Extensibility            13
Cilium                   10
Autoscaling               9
```

Capstones combine several topics in one scenario, often with more than one fault at a time.

## Command line

```bash
kc doctor                                   # what your cluster supports
kc list --min 3 --max 6                     # challenges by difficulty
kc start pods-001                           # set up a challenge
kc status                                   # the challenge in progress and the cleanup bonus still open
kc open                                     # the TUI, straight into the shell of the challenge in progress
kc verify                                   # verify, hint, reset, show and path work on the challenge in progress
kc hint --yes                               # each new hint costs points; without --yes it only says how many
kc reset                                    # start the challenge in progress over
kc cleaned                                  # check the cleanup of the last challenge you completed
kc next                                     # what to do now (--start to start it)
kc daily                                    # one challenge a day, the same all day
kc exam start --count 5 --tag cka --max 6   # timed exam in the TUI (kc exam end, or E, ends it)
kc stats                                    # streaks, activity heatmap and points (--json for scripts)
kc gc                                       # reset what abandoned challenges left in the cluster
```

## TUI keys

```
s      start the selected challenge
t      open a shell in the workspace (alt+v verifies, alt+q goes back)
v      verify
h      next hint
S      solution
r      reset (on the active challenge, start it over)
c      check the cleanup bonus
m      your notes for the challenge, in Markdown
d      documentation links for the challenge
n      nodes window
a      pick a random challenge
/      search
f      filters (space toggles an option)
F      turn the config filters on or off
tab    switch views
```

The TUI also keeps track of how long each challenge's shell has been on screen. You can see it in the detail pane,
the Progress tab, `kc status` and `kc stats --json`.

## Configuration

Settings live in `~/.config/kubecracked/config.yaml`: the cluster mode (the managed kind cluster or an existing one),
kubeconfig and context, workspace, editor, prerequisite locks, and filters by difficulty, type, category, completion
and what your cluster can run.

```bash
kc config set cluster.mode existing                 # use your own cluster instead of kind
kc config set kubeconfig ~/.kube/my-cluster.yaml
kc config set context my-context                    # a context name from that file
kc config set filters.maxDifficulty 4
kc config set filters.excludeTypes helm,cleanup
kc config set --help                                # every key
kc config show                                      # effective config
kc config edit                                      # open the commented file in your editor
```

`--kubeconfig`, `--context` and `--config` are global flags for a single run. They don't change the file.

## Documentation

[docs/](docs/README.md) covers the architecture, a walk through the code, the challenge format, the verification
engine, the TUI, the data model, testing and maintenance.

New challenges go in `challenges/<category>/<resource>/<NNN-slug>/challenge.yaml`. The format is described in
[docs/challenges.md](docs/challenges.md) and the test workflow in [docs/testing.md](docs/testing.md). In short,
`just kind-up` creates a separate test cluster, `just check` runs vet, the unit tests and the catalog lint,
`just dev-test <ids>` runs challenges with their reference solutions, and `just dev-test-negative <ids>` makes sure
they fail when nobody solves them.

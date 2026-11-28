# Architecture

## The idea in one paragraph

A challenge is **data, not code**. Each `challenge.yaml` describes what the user must build, how to prepare the
cluster, and a list of declarative checks. A small engine evaluates those checks against the **live cluster** using
client-go (plus `kubectl`/`helm` for a few things). Everything else (TUI, CLI, SQLite progress, scoring) sits
around that core. Adding the 500th challenge means writing YAML, not Go.

## Packages and their dependencies

```
                        cmd/kc
                          │
                      internal/cli ──────────────┐
                     /     │      \              │
            internal/tui   │    internal/config  │
                 │   \     │                     │
                 │  internal/runner              │
                 │   /    │     \                │
      internal/verify  internal/store  challenges (embed.FS)       internal/cluster (kind + helm)
           │      \
           │    internal/kube ── client-go, kubectl, helm, bash
           │
     internal/challenge  ◄── used by almost everyone (the data model)

     internal/theme  ◄── colours/markdown, used by cli and tui

     internal/tui also uses charmbracelet/x/xpty (PTY) + x/vt (terminal emulator) for the embedded shell (t)
```

Rules that keep this tidy:

- `challenge` depends only on `theme` (icons in the rendered markdown). It's the shared vocabulary (types + loading +
  validation).
- `verify` knows how to *check*, nothing about progress or UI.
- `store` knows SQLite and nothing about Kubernetes.
- `runner` is the only package that combines cluster, store and engine. Both the CLI and the TUI go through it,
  so they behave the same.
- `cli` and `tui` are thin presentation layers.

| Package | Responsibility | Key types / funcs |
|---|---|---|
| `challenge` | YAML schema, loading, sorting, lint, markdown rendering | `Challenge`, `Check`, `Assertion`, `Catalog`, `Load`, `Validate` |
| `kube` | Talk to the cluster | `Client`, `Resolve`, `Get`, `List`, `Probe`, `Kubectl`, `Helm`, `Bash` |
| `verify` | Evaluate checks | `Engine`, `Report`, `CheckResult`, `Options`, `Evaluate` |
| `store` | Persist progress | `Store`, `Progress`, `Stats`, `RecordAttempt` |
| `runner` | Challenge lifecycle and scoring | `Runner`, `Start`, `Reset`, `Verify`, `VerifyCleanup`, `SelfTest`, `Points` |
| `config` | User config file and filters | `Config`, `Cluster`, `Filters`, `Load`, `Visible` |
| `cluster` | The managed kind cluster | `Up`, `Down`, `Exists`, `KubeconfigPath`, `MissingTools` |
| `theme` | Palette, bars, markdown style | `Difficulty`, `Bar`, `Heat`, `Markdown` |
| `tui` | Interactive app | `Run`, `model`, `RenderStats` |
| `cli` | Cobra commands, wiring | `Execute`, `App`, `devCmd`, `configCmd` |
| `challenges` | Embeds the catalog | `FS` |

## Startup and wiring

`main` calls `cli.Execute()`. Cobra's `PersistentPreRunE` builds an `App` (`cli/app.go`) before any command:

1. Load the config file (`config.Load`).
2. Pick the cluster. In the default **kind mode** (`cluster.mode: kind`, no `--kubeconfig`/`--context` flags), kc
   points `kube` at its own kubeconfig `~/.local/share/kubecracked/kind-<name>.kubeconfig` and context `kind-<name>`.
   In **existing mode** it uses the flags/config/kubectl defaults.
3. Load the catalog from the embedded FS, or from disk with `--challenges` / `KC_CHALLENGES` / `challengesDir`.
4. Open the SQLite store.
5. Resolve the workspace root.

The Kubernetes client is created **lazily** (`App.Kube()` / `App.Runner()`), so `kc list`, `kc show`, `kc stats`
and `kc lint` work without a cluster. In kind mode `App.Kube()` first checks that the kind cluster exists and returns
`ErrNoCluster` otherwise; running plain `kc` then offers to create it (`clusterUp`) before opening the TUI.

## The managed cluster

`kc cluster up` (`internal/cluster/kind.go`, `Up`) is idempotent:

1. Check `docker`, `kind`, `kubectl`, `helm` are installed and Docker is running.
2. `kind create cluster` with a generated config (no default CNI, `kubeProxyMode: none`, 1 control plane + N
   workers), or `kind export kubeconfig` if it already exists.
3. Apply the Gateway API standard CRDs at `gatewayAPIVersion` (the version the installed Cilium supports, not
   necessarily the newest). Cilium only starts its Gateway controller if they exist before it starts.
4. `helm upgrade --install cilium` from `https://helm.cilium.io` (kube-proxy replacement, ingress controller,
   Gateway API, `ipam.mode=kubernetes`), restart its operator and agents so a changed config takes effect, wait
   for nodes Ready.
5. Create the `kubecracked-gateways` CiliumLoadBalancerIPPool, which only serves the Services of Gateways, so every
   Gateway gets an address (reachable inside the cluster) and becomes Programmed.
6. `helm upgrade --install metrics-server` with `--kubelet-insecure-tls`.

Charts are installed with `--repo`, so no `helm repo add` touches the user's Helm config. `kc cluster down` runs
`kind delete cluster` and removes the kubeconfig; progress in SQLite is untouched.

`kc cluster repair` (`cli/cluster_cmd.go`, `repairNodes`) runs `Runner.Reset` for every challenge that requires
`node-access`. Their cleanup scripts restore what node challenges change, on every node, so it fixes the cluster
whichever challenge was active or abandoned. It does nothing on clusters where node challenges can't run.

## Lifecycle of a challenge

```
           kc start / TUI "s"                         kc verify / TUI "v"
 ┌──────────────────────────────────┐        ┌──────────────────────────────────────┐
 │ runner.Start                      │        │ runner.Verify                         │
 │  1. create namespace kc-<id>      │        │  VerifyChecks → run each Check        │
 │     (label kubecracked.dev/...)   │        │  → Report{Results}                    │
 │  2. write workspace files         │        │  store.RecordAttempt                  │
 │  3. kubectl apply setup.manifests │        │   first pass → completed_at + points  │
 │  4. wait for setup.waitFor        │        └──────────────────────────────────────┘
 │  5. bash setup.script             │
 │  6. store.MarkStarted             │                 kc cleaned / TUI "c"
 └──────────────────────────────────┘        ┌──────────────────────────────────────┐
                                             │ runner.VerifyCleanup                  │
            user works with                  │  generated "absent" checks for the    │
       kubectl / helm / editor / shell       │  namespace, cleanup.resources, helm   │
                                             │  + cleanup.checks                     │
           kc reset / TUI "r r"              │  pass after completion → bonus once   │
 ┌──────────────────────────────────┐        └──────────────────────────────────────┘
 │ runner.Reset                      │
 │  1. bash cleanup.script           │
 │  2. helm uninstall cleanup.helm   │
 │  3. delete cleanup.resources      │
 │     (--wait=false)                │
 │  4. delete namespaces (wait)      │
 │  5. wait for step 3 objects       │
 └──────────────────────────────────┘
```

Why reset deletes in that order: cluster-scoped objects can be blocked by finalizers until the namespaced objects
using them are gone (a PersistentVolume stays while its PVC exists). So we *request* their deletion, remove the
namespaces, and only then wait.

## How verification reaches the cluster

```
Check{resource: deploy, objName: web, assert: [...]}
   │
   ▼
kube.Client.Resolve("deploy")
   RESTMapper + shortcut expander over cached discovery
   → GVR apps/v1/deployments, namespaced
   │
   ▼
dynamic client Get/List → unstructured.Unstructured (map[string]any)
   │
   ▼
verify.Evaluate(obj.Object, assertion)
   k8s.io/client-go/util/jsonpath → values → operator → "" (ok) or a reason
```

Because everything goes through the dynamic client, any resource works, CRDs included (Cilium, your own). On a
miss, `Resolve` invalidates the discovery cache once and retries, so a CRD the user just created is found.

Some checks don't use client-go:

- `can-i` uses the typed client to create a `SubjectAccessReview`.
- `exec` runs `kubectl exec` (simpler than SPDY/websocket streaming in-process).
- `helm` runs `helm status|history|get values -o json`.
- `script` runs `bash` with `set -euo pipefail`.
- `file` and `answer` read files from the workspace.

## The two front ends

Both the CLI and the TUI call the same `runner` methods. The differences:

- The CLI prints with lipgloss and exits. Errors become exit code 1.
- The TUI runs every slow operation (start, verify, reset, cleanup check, cluster probe) as a `tea.Cmd` in the
  background, and gets the result back as a message. See [tui.md](tui.md).

## External tools

| Tool | Used for | Required? |
|---|---|---|
| `kubectl` | applying setup manifests, `exec`, reset deletes, inside scripts | yes |
| `helm` | helm checks and helm challenges | only for `requires: [helm]` |
| `bash` | setup/solution/cleanup scripts, `script` checks | yes |
| `openssl` | a few setup scripts (TLS secrets, CSR) | for those challenges |
| `$EDITOR` / `$SHELL` | `kc config edit`, the TUI's `t` key (`t` falls back to `bash`) | optional |

`kube.Settings` (`Env`, `Kubectl`, `Helm`, `Bash`) and the bash prelude make sure these tools talk to the same cluster as kc itself when a
`kubeconfig`/`context` override is configured.

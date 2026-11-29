# Testing

There are three layers. Run the first two all the time and the third whenever challenges change.

| layer | command | needs a cluster |
|---|---|---|
| unit tests | `just test` | no |
| static checks | `just check` (vet + tests + catalog lint) | no |
| challenge self-tests | `just dev-test …` / `just dev-test-negative …` / `just dev-test-sabotage` | yes, the kind test cluster |
| docs links | `just docs-check` | no (needs internet) |

## Unit tests

`internal/verify/assert_test.go` covers the assertion operators and JSONPath edge cases (escaped dots, filters,
multiple values, missing fields). It's table-driven, so add a row whenever you change `assert.go` or hit a surprising
comparison.

`internal/config/set_test.go` covers `kc config set`: creating the file from the template (comments kept), every
value type, and that invalid keys/values leave the file untouched.

The rest, by package:

| package | file | covers |
|---|---|---|
| `challenge` | `loader_test.go`, `model_test.go`, `catalog_test.go` | sort order from `categories.yaml`, duplicate ids and unknown fields (`fstest.MapFS`), `Validate` (docs, `files:` paths), per-check problems, the embedded catalog lints clean |
| `config` | `config_test.go` | `Filters.Allows/Visible/Active`, `Expand`, strict `Load` errors |
| `store` | `store_test.go` | active challenge, completion once, cleanup bonus (lost after a kc reset), `streaks` (gaps, yesterday, DST), migrations |
| `runner` | `points_test.go`, `steps_test.go`, `tip_test.go`, `verify_test.go` | points with hints and the solution, the "how to solve" steps, the "did you apply it?" tip, `Verify` through the tasks of a challenge |
| `kube` | `exec_test.go`, `resolve_test.go` | scripts run every line (`bash -c`, not stdin), `Resolve` (plural, `x.group`, `x.version.group`, scope) |
| `verify` | `checks_test.go`, `assert_test.go`, `engine_test.go` | `resource` (get, selector, any/all, count, absent), `can-i`, `file`, `answer` (fixed and `fromResource`), `script`, `StopOnFail`, the `Missing` flag, `len` |
| `tui` | `snapshot_test.go`, `list_test.go`, `term_shell_test.go`, `keys_test.go`, `truncate_test.go` | the first screen against `testdata/initial.golden`, list scrolling, `compact`, the embedded shell's rc files, `!` then `s` `s` on a locked challenge, truncating styled text |
| `cli` | `dev_docs_test.go`, `app_test.go`, `exam_test.go`, `daily_test.go`, `dev_test.go` | anchor detection for `kc dev docs`, kubeconfig/context precedence in `newApp`, `pickExam`, `pickDaily`, `dev test` outcomes |

Tests that need a cluster use `kube/kubetest.New(objects...)`: a `kube.Client` over client-go's fake dynamic client
and clientset, with a fixed REST mapper (pods, configmaps, services, namespaces, deployments; plural names only). Add
a kind to its `resources` list when a test needs it. It's a separate package so the fakes stay out of the kc binary.
For `can-i`, add a reactor for `subjectaccessreviews` to the returned clientset (see `TestCanICheck`).

The TUI snapshot builds the model from a two-challenge `fstest.MapFS` catalog and a fake probe result, so it needs no
cluster. After an intended UI change: `go test ./internal/tui -run InitialScreen -update`, then review the diff of
`testdata/initial.golden` like code.

## Catalog lint

`kc lint` (`just lint`) loads every `challenge.yaml` strictly and runs `Validate()` + prereq checks. It catches typos
in field names, unknown types/requirements, missing solutions, checks without required fields, bad timeouts,
`files:` paths outside the workspace, and an apostrophe in a comment inside a single-quoted `kc_node '...'` command
(it ends the quote early, so the rest runs on the host or not at all), and `kubectl logs ... | grep -q` in a script
(under `pipefail`, `grep -q` stops reading at the first match and kubectl dies of SIGPIPE once the log is long, so
the check fails at random; `grep PATTERN > /dev/null` reads everything). It also prints how many challenges exist
per type.

## The test cluster

```bash
just kind-up     # kc cluster up --name kubecracked-test → writes ./.kind-kubeconfig
just kind-down
```

It's exactly what `kc cluster up` builds for users (`internal/cluster`), under a different name
(`kubecracked-test`) so testing never touches your learning cluster: kind with 1 control plane + 2 workers on
Kubernetes v1.36.4 (`cluster.DefaultNodeImage`, the newest version Cilium 1.20 supports; kind v0.33's own default is
v1.37), no default CNI and no kube-proxy, then, via Helm:

- **Cilium** (latest chart unless `cluster.ciliumVersion` / `--cilium-version` pins it) with kube-proxy replacement
  and the ingress and Gateway API controllers, so NetworkPolicies are enforced, L7 policies work, there's an
  IngressClass and a GatewayClass, and LB IPAM is available. Note: Cilium 1.19.x fails BPF helper probes on Linux
  7.x kernels; 1.20.5 works.
- The **Gateway API CRDs** (the version Cilium supports) and an LB IPAM pool that gives Gateways an address.
- **metrics-server** (`--kubelet-insecure-tls`, needed on kind), for HPA challenges.
- kind's built-in **local-path** default StorageClass covers `default-storage`.

So every requirement is satisfied, and every challenge can be tested. `kc doctor` confirms it.

The `just dev-test*` recipes always pass `--kubeconfig ./.kind-kubeconfig` (override with `KIND_KUBECONFIG`), so they
can't hit your learning cluster or a real one by accident.

## `kc dev test`

```bash
just dev-test pods-001 svc-004          # specific challenges
just dev-test -c networking,cilium      # categories
just dev-test                           # everything (--all)
just dev-test-negative -c helm          # must NOT pass unsolved
```

For each challenge (`runner.SelfTest`):

1. **Reset** (in case a previous run left something).
2. **Start**: same as a user would get.
3. **Apply the reference solution** (`solution.manifests`, then `solution.script`).
4. **Verify** with a 120s minimum timeout per check and stop at the first failure.
5. **Reset** again, then verify the cleanup really removed everything (warns `cleanup incomplete: …` otherwise).

Before starting and after every challenge, it checks the cluster is healthy (`kube.Client.Healthy`: `/readyz` is
`ok` and kc's user may still do everything), waiting up to 3 minutes since node challenges restart the API server.
If it isn't, it prints `the cluster is broken after <id>` and marks the challenges it hadn't started yet as
`not run`, instead of failing hundreds of them one by one (ops-011 once wiped etcd that way).

It uses a **temporary workspace root and database**, so your real progress and workspaces are never touched.
`-p N` runs N challenges in parallel (default 8 in the recipes, 4 in the raw command).

### Negative mode

`--negative` skips step 3 and verifies once, without waiting. The run is green (`✓ … N/M checks fail unsolved`) when
the challenge does **not** pass, and red (`passes without doing anything!`) when it does. A challenge that passes
unsolved is broken: its checks don't actually require the work.

### Sabotage mode

`--sabotage` (`just dev-test-sabotage`) runs only `type: cleanup` challenges. Instead of cleaning up, it takes the
shortcut a user might: deletes the challenge's namespaces, cleanup resources and Helm releases (not its cleanup
script), recreates the empty namespace, and verifies once. It's green when verification **fails**, which proves the
challenge's guards (for example the UIDs stored in `$KC_WORKSPACE/.keep`) catch it; red is
`passes after deleting everything!`.

### Docs links

`just docs-check` (`kc dev docs`) fetches every `docs:` URL of the catalog and reports pages that don't answer 200,
redirect stubs and missing `#anchors`. It takes a few seconds and needs no cluster; run it after adding docs and
now and then, since docs sites move pages. `kc dev test` checks the `explain` paths.

### Reading failures

```
✗ netpol-004                   2m46s
  ✓ worker-egress selects only app=worker
  ✗ DNS still resolves
    `nslookup api` from worker failed: command terminated with exit code 1
```

Was it the solution, the check, or the environment? Debug it by hand:

```bash
export KUBECONFIG=$PWD/.kind-kubeconfig
./kc --kubeconfig $KUBECONFIG --challenges challenges dev test netpol-004 --keep   # leave everything in place
kubectl -n kc-netpol-004 get all,netpol
kubectl -n kc-netpol-004 exec worker -- nslookup api
./kc --kubeconfig $KUBECONFIG --challenges challenges verify netpol-004 --db /tmp/scratch.db
./kc --kubeconfig $KUBECONFIG --challenges challenges reset netpol-004
```

### Parallelism caveats

Challenges that mutate nodes (labels, taints in `scheduling`) or cluster-wide state can interfere with each other.
If something fails only in a big parallel run, rerun it alone (`-p 1`) before assuming a bug.

### Full regression

`just regression` runs it all. `just dev-test` (= `--all -p 8`) would run node challenges next to everything else,
so the recipe splits the catalog in two halves:

1. One at a time (`-p 1`): the `operations` category plus every challenge that requires `node-changes` (they
   label, taint or fill real nodes) or `node-access`.
2. Everything else with `-p 8` (`-c <every other category> --skip node-changes,node-access`).

Then the same two with `--negative`, and `--sabotage` for the cleanup challenges. While it runs, the recipe stops
your own kind cluster (`kubecracked`, about 2 GB of RAM) and starts it again at the end, waiting until its nodes
and system Pods are Ready. On a kind cluster it takes about two and a half hours (500 challenges, 2026-11-29: 142
minutes, 497 passed, the 3 failures fixed afterwards). The 404 of 2026-11-25 took about an hour and a half. An earlier full run (2026-11-24, 268 challenges) found two timing bugs that single runs had missed: a pipe ending in `awk '{...; exit}'`
under `pipefail` (SIGPIPE, exit 141) and a setup that didn't wait for the kubelet to restart a static Pod whose
back-off grows with every stop.

## Manual TUI testing

Point the TUI at the test cluster with throwaway state:

```bash
KC_DB=/tmp/kc.db KC_WORKSPACE=/tmp/kc-ws ./kc --kubeconfig $PWD/.kind-kubeconfig --challenges challenges
```

`--challenges challenges` makes edits to YAML visible without rebuilding.

# Writing challenges

## Where they live

```
challenges/
  categories.yaml                      # category order + titles + resource order
  embed.go                             # embeds category dirs into the binary
  networking/
    services/
      004-no-endpoints/
        challenge.yaml
  helm/releases/001-install/
    challenge.yaml
    files/kc-web/...                   # copied into the workspace on start
```

- Path: `<category>/<resource>/<NNN-slug>/challenge.yaml`. The directory name is for humans; the `id` is what counts.
- `id`: `<short>-NNN` (`pods-013`, `netpol-006`). It's the database key and the namespace suffix
  (`kc-pods-013`), so **never rename an existing id**.
- New category: add the directory to `embed.go` and an entry to `categories.yaml`.

## Full schema

```yaml
id: svc-008
title: Short title, imperative or descriptive
category: networking
resource: services                 # primary api-resource (plural)
resources: [endpointslices]        # extra tags, searchable in the TUI
type: troubleshoot                 # build|fix|troubleshoot|incident|imperative|rbac|network|rollback|helm|cleanup
difficulty: 3                      # 1..10
namespace: ""                      # omit → kc-<id>; "" → none; or an explicit kc-* name (reset deletes it)
requires: [cilium]                 # cilium|helm|metrics|ingress|default-storage|gateway-api|multi-worker|internet|service-topology|node-changes|node-access
prereqs: [svc-004]                 # soft lock
tags: [cka, ckad]                  # certifications it prepares for: cka, ckad, cks (closed list, kc lint checks it)
description: |
  Markdown. Say what to achieve and every value the checks verify.
hints:
  - first nudge
  - more specific
docs:                              # 1-3 official pages (kubernetes.io, helm.sh, docs.cilium.io, gateway-api.sigs.k8s.io)
  - title: Liveness, readiness and startup probes
    url: https://kubernetes.io/docs/concepts/workloads/pods/probes/
    summary: When each probe runs and what happens when it fails
    explain: pods.spec.containers.livenessProbe   # optional, kc dev test checks it exists
files:                             # starter files written to the workspace (never overwritten).
                                   # Without files:, kc writes no solution.yaml (only the cluster is checked),
                                   # unless a `file` check reads solution.yaml: then it gets a # header.
                                   # An empty answer.txt gets a # header; answer checks ignore # lines
  solution.yaml: |
    # broken manifest to fix...
  answer.txt: ""
setup:
  createNamespace: true            # default
  manifests: |                     # kubectl apply -n <ns> -f -
  waitFor: [deployment/web, pod/client]
  script: |                        # bash, after manifests and waitFor
solution:
  notes: |                         # shown with `kc solution`
  manifests: |
  script: |
checks:
  - name: what the user sees
    ...
cleanup:
  namespaces: [kc-svc-008-other]
  resources: [{resource: clusterroles, name: kc-foo}]
  helm: [{release: web}]
  script: |
  checks: [...]
```

Check types and assertions are documented in [verification.md](verification.md).

### Tasks (challenges in stages)

Instead of `checks`, a challenge can have `tasks`: stages that unlock one after the other, like an incident where
you first restore service and then fix the cause (`deploy-019` is the example). Each task has a title, a
description, its own `setup` (applied when it unlocks), its own `solution` and its `checks`, which the TUI shows
as a checklist of **subtasks**, ticked by the last verify. Every task's title is visible from the start (in the
list, under the selected challenge, and in the detail pane), but a task's description only when it unlocks: write
titles that say what to achieve without giving the solution away ("Stop the outage", not "Roll back to v1").

```yaml
description: |                     # the scenario, shown above the tasks
tasks:
  - title: Stop the outage
    description: |
    setup: {manifests: ..., script: ...}   # optional, runs when the task unlocks (task 1's after the challenge's)
    solution: {notes: ..., script: ...}    # used by kc dev test, shown by kc solution
    checks: [...]                          # the subtasks
  - title: Ship v2 safely
    ...
solution:
  notes: |                         # optional: the lesson of the whole challenge
```

A verify checks the current task only. When it passes, the next task unlocks (its setup runs) and the challenge
is completed, with its points, when the last task passes. A reset goes back to the first task. `kc dev test`
walks the tasks with their solutions; `--negative` expects the first task to fail.

### Docs

The detail pane lists the doc titles as terminal hyperlinks, and `d` (`alt+d` in the shell) opens a window to open
them in the browser, copy their `kubectl explain` command or run it. In `troubleshoot` and `fix` challenges the right
doc often names the cause, so the docs stay hidden until the first hint or until the challenge is done
(`Challenge.DocsVisible`). Write the summary so it explains the page, not the answer.

### Node challenges

Challenges that break nodes go in the `operations` category with `requires: [node-access]` (kind clusters only,
unless the config sets `nodeChallenges: true`). Scripts run commands on a node with `kc_node NODE 'command'`. Back
up every file you change as `<file>.kc-orig`, and write the cleanup so it restores **every** node, even if the
namespace is gone: a reset must always leave a working cluster. Test them one at a time (`-p 1`).

## Types: what each one means

| type | the user… | typical checks |
|---|---|---|
| `build` | writes manifests from a spec | resource assertions + behaviour (Ready, exec) |
| `fix` | repairs a given broken manifest or object | the end state works |
| `troubleshoot` | finds the **root cause** of a broken setup and fixes it properly (or reports a finding) | the cause is gone, not only the symptom; or `answer` |
| `incident` | **restores service now** with the least risky action (rollback, scale, cordon, divert traffic), often with several symptoms | the service works again, several mitigations accepted; guards that nothing got worse (no data loss, nothing extra deleted) |
| `imperative` | uses kubectl verbs (`create`, `expose`, `scale`, `set`, `patch`) | resulting state, sometimes markers like annotations |
| `rbac` | grants exactly the right permissions | `can-i` checks for allowed **and** denied actions |
| `network` | controls traffic | `exec` checks that succeed **and** checks with `fail: true` |
| `rollback` | undoes a bad change (teaches the tool; `incident` teaches the decision) | revision numbers + spec + availability |
| `helm` | installs/configures/authors charts | `helm` checks + resulting resources |
| `cleanup` | deletes the right things and nothing else | `absent` + "the rest is still there" |

## Patterns that work

**Setup creates the problem, checks describe the goal.** For troubleshooting, put the broken state in
`setup.manifests` and only check the end state. Don't check *how* it was fixed unless the description demands a
method (e.g. "use `rollout undo`", verified through the revision number).

**Behaviour over fields.** Prefer "client can reach the service" (`exec`) and "viewer cannot delete pods" (`can-i`)
over asserting a specific field layout. Many correct YAMLs exist; behaviour has one right answer.

**Always test both sides.** Network: one allowed path and one blocked path. RBAC: what's allowed and what isn't.
Otherwise "allow everything" or "deny everything" passes.

**Client Pods for traffic tests** go in setup:

```yaml
    apiVersion: v1
    kind: Pod
    metadata: {name: client, labels: {app: client}}
    spec:
      containers: [{name: main, image: busybox:1.37, command: [sleep, "86400"]}]
```

Add them to `waitFor: [pod/client]` when the check runs right after setup.

**Proving an imperative method was used.** Some commands leave fingerprints:
`kubectl create job --from=cronjob/x` sets the annotation `cronjob.kubernetes.io/instantiate: manual`;
`rollout undo` produces a new revision number; `--cascade=orphan` leaves Pods with no `ownerReferences`.

**Answers that depend on the cluster** (node names, identities, leader holders) use `fromResource`.

**Cluster-scoped objects** are named `kc-*`, listed in `cleanup.resources`, and called out in the description
("this is cluster-scoped, delete it when you're done").

**Node mutations** (labels, taints) use the `kubecracked.dev/` prefix, are removed in `cleanup.script`, and verified
in `cleanup.checks`. Avoid `NoExecute` taints and drains on real clusters.

**Waiting in setup.** `waitFor` handles Deployments/StatefulSets/DaemonSets (rollout status) and Pods (Ready). For
anything else, use `kubectl wait` in `setup.script`, which runs after manifests and `waitFor`.

## Pitfalls (each one has bitten us)

- YAML 1.1 turns `n`, `y`, `on`, `off`, `yes`, `no` into booleans. Don't use them as names or values unquoted.
- `read a b < <(cmd)` fails under `set -e` when the output has no trailing newline (jsonpath output doesn't).
  Use `a=$(cmd)`.
- busybox `nslookup` doesn't apply search domains. Use FQDNs.
- In alpine nginx, `localhost` may resolve to `::1` while a custom `listen 80;` is IPv4-only. Use `127.0.0.1`.
- Shell variables inside `solution.script` heredocs expand. Quote the heredoc delimiter (`<<'EOF'`) when writing
  templates containing `{{ }}` or `$`.
- `defaultMode: 0400` is octal in YAML but the API returns `256`. Assert on `256`.
- NetworkPolicy `ports` refer to the **Pod** port, not the Service port.
- Some fields are immutable (Pod resources, PVC storage class, selectors), so the fix may require recreating the
  object. That's a good lesson, but say so in hints.
- Images: pin tags, prefer `nginx:1.27-alpine`, `busybox:1.37`, `nginxinc/nginx-unprivileged:1.27-alpine`.

## Difficulty rubric

| level | shape |
|---|---|
| 1-2 | one object, one concept; often one kubectl command |
| 3-4 | a few fields or objects; single-fault debugging |
| 5-6 | several objects interacting (netpol + DNS, partitions, CRD schemas) |
| 7-8 | advanced APIs (CEL admission policies, L7 policies, CSRs, API Priority and Fairness) |
| 9-10 | capstones: many topics at once, or several simultaneous faults |

Points are difficulty × 10, so the rubric also sets the reward.

## Checklist before committing a challenge

- [ ] Description states every value the checks verify (names, namespace, numbers, images)
- [ ] 1-3 hints, from a nudge to almost the answer
- [ ] 1-3 `docs` with working URLs (`just docs-check <id>`) and, where it helps, an `explain` path
- [ ] `solution` present and correct
- [ ] Checks accept every reasonable solution and test behaviour where possible
- [ ] Anything outside the namespace is in `cleanup`
- [ ] With `tasks`: each one says what to do, its subtask names read as a checklist, and its setup is idempotent
- [ ] `just lint` passes
- [ ] `just dev-test <id>` is green, and `just dev-test-negative <id>` is green too (it reports `N/M checks fail unsolved`)
- [ ] For `type: cleanup`, `just dev-test-sabotage <id>` is green too (deleting everything must not pass)

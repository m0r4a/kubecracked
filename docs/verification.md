# The verification engine

Source: `internal/verify/engine.go` and `internal/verify/assert.go`.

## Flow

```
Engine.VerifyChecks(ctx, ch, checks, opts)
  └─ run(checks)
       for each check:
         timeout = max(check.timeout, opts.MinTimeout)   (0 if opts.NoWait)
         loop:
           res = runOne(check)          ← 30s context, recover() on panic
           stop if passed, timed out, or ctx cancelled
           sleep 2s
         append res; stop early if StopOnFail
  → Report{Results []CheckResult{Name, Passed, Message}, Duration}
```

`Report.Passed()` is true only if there is at least one result and all of them passed.

### Timeouts and retries

A check's `timeout` says how long the cluster may need to reach the expected state (a Pod becoming Ready, an HPA
getting metrics). It's only honoured when someone is waiting:

| caller | options | behaviour |
|---|---|---|
| TUI `v`, `kc verify` | `NoWait: true` | every check runs once, so feedback is instant |
| `kc verify --wait 60s` | `MinTimeout: 60s` | retry each check up to 60s |
| `kc dev test` | `MinTimeout: 120s, StopOnFail` | the solution was just applied, so give it time |

## Check types

Every check returns `""` for success or a reason string. The reason is what the user sees, so make it helpful and
spoiler-free.

### `resource` (default)

```yaml
- name: 3 replicas available
  resource: deployments          # anything Resolve understands
  objName: web                   # OR selector: app=web / fieldSelector: status.phase=Running
  namespace: other-ns            # optional; "" = cluster scope; default = challenge ns
  timeout: 60s
  count: {equals: 3}             # optional, assertion on the number of matched objects
  match: any                     # optional, default all
  absent: false                  # true = must NOT exist
  assert:
    - path: .status.availableReplicas
      equals: 3
```

Logic (`checkResource`):

1. Resolve the type. With `absent: true`, an unknown type counts as success.
2. With `objName` → Get, else List with label/field selectors.
3. `absent`: fail if anything was found. An object being deleted reports "still terminating".
4. `count` is evaluated first if present. Zero objects + `count` → only the count decides.
5. Zero objects and no `count` → "not found".
6. With `match: all` (default) every object must satisfy every assertion; with `match: any` one is enough.
   When several objects are involved, the failure message is prefixed with the object name.

### `can-i`

```yaml
- name: viewer cannot delete pods
  type: can-i
  as: system:serviceaccount:kc-role-001:viewer   # or a plain user like "jane"
  groups: []                                     # optional extra groups
  verb: delete
  group: ""                                      # API group: "" core, "apps", ...
  resource: pods
  subresource: log                               # optional
  objName: feature-flags                         # optional (resourceNames)
  namespace: ""                                  # optional; "" = cluster-wide question
  expect: false
```

It creates a `SubjectAccessReview`, the same thing `kubectl auth can-i --as` does. For ServiceAccount users it
automatically adds the implicit groups (`system:serviceaccounts`, `system:serviceaccounts:<ns>`,
`system:authenticated`), so bindings to those groups are evaluated correctly. Your kubeconfig user needs permission
to create SubjectAccessReviews (cluster admins have it).

### `exec`

```yaml
- name: intruder is blocked
  type: exec
  pod: intruder                  # OR selector: app=client (first Running pod)
  container: main                # optional
  namespace: other               # optional
  command: [wget, -qO-, -T, "3", http://backend]
  fail: true                     # expect a non-zero exit code
  output: {contains: Welcome}    # optional assertion on trimmed stdout
```

The Pod is checked to be **Running first**. Otherwise a "must fail" check would pass just because the Pod isn't
there. For the same reason, a `fail: true` check fails when kubectl itself fails (exit code -1, or stderr starting
with `error:` or `Error from server`), since then no traffic test ran. Connectivity tests use busybox `wget -T 3`, so
a dropped connection fails in about 3 seconds.

A challenge with no namespace and no `cleanup:` block has nothing to clean up. `VerifyCleanup` then returns one
passing result ("nothing to clean up") so the cleanup bonus is reachable.

### `helm`

```yaml
- name: rolled back
  type: helm
  release: api
  namespace: ...                 # optional
  query: history                 # status (default) | history | values | allValues
  absent: false                  # true = release must not exist
  assert:
    - path: '.items[-1:].revision'
      equals: 3
```

| query | command | JSON shape |
|---|---|---|
| `status` | `helm status -o json` | `{name, info: {status, description…}, config, version, namespace, manifest}` |
| `history` | `helm history -o json --max 100` | wrapped by the engine as `{items: [{revision, status, chart, app_version, description}]}` |
| `values` | `helm get values -o json` | only user-supplied values |
| `allValues` | `helm get values -o json --all` | merged values |

Helm v4's `status` output doesn't include chart metadata. To check which chart a release came from, use `history`
and `'.items[-1:].chart'` (`kc-web-0.1.0`), which works on Helm 3 and 4.

### `script`

```yaml
- name: logs contain the greeting
  type: script
  run: |
    kubectl logs printer -n "$KC_NS" | grep -q hello || { echo "logs: $(kubectl logs printer -n "$KC_NS" | head -1)"; exit 1; }
```

Runs with `bash -c` and `set -euo pipefail`, in the workspace directory, with `KC_ID`, `KC_NS`, `KC_WORKSPACE`.
Exit 0 = pass. On failure the **last line of output** becomes the message, so `echo` something useful before
`exit 1`. Use scripts as an escape hatch when the declarative checks can't express something (comparing two values,
counting nodes, server-side dry-runs).

### `file`

```yaml
- name: rendered.yaml has the Deployment
  type: file
  path: rendered.yaml            # relative to the workspace
  select: {kind: Deployment}     # first YAML document whose fields match
  assert:
    - path: .spec.replicas
      equals: 4
```

For outputs the user produces locally (`helm template`, `kubectl create --dry-run -o yaml`). Multi-document YAML is
split on `---` lines.

### `answer`

```yaml
- name: answer.txt names the node
  type: answer
  path: answer.txt
  fromResource:                  # compare with a live value (case-insensitive)
    resource: pods
    objName: lost
    path: .spec.nodeName
  assert:                        # and/or fixed assertions on the trimmed answer
    - equals: "42"
```

For "investigate and report" challenges. Lines starting with `#` are ignored (kc writes an instruction header
into empty `answer.txt` files). Failure messages are generic ("that is not the right answer") so they
don't leak the answer. Prefer `fromResource` whenever the value depends on the cluster.

## Assertions in depth

```yaml
assert:
  - path: '.spec.containers[?(@.name=="app")].image'
    equals: nginx:1.27-alpine
    message: optional custom failure text
```

### Paths

kubectl JSONPath ([reference](https://kubernetes.io/docs/reference/kubectl/jsonpath/)), braces optional:

| path | meaning |
|---|---|
| `.spec.replicas` | a field |
| `.spec.containers[0].image` | index |
| `.spec.containers[*].name` | all names (several values) |
| `'.spec.containers[?(@.name=="app")].image'` | filter |
| `'.metadata.annotations.kubernetes\.io/change-cause'` | keys with dots: escape them |
| `'.items[-1:].revision'` | last element (slice) |
| `'{.a}{.b}'` | two expressions, values concatenated in a list |

Quote paths with `[?(`, `\.` or `{` in YAML (single quotes are easiest).

The concatenation trick is handy to accept a field set at either of two levels:
`'{.spec.securityContext.runAsNonRoot}{.spec.containers[0].securityContext.runAsNonRoot}'` with `contains: "true"`.

### Operators

| operator | passes when |
|---|---|
| `equals: X` | the value (or space-joined values) as a string == `X` |
| `notEquals: X` | != `X` (passes when the path is missing) |
| `contains: X` | list: an element == `X`; map: has key `X`; string: substring |
| `notContains: X` | the opposite |
| `matches: re` | Go regexp matches the (joined) string |
| `exists: true/false` | the path resolves to a non-null value / doesn't |
| `gt/gte/lt/lte: N` | numeric comparison (numeric strings are parsed) |
| `in: [a, b]` | the (joined) value is one of the list |
| `len: N` | items of a single list or map, otherwise the number of values (`[*].name` with one container is 1) |
| *(none)* | the path must resolve to something |
| `each: true` + operator | apply the operator to every extracted value individually |

One operator per assertion (`gt/gte/lt/lte` together count as one): `kc lint` rejects more. `count` takes
`equals`/`gte`/..., not `len`.

### Semantics that matter

- **Everything is compared as strings.** `str()` formats numbers without trailing zeros, so `equals: 3` matches
  `int64(3)`, and `equals: "3"` matches too. Booleans become `"true"`/`"false"`.
- **Nils are dropped** before evaluation (`AllowMissingKeys` produces them for missing fields).
- **One value vs several.** One extracted value is a scalar. Several become a list: `equals`/`matches`/`in`
  compare the space-joined string, while `contains` looks for an element.
- **`count`** on a resource check is an assertion on a number. Its path is only used as a label.
- **`output`** on an exec check is an assertion on trimmed stdout.

### Writing good failure messages

The default message is `<path>: expected "X", got Y`, which is usually fine. Override it with `message:` when the
expected value would give the answer away, or when the path is cryptic (`expected the Deployment to be at revision 3
after rollout undo`).

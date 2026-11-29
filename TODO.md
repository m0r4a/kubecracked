# TODO

Findings from a full read of the code, ordered by priority. Each item says where, why it matters and a suggested fix.
Most are small and self-contained, so they make good first changes for getting to know the codebase.

Items are tagged in bold: **bug**, **risk** (correctness), **UX**, **refactor**, **tests**, **security**, **content**.

---

## P1: bugs

None known. The last QA pass (2026-11-23) fixed the cleanup check with nothing to clean, the detail pane
jumping to the top, multiplied watch loops, restarting a started challenge, `exec` checks with `fail: true` passing on
kubectl errors, non-atomic completion and the missing API timeout.

---

## P2: robustness and UX

None open. The embedded shell's keys are final (the owner accepted losing zsh's `alt+h`/`alt+q`/`alt+l`/`alt+d`/
`alt+n` inside it), and the Nerd Font width issue is fine as it is.

## P3: refactors

None pending. Done on 2026-11-24: versioned migrations (`store.migrations`, `PRAGMA user_version`), `kube.Settings`
instead of package globals, and per-check validation (`Check.problems`).

---

## Tests and CI

- **tests** Unit tests now cover every package with logic (table in docs/testing.md), including a TUI golden snapshot
  (`internal/tui/testdata/initial.golden`) and the verify engine's check types against client-go fakes
  (`kube/kubetest`), all without a cluster. Since 2026-11-27 also `newApp`'s kubeconfig precedence, `pickExam`,
  `pickDaily`, `runner.Verify` through tasks and one TUI key flow. Still thin: `exec` and `helm` checks (they shell
  out), `cluster` (kind and helm), and most TUI key handling.
- **tests** **`kc dev test --sabotage`** (done 2026-11-24): deletes a cleanup challenge's namespaces and cleanup
  resources and expects verification to fail. All 8 cleanup challenges pass it. It doesn't cover subtler shortcuts
  (recreating a protected object with the same name), which the UID guards handle per challenge.
- **tests** **Full regression** (recipe in `docs/testing.md`): last run 2026-11-29 on Kubernetes 1.36.4, 500 challenges,
  142 minutes: 497 passed with their solutions (capstone-019, ops-022 and ops-027 failed; all three fixed and
  tested alone afterwards), 500/500 fail `--negative`, 11/11 fail `--sabotage`. ops-022's failure was etcd's
  serving certificate keeping a kind node's old IP after a restart. Watch ops-011's reset in the next run: an
  empty `kc-ops-011` namespace was left behind. On 1.36 an earlier run caught ops-011 (etcd 3.6 has no `etcdctl-3.5`, the restore silently did nothing and etcd
  started empty, wiping the cluster); `kc dev test` now stops when the cluster is broken.
- **tests** **Timing-sensitive challenges** (reviewed 2026-11-24): `deploy-007`, `ds-006` and `deploy-018` no longer need
  the whole rollout to fit in their 20s window (the first replaced Pod is what a wrong strategy fails on),
  `ing-005` waits up to 180s for the Ingress controller, `pdb-004` evicts a Running Pod. Slow by nature, not
  flaky: `cm-008` and `secret-007` (kubelet volume refresh, up to ~2 minutes), `hpa-004` (metrics-server + HPA sync,
  240s), `ops-018` (Lease renewals), `cleanup-007` (long setup), `cnp-007` (only its reference solution reads
  Hubble). Still sampled inside the 30s check cap: `deploy-006`, `pods-027`.
- **tests** **CI** (GitHub Actions): `go vet`, `go test`, `kc lint` on every push. Optionally a nightly job that runs
  `just kind-up` + `just dev-test` and `just dev-test-negative`. It takes ~15 minutes and catches API/image drift.

---

## Security notes

- **risk** **`internet` is probed from the host**, not from a Pod (`kube.hasInternet`: HEAD to example.com, 3s). That's
  exact for `helm-004` (the helm CLI downloads the chart on the host) but only a guess for `cnp-003`, whose Pods
  need egress to the internet: a cluster with an egress firewall passes the probe and the challenge still can't
  work. A Pod-based probe would be exact but slow for `kc doctor`; the owner chose to keep the host probe.
- Node safety on real clusters (done 2026-11-24): challenges that label, taint or fill nodes need `node-changes`
  (kind, or `nodeChallenges: true`), and those that assume 2+ workers need `multi-worker`, so neither starts on an
  `existing` cluster by accident.

kc trusts its catalog completely:

- Setup, solution, cleanup and `script` checks run **arbitrary bash** with the user's kubeconfig.

That's fine for the embedded catalog. `files:` paths that escape the workspace are rejected by `Validate`
(`filepath.IsLocal`, since 2026-11-24). If you ever load third-party challenge packs (`--challenges`, a future
"community challenges" feature), also show a warning before running scripts from catalogs you didn't build.

---

## Content

- **content** **Docs links rot** (gateway-api.sigs.k8s.io moved every guide a day after they were added). `just docs-check`
  (`kc dev docs`) checks them all in seconds: 405 links OK on 2026-11-29 (bind-001's Binding page had moved to
  `kubernetes-api/definitions/`). Run it now and then, or in CI.
- **content** **Field-only challenges**: 27 challenges check no behaviour (no exec, script, can-i or status). Most are quizzes
  (`answer.txt`) or objects with nothing observable within the 30s cap (cj-003, pv-002, vac-001, lease-002,
  podtemplate-001, ns-001). ingclass-001 and sc-001 now dry-run an object without a class, and cj-001/cj-004 run a
  Job from the CronJob.

- **content** **More node challenges**: a full `/var` (without filling the host disk: a small tmpfs), kubelet client
  certificate rotation. (kubeadm join with a token and a kubeadm patch upgrade were added in batch 4 as ops-021
  and ops-022; expired API server certificate, crash-looping CNI agent, etcd restore, CoreDNS, static Pods,
  crictl, NoExecute taints and Lease renewals on 2026-11-24 as ops-011..018.)
- **content** **A rogue container found with crictl** doesn't work as a challenge: the kubelet kills any CRI sandbox it
  didn't create within ~100s. A container started with `ctr` in another containerd namespace would survive, but
  `crictl` can't see it either.

## Pending evaluation (owner: not now, maybe later)

- **CSI driver** in `kc cluster up` (csi-hostpath): unlocks VolumeSnapshot, volume expansion, RWX and block volumes.
- **Private registry inside kind**: unlocks ImagePullBackOff from bad credentials and mutable tags with
  `imagePullPolicy`.
- **Building images** (Dockerfile, `docker build` + `kind load`): a CKAD topic; needs a new requirement (docker and
  kind mode).
- **Research before writing**: kubelet client certificate rotation as a node challenge (kubeadm join and upgrade
  are done: ops-021, ops-022).

## Features (from the roadmap)

Done: `kc next`, `kc gc`, `kc daily`, `kc exam start|end`, `kc stats --json`, and since 2026-11-27 the daily in the
TUI (a Daily category on top of the list; a tab row countdown and a `D` key were dropped as clutter), notes per challenge (`m` / `alt+m`) and time per challenge (counted while the shell is
on screen). Still open, roughly by effort (the owner puts catalog quality first, so ask before starting any of
them):

1. Persist the last verification report per challenge (JSON column in `attempts`) so the TUI shows it after a restart.
2. Learning paths (ordered lists in `categories.yaml`, a "Paths" tab).
3. Notes: `kc notes <id>` to edit them in `$EDITOR` from a terminal (the TUI window is the only editor now).
4. Time: pause when the terminal loses focus (Bubble Tea's focus reports, `tea.View.ReportFocus`). Left out on
   purpose for now: reading the docs in the browser is part of solving, and tmux needs `focus-events on`.

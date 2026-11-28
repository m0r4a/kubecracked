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
- **tests** **Full regression** (recipe in `docs/testing.md`): last run 2026-11-25 on Kubernetes 1.36.4, 404 challenges,
  all green (27 node challenges with `-p 1`, 377 with `-p 8 --skip node-changes,node-access`, the same with
  `--negative`, and `--sabotage`: about 95 minutes in total). On 1.36 it caught ops-011 (etcd 3.6 has no `etcdctl-3.5`, the restore silently did nothing and etcd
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
  (`kc dev docs`) checks them all in seconds: 316 links OK on 2026-11-24. Run it now and then, or in CI.
- **content** **Field-only challenges**: 27 challenges check no behaviour (no exec, script, can-i or status). Most are quizzes
  (`answer.txt`) or objects with nothing observable within the 30s cap (cj-003, pv-002, vac-001, lease-002,
  podtemplate-001, ns-001). ingclass-001 and sc-001 now dry-run an object without a class, and cj-001/cj-004 run a
  Job from the CronJob.

- **content** **More node challenges**: kubeadm upgrade of a node, joining a node with a new token, a full `/var`
  (without filling the host disk: a small tmpfs), kubelet client certificate rotation. (Expired API server
  certificate, crash-looping CNI agent, etcd restore, CoreDNS, static Pods, crictl, NoExecute taints and Lease
  renewals were added on 2026-11-24 as ops-011..018.)
- **content** **A rogue container found with crictl** doesn't work as a challenge: the kubelet kills any CRI sandbox it
  didn't create within ~100s. A container started with `ctr` in another containerd namespace would survive, but
  `crictl` can't see it either.

## Features (from the roadmap)

Done: `kc next`, `kc gc`, `kc daily`, `kc exam start|end` and `kc stats --json`. Still open, roughly by effort
(the owner puts catalog quality first, so ask before starting any of them):

1. Daily challenge in the TUI (the exam runs inside the TUI since 2026-11-27, with its countdown).
2. Persist the last verification report per challenge (JSON column in `attempts`) so the TUI shows it after a restart.
3. Learning paths (ordered lists in `categories.yaml`, a "Paths" tab).
4. **Notes per challenge (asked by the owner, 2026-11-27, next up)**: a scratchpad window like the docs and nodes
   ones (a key in the list and an `alt+` key in the shell), editing Markdown and rendering it with glamour. Kept per
   challenge (a `notes` table in SQLite, or `notes.md` in the workspace so any editor works too), shown in the detail
   pane and exported by `kc stats --json` so a planning assistant can read how each challenge went.
5. **Time per challenge (asked by the owner, 2026-11-27, next up)**: a timer in the TUI that only counts while the
   embedded shell of that challenge is on screen (`termShown`, paused when hidden, when another window is open
   and while kc isn't running). Stored per challenge (seconds, a column in `progress` via a new migration), shown in
   the detail pane, the progress dashboard, `kc status` and `kc stats --json` (`secondsSpent`).

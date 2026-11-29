# kubecracked documentation

These docs explain how kubecracked works inside: what each package does, how data flows from a YAML file to a
green check mark in the TUI, and how to extend it. Read them alongside the code.

## Reading order

| # | Doc | What you get |
|---|---|---|
| 1 | [architecture.md](architecture.md) | The big picture: packages, dependencies between them, and the lifecycle of a challenge |
| 2 | [code-tour.md](code-tour.md) | A file-by-file walk through the code, in the order it's easiest to read |
| 3 | [verification.md](verification.md) | The verification engine in depth: check types, JSONPath, assertion semantics |
| 4 | [challenges.md](challenges.md) | How to write a challenge: the YAML schema, patterns that work, pitfalls |
| 5 | [tui.md](tui.md) | The Bubble Tea v2 app: model, messages, layout, async operations |
| 6 | [data-and-config.md](data-and-config.md) | SQLite schema, scoring, the config file, paths and precedence rules |
| 7 | [testing.md](testing.md) | Unit tests, the kind test cluster and `kc dev test` |
| 8 | [maintenance.md](maintenance.md) | Recipes for common changes, upgrading dependencies |
| 9 | [../TODO.md](../TODO.md) | Prioritized bugs, refactors, missing tests and security notes |

A good way to learn the code: read 1 and 2, then follow one command end to end with the code open. `kc verify
pods-001` is a good one: `cli/commands.go` → `runner.Verify` → `verify.Engine.VerifyChecks` → `checkResource` →
`Evaluate` → `store.RecordAttempt`.

## Glossary

| Term | Meaning |
|---|---|
| **Challenge** | One exercise: a `challenge.yaml` with description, optional setup, a reference solution and checks |
| **Catalog** | Every challenge loaded from `challenges/` (embedded in the binary, or from disk with `--challenges`) |
| **Check** | One verification step (a resource assertion, an RBAC question, an exec, a helm query, a script…) |
| **Assertion** | A JSONPath plus one operator (`equals`, `contains`, `exists`…) evaluated against an object |
| **Workspace** | `~/kubecracked/workspace/<id>/`, the user's working directory for a challenge |
| **Challenge namespace** | `kc-<id>`, created on start and deleted on reset |
| **Setup** | What `kc start` does to the cluster: create the namespace, apply manifests, run a script |
| **Reset** | Delete everything a challenge created: namespaces, listed cluster objects, helm releases |
| **Cleanup check** | Verifying the user removed everything themselves (`kc cleaned`), worth bonus points |
| **Managed cluster** | The local kind cluster kc creates with `kc cluster up` (default mode); `existing` mode uses your own cluster instead |
| **Requirement** | A cluster/host capability a challenge needs (`cilium`, `helm`, `metrics`, `ingress`, `default-storage`, `gateway-api`, `multi-worker`, `internet`, `service-topology`, `node-changes`, `node-access`) |
| **Prereq** | Another challenge that should be completed first (soft lock) |
| **Self-test** | `kc dev test`: apply the reference solution and verify it, to prove a challenge works |
| **Negative test** | `kc dev test --negative`: verify *without* the solution, to prove a challenge can't pass by accident |
| **Sabotage test** | `kc dev test --sabotage`: delete everything instead of cleaning up, to prove a cleanup challenge can't be solved that way |

## Repository at a glance

```
cmd/kc/            main package (5 lines of real code)
internal/          all Go code, one package per concern
challenges/        the catalog: YAML + embed.go
docs/              you are here
TODO.md            prioritized bugs / refactors / tests to do
justfile           build / check / test recipes
CLAUDE.md          condensed project notes for AI coding assistants
```

About 4,800 lines of Go, of which ~1,200 are the TUI. The rest of the repository is challenge YAML.

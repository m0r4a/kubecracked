# Maintenance guide

## Everyday commands

```bash
just                 # list recipes
just build           # ./kc with version from git describe
just run             # build + TUI (just run list --min 5 → any subcommand)
just check           # vet + unit tests + catalog lint
just install         # ~/.local/bin/kc
```

The version is injected with `-ldflags -X github.com/m0r4a/kubecracked/internal/cli.version=…`. Tag releases
(`git tag v0.1.0`) and `kc --version` will show them.

## Recipes for common changes

### Add a challenge

See [challenges.md](challenges.md). In short: copy a similar directory, change `id`, write the description, setup,
solution and checks, then `just lint && just dev-test <id> && just dev-test-negative <id>`.

### Add a category

1. Create `challenges/<category>/<resource>/...`.
2. Add the directory to the `//go:embed` line in `challenges/embed.go`. Without this, it works with `--challenges`
   but silently disappears from the built binary.
3. Add `{id, title, resources: [...]}` to `challenges/categories.yaml` (controls order and display name).

### Add a requirement (e.g. `gateway-api`, already done: see `hasAcceptedGatewayClass`)

1. Constant + entry in `KnownRequirements` (`internal/challenge/model.go`).
2. Detection in `kube.Client.Probe` (`internal/kube/client.go`), e.g. check for the `gateway.networking.k8s.io` group.
3. If it's an add-on, install it in `cluster.Up` (`internal/cluster/kind.go`) so the default cluster has it.
4. The TUI header and `kc doctor` iterate `KnownRequirements`, so they pick it up automatically.

### Add a check type

1. Constant + a case in `Check.problems` (its required fields), and any new fields on `Check` (`model.go`). Keep YAML names short and consistent.
2. Required-field validation in `Challenge.Validate`.
3. A `checkXxx(ctx, ch, ck) string` method in `verify/engine.go` and a `case` in `runOne`.
4. Document it in [verification.md](verification.md) and in `CLAUDE.md`.
5. Write a challenge that uses it and self-test it.

### Add an assertion operator

Field on `Assertion`, a `case` in `op()` (`verify/assert.go`), rows in `assert_test.go`, a line in
[verification.md](verification.md#operators).

### Add a config setting

1. Field on `config.Config` (or `Cluster`/`Filters`) with a `json:` tag.
2. Entry in `config.Keys` (`internal/config/set.go`) so `kc config set` accepts it, plus a case in `set_test.go`.
3. A commented line in `config.Template`.
4. Document it in [data-and-config.md](data-and-config.md#the-config-file).

### Add a CLI command

Add a function `xxxCmd(app **App) *cobra.Command` in `cli/commands.go`, or in its own file when it's big (use
`withChallenge` for `<id>` commands and `signalCtx` for anything touching the cluster), and register it in
`root.AddCommand(...)` in `Execute`. If the TUI should have it too, see
[tui.md](tui.md#adding-a-key-binding).

### Change scoring

`runner.Points` / `runner.CleanupBonus`. Points are frozen at completion, so changes only affect future completions.
Update the help text in `help.go` and [data-and-config.md](data-and-config.md#scoring).

### Changing the database schema

The base schema (`schema` in `store.go`) is `CREATE TABLE IF NOT EXISTS`: leave it as it is. Every change after it
goes at the **end** of `migrations`, one SQL statement per entry:

```go
var migrations = []string{
	`ALTER TABLE attempts ADD COLUMN report TEXT`,
}
```

`Open` runs the ones the database hasn't run yet, each in a transaction together with `PRAGMA user_version = N`, so
a database is never left half migrated. Never edit or remove a migration once it's released: databases out there
already ran it. `TestMigrations` shows the pattern.

Never rename challenge IDs: they're the keys of the progress tables.

## Upgrading dependencies

Always check what's actually the latest:

```bash
for m in charm.land/bubbletea/v2 charm.land/bubbles/v2 charm.land/lipgloss/v2 charm.land/glamour/v2 \
         github.com/charmbracelet/x/vt github.com/charmbracelet/x/xpty \
         github.com/spf13/cobra modernc.org/sqlite k8s.io/client-go k8s.io/apimachinery k8s.io/api sigs.k8s.io/yaml; do
  printf '%-28s ' $m; curl -s https://proxy.golang.org/$m/@latest | sed 's/.*"Version":"\([^"]*\)".*/\1/'; echo
done
go get <module>@<version> && go mod tidy && just check
```

Things to watch:

- **client-go / apimachinery / api** move together. Keep them on the same minor version.
- **Charm** libraries: read release notes for breaking changes. The TUI depends on the `View`, key message and
  Bubbles setter APIs. `x/vt` and `x/xpty` are pre-1.0 (embedded shell, `tui/term.go`): after upgrading them, open
  `t` and try the prompt, nvim, ctrl+c and a window resize.
- **Kubernetes APIs in challenges** get deprecated: `kubectl api-resources` on a new cluster version, then run the
  full `just dev-test` on a kind cluster with the new `kindest/node` image.
- **Cilium / metrics-server** install the latest chart by default. After a new release: `just kind-down && just kind-up`
  and rerun `just dev-test -c cilium,networking,autoscaling`. Pin with `cluster.ciliumVersion` if something breaks.
- **Container images in challenges** (`nginx:1.27-alpine`, `busybox:1.37`…) are pinned on purpose. Bump them with a
  search-and-replace and a full `dev-test`.

## Known issues and refactors

The prioritized list of bugs, robustness issues, refactors, missing tests and security notes lives in
[`TODO.md`](../TODO.md) at the repository root. Keep it up to date: remove items when fixed, add new findings.

## Roadmap ideas

The coverage gaps (resources without challenges, thin types, difficulty distribution) and product ideas are listed in
`CLAUDE.md` under "Gaps and next steps". The short version:

- Grow towards ~1000 challenges, at least 5 per api-resource, weighted by importance.
- More `fix`, `rollback` and L7–L10 challenges; capstones.
- Webhooks, DRA, review APIs, multi-CIDR Services, the remaining Cilium CRDs.
- Learning paths, timed exam mode, `kc next`, daily challenge, notes, `kc gc` for leftovers.

# kubecracked — `just` to list recipes

bin := "kc"
prefix := env("PREFIX", home_directory() / ".local")
version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
ldflags := "-s -w -X github.com/m0r4a/kubecracked/internal/cli.version=" + version

# Separate kind cluster for testing challenges (not your learning cluster).
# Never point dev-test at a real cluster.
test_cluster := "kubecracked-test"
kind_kubeconfig := env("KIND_KUBECONFIG", justfile_directory() / ".kind-kubeconfig")

[private]
default:
    @just --list --unsorted

# Build ./kc
build:
    go build -trimpath -ldflags '{{ldflags}}' -o {{bin}} ./cmd/kc

# Install kc into $PREFIX/bin (default ~/.local/bin)
install: build
    install -Dm755 {{bin}} {{prefix}}/bin/{{bin}}

# Remove kc from $PREFIX/bin
uninstall:
    rm -f {{prefix}}/bin/{{bin}}

# Build and open the TUI (extra args go to kc)
run *args: build
    ./{{bin}} {{args}}

# Unit tests
test:
    go test ./...

# go vet
vet:
    go vet ./...

# Validate the challenge catalog
lint: build
    ./{{bin}} --challenges challenges lint

# vet + tests + catalog lint
check: vet test lint

# Apply reference solutions on the kind cluster: `just dev-test pods-001 svc-002`, `just dev-test -c helm`, `just dev-test --all`
dev-test *args="--all": build
    ./{{bin}} --kubeconfig {{kind_kubeconfig}} --challenges challenges dev test -p 8 {{args}}

# Same, but expect every challenge to FAIL unsolved
dev-test-negative *args="--all": build
    ./{{bin}} --kubeconfig {{kind_kubeconfig}} --challenges challenges dev test -p 8 --negative {{args}}

# Cleanup challenges: delete everything instead of cleaning up and expect verification to FAIL
dev-test-sabotage *args="--all": build
    ./{{bin}} --kubeconfig {{kind_kubeconfig}} --challenges challenges dev test -p 8 --sabotage {{args}}

# Check every docs link of the catalog (HTTP 200, no redirect stub, #anchor present)
docs-check *ids: build
    ./{{bin}} --challenges challenges dev docs {{ids}}

# Create the kind test cluster (same setup as `kc cluster up`, separate name and kubeconfig)
kind-up: build
    ./{{bin}} cluster up --name {{test_cluster}} --write-kubeconfig {{kind_kubeconfig}}

# Delete the kind test cluster
kind-down: build
    ./{{bin}} cluster down --name {{test_cluster}} --yes
    rm -f {{kind_kubeconfig}}

# Remove build output
clean:
    rm -f {{bin}}

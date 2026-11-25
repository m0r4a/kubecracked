# kubecracked — `just` to list recipes

bin := "kc"
prefix := env("PREFIX", home_directory() / ".local")
version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
ldflags := "-s -w -X github.com/m0r4a/kubecracked/internal/cli.version=" + version

# Separate kind cluster for testing challenges (not your learning cluster).
# Never point dev-test at a real cluster.
test_cluster := "kubecracked-test"
kind_kubeconfig := env("KIND_KUBECONFIG", justfile_directory() / ".kind-kubeconfig")

# Your own kind cluster (`kc cluster up`), stopped during `just regression`.
own_cluster := "kubecracked"
own_kubeconfig := env("XDG_DATA_HOME", home_directory() / ".local" / "share") / "kubecracked" / ("kind-" + own_cluster + ".kubeconfig")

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

# Full regression on the test cluster (node challenges alone, --negative, --sabotage); pauses your own kind cluster
regression: build
    #!/usr/bin/env bash
    set -uo pipefail
    kc=(./{{bin}} --kubeconfig {{kind_kubeconfig}} --challenges challenges dev test)
    # Challenges that break or change nodes can't share the cluster with anything else.
    files=$( { grep -rlE '^requires:.*node-(changes|access)' challenges --include=challenge.yaml; find challenges/operations -name challenge.yaml; } | sort -u)
    serial=$(sed -n 's/^id: //p' $files | sort | tr '\n' ' ')
    categories=$(ls -d challenges/*/ | xargs -n1 basename | grep -vx operations | paste -sd,)
    skip=node-changes,node-access

    own=$(docker ps -q --filter label=io.x-k8s.kind.cluster={{own_cluster}})
    if [ -n "$own" ]; then
        echo "stopping your kind cluster {{own_cluster}} until the regression ends"
        docker stop $own > /dev/null
    fi
    restart() {
        [ -n "$own" ] || return
        echo "starting your kind cluster {{own_cluster}} again"
        docker start $own > /dev/null
        # Right after a start the nodes may still show their old Ready status: wait for the system Pods too.
        sleep 30
        if ! { kubectl --kubeconfig "{{own_kubeconfig}}" wait --for=condition=Ready nodes --all --timeout=5m &&
               kubectl --kubeconfig "{{own_kubeconfig}}" wait --for=condition=Ready pods --all -n kube-system --timeout=5m; } > /dev/null; then
            echo "{{own_cluster}} isn't Ready: check it with kc cluster status, or recreate it with kc cluster down && kc cluster up"
        fi
    }
    trap restart EXIT

    failed=()
    phase() {
        local name=$1
        shift
        echo
        echo "== $name"
        "${kc[@]}" "$@" || failed+=("$name")
    }
    start=$(date +%s)
    phase "node challenges (one at a time)" -p 1 $serial
    phase "every other challenge" -p 8 -c "$categories" --skip "$skip"
    phase "node challenges, unsolved" -p 1 --negative $serial
    phase "every other challenge, unsolved" -p 8 --negative -c "$categories" --skip "$skip"
    phase "cleanup challenges, sabotaged" -p 8 --sabotage --all
    echo
    echo "regression took $(( ($(date +%s) - start) / 60 )) minutes"
    if [ ${#failed[@]} -gt 0 ]; then
        echo "failed phases: ${failed[*]}"
        exit 1
    fi
    echo "every phase passed"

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

set shell := ["bash", "-euo", "pipefail", "-c"]

frontend:
    cd controlplane/web && npm ci && npm run build

version := env("M_FACTORY_VERSION", "dev")

build: frontend
    mkdir -p bin
    go build -trimpath -ldflags="-X main.version={{version}}" -o bin/m-factory ./controlplane
    go build -trimpath -ldflags="-X main.version={{version}}" -o bin/m-runner ./runner

# Start the local control plane.
control-plane: build
    ./bin/m-factory init "${M_FACTORY_DIR:-../m-factory-dev}" > /dev/null
    cd "${M_FACTORY_DIR:-../m-factory-dev}" && "$OLDPWD/bin/m-factory" start

# Start a local runner.
runner: build
    cd "${M_FACTORY_DIR:-../m-factory-dev}" && "$OLDPWD/bin/m-runner" start

# Start the local control plane and a runner together.
local: build
    #!/usr/bin/env bash
    set -euo pipefail

    cleanup() {
        trap - EXIT INT TERM
        while IFS= read -r child_pid; do
            kill "$child_pid" 2>/dev/null || true
        done < <(jobs -pr)
        wait 2>/dev/null || true
    }
    trap cleanup EXIT
    trap 'exit 130' INT TERM

    # M-Factory runs from its config directory. init keeps files that exist.
    directory=${M_FACTORY_DIR:-../m-factory-dev}
    binary="$PWD/bin/m-factory"
    runner="$PWD/bin/m-runner"
    "$binary" init "$directory" >/dev/null
    cd "$directory"
    "$binary" start &
    control_plane_pid=$!
    "$runner" start &
    runner_pid=$!

    status=0
    while true; do
        if ! kill -0 "$control_plane_pid" 2>/dev/null; then
            wait "$control_plane_pid" || status=$?
            break
        fi
        if ! kill -0 "$runner_pid" 2>/dev/null; then
            wait "$runner_pid" || status=$?
            break
        fi
        sleep 1
    done
    exit "$status"

# The recipes below run in every module of go.work: the repository root has no
# go.mod, so ./... there matches no packages. go-modules prints the module
# directories and fails unless they are exactly the six modules, so a broken
# or missing go.work, or GOWORK=off, fails a check instead of skipping it.
modules := "go list -m -f '{{.Dir}}'"
expected_modules := "bdd controlplane e2e runner shared testkit"

go-modules:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! listed="$({{modules}})"; then
        echo "go-modules: go list -m failed; run from the repository with go.work and without GOWORK=off" >&2
        exit 1
    fi
    names="$(while IFS= read -r module; do basename "$module"; done <<< "$listed" | sort | tr '\n' ' ')"
    if [ "${names% }" != "{{expected_modules}}" ]; then
        echo "go-modules: go.work lists [${names% }], want [{{expected_modules}}]; run from the repository with go.work and without GOWORK=off" >&2
        exit 1
    fi
    printf '%s\n' "$listed"

test:
    #!/usr/bin/env bash
    set -euo pipefail
    modules="$(just go-modules)"
    while IFS= read -r module; do
        if [ "$(basename "$module")" = bdd ]; then continue; fi
        (cd "$module" && go test -race ./...)
    done <<< "$modules"
    # bdd runs the product as separate processes built without -race, so the
    # race detector in the test process would check nothing. -count=1 because
    # the go test cache does not see changes to the product it builds with an
    # external command.
    (cd bdd && go test -count=1 ./...)
    # These tests read what go test cannot see: go list output, go.mod files and
    # the docs outside the e2e module. A cached pass could hide a broken rule or
    # link, so they always run again.
    (cd e2e && go test -race -count=1 ./boundaries/... ./examples/...)

vet:
    #!/usr/bin/env bash
    set -euo pipefail
    modules="$(just go-modules)"
    while IFS= read -r module; do (cd "$module" && go vet ./...); done <<< "$modules"

staticcheck_version := "v0.8.2"

staticcheck:
    #!/usr/bin/env bash
    set -euo pipefail
    modules="$(just go-modules)"
    while IFS= read -r module; do (cd "$module" && go run honnef.co/go/tools/cmd/staticcheck@{{staticcheck_version}} ./...); done <<< "$modules"

build-all:
    #!/usr/bin/env bash
    set -euo pipefail
    modules="$(just go-modules)"
    while IFS= read -r module; do (cd "$module" && go build ./...); done <<< "$modules"

tidy-check:
    #!/usr/bin/env bash
    set -euo pipefail
    modules="$(just go-modules)"
    while IFS= read -r module; do (cd "$module" && go mod tidy -diff); done <<< "$modules"

format-check:
    #!/usr/bin/env bash
    set -euo pipefail
    tmp="$(mktemp)"
    trap 'rm -f "$tmp"' EXIT
    git ls-files -z --cached --others --exclude-standard -- '*.go' > "$tmp"
    go_files=()
    while IFS= read -r -d '' file; do
        if [ -f "$file" ]; then
            go_files+=("$file")
        fi
    done < "$tmp"
    if [ "${#go_files[@]}" -gt 0 ]; then
        files="$(gofmt -l -- "${go_files[@]}")"
        if [ -n "$files" ]; then
            printf '%s\n' "$files"
            exit 1
        fi
    fi

check:
    python3 -m unittest discover -s scripts -p 'test_*.py'
    python3 -m unittest discover -s deploy/kubernetes -p 'test_*.py'
    python3 -m unittest discover -s deploy/cloudrun -p 'test_*.py'
    cd controlplane/web && npm ci && npm test && npm run build
    just format-check
    just tidy-check
    just vet
    just staticcheck
    just test
    just build-all

set shell := ["bash", "-euo", "pipefail", "-c"]

shell_scripts := "deploy/pi-os/*.sh deploy/pi-os/pipanda-camera-source deploy/pi-os/pipanda-camera-test deploy/pi-os/pipanda.bash-completion deploy/pi-os/tests/*.sh web/e2e/run.sh"

# Show available development commands.
default:
    @just --list

# Install frontend dependencies from the lockfile.
install:
    bun install --cwd web --frozen-lockfile

# Run the backend with simulated printers on port 8080. Pair it with `just web`.
dev:
    go run ./cmd/simulator

# Run the real backend, for example `just run setup` or `just run serve`.
run *args:
    go run . {{args}}

# Run the Vite development server, which passes API requests to port 8080.
web *args:
    bun run --cwd web dev {{args}}

# Build the pipanda binary with the web app inside.
build version="dev": web-build
    go build -trimpath -ldflags "-s -w -X main.version={{version}}" -o dist/pipanda .

# Build the static binary for a 64-bit Raspberry Pi.
cross-pi version="dev": web-build
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version={{version}}" -o dist/pipanda-arm64 .
    # The web app must be inside; an empty web/dist builds without an error.
    grep -q '/assets/index-' dist/pipanda-arm64

# Format Go and Nix sources.
fmt:
    gofmt -w $(git ls-files '*.go')
    nixfmt devenv.nix

# Check formatting without changing files.
fmt-check:
    test -z "$(gofmt -l $(git ls-files '*.go') | tee /dev/stderr)"
    nixfmt --check devenv.nix

# Run the Go checks and tests.
test:
    go vet ./...
    go test ./...

# Run the Go tests with the race detector, which needs a C compiler.
test-race:
    CGO_ENABLED=1 go test -race ./...

# Type-check the frontend.
web-check:
    bun run --cwd web check

# Build the frontend into web/dist, where the binary embeds it from.
web-build:
    bun run --cwd web build

# Test the built app in Chromium against simulated printers.
web-e2e: web-build
    web/e2e/run.sh

# Check the Raspberry Pi scripts, installer and camera configuration.
deploy-check:
    for f in {{shell_scripts}}; do bash -n "$f"; done
    shellcheck {{shell_scripts}}
    yq eval deploy/pi-os/go2rtc.yaml >/dev/null
    yq eval deploy/pi-os/go2rtc-dashboard.yaml >/dev/null
    bash deploy/pi-os/tests/run.sh

# Run the fast checks.
check: fmt-check test web-check

# Run everything.
ci: check deploy-check web-e2e cross-pi

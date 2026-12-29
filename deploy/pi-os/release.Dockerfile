# syntax=docker/dockerfile:1

# Checks the source and builds the files of a release. Run from the repository:
#   docker buildx build -f deploy/pi-os/release.Dockerfile \
#     --build-arg VERSION=1.2.3 --output release .
# The stages run in parallel, and the cache mounts outlive a change of the source.

FROM docker.io/oven/bun:1.4 AS web
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN --mount=type=cache,id=pipanda-bun,target=/root/.bun/install/cache \
    bun install --frozen-lockfile
COPY web/ ./
# This also checks the types.
RUN bun run build

FROM docker.io/library/golang:1.27-bookworm AS source
WORKDIR /src
ENV CGO_ENABLED=0
COPY . .

FROM source AS go-check
RUN --mount=type=cache,id=pipanda-go-mod,target=/go/pkg/mod \
    --mount=type=cache,id=pipanda-go-build,target=/root/.cache/go-build \
    test -z "$(gofmt -l . | tee /dev/stderr)" && \
    go vet ./... && \
    go test ./... && \
    touch /passed

FROM docker.io/library/debian:bookworm-slim AS tools
RUN apt-get update && \
    apt-get install --yes --no-install-recommends shellcheck && \
    rm -rf /var/lib/apt/lists/*
WORKDIR /src

FROM tools AS script-check
COPY deploy deploy
COPY web/e2e/run.sh web/e2e/run.sh
RUN set -eu; \
    scripts="$(ls deploy/pi-os/*.sh deploy/pi-os/tests/*.sh) web/e2e/run.sh \
      deploy/pi-os/pipanda-camera-source deploy/pi-os/pipanda-camera-test deploy/pi-os/pipanda.bash-completion"; \
    for script in $scripts; do bash -n "$script"; done; \
    shellcheck $scripts; \
    bash deploy/pi-os/tests/run.sh; \
    touch /passed

FROM source AS binary
COPY --from=web /src/web/dist web/dist
ARG VERSION
# An empty web/dist builds without an error, so look for the web app.
RUN --mount=type=cache,id=pipanda-go-mod,target=/go/pkg/mod \
    --mount=type=cache,id=pipanda-go-build,target=/root/.cache/go-build \
    GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/pipanda . && \
    grep -q '/assets/index-' /out/pipanda

FROM tools AS installer
ADD --chmod=0755 --checksum=sha256:359fabade8a7a51e81a55fe6df6b0ef81764a5e1d63179577534eaaa71904b50 \
    https://github.com/AlexxIT/go2rtc/releases/download/v1.9.14/go2rtc_linux_arm64 /in/go2rtc
COPY deploy deploy
COPY --from=binary /out/pipanda /in/pipanda
# Nothing is released unless the checks passed.
COPY --from=go-check /passed /in/go-check
COPY --from=script-check /passed /in/script-check
ARG VERSION
RUN set -eu; \
    mkdir /release /tmp/extracted /tmp/staged; \
    bash deploy/pi-os/make-installer.sh "$VERSION" /in/pipanda /in/go2rtc "/release/pipanda-$VERSION-aarch64.run"; \
    cd /release; \
    cp "pipanda-$VERSION-aarch64.run" pipanda-latest-aarch64.run; \
    for file in *.run; do sha256sum "$file" >"$file.sha256"; done; \
    cp /src/deploy/pi-os/bootstrap.sh install.sh; \
    ./pipanda-latest-aarch64.run --extract /tmp/extracted; \
    bash /tmp/extracted/install.sh --root /tmp/staged; \
    test -x /tmp/staged/usr/local/bin/pipanda; \
    test -x /tmp/staged/usr/local/bin/pipanda-update; \
    test -f /tmp/staged/etc/systemd/system/pipanda.service

FROM scratch
COPY --from=installer /release /

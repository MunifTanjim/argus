# syntax=docker/dockerfile:1
#
# Three stages. `argus-test` carries a scripted fake claude for internal/e2elive.
# `argus-demo` carries the real Claude Code CLI for scripts/demo.sh and compose.
# The two agents never share an image: the real CLI installs itself at
# /usr/local/bin/claude, which is where the fake lives.
#
# Build context is the REPO ROOT because assets.go //go:embed's
# app/android/.../ic_launcher.png.

# ---- builder -----------------------------------------------------------------
FROM golang:1.26-alpine AS builder
RUN apk add --no-cache bash git pkgconf xz
# Zig builds libghostty-vt and links argus. Keep the version and checksums in
# step with scripts/libghostty.env.
ARG ZIG_VERSION=0.17.1
ARG ZIG_SHA256_X86_64=3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a
ARG ZIG_SHA256_AARCH64=a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795
RUN arch=$(uname -m) && \
    case "$arch" in x86_64) sum=$ZIG_SHA256_X86_64 ;; aarch64) sum=$ZIG_SHA256_AARCH64 ;; *) exit 1 ;; esac && \
    wget -q -O /tmp/zig.tar.xz "https://ziglang.org/download/${ZIG_VERSION}/zig-${arch}-linux-${ZIG_VERSION}.tar.xz" && \
    echo "${sum}  /tmp/zig.tar.xz" | sha256sum -c - && \
    mkdir /opt/zig && tar -xJf /tmp/zig.tar.xz -C /opt/zig --strip-components=1 && \
    ln -s /opt/zig/zig /usr/local/bin/zig && rm /tmp/zig.tar.xz
ARG VERSION=docker-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# libghostty-vt is built in its own layer, before the sources are copied, so
# that the layer changes only with the pins in scripts/libghostty.env. A layer
# cache (local, or the CI cache) then skips the build. .dockerignore leaves
# .cache/ out of the context, so the COPY below keeps this build.
COPY scripts/libghostty.sh scripts/libghostty.env scripts/
RUN --mount=type=cache,target=/root/.cache/zig scripts/libghostty.sh build >/dev/null
COPY . .
# argus links libghostty-vt with cgo. scripts/libghostty.sh targets musl and
# links statically, so the binary runs on both Alpine (musl) and Debian.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/root/.cache/zig \
    eval "$(scripts/libghostty.sh env)" && \
    go build -ldflags "-X main.version=${VERSION}" -o /out/argus ./cmd/argus
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /out/claude ./cmd/fakeclaude

# ---- runtime-base ------------------------------------------------------------
FROM alpine:3 AS runtime-base
# ca-certificates: outbound TLS (e.g. web-push). tini: clean PID 1 signal
# handling. tmux: agent sessions live here. procps: discovery shells out to
# BSD-style `ps -ax -o pid= -o tty= ...` (busybox ps rejects these flags).
# git: repo-name detection.
RUN apk add --no-cache ca-certificates tini tmux procps git \
    && adduser -D -h /home/argus argus
COPY --from=builder /out/argus /usr/local/bin/argus
USER argus
WORKDIR /home/argus
ENV HOME=/home/argus
EXPOSE 8443
ENTRYPOINT ["/sbin/tini", "--", "argus"]

# ---- argus-test --------------------------------------------------------------
FROM runtime-base AS argus-test
COPY --from=builder /out/claude /usr/local/bin/claude

# ---- argus-demo --------------------------------------------------------------
FROM runtime-base AS argus-demo
USER root
# nodejs/npm: install the Claude Code CLI. libc6-compat: musl shim in case the
# claude CLI ships a glibc-linked helper (see docker/README.md fallback).
RUN apk add --no-cache nodejs npm libc6-compat \
    && npm install -g @anthropic-ai/claude-code
USER argus

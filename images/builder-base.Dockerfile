# builder-base — rootfs for the ephemeral builder microVM (spec §4.5, ADR-003).
# Contains BuildKit, Railpack, git, and the OCI exporter. Builds run INSIDE this
# VM so untrusted `npm install` gets VM-grade isolation; the 2 GB RAM cap is the
# VM boundary. Never run builds in a host container.
#
# Multi-arch: TARGETARCH is set automatically by `docker buildx build`. The
# Production and acceptance use linux/amd64. The image remains multi-arch so
# CI can verify that the cross-compiled guest binaries and upstream assets stay
# complete for every published platform.
#
# Railpack, BuildKit, and runc are compiled from checksum-pinned sources
# below so the image does not inherit stale Go dependencies from opaque
# upstream binaries. Versions are pinned via build-args so CI can override
# them per release without churning this file.

# ---- railpack (Node/Python builder, spec §4.5) ---------------------------
# Keep the matching frontend release (railpackFrontendRef in
# guest/init/main_linux.go), but build the CLI from its checksum-pinned source
# with this image's Go toolchain and check its Go dependency floors (see the
# railpack-build stage) rather than importing the upstream binary.
#
# The frontend runs on this image's BuildKit daemon (BUILDKIT_VERSION), not on
# the BuildKit it was built against (0.35.1 for Railpack 0.46.1). Since
# 2026-12-19 the daemon (0.35.2) is at least as new as that client, so every
# capability Railpack can request exists; Railpack's LLB generator
# (buildkit/build_llb) is unchanged since 0.38.0. Recheck when either moves.
ARG RAILPACK_VERSION=0.46.1
ARG RAILPACK_SOURCE_SHA256=68bd1ab2717b11e1fbb8be237f7ca80f67ea4dab556a13bf7d3ed466d0cf08ee

# Railpack bootstraps the mise named in its core/mise/version.txt (2026.12.3
# for 0.46.1) and otherwise downloads it on every build. Stage that musl
# asset so guest-init can seed Railpack's expected cache path before prepare
# runs. It is the same mise as the railpack-builder:mise-<version> image the
# plan's install step runs in, so bump both together with RAILPACK_VERSION.
ARG MISE_VERSION=2026.12.3
ARG MISE_SHA256_AMD64=17e3120b67781b93da3d49c0dc62e287f2576e338b32f5d1c3095c9de7d2ba1e
ARG MISE_SHA256_ARM64=7777120ca0a3fb2f0394122fe25a556b7b84a7b450cd18a340fb825cbd1b99b4

# ---- buildkit (Dockerfile builds, spec §4.5 fallback path) ----------------
# Rootless inside the VM — rootless-runc inside a VM is functionally root, and
# the VM boundary is the actual security perimeter (ADR-003).
# 0.35.2 fixes CVE-2026-147362..147366 and CVE-2026-148832 (Git ref/tag
# cache poisoning, unsigned tag text, buildkitd crashes; 2026-12-10).
ARG BUILDKIT_VERSION=0.35.2
ARG BUILDKIT_SOURCE_SHA256=7912de3a25c79658ce09e48fdc54da27b46d4c118b7d1290b90c0b2e6b932c45
ARG BUILDKIT_REVISION=44bd8481ac316b532d5514834d7796cfcd1f4ec6
ARG GO_ARCHIVE_VERSION=0.3.0
# BuildKit 0.35.2 requires gRPC v1.85.1; pinning it keeps the build exact.
ARG BUILDKIT_GRPC_VERSION=1.85.1
# BuildKit 0.35.2 selects klauspost/compress v1.20.2; keep the floor at the
# release that fixed GO-2026-6865 (HIGH) and later.
ARG BUILDKIT_COMPRESS_VERSION=1.20.3
# BuildKit 0.35.2 requires containerd v2.4.2; build it with v2.4.3, the
# current patched release (the one Railpack 0.46.1 requires as well). The
# 2.3 line it used to get (2.3.7) would now be a downgrade.
ARG CONTAINERD_VERSION=2.4.3
# BuildKit 0.35.2 selects go.opentelemetry.io/otel/sdk v1.47.0, the release
# that fixed GHSA-q7gw-24fr-5p69 (attribute length limit bypass). The BuildKit build
# raises every stable otel module it requires to this release; a retired
# module without it (exporters/jaeger) keeps its version and still links the
# patched sdk/trace. Railpack 0.46.1 already requires v1.48.0.
ARG OTEL_VERSION=1.47.0
ARG RUNC_EBPF_VERSION=0.22.0
ARG RUNC_CGROUPS_VERSION=0.1.0

# runc 1.5.4 fixes CVE-2026-151720 (tmpcopyup follows symlinks, HIGH,
# 2026-12-18) and CVE-2026-119101 (fixed in 1.5.3, HIGH). Upstream release
# binaries embed an older golang.org/x/net and Go toolchain, so build
# the same release from checksum-pinned source with the image's Go 1.26.12
# toolchain and an explicit dependency floor. The static-pie result runs on
# Alpine without inheriting the host libc.
ARG RUNC_VERSION=1.5.4
ARG RUNC_SOURCE_SHA256=ae97415d626e82c0e579adc72161494ca485318bdd7364e1bfa644b8e6e4b767

# ---- guest-init version (issue #938 / PR-B / ADR-114) -------------------
# Multi-arch builds CANNOT pre-stage guest-init in the build context because
# both arches would overwrite the same host path (review finding #2 on PR
# #940). Instead, build guest-init inside the Dockerfile via cross-compile
# so each arch's binary lands in its own image. The Go builder base is
# digest-pinned via images/Dockerfile.lock just like alpine:3.23 below.
# Issue #938: building guest-init inside the image (instead of in the
# workflow) also keeps each published architecture self-contained without
# per-arch files in the build context.
# Note: the version is intentionally baked into the FROM line (no ARG)
# so images/Dockerfile.lock has a literal "golang:1.26.12" alias to
# match against. Bumping the Go version is a two-step: change this
# line, run `make images-lock-update` to refresh the lock and digest.
# BuildKit v0.32.x requires Go 1.26.3 or newer. Use 1.26.12 so the
# builder includes the standard-library security fixes released after
# 1.25.9; the repo's `tool` directive also rejects older
# toolchains with `unknown directive: tool` (verified during PR #940
# review).

# ---- stage 1: build guest-init for the target arch -----------------------
# Image registry digest pinned via images/Dockerfile.lock; make
# images-lock-update resolves the current digest and rewrites BOTH
# this line and the lock entry. The base manifest-list digest pins
# every per-arch child manifest so buildx's per-arch resolution
# stays race-free under multi-arch build (per-arch digests are not
# stable across re-pulls, but the manifest-list digest is). Use the native
# build platform for the toolchain and cross-compile the target artifact; this
# avoids emulating the Go compiler for arm64 multi-arch builds.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26.12@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS guest-init-build
WORKDIR /src
# guest-init is a pure-Go binary; no submodule vendoring needed. The
# repository is the build context, so COPY . picks up the whole tree.
# .dockerignore (repo root) keeps secrets, .git, and local caches out.
COPY . /src
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
      go build -trimpath -tags linux \
        -o /out/faas-guest-init ./guest/init

# Railpack is compiled from its checksum-pinned source with the image's Go
# 1.26.12 toolchain, so the binary never carries an older upstream Go
# standard library. Railpack 0.46.1's own go.mod already requires patched
# x/crypto v0.60.0, containerd v2.4.3 and otel v1.48.0, so those are not
# forced here (that could downgrade them). Its x/net v0.63.0 predates the
# GO-2026-7052 fix, so x/net alone is raised to v0.64.0 before the tidy.
# The checks below are floors read from the binary's
# exact module lines: the build fails if a later Railpack selects anything
# older (or drops a module the floor names), and newer versions pass.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26.12@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS railpack-build
WORKDIR /src/railpack
ARG RAILPACK_VERSION
ARG RAILPACK_SOURCE_SHA256
ARG TARGETOS
ARG TARGETARCH
# Source archives come straight from codeload.github.com, which serves
# github.com/<repo>/archive/refs/tags/<tag>.tar.gz behind a redirect: the
# bytes, and so the SHA-256 pins, are the same. On 2026-11-08 the github.com
# front end returned 502-504 for hours while codeload answered, and every
# builder-base build failed here.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && \
      rm -rf /var/lib/apt/lists/* && \
      curl -fsSL --retry 3 --retry-all-errors --retry-delay 2 \
        -o /tmp/railpack-source.tgz \
        "https://codeload.github.com/railwayapp/railpack/tar.gz/refs/tags/v${RAILPACK_VERSION}" && \
      echo "${RAILPACK_SOURCE_SHA256}  /tmp/railpack-source.tgz" | sha256sum -c - && \
      tar -xzf /tmp/railpack-source.tgz --strip-components=1 -C /src/railpack && \
      rm /tmp/railpack-source.tgz && \
      go mod edit -go=1.26.12 && \
      go mod edit -require=golang.org/x/net@v0.64.0 && \
      GOTOOLCHAIN=local go mod tidy && \
      GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
        GOMAXPROCS=2 GOMEMLIMIT=2GiB GOGC=10 \
        go build -p 1 -mod=mod -buildvcs=false -trimpath \
          -ldflags "-s -w -X main.version=${RAILPACK_VERSION}" \
          -o /out/railpack ./cmd/cli && \
      go version -m /out/railpack | tee /tmp/railpack-build-info && \
      grep -q '^/out/railpack: go1.26.12$' /tmp/railpack-build-info && \
      for floor in golang.org/x/net@v0.64.0 golang.org/x/crypto@v0.60.0 \
          github.com/containerd/containerd/v2@v2.4.3 \
          go.opentelemetry.io/otel/sdk@v1.48.0 go.opentelemetry.io/otel/trace@v1.48.0; do \
        mod="${floor%@*}"; want="${floor#*@}"; \
        got="$(awk -v mod="$mod" '$1 == "dep" && $2 == mod {print $3}' /tmp/railpack-build-info)"; \
        if [ -z "$got" ] || [ "$(printf '%s\n%s\n' "$want" "$got" | sort -V | head -n 1)" != "$want" ]; then \
          echo "railpack selects ${mod} ${got:-(missing)}, want >= ${want}" >&2; exit 1; \
        fi; \
      done

# ---- runc (builder OCI runtime) -----------------------------------------
# The official runc asset is intentionally not copied into the final image:
# its embedded module metadata contains fixed HIGH vulnerabilities. Build the
# pinned release from source instead. We build on TARGETPLATFORM because runc
# enables cgo for seccomp; buildx's QEMU path is bounded to this small binary
# and keeps the cross-compiled BuildKit stages native and fast.
FROM --platform=$TARGETPLATFORM mirror.gcr.io/library/golang:1.26.12@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS runc-build
WORKDIR /src/runc
ARG RUNC_VERSION
ARG RUNC_SOURCE_SHA256
ARG RUNC_EBPF_VERSION
ARG RUNC_CGROUPS_VERSION
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl libseccomp-dev && \
      rm -rf /var/lib/apt/lists/* && \
      curl -fsSL -o /tmp/runc-source.tgz \
        "https://codeload.github.com/opencontainers/runc/tar.gz/refs/tags/v${RUNC_VERSION}" && \
      echo "${RUNC_SOURCE_SHA256}  /tmp/runc-source.tgz" | sha256sum -c - && \
      tar -xzf /tmp/runc-source.tgz --strip-components=1 -C /src/runc && \
      rm /tmp/runc-source.tgz && \
      go mod edit -go=1.26.12 && \
      go mod edit -require=github.com/opencontainers/cgroups@v${RUNC_CGROUPS_VERSION} && \
      go mod edit -require=github.com/cilium/ebpf@v${RUNC_EBPF_VERSION} && \
      go mod edit -require=golang.org/x/net@v0.64.0 && \
      go mod download && \
      CGO_ENABLED=1 GOOS=linux GOARCH=${TARGETARCH} \
        go build -mod=mod -trimpath -buildmode=pie \
          -tags "seccomp urfave_cli_no_docs netgo osusergo" \
          -ldflags "-linkmode external -extldflags -static-pie -X main.gitCommit=v${RUNC_VERSION}" \
          -o /out/runc . && \
      go version -m /out/runc | tee /tmp/runc-build-info && \
      grep -q 'golang.org/x/net.*v0.64.0' /tmp/runc-build-info && \
      ! grep -Eq 'golang\.org/x/net[[:space:]]+v0\.50\.0|go1\.25\.12|go1\.26\.6' /tmp/runc-build-info

# BuildKit's server has a deliberately strict session liveness check. The
# stock buildctl release has no flag for its per-session timeout header, while
# slow bare-metal builders can spend several minutes importing a remote layer.
# Build both upstream binaries from the same source tree so the repository
# patch and the dependency floors apply consistently to buildctl and buildkitd.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26.12@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS buildkit-client-build
WORKDIR /src/buildkit
ARG BUILDKIT_VERSION
ARG BUILDKIT_REVISION
ARG TARGETOS
ARG TARGETARCH
ARG BUILDKIT_SOURCE_SHA256
ARG GO_ARCHIVE_VERSION
ARG BUILDKIT_GRPC_VERSION
ARG BUILDKIT_COMPRESS_VERSION
ARG CONTAINERD_VERSION
ARG OTEL_VERSION
COPY images/buildkit-session-health.patch /tmp/buildkit-session-health.patch
COPY images/buildkit-frontend-startup.patch /tmp/buildkit-frontend-startup.patch
# BuildKit 0.35.2 still selects the vulnerable go-archive v0.2.0. Keep the source release's vendored
# dependency graph for a fast, reproducible build, with fixed module floors. Pin x/net and x/crypto to
# patched versions, then regenerate the vendor tree from the selected graph
# so the modules and their transitive source match module metadata.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl git && \
      rm -rf /var/lib/apt/lists/* && \
      curl -fsSL --retry 3 --retry-all-errors --retry-delay 2 \
        -o /tmp/buildkit-source.tgz \
        "https://codeload.github.com/moby/buildkit/tar.gz/refs/tags/v${BUILDKIT_VERSION}" && \
      echo "${BUILDKIT_SOURCE_SHA256}  /tmp/buildkit-source.tgz" | sha256sum -c - && \
      tar -xzf /tmp/buildkit-source.tgz --strip-components=1 -C /src/buildkit && \
      rm /tmp/buildkit-source.tgz && \
      git apply /tmp/buildkit-session-health.patch /tmp/buildkit-frontend-startup.patch && \
      go mod edit -require=github.com/moby/go-archive@v${GO_ARCHIVE_VERSION} && \
      go mod edit -require=golang.org/x/net@v0.64.0 && \
      go mod edit -require=golang.org/x/crypto@v0.60.0 && \
      go mod edit -require=google.golang.org/grpc@v${BUILDKIT_GRPC_VERSION} && \
      go mod edit -require=github.com/klauspost/compress@v${BUILDKIT_COMPRESS_VERSION} && \
      go mod edit -require=github.com/containerd/containerd/v2@v${CONTAINERD_VERSION} && \
      otel_mods=$(awk '{p=$1; v=$2} $1=="require"{p=$2; v=$3} p ~ /^go\.opentelemetry\.io\/otel(\/|$)/ && v ~ /^v1\./ {print p}' go.mod) && \
      for m in $otel_mods; do \
        if go list -mod=mod -m "$m@v${OTEL_VERSION}" >/dev/null 2>&1; then go mod edit -require="$m@v${OTEL_VERSION}"; fi; \
      done && \
      go mod tidy && \
      go mod vendor && \
      go test -mod=vendor ./frontend/gateway -run '^TestServeWaitsForColdFrontend$' -count=1 && \
      BUILDKIT_LDFLAGS="-X github.com/moby/buildkit/version.Version=v${BUILDKIT_VERSION} -X github.com/moby/buildkit/version.Revision=${BUILDKIT_REVISION} -X github.com/moby/buildkit/version.Package=github.com/moby/buildkit" && \
      CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
        go build -mod=vendor -trimpath -ldflags "${BUILDKIT_LDFLAGS}" -o /out/buildkitd ./cmd/buildkitd && \
      CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
        go build -mod=vendor -trimpath -ldflags "${BUILDKIT_LDFLAGS}" -o /out/buildctl ./cmd/buildctl && \
      go version -m /out/buildkitd | grep -q "github.com/containerd/containerd/v2.*v${CONTAINERD_VERSION}" && \
      go version -m /out/buildctl /out/buildkitd | awk -v want="v${OTEL_VERSION}" '$2 ~ /^go\.opentelemetry\.io\/otel\/(sdk|trace)$/ {seen=1; if ($3 != want) bad=1} END {exit !(seen && !bad)}' && \
      ! go version -m /out/buildctl /out/buildkitd | grep "github.com/klauspost/compress" | grep -vq "v${BUILDKIT_COMPRESS_VERSION}"

# ---- stage 2: assemble the runtime rootfs -------------------------------
# See the stage 1 FROM above re: $TARGETPLATFORM handling.
# Docker's build-time /etc/resolv.conf is a read-only injected mount, so keep
# the guest resolver as a real file in a scratch stage and COPY it into the
# final filesystem. The guest-init fallback remains for operator overrides.
FROM scratch AS builder-resolver
COPY images/builder-resolv.conf /etc/resolv.conf

# Alpine supplies the small, currently supported userland for the builder
# VM. The image reference is digest-pinned via images/Dockerfile.lock.
FROM mirror.gcr.io/library/alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
# Issue #197 B3.5: the `alpine:3.23` tag is mutable. The digest is
# pinned via images/Dockerfile.lock; `make images-lock-update` resolves
# the current registry digest and updates BOTH the lock and the FROM
# line. CI runs `make images-lock-check` to fail any PR that drifts.
ARG RAILPACK_VERSION
ARG BUILDKIT_VERSION
ARG MISE_VERSION
ARG MISE_SHA256_AMD64
ARG MISE_SHA256_ARM64
ARG TARGETARCH
ARG RUNC_VERSION

# Railpack's mise/python-build path executes Bash scripts. Alpine's BusyBox
# /bin/sh is not a substitute when invoked as "bash"; keep the real Bash
# package in the runtime builder rootfs.
RUN apk add --no-cache \
      bash git ca-certificates curl xz shadow-subids fuse-overlayfs util-linux util-linux-misc && \
    apk upgrade --no-cache

# Install the source-built static-pie runtime. The build stage applies the
# same target-architecture selection that the final image uses.
COPY --from=runc-build /out/runc /usr/bin/runc
RUN chmod 0755 /usr/bin/runc

# guest-init and BuildKit use the stable platform path for the OCI runtime;
# the source-built static-pie binary above is installed under /usr/bin.
RUN ln -s /usr/bin/runc /usr/local/bin/runc

# guest-init uses util-linux unshare's automatic subordinate-ID mapping. The
# BusyBox applet does not provide --map-auto, so assert the actual runtime
# contract while assembling the image instead of discovering a
# stale/incomplete builder rootfs only after a VM has booted.
RUN test -x /usr/local/bin/runc && \
    test -x /usr/bin/unshare && \
    /usr/bin/unshare --help 2>&1 | grep -q -- '--map-auto'

# Rootless BuildKit runs inside the builder microVM's user namespace. Give
# the mapped root a bounded subordinate range so runc can materialise image
# ownership (for example root:shadow) without falling back to host access.
RUN printf 'root:100000:65536\n' > /etc/subuid && \
    printf 'root:100000:65536\n' > /etc/subgid

# BuildKit rootless. Both binaries come from the source build above; using the
# upstream release tarball here would reintroduce its older Go modules and
# standard library into the final image.
COPY --from=buildkit-client-build /out/buildkitd /usr/local/bin/buildkitd
COPY --from=buildkit-client-build /out/buildctl /usr/local/bin/buildctl
RUN chmod 0755 /usr/local/bin/buildkitd /usr/local/bin/buildctl

COPY --from=railpack-build /out/railpack /usr/local/bin/railpack
RUN chmod 0755 /usr/local/bin/railpack && \
      /usr/local/bin/railpack --version | grep -Fx "railpack version ${RAILPACK_VERSION}"

# Railpack currently downloads a glibc mise asset at build time. Keep a
# musl-compatible copy in the builder image; guest-init stages it into the
# tmpfs-backed Railpack cache immediately before the build starts.
RUN case "${TARGETARCH}" in \
      amd64) MISE_ARCH=x64 ;; \
      arm64) MISE_ARCH=arm64 ;; \
      *) echo "unsupported TARGETARCH=${TARGETARCH}" >&2; exit 1 ;; \
    esac && \
    mkdir -p /usr/local/lib/faas/mise /opt/mise && \
    curl -fsSL --retry 5 --retry-all-errors --retry-delay 5 -o /tmp/mise.tgz \
      "https://github.com/jdx/mise/releases/download/v${MISE_VERSION}/mise-v${MISE_VERSION}-linux-${MISE_ARCH}-musl.tar.gz" && \
    case "${TARGETARCH}" in \
      amd64) MISE_SHA256="${MISE_SHA256_AMD64}" ;; \
      arm64) MISE_SHA256="${MISE_SHA256_ARM64}" ;; \
      *) echo "unsupported TARGETARCH=${TARGETARCH}" >&2; exit 1 ;; \
    esac && \
    echo "${MISE_SHA256}  /tmp/mise.tgz" | sha256sum -c - && \
    tar -C /opt/mise -xzf /tmp/mise.tgz && \
    install -m 0755 /opt/mise/mise/bin/mise \
      "/usr/local/lib/faas/mise/mise-${MISE_VERSION}" && \
    rm -rf /opt/mise /tmp/mise.tgz

# curl is only an image-build transport; the guest uses BuildKit, Railpack,
# git, and fuse-overlayfs at runtime. Removing curl (and its orphaned
# libcurl dependency) keeps the builder admission scan free of transport
# vulnerabilities that cannot be fixed by the current Alpine repository.
RUN apk del curl

# guest-init copied from the build stage. Each arch's manifest receives the
# arch-matching binary because buildx resolves TARGETARCH per image in the
# multi-arch build — no host-side pre-build required, no overwrite bug.
COPY --from=builder-resolver /etc/resolv.conf /etc/resolv.conf
COPY --from=guest-init-build /out/faas-guest-init /usr/local/bin/faas-guest-init
RUN chmod +x /usr/local/bin/faas-guest-init

WORKDIR /build

# BuildKit is deliberately launched rootless inside the builder VM's user
# namespace. The workspace is disposable VM-local state, so it must be
# writable by the mapped worker uid rather than relying on the image's root
# ownership surviving OCI-to-ext4 materialisation.
RUN chmod 0777 /build

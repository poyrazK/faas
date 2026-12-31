# The Ubuntu sandbox computer (ADR-20261128180407).
#
# Sessions created with preset ubuntu boot this image as an image session
# (apid FAAS_SANDBOX_UBUNTU_IMAGE names its published digest). guest-init stays
# PID 1. Unlike agent-base (Alpine, musl), this is a glibc system, so
# manylinux wheels, Playwright's browsers and vendor binaries work, and apt is
# there for everything else.
#
# Commands run as app (uid 1000, home /home/app, guest-init's sandbox user)
# or as root (ADR-20261027090013 §10); app has passwordless sudo, so tools that
# call sudo work. The VM is the boundary.
#
# Node 22 comes from the official Debian build (Ubuntu 24.04's nodejs is 18).
# ---- runc (Docker's OCI runtime) ------------------------------------------
# Docker 29.10.1 bundles runc 1.5.3 (CVE-2026-151720, HIGH) and the official
# runc release binary embeds golang.org/x/net v0.55.0, so build runc 1.5.4
# from checksum-pinned source the way builder-base does, with Go 1.26.12 and
# x/net v0.64.0. install-docker-engine.sh installs it over the bundle's runc.
FROM --platform=$TARGETPLATFORM mirror.gcr.io/library/golang:1.26.12@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS runc-build
WORKDIR /src/runc
ARG TARGETARCH
ARG RUNC_VERSION=1.5.4
ARG RUNC_SOURCE_SHA256=ae97415d626e82c0e579adc72161494ca485318bdd7364e1bfa644b8e6e4b767
ARG RUNC_EBPF_VERSION=0.22.0
ARG RUNC_CGROUPS_VERSION=0.1.0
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
      CGO_ENABLED=1 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
        go build -mod=mod -trimpath -buildmode=pie \
          -tags "seccomp urfave_cli_no_docs netgo osusergo" \
          -ldflags "-linkmode external -extldflags -static-pie -X main.gitCommit=v${RUNC_VERSION}" \
          -o /out/runc . && \
      go version -m /out/runc | tee /tmp/runc-build-info && \
      grep -q 'golang.org/x/net.*v0.64.0' /tmp/runc-build-info && \
      ! grep -Eq 'golang\.org/x/net[[:space:]]+v0\.(50|55)\.0|go1\.25\.' /tmp/runc-build-info

FROM mirror.gcr.io/library/node:22-bookworm-slim@sha256:3f85f6ebae3420802287ac84c5d8f12390b5b594d1348c23940151ea59a2e3e6 AS node

FROM mirror.gcr.io/library/ubuntu:24.04@sha256:2cdbdced2e493da98397988c0b9d4da21e8d4e4294a9bda51ee17d2df95e246a
# Issue #197 B3.6: mutable tags pinned via images/Dockerfile.lock.

ENV DEBIAN_FRONTEND=noninteractive \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8

# build-essential: native npm and pip packages. python3-pip and python3-venv:
# agents install packages; the PEP 668 marker is removed so pip installs as in
# other sandboxes. sudo: app's passwordless root (§10). The rest are the tools
# agents reach for in a shell. openssh-server: `gregale sandbox session ssh`
# starts it as app, on loopback (ADR-20261230150000); the host keys its package
# makes would be the same in every sandbox, so they go.
RUN apt-get update && \
    apt-get upgrade -y && \
    apt-get install -y --no-install-recommends \
      bash build-essential ca-certificates curl file git jq less lsof \
      openssh-client openssh-server procps python3 python3-dev python3-pip python3-venv \
      ripgrep rsync sudo tzdata unzip wget xz-utils zip && \
    rm -f /usr/lib/python3*/EXTERNALLY-MANAGED /etc/ssh/ssh_host_* && \
    ln -sf /usr/bin/python3 /usr/local/bin/python && \
    apt-get clean && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
# The npm bundled with Node 22 carries flagged dependencies (cross-spawn,
# brace-expansion, pacote, ip-address, picomatch); replace it with the
# checksummed npm agent-base pins.
ARG NPM_VERSION=11.21.2
ARG NPM_SHA256=8ad8563b81e71b90ef405b140bccf3ba9b5e7884ab210bd49ee4e2f4bc6f61f5
RUN ln -sf ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm && \
    ln -sf ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx && \
    ln -sf ../lib/node_modules/corepack/dist/corepack.js /usr/local/bin/corepack && \
    cd /tmp && \
    npm pack "npm@${NPM_VERSION}" --silent && \
    echo "${NPM_SHA256}  /tmp/npm-${NPM_VERSION}.tgz" | sha256sum -c - && \
    npm install -g --offline --no-audit --no-fund "/tmp/npm-${NPM_VERSION}.tgz" && \
    test "$(npm --version)" = "${NPM_VERSION}" && \
    npm cache clean --force && rm -rf /root/.npm /tmp/npm-*.tgz && \
    node --version && npm --version

# Ubuntu's image has user ubuntu at uid 1000; guest-init runs commands as
# app at uid 1000 with home /home/app.
RUN usermod -l app -d /home/app -m ubuntu && \
    groupmod -n app ubuntu && \
    echo 'app ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/app && \
    chmod 0440 /etc/sudoers.d/app && \
    visudo -cf /etc/sudoers.d/app && \
    mkdir -p /workspace && \
    chown 1000:1000 /workspace

# ADR-20261207161113 §2: the Docker Engine guest-init starts for docker: true
# sessions, with legacy iptables (the guest kernel has no NFT_MASQ). After
# the user rename, so app joins the docker group.
ARG DOCKER_VERSION=29.10.1
ARG DOCKER_SHA256=061642059fa7f2ed9b2f04a327a951cff4249585cf04b2661c2a6539197c9962
ARG DOCKER_COMPOSE_VERSION=5.8.1
ARG DOCKER_COMPOSE_SHA256=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359
ARG DOCKER_BUILDX_VERSION=0.39.1
ARG DOCKER_BUILDX_SHA256=903090816da68f8bc1a2ff5346dd163a5adacfce4548d003c75df42cd47a9bf4
ARG CONTAINERD_VERSION=2.4.3
ARG CONTAINERD_SHA256=3c04696609939393e9943924009ce39177bdf0718d742b35796cb2b42adcbf05
# runc 1.5.4 from the runc-build stage, over Docker's bundled 1.5.3.
ARG RUNC_VERSION=1.5.4
COPY --from=runc-build --chmod=0755 /out/runc /tmp/runc
COPY --chmod=0755 images/install-docker-engine.sh /tmp/install-docker-engine.sh
RUN apt-get update && \
    apt-get install -y --no-install-recommends iptables && \
    /tmp/install-docker-engine.sh && \
    rm -f /tmp/install-docker-engine.sh && \
    apt-get clean && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

WORKDIR /workspace

# Layer extraction keeps only permission bits, so imaged restores setuid on
# sudo when it stages this base (pkg/imaged baseSetuidPaths). The label
# records that contract in the image config.
LABEL dev.gregale.base.setuid="/usr/bin/sudo"

# agent-base — the shared, read-only drive0 for agent runs (ADR-20261027090010 §2).
# Content-addressed, staged once per agent node. A run adds only its input
# drive and writable scratch; a seller harness adds its own drive1 layer.
#
# All three presets live here: Codex CLI, OpenCode and Claude Code. A preset
# is a binary in this image plus its command in pkg/agentpresets/presets.json,
# not an image of its own. The binaries are large (Codex about 430 MB,
# Claude Code about 280 MB, OpenCode about 190 MB unpacked), so they are
# counted once in base residency rather than once per run.
#
# The versions are pinned three times, and pkg/agentpresets tests that they
# agree: images/agent-base/package.json, its integrity-pinned lockfile, and
# the catalog. Bump all three together, then regenerate the lockfile with
# `npm install --package-lock-only --ignore-scripts` in images/agent-base.
#
# Claude Code is Anthropic's published npm package and binary, unmodified.
# No managed settings pin providers or disable sign-in methods (ADR-20261027090010 §2
# and §7 set out the hosting terms).
#
# The sandbox browser (ADR-20261112121456 phase 2, ADR-20261027090014 §4.3)
# lives here too, so every session and run can start one without an image of
# its own: Alpine's Chromium (about 300 MB, counted once per node like the
# harnesses), playwright-core for scripts inside the VM, Playwright MCP for
# MCP-speaking harnesses, and gregale-browser, which starts Chromium and
# serves its DevTools protocol on 127.0.0.1:9222 for the session's preview
# URL.
#
# Node 22 on Alpine (musl), the same digest as runner-node22: every harness
# ships a musl build, and the memory experiment measured this base.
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

FROM mirror.gcr.io/library/node:22-alpine@sha256:b68355f52e69a1401b0dfa53f8655f4fe906cf92729e6a5a4b25966de109c975
# Issue #197 B3.6: mutable tag pinned via images/Dockerfile.lock.

# Node 22 bundles npm 10.9, whose own dependencies carry fixed HIGH advisories
# (brace-expansion, sigstore, pacote, picomatch, ip-address; CVE scan
# 2026-11-14). npm 11.21.2 bundles the fixed releases. The registry tarball is
# pinned by SHA-256 (its registry integrity is sha512-7HPApk+AflMU...) and
# carries its dependencies, so the install is offline. The two findings no npm
# release fixes yet are reviewed in images/agent-base.grype.yaml.
ARG NPM_VERSION=11.21.2
ARG NPM_SHA256=8ad8563b81e71b90ef405b140bccf3ba9b5e7884ab210bd49ee4e2f4bc6f61f5

# Git LFS 3.8.1 fixes CVE-2026-105802 and CVE-2026-105803. Build that release
# with patched x/net to also clear GO-2026-6612, GO-2026-7051 and GO-2026-7052.
ARG GIT_LFS_VERSION=3.8.1
ARG GIT_LFS_SHA256=1939307bef808580f7c8954ede7072889d7e76721f5d6fdc4ab110bf907330ab
ARG GIT_LFS_REVISION=a662a6db
ARG GIT_LFS_GO_VERSION=go1.26.12
ARG GIT_LFS_X_NET_VERSION=v0.64.0

COPY --chmod=0644 images/agent-base/package.json images/agent-base/package-lock.json /opt/gregale/agents/
COPY --chmod=0644 pkg/agentpresets/presets.json /usr/share/faas/agent-presets.json
COPY --chmod=0755 images/agent-base/finish-install.sh /tmp/finish-install.sh
COPY --chmod=0755 images/agent-base/gregale-browser.mjs /opt/gregale/browser/gregale-browser.mjs

# git: checkouts and the harnesses' git tools. python3: common agent tooling.
# ripgrep: Claude Code's search on musl (USE_BUILTIN_RIPGREP=0).
# libstdc++, libgcc: the musl harness builds. bash: harness shell tools.
# chromium and its fonts: the sandbox browser (fonts so pages render text).
# build-base and python3-dev support native npm and Python package builds.
# openssh-server: `gregale sandbox session ssh` starts it as app, on loopback,
# with a host key of the session's own (ADR-20261230150000).
# npm stays, unlike in the runner bases: agents install and test projects.
# Both install scripts that run here (opencode-ai, claude-code) only link
# their locked platform binary into place; finish-install.sh checks that.
# zlib floor: CVE-2026-4738 (CRITICAL, fixed in Alpine zlib 1.4-r0; issue
# #6727), the same floor runner-node22.Dockerfile sets on this base.
RUN --mount=type=secret,id=proxy_ca,target=/etc/ssl/certs/ca-certificates.crt \
    apk upgrade --no-cache && \
    apk add --no-cache bash git python3 ripgrep libstdc++ libgcc 'zlib>=1.4-r0' \
      chromium nss freetype harfbuzz ttf-freefont font-noto-emoji sudo \
      curl build-base python3-dev py3-pip jq openssh-client openssh-server openssl patch rsync \
      file zip unzip xz zstd sqlite bind-tools && \
    apk add --no-cache --virtual .git-lfs-build go && \
    curl -fsSL --retry 3 -o /tmp/git-lfs.tar.gz \
      "https://github.com/git-lfs/git-lfs/releases/download/v${GIT_LFS_VERSION}/git-lfs-v${GIT_LFS_VERSION}.tar.gz" && \
    echo "${GIT_LFS_SHA256}  /tmp/git-lfs.tar.gz" | sha256sum -c - && \
    tar -xzf /tmp/git-lfs.tar.gz -C /tmp && \
    (cd "/tmp/git-lfs-${GIT_LFS_VERSION}" && \
      export GOTOOLCHAIN="${GIT_LFS_GO_VERSION}" GOMODCACHE=/tmp/git-lfs-mod GOCACHE=/tmp/git-lfs-build && \
      go get "golang.org/x/net@${GIT_LFS_X_NET_VERSION}" && \
      CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/git-lfs/git-lfs/v3/config.GitCommit=${GIT_LFS_REVISION}" \
        -o /usr/local/bin/git-lfs ./git-lfs.go) && \
    rm -rf "/tmp/git-lfs-${GIT_LFS_VERSION}" /tmp/git-lfs-mod /tmp/git-lfs-build /tmp/git-lfs.tar.gz && \
    apk del .git-lfs-build && \
    # PEP 668: without this marker gone, `pip install` in a session answers
    # "externally-managed-environment". The session is the user's own machine
    # (sandbox-ubuntu.Dockerfile removes it too). The second path is where
    # this Python's pip looks, whatever the directory is called.
    rm -f /usr/lib/python3*/EXTERNALLY-MANAGED \
      "$(python3 -c 'import sysconfig; print(sysconfig.get_path("stdlib"))')/EXTERNALLY-MANAGED" && \
    git lfs install --system --skip-repo && \
    chmod 0755 /opt/gregale /opt/gregale/agents /opt/gregale/browser /usr/share/faas && \
    cd /opt/gregale/agents && \
    NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt npm ci --omit=dev --no-audit --no-fund && \
    /tmp/finish-install.sh && \
    cd /tmp && \
    NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt npm pack "npm@${NPM_VERSION}" --silent && \
    echo "${NPM_SHA256}  /tmp/npm-${NPM_VERSION}.tgz" | sha256sum -c - && \
    npm install -g --offline --no-audit --no-fund "/tmp/npm-${NPM_VERSION}.tgz" && \
    test "$(npm --version)" = "${NPM_VERSION}" && \
    npm cache clean --force && rm -rf /root/.npm /tmp/* && \
    if id app >/dev/null 2>&1; then :; \
    elif id node >/dev/null 2>&1; then sed -i 's/^node:/app:/' /etc/passwd; \
    else adduser -D -u 1000 app; fi && \
    # ADR-20261027090013 §10: root inside the guest is the VM's, so app gets
    # passwordless sudo and tools that call sudo work.
    echo 'app ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/app && \
    chmod 0440 /etc/sudoers.d/app && \
    visudo -cf /etc/sudoers.d/app

# The run environment comes from the preset catalog's env (vmmd sets it per
# run); these copies only serve containers started from the OCI image, such
# as the image contract check.
ENV DISABLE_AUTOUPDATER=1 \
    USE_BUILTIN_RIPGREP=0 \
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1

# ADR-20261207161113 §2: the Docker Engine guest-init starts for docker: true
# sessions, with legacy iptables (the guest kernel has no NFT_MASQ).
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
RUN --mount=type=secret,id=proxy_ca,target=/etc/ssl/certs/ca-certificates.crt \
    apk add --no-cache iptables iptables-legacy && \
    /tmp/install-docker-engine.sh && \
    rm -f /tmp/install-docker-engine.sh

# Layer extraction keeps only permission bits, so imaged restores setuid on
# sudo when it stages this base (pkg/imaged baseSetuidPaths). The label
# records that contract in the image config: a base staged before the restore
# existed has a different config digest and is restaged on the next pin.
LABEL dev.gregale.base.setuid="/usr/bin/sudo"

# One-shot run layout (ADR-20261027090010 §3): guest-init unpacks the read-only input
# drive to /input; the harness works in /work and writes results to
# /work/output.
RUN mkdir -p /input /work/output && chown -R 1000:1000 /work
WORKDIR /work

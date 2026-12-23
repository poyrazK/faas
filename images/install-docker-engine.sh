#!/bin/sh
# ADR-20261207161113 §2: installs a pinned Docker Engine into a sandbox base
# (agent-base on Alpine, sandbox-ubuntu on Ubuntu). guest-init starts dockerd
# only for sessions created with docker: true; the binaries cost nothing
# otherwise.
#
# Needs, from the Dockerfile's ARGs: DOCKER_VERSION, DOCKER_SHA256,
# DOCKER_COMPOSE_VERSION, DOCKER_COMPOSE_SHA256, DOCKER_BUILDX_VERSION,
# DOCKER_BUILDX_SHA256, CONTAINERD_VERSION, CONTAINERD_SHA256 and RUNC_VERSION,
# plus a runc built from source at /tmp/runc (the Dockerfile's runc-build
# stage). The distribution's iptables (with its legacy
# backend) must already be installed: the guest kernel has the legacy
# MASQUERADE target but not NFT_MASQ, so dockerd's iptables is pointed at the
# legacy one.
set -eu

: "${DOCKER_VERSION:?}" "${DOCKER_SHA256:?}"
: "${DOCKER_COMPOSE_VERSION:?}" "${DOCKER_COMPOSE_SHA256:?}"
: "${DOCKER_BUILDX_VERSION:?}" "${DOCKER_BUILDX_SHA256:?}"
: "${CONTAINERD_VERSION:?}" "${CONTAINERD_SHA256:?}"
: "${RUNC_VERSION:?}"
runc_src=${RUNC_BIN:-/tmp/runc}
test -x "$runc_src" || { echo "install-docker-engine: no runc at $runc_src" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fetch() { # url sha256 out
  curl -fsSL --retry 3 --proto '=https' -o "$3" "$1"
  echo "$2  $3" | sha256sum -c -
}

# The engine: dockerd, containerd, runc, docker-init, docker-proxy and the
# docker CLI, statically linked (download.docker.com publishes no checksum;
# the pin is the bundle's own SHA-256).
fetch "https://download.docker.com/linux/static/stable/x86_64/docker-${DOCKER_VERSION}.tgz" \
  "$DOCKER_SHA256" "$tmp/docker.tgz"
tar -xzf "$tmp/docker.tgz" -C "$tmp"
for bin in docker dockerd containerd containerd-shim-runc-v2 ctr runc docker-init docker-proxy; do
  install -m 0755 "$tmp/docker/$bin" "/usr/local/bin/$bin"
done

# containerd from its own static release, over the bundle's: Docker's bundle
# can lag containerd's security releases (29.10.1 bundles 2.4.2, whose
# golang.org/x/net fails the image CVE gate). Checked against the release's
# published checksum.
fetch "https://github.com/containerd/containerd/releases/download/v${CONTAINERD_VERSION}/containerd-static-${CONTAINERD_VERSION}-linux-amd64.tar.gz" \
  "$CONTAINERD_SHA256" "$tmp/containerd.tgz"
mkdir "$tmp/containerd"
tar -xzf "$tmp/containerd.tgz" -C "$tmp/containerd"
for bin in containerd containerd-shim-runc-v2 ctr; do
  install -m 0755 "$tmp/containerd/bin/$bin" "/usr/local/bin/$bin"
done

# runc built from pinned source by the Dockerfile, over the bundle's: Docker
# 29.10.1 bundles runc 1.5.3, which has CVE-2026-151720 (HIGH, fixed in
# 1.5.4), and the official release binary embeds an older golang.org/x/net.
install -m 0755 "$runc_src" /usr/local/bin/runc
rm -f "$runc_src"

# The compose and buildx CLI plugins, checked against their releases'
# published checksums.
plugins=/usr/local/lib/docker/cli-plugins
mkdir -p "$plugins"
fetch "https://github.com/docker/compose/releases/download/v${DOCKER_COMPOSE_VERSION}/docker-compose-linux-x86_64" \
  "$DOCKER_COMPOSE_SHA256" "$plugins/docker-compose"
fetch "https://github.com/docker/buildx/releases/download/v${DOCKER_BUILDX_VERSION}/buildx-v${DOCKER_BUILDX_VERSION}.linux-amd64" \
  "$DOCKER_BUILDX_SHA256" "$plugins/docker-buildx"
chmod 0755 "$plugins/docker-compose" "$plugins/docker-buildx"

install -d -m 0755 /usr/local/sbin
# Legacy iptables first on PATH (/usr/local/sbin precedes /usr/sbin in the
# guest's PATH and in dockerd's).
for t in iptables iptables-save iptables-restore ip6tables ip6tables-save ip6tables-restore; do
  legacy=$(command -v "${t%%-*}-legacy${t#"${t%%-*}"}" 2>/dev/null || true)
  if [ -z "$legacy" ]; then
    echo "install-docker-engine: ${t%%-*}-legacy${t#"${t%%-*}"} is missing; install the distribution's legacy iptables first" >&2
    exit 1
  fi
  ln -sf "$legacy" "/usr/local/sbin/$t"
done

# The docker group owns dockerd's socket; app (uid 1000) is in it, so
# docker works without sudo.
if command -v addgroup >/dev/null 2>&1 && ! command -v groupadd >/dev/null 2>&1; then
  getent group docker >/dev/null || addgroup -S docker
  id app >/dev/null 2>&1 && addgroup app docker
else
  getent group docker >/dev/null || groupadd -r docker
  id app >/dev/null 2>&1 && usermod -aG docker app
fi

# The engine reports its version without a daemon.
/usr/local/bin/dockerd --version
/usr/local/bin/docker --version
/usr/local/bin/containerd --version
/usr/local/bin/runc --version | grep -q "^runc version ${RUNC_VERSION}$"
/usr/local/bin/docker compose version
/usr/local/bin/docker buildx version

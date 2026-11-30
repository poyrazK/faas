# runner-python313 — base rootfs (drive0) for Python 3.13 function
# deploys (spec §4.6, §4.9). Pairs with guest/runners/python313/main.go.
# Content-addressed, staged to /srv/fc/base/runner-python313.ext4.
#
# Tier 1 PR 2 (ADR-052): this base is auto-staged by imaged through
# pkg/imaged/base_stage.go::EnsureRuntimeBase. Production nodes receive
# a digest-pinned ref from the deployment pipeline; no manual ext4 copy is
# part of the supported workflow.
#
# Wolfi keeps Python 3.13 as a versioned package while its minimal glibc base
# avoids the unfixed CRITICAL findings in the Debian 12 and 13 Python images.
# The package name pins the interpreter minor; patch releases remain eligible
# for security updates. The image stays standalone in DefaultRuntimeBaseRefs
# because its OCI layer chain is not derived from base-debian-parent.
#
# The two-drive scheme still amortizes this base across every python313 app on
# the box — per-app cost is just the customer's site-packages + handler.
# Debug tools for `gregale app exec --debug` (ADR-20261117070620): the pinned
# static BusyBox (root:root 0555) with applet links, at /usr/lib/gregale/debug.
# guest-init mounts it only into a debug session's private mount namespace; it
# is not on any PATH. Every runtime base carries the same BusyBox.
FROM mirror.gcr.io/library/busybox:1.37.0-musl@sha256:f6a95d611e0a8780fabdb2aec43e31275b2720dfefa3e41b16835bfc42454478 AS gregale-debug-tools
RUN set -eu; mkdir -p /out/bin; cp /bin/busybox /out/busybox; \
    for applet in $(/bin/busybox --list); do ln -s ../busybox "/out/bin/$applet"; done; \
    chmod 0555 /out/busybox

FROM cgr.dev/chainguard/wolfi-base:latest@sha256:ae8bea849d2ba44e9e5b284d760bf705cd67c43f1ab9e64bcfe21ef570ce2ddc
# Issue #197 B3.6 (extension): mutable tag pinned via images/Dockerfile.lock.
# tzdata: Wolfi's Python has no system zoneinfo database, and apps such as
# Django (USE_TZ) fail with ZoneInfoNotFoundError("UTC") without it. The
# Debian-based runner-python312 already carries it.
RUN --mount=type=secret,id=proxy_ca,target=/etc/ssl/certs/ca-certificates.crt apk add --no-cache bash ca-certificates python-3.13 tzdata && \
    mkdir -p /usr/local/bin && \
    ln -sf /usr/bin/python3.13 /usr/local/bin/python3 && \
    ln -sf /usr/bin/python3.13 /usr/local/bin/python

# Guest runtime user (uid 1000, spec §4.8). Keep the static identity in the
# shared skeleton instead of retaining an account-management package.
COPY images/rootfs-skel/ /
# Wolfi's mode-000 placeholder has no login use inside the microVM and blocks
# unprivileged ext4 assembly from copying the complete runtime tree.
RUN --mount=type=secret,id=proxy_ca,target=/etc/ssl/certs/ca-certificates.crt rm -f /etc/shadow
COPY --chmod=0644 guest/profiling/python/requirements.txt /opt/gregale/profiling/requirements.txt
RUN --mount=type=secret,id=proxy_ca,target=/etc/ssl/certs/ca-certificates.crt chmod 0755 /opt/gregale /opt/gregale/profiling && \
    apk add --no-cache --virtual .profiling-build py3.13-pip && \
    PIP_CERT=/etc/ssl/certs/ca-certificates.crt python3 -m pip install --no-cache-dir --require-hashes --only-binary=:all: \
      --target /opt/gregale/profiling/python -r /opt/gregale/profiling/requirements.txt && \
    apk del .profiling-build
COPY --chmod=0644 guest/profiling/python/sitecustomize.py /opt/gregale/profiling/python/sitecustomize.py
COPY --chmod=0644 guest/profiling/python/_gregale_heap.py /opt/gregale/profiling/python/_gregale_heap.py
COPY --chmod=0644 guest/profiling/python/_gregale_stacks.py /opt/gregale/profiling/python/_gregale_stacks.py
COPY --chmod=0644 guest/tracing/python/requirements.txt /opt/gregale/tracing/requirements.txt
RUN --mount=type=secret,id=proxy_ca,target=/etc/ssl/certs/ca-certificates.crt mkdir -p /opt/gregale/tracing/python/lib && \
    chmod 0755 /opt/gregale/tracing /opt/gregale/tracing/python /opt/gregale/tracing/python/lib && \
    apk add --no-cache --virtual .tracing-build py3.13-pip && \
    PIP_CERT=/etc/ssl/certs/ca-certificates.crt python3 -m pip install --no-cache-dir --require-hashes --only-binary=:all: \
      --target /opt/gregale/tracing/python/lib -r /opt/gregale/tracing/requirements.txt && \
    mkdir -p /opt/gregale/tracing/python/deps && cd /opt/gregale/tracing/python/lib && \
    for f in *; do case "$f" in opentelemetry*) ;; *) mv "$f" ../deps/ ;; esac; done && \
    chmod 0755 /opt/gregale/tracing/python/deps && \
    apk del .tracing-build
COPY --chmod=0644 guest/tracing/python/sitecustomize.py /opt/gregale/tracing/python/sitecustomize.py
WORKDIR /app

# ADR-20261117070620: debug tools for `gregale app exec --debug`.
COPY --from=gregale-debug-tools /out/ /usr/lib/gregale/debug/

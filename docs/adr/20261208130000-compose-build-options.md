# ADR-20261208130000 · Compose build options: cache_from, network, extra_hosts, shm_size, ulimits, labels

- **Status:** accepted (owner, 2026-12-08: "4" from the Docker capabilities list;
  cache_from only, with build.ulimits and build.labels)
- **Date:** 2026-12-08
- **Related:** [ADR-20261019142544](20261019142544-compose-build-args-and-target.md)
  (build args and target), ADR-003 (builds in builder microVMs),
  [ADR-20261110210000](20261110210000-customer-secrets-open-only-on-the-control-plane.md)
  (the build registry scope), [ADR-20261205140000](20261205140000-project-registry-credentials.md)
  (registry credentials),
  [ADR-20261208090000](20261208090000-compose-hostname-extra-hosts.md) (runtime
  hostname and extra_hosts).

## Context

A Compose `build:` section often carries more than `args` and `target`. The
scan warned and ignored `cache_from`, `cache_to`, `network`, `extra_hosts`,
`shm_size`, `ulimits` and `labels`, so builds that need a larger `/dev/shm`, a
raised `nofile`, a partner host name, or no network at all behaved
differently on Gregale than under `docker compose build`. The builder VM runs
BuildKit 0.32 with the built-in Dockerfile frontend, which already accepts
each of these as a frontend option.

## Decision

The options join `api.DockerfileBuildOptions`, so they travel with args and
target (app manifest → build manifest), are covered by the builder guest's
acknowledgement hash, and apply only to Dockerfile builds:

| Compose key | Stored as | BuildKit | Bound (pkg/api/limits.go) |
|---|---|---|---|
| `build.cache_from` (image ref or `type=registry,ref=…`) | `cache_from` | `--import-cache type=registry,ref=…` | `DockerfileBuildCacheFromMax` refs |
| `build.network: none` | `network` | `force-network-mode=none` | only `none` |
| `build.extra_hosts` | `extra_hosts` (`api.HostEntry`) | `add-hosts` | `ExtraHostsMax`, same grammar as the runtime key |
| `build.shm_size` | `shm_size_mb` | `shm-size` (bytes) | `DockerfileBuildShmSizeMaxMB` |
| `build.ulimits` | `ulimits` | `ulimit` | Docker's ulimit names; soft ≤ hard; −1 unlimited |
| `build.labels` | `labels` | `label:<key>` | `DockerfileBuildLabelsMax`, key and value sizes |

- **cache_from** pulls only from registries. Its repositories join the
  deployment's build registry scope, so the app's registry credential covers
  them as it covers `FROM` images; a missing cache image is not an error
  (BuildKit skips it). Gregale's own per-app dependency cache still applies.
  `type=local`, `type=gha` and other sources are left out with a warning.
- **cache_to** is left out with a warning: the platform keeps its own build
  cache, and builder VMs hold no registry push credentials.
- **network** `none` cuts the build's RUN steps off the network. `default` and
  `sandbox` are the normal build network. `host` is left out with a warning,
  since it would escape the build sandbox. Any other named network is left out
  too, because Compose networks do not exist during a build.
- **extra_hosts** only adds names to the build's RUN steps' `/etc/hosts`. The
  builder VM's egress policy is unchanged. `host-gateway` is left out with a
  warning, as at runtime.
- **shm_size** is bounded well below the 2048 MB build VM. The VM is still
  the build's resource cap (ADR-003).

Options that are not set leave the JSON unchanged (`omitempty`), so existing
apps keep their build-options hash and see no diff.

The scan used to ignore these keys with a warning, and Compose files that
carry them already deploy. A value the builder cannot apply (malformed, an
unset variable, over a limit, `nofile: -1`) is therefore still only a
warning and is left out. It never fails the scan.

## Release skew

An older builder guest drops the new fields when it decodes the build
manifest. Its acknowledgement hash would then differ, and builderd would
refuse the artifact. Because control plane ships before runtime, apps that
already declare these keys would start failing. builderd therefore sends the
options only when `FAAS_BUILDER_COMPOSE_BUILD_OPTIONS=1` is set. Until then
it leaves them out and logs that they were ignored, which is the previous
behaviour. The guest acknowledges the rest. Turn it on once the runtime
release that applies the options has reached the builder image on every
compute node.

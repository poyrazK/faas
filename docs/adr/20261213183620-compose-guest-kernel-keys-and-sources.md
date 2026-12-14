# ADR-20261213183620 · Compose sysctls, capabilities, tmpfs and more secret/config sources

- **Status:** accepted (owner, 2026-12-13: vetted sysctl allowlist, safe
  capability allowlist, tmpfs sizes honoured up to half the guest RAM, all three
  missing sources)
- **Date:** 2026-12-13
- **Amends:** ADR-1337 (Compose key reporting),
  [ADR-20261023090000](20261023090000-compose-runtime-secret-files.md) (secret
  files), [ADR-20261206120000](20261206120000-compose-configs-as-files.md)
  (configs as files)
- **Related:** [ADR-20261208170000](20261208170000-compose-runtime-ulimits.md)
  (the same manifest path and start helper),
  [ADR-20261025111339](20261025111339-guest-container-runtime-parity.md)
  (container-like guest)

## Context

The scan warns about `sysctls`, `cap_add`, `cap_drop`, `shm_size` and `tmpfs`,
saying that each service runs in its own microVM. That reason argues for them,
not against them. The guest kernel belongs to the service alone, so a sysctl
or a capability inside it reaches no other tenant. Real images need them:

- Redis wants `vm.overcommit_memory=1`.
- Elasticsearch wants `vm.max_map_count`.
- Servers raise `net.core.somaxconn`.
- Network tools need `NET_ADMIN` or `NET_RAW`.
- Chromium needs a bigger `/dev/shm`.
- Many files mount a scratch `tmpfs`.

Secrets work only with `environment:` sources and configs only with `file:`
and `content:` sources. Compose files commonly declare `secrets: {x: {file:
./x.txt}}` and `external: true`, and those services start without the file.

Platform code also runs inside the guest: guest-init (PID 1), the resume hook
and the instance identity file. A key must not let the app reach them beyond
what its user can already reach.

## Decision

### Runtime keys

The keys travel together as `api.ContainerOptions`:

- the app's `ProjectContainerOptions`;
- the guest manifest, `AppManifest.ContainerOptions` (`omitempty`);
- the plan, `PlanWorkload.ContainerOptions`.

Like `ulimits`, they are a manifest change, not layer content. A value the scan
cannot apply is a warning and is left out. These keys used to be ignored, so
they never fail the scan. Only the main app process is affected. Sidecars,
workers, jobs and app tasks keep the guest defaults, as with `ulimits`.

- **`sysctls`** (a map or a `key=value` list). guest-init writes them under
  `/proc/sys` before the app starts. The kernel state is part of the
  snapshot, so a restore keeps it. Only a vetted allowlist is applied:
  - Docker's namespaced set: `kernel.msgmax`, `kernel.msgmnb`,
    `kernel.msgmni`, `kernel.sem`, `kernel.shmall`, `kernel.shmmax`,
    `kernel.shmmni`, `kernel.shm_rmid_forced`, `fs.mqueue.*` and `net.*`;
  - `vm.overcommit_memory` and `vm.max_map_count`.

  Any other key, for example the `kernel.*` keys that steer panics, random
  seeding or the clock the resume hook relies on, is a warning. A value the
  kernel refuses fails the start with `guest-init: sysctls: …`, as Docker
  fails the container.
- **`cap_add` / `cap_drop`** (Docker names, with or without `CAP_`, plus
  `ALL` for `cap_drop`). The app runs as the image's user, `app` (uid 1000)
  by default.
  - `cap_add` grants the listed capabilities to a non-root user as ambient
    capabilities, so they survive `execve`.
  - The safe set is Docker's default set plus `NET_ADMIN`, `NET_BROADCAST`,
    `IPC_LOCK`, `IPC_OWNER`, `SYS_NICE`, `SYS_RESOURCE`, `LEASE`,
    `WAKE_ALARM` and `BLOCK_SUSPEND`.
  - Capabilities that reach guest-init, its memory or kernel state are
    refused with a warning: `SYS_ADMIN`, `SYS_PTRACE`, `SYS_MODULE`,
    `SYS_RAWIO`, `SYS_TIME`, `SYS_BOOT`, `DAC_READ_SEARCH`, `BPF`,
    `PERFMON`, `CHECKPOINT_RESTORE`, `SYSLOG`, `MAC_*`, `AUDIT_CONTROL`,
    `AUDIT_READ`, `LINUX_IMMUTABLE`, `SYS_PACCT` and `SYS_TTY_CONFIG`.
    `privileged` stays a warning.
  - `cap_drop` removes the capabilities from the app's bounding set in the
    start helper, before `execve`. It holds for a root user too.
  - `user: root` already has every capability inside the guest, as before
    this ADR, so `cap_add` changes nothing for it. The allowlist limits what a
    non-root process is granted, not what root holds.
- **`shm_size`** (bytes or a Docker size such as `256m`). guest-init remounts
  `/dev/shm` with that size.
- **`tmpfs`** (a path or a list, with optional `:size=…,mode=…`) and
  **`volumes` entries of `type: tmpfs`** (`target` and `tmpfs.size`/`mode`).
  - guest-init mounts a tmpfs at each target, `nosuid,nodev`, mode `1777` by
    default as Docker does, with `noexec` when asked.
  - A target the platform manages is a warning: the paths config files may not
    use (`/proc`, `/sys`, `/dev`, `/run/secrets`, the guest-init paths), plus
    `/` and `/tmp`.
  - At most `ComposeTmpfsMountsMax` (8) mounts, in `pkg/api/limits.go`.
  - **Size.** A given size is honoured up to half the guest's RAM. With no
    size the kernel default applies, which is the same half-RAM bound `/tmp`
    and `/dev/shm` already have. guest-init lowers a larger size with a log
    line naming the mount.
  - What a tmpfs holds counts against the service's plan RAM, as Docker
    counts it against the container's memory. No disk, layer or snapshot
    format changes.

Other `volumes` entries keep their warning. A value in any of these keys that
cannot be interpolated (an unset `${VAR:?}`) leaves the key out with a warning;
it never fails the scan. guest-init resolves a tmpfs target through the
image's symlinks and refuses one that lands on a platform path, since
`/var/run` links to `/run` in most images; `/var/run` and `/var/lock` are
refused by the scan too. An empty sysctl value is refused, as the kernel would
reject it at every start.

### Secret and config sources

- **`secrets` with `external: true`** become the file from the app secret
  named by the definition's `name:`, or by the source name when there is no
  `name:`. This is the same as `environment: NAME`.
- **`secrets` with `file: PATH`** become the file from the app secret named
  `COMPOSE_SECRET_<SOURCE>`. The source is upper-cased and any character other
  than a letter or digit becomes `_`. The scan interpolates the path as
  Compose does and records it per workload (`Workload.SecretFileSources`,
  not part of the plan). The key is not a required runtime key, so deploy
  readiness never blocks on it; a missing value means no file, as for
  `environment:` secrets.
  - `gregale deploy` reads the file from the local checkout and sends its
    content with the deploy's initial secrets, only to the services that
    declare the secret (`projectSecretOwners`).
  - Only files inside the source are read. The scan leaves out an absolute
    path or one that leaves the source, and the CLI refuses a symlink that
    resolves outside it, so a cloned project cannot make a deploy upload a
    file such as `~/.ssh/id_ed25519`.
  - Two secrets whose names map to the same key (`db-password` and
    `db_password`) are refused: the scan leaves the second out with a
    warning, and the CLI fails if two services read one key from different
    files.
  - The file is left out of the uploaded source, so the value never lands in
    the source archive, a layer or a build context.
  - A file larger than the plan's `SecretValueMaxBytes` fails the deploy in
    the CLI and names the file. A file that is missing locally leaves the key
    unset, with the existing warning.
  - The local file is the source of truth, as in Compose: each deploy sends
    its current content, and `--secrets-file` wins over it for the same key.
- **`configs` with `environment: NAME` or `external: true`** (the name is
  `name:` or the source) become an `api.ConfigFile` with `Environment` set and
  no `Content`.
  - imaged writes nothing into the layer for it.
  - guest-init writes the file at `target` before the app starts, and before
    an app task (a release command or job) runs, from the variable or app
    secret it already received. The file is owned by root, with the
    config's mode, as for `file:` configs.
  - A variable without a value writes nothing, so a file the image has at the
    target stays; the start logs the name.

## Release skew

The manifest decoder ignores unknown keys. An older guest-init starts the app
without the new options and without environment-backed config files, which is
the previous behaviour minus the warning. The next deploy after the runtime
release applies them. An older imaged sees a config file with no content and
writes an empty file. The CLI part works against any server, because the
server already accepts the secret through the deploy bundle.

## Consequences

- Compose files for Redis, Elasticsearch/OpenSearch, Chromium and network
  tools deploy without being edited.
- A sysctl or capability outside the allowlists keeps a warning that names
  it.
- Slices: (1) runtime keys, end to end; (2) secret and config sources.

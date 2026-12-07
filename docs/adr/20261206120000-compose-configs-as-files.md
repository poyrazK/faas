# ADR-20261206120000 · Compose configs as files in the app layer

- **Status:** accepted (owner decisions 2026-12-06)
- **Date:** 2026-12-06
- **Related:** [ADR-20261023090000](20261023090000-compose-runtime-secret-files.md)
  (Compose secrets as files in /run/secrets); spec §4.6 (two-drive rootfs).

## Context

A Compose service's `configs:` mounts files into its container, most often a
web server or proxy configuration (`nginx.conf`, `Caddyfile`, `prometheus.yml`)
next to a stock image. The scan only warned ("build the file into the image"),
so a project using stock images with a config had to add a Dockerfile.

## Decision

### Delivery: baked into the app layer

- The scan reads each config's bytes and the app's project-managed manifest
  carries them (`ProjectConfigFiles`: target, mode, content). imaged copies
  them into the deployment's `AppManifest.ConfigFiles`, and rootfs writes each
  one as a regular file at its target in the per-app layer (drive1), beside
  `/etc/faas/app.json`, replacing a file the image has there. This covers
  built and `image:` services and every layer path (two-drive, full rootfs,
  shared upstream base, local images).
- Snapshots carry the files, so a wake reads nothing new. A changed config is
  a new deployment, as a Compose config is fixed for a container's life.
- Layer reuse keys on the configs (`layerContentFields`), and a manifest-only
  patch of a published layer refuses when they differ, so the layer is built
  again.
- Not chosen: writing them from guest-init at boot (more guest code on every
  wake, and the bytes would ride in the manifest anyway), or a third drive
  (the two-drive layout is load-bearing, §4.6).

### Sources

- `file:` is a path in the uploaded source, relative to the Compose file
  that declares the config (inside the source). `content:` is inline text.
- Definitions are interpolated like the rest of the file: `${VAR}` in
  `content:` and `file:` takes the project's values, and `$$` is a literal
  `$`. A config declared in an included Compose file is available to every
  service, with that file's own values and directory; the root file's
  declaration wins a name clash.
- `environment:` and `external:` configs, and a `file:` outside the source or
  missing from it, are left out with a warning, as file and external secrets
  are (ADR-20261023090000). An undeclared name fails the scan.

### Targets and modes

- `target` defaults to `/<source>`, as in Compose, and must be an absolute,
  clean path to a file. Paths the platform mounts over or owns are not written:
  `/proc`, `/sys`, `/dev`, `/tmp`, `/run/secrets`, `/run/faas`, `/etc/faas`,
  `/sbin/init`, `/usr/local/bin/faas-runner`. Compose accepts those targets,
  so such a config is left out with a warning rather than failing the deploy;
  a malformed target (relative, `..`) fails the scan. A target that is a
  directory in the image fails the build; one target under another fails the
  scan.
- `mode` defaults to `0444`. Files are owned by root; `uid`/`gid` are ignored
  with a warning, which says so when the mode leaves the file unreadable to a
  service that does not run as root.
- The set of configs is compared without regard to order: reordering entries
  is not a change, and does not rebuild the layer.
- Limits (`pkg/api/limits.go`): 32 configs per service (`ConfigFilesMax`),
  64 KiB each (`ConfigFileMaxBytes`), 256 KiB together
  (`ConfigFilesTotalMaxBytes`), targets up to 1024 characters
  (`ConfigFileTargetMaxLen`). They are configuration files, not data; larger
  files belong in the image. They count toward the app layer size limit.

### Scope

- Only the main workload's layer gets them, as with secret files. A Compose
  service folded into another as its release command adds its configs to its
  owner's; two different contents at one target fail the scan.
- Configs are not secrets: they are stored in the app's manifest and the
  layer. Use `secrets:` for credentials.

### Deployment checks

A plan carries a digest of each service's configs (`config_files_sha256`,
SHA-256 over target, mode and content in target order), not their content,
so a deployment readiness check stays metadata-only and still sees whether
an atomic release would change them.

## Release compatibility

`ConfigFiles` and `ProjectConfigFiles` are new `omitempty` JSON keys. An imaged
from before this change ignores them and builds the layer without the files
until it is upgraded; guest-init does not read them. No migration.

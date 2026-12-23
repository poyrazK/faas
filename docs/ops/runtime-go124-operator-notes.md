# `go124` runtime: operator notes

Moved out of the customer page `docs/runtimes/go124.md` (ADR-20261028200304).

## Original introduction

Go on both deploy surfaces — apps (long-running, static binary in
an OCI image layer) and functions (§4.9 envelope contract, served by a
persistent handler process or a per-request subprocess). Built by
Railpack's Go provider; detected from `go.mod` (priority:
`docker > node > python > go`).

Functions (`go124`, `go124-alpine`) compile with
`pkg/api.GoBuildToolchain`. Until issue #2641 was fixed, functions built
with Go 1.24.13.

Restored handler processes are replaced rather than reseeded because a
process resumed from a snapshot would carry the random-number state it held
at capture (GHSA-24j2-p895-mwc9, ADR-687). Streaming follows ADR-999; the
request timeout bounds follow ADR-1150.

## Executable selection

For source builds, imaged reads the compiled executable path from the exported
OCI image configuration and normalizes it to `/app/handler`. Railpack 0.38
exports `/app/out` with working directory `/app` and a `bash -c ./out` launch
command. Older exports without process metadata retain the `/app/server`
fallback. Image assembly only accepts a literal executable inside `/app`;
it does not execute shell expressions or follow symlinks outside the image.
This normalization applies to both `go124` and `go124-alpine`
(`pkg/imaged/go_function_artifact.go`).

## App contract

Railpack emits a static binary at `/app/server` and the OCI image's
`Cmd: ["/app/server"]` lands in the layer manifest via
`manifestFromImageConfig` in `pkg/imaged/handler.go` — no customer
wiring required. This is the **first runtime on the app path whose
entrypoint is a static binary**; previously every runtime went through
a runner-scaffold manifest.

If `manifestFromImageConfig` ever flips to reading `cfg.Entrypoint`
instead of `cfg.Cmd`, the manifest will be empty and validation will
fail loudly. This contract is now pinned by
`TestManifestFromImageConfig_AppModeCmd` (positive:
`cfg.Cmd = ["/app/server"]` produces the manifest entrypoint verbatim,
plus the defensive-copy pin: mutating `cfg.Cmd[0]` after conversion
does NOT mutate `manifest.Entrypoint[0]`, because the function uses
`slices.Clone(cfg.Cmd)` to force a fresh backing array)
and `TestManifestFromImageConfig_NoCmdYieldsEmptyEntrypoint` (negative:
an image without `Cmd` produces an empty entrypoint that fails
`manifest.Validate()` with `"empty entrypoint"`). Both tests live in
`pkg/imaged/handler_test.go`.

## Base image

- Base ref: `ghcr.io/onebox-faas/runner-go124:latest`
- Source: `images/runner-go124.Dockerfile`
  (`FROM cgr.dev/chainguard/bash:latest`, digest-pinned for linux/amd64)
- The final runtime base keeps the matching glibc libraries but omits the Go
  compiler/toolchain. The two-drive scheme shares that base across all
  `go124` apps; per-app cost is just the static binary (~5–30 MB).

## Operational configuration

The runtime base is **auto-staged** by `imaged` through
`pkg/imaged/base_stage.go::EnsureRuntimeBase`. The deployment pipeline
must write `FAAS_DEPLOY_BASE_REF_GO124` as an immutable OCI digest in
`/etc/faas/runtime-bases.env`; the default `:latest` is for unnamed
development daemons only.

The deployment pipeline publishes the image, records its config digest,
renders that digest into the node configuration, and starts `imaged`.
`imaged` pulls, validates, and stages the ext4 automatically; subsequent
boots short-circuit on the digest sidecar. Operators must not build, copy,
or manually place a runtime `.ext4` on a compute node.

## Alpine variant

The platform resolves the base via `pkg/imaged/base.go::baseRefFor`.
Auto-staged by imaged the same way as the bookworm base. The deployment
pipeline must set `FAAS_DEPLOY_BASE_REF_GO124_ALPINE` to a digest-pinned
production ref; operators do not build, copy, or manually place its `.ext4`
on a node.

**Source:** `images/runner-go124-alpine.Dockerfile`
(`FROM golang:1.24-alpine`).

**Migration:** `00043_app_runtime_go124_alpine.sql` widens the
`apps_runtime_check` constraint to accept `'go124-alpine'` alongside
the older three runtimes. No default-flip is performed in this PR.
Future PRs may flip the default once fleet-wide `snapshot_fleet_avg_mb`
is measured with both bases co-resident
(`pkg/api/limits.go::FleetSnapshotAvgTargetMB = 130`, alarm 160).

## Detection priority

`pkg/builderd/detect.go` priority order is
`docker > node > python > go`.

## Failure modes

| Symptom | Cause | Fix |
|---|---|---|
| `unsupported function runtime "go124-alpine"` | migration `00043` not applied, or the deployment pipeline has not supplied a valid digest-pinned base ref | apply the migration and repair the node's rendered base-ref configuration; imaged stages the base automatically |
| `app.Cmd empty` manifest error | `manifestFromImageConfig` regression | revert the field flip in `pkg/imaged/handler.go` |

## See also

- `docs/STATUS.md` — runtime roster
- `pkg/api/build.go::FrameworkRailpackGo` — wire contract
- `pkg/builderd/dispatch.go::MapFramework` — detection → wire
- `guest/init/main_linux.go` — in-VM `--plan go` dispatch
- `guest/runners/go124/main.go` — function runner shim
- `images/runner-go124.Dockerfile` — base image

<!-- CI status: migration 00037_app_runtime_go124.sql verified on PR #201; 00043_app_runtime_go124_alpine.sql added in Tier 2 PR. -->

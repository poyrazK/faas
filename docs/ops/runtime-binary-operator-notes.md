# `binary` runtime: operator notes

Moved out of the customer page `docs/runtimes/binary.md` (ADR-20261028200304).

The runtime is specified by ADR-987. Builds run in an ephemeral builder
microVM (ADR-003). Restored handler processes are replaced because a
compiled program has no reseed hook (GHSA-24j2-p895-mwc9, ADR-687). Each
request and response is one §4.9 envelope per line.

## Base image

`binary` has no base image of its own: it runs on the `go124` runner base
(`base/runner-go124-<arch>.ext4`) with the `go124` runner started as
`faas-runner --runtime binary`. `api.FunctionBaseRuntime` maps the runtime
to `go124` wherever a base or runner is selected, so the base is shared
exactly as for `go124`: auto-staged by imaged through
`pkg/imaged/base_stage.go::EnsureRuntimeBase` from the digest-pinned
`FAAS_DEPLOY_BASE_REF_GO124`. There is no `binary` base ref to configure.

Dockerfile builds record no runtime base, so a `binary` deployment pins no
runtime release.

The runner labels request telemetry and its metrics with the runtime
`binary`, and sets `X-Faas-Guest-Runtime: binary` on the guest response.

## See also

- `docs/adr/987-binary-function-runtime.md` — decision record
- `docs/ops/runtime-go124-operator-notes.md` — the shared base
- `cmd/gregale/templates/function-rust/` — Rust template
- `cmd/e2e/binary_function_metal_test.go` — metal test: template build,
  gateway request, and handler replacement across snapshot restores
- `pkg/imaged/go_function_artifact.go` — executable selection
- `guest/runners/go124/main.go` — runner shim (`--runtime binary`)

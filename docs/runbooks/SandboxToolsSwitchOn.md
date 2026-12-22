# Sandbox tools: switch-on

Turns on sandbox tools (ADR-20261218142233): a sandbox session's disk
published as a versioned tool other agents call. Versions are checkpoints, so
[checkpoints](SandboxCheckpointsVolumesSwitchOn.md) go on first. Two gates:

- apid's switch `FAAS_SANDBOX_TOOLS`: can the platform serve it at all;
- the account flag `sandbox_tools` (capability `sandbox-tools`, a child of
  `agents`): may this account use it. Off by default. An account that only
  calls tools granted to it needs the flag too.

With either off, the routes answer `sandbox_unsupported` or 404,
`GET /v1/capabilities` lists the capability as hidden, and the CLI and MCP
server leave the commands and tools out.

## 0. Prerequisites

- **Release:** apid, and agentd, schedd and vmmd on every agent-pool node,
  run a release that carries #9061. An older vmmd or agentd would restore the
  session's memory; the pipeline refuses such a boot (`clean_boot_failed`),
  so nothing leaks, but no version becomes ready.
- **Migrations:** every `sandbox_tool*` migration is applied (`goose status`
  on the control plane).
- **Metal evidence:** `TestMetalSandboxDiskOnlyStart` and `make leakcheck`
  passed for this release. The last pass (2026-12-20) predates the renumbering
  of vmmd's `disk_only` field to 49.
- **Checkpoints on and verified:** sections 1 to 3 of
  [SandboxCheckpointsVolumesSwitchOn](SandboxCheckpointsVolumesSwitchOn.md),
  for checkpoints. Named volumes are not needed.

## 1. Switch on

In `deploy/ansible/group_vars/control_plane/sandbox_sessions.yml`:

```yaml
faas_sandbox_checkpoints: true
faas_sandbox_tools: true
```

Converge the control plane. `control_plane_service` renders
`FAAS_SANDBOX_TOOLS=1` into apid's `zz-faas-environment.conf` and restarts
apid, which then runs the publish and call workers. With checkpoints off the
switch is not rendered.

## 2. Release to accounts

First the owner account, and the journey's second account:

```sh
gregalectl flags allow --key sandbox_checkpoints --account-id <account-id> --reason "sandbox tools trial" --yes
gregalectl flags allow --key sandbox_tools --account-id <account-id> --reason "sandbox tools trial" --yes
gregalectl flags inspect --key sandbox_tools --account-id <account-id>
```

Both accounts need `agents` on as well. Widen the rule only after section 3
passes.

## 3. Verify

1. Run `TestSandboxTools` against production (`scripts/e2e-journeys.sh`) with
   `GREGALE_E2E_OTHER_TOKEN` set: every step passes and none skips. It leaves
   one $0.01 charge on the owner account's open sandbox tool statement; do not
   invoice it.
2. On apid's metrics, `sandbox_tool_publishes_total{outcome="ready"}` and
   `sandbox_tool_calls_total{outcome="succeeded"}` rose, and
   `sandbox_tool_worker_errors_total` stayed flat.
3. No session labelled `gregale.tool` is left running once the calls are done:

   ```sql
   SELECT id, state, created_at, expires_at FROM sandbox_sessions
    WHERE labels ? 'gregale.tool'
      AND state NOT IN ('closed', 'expired', 'failed');
   ```

   One that stays is a bug: a worker records a session's id before starting
   it, so a publish or call that ended has closed it.
4. Watch the agent runs dashboard's sandbox tool panels for a day, and the
   alerts in [FaasSandboxToolsFailing](FaasSandboxToolsFailing.md).

## Off switch

For one account, turn its flag off: its routes and MCP tools disappear at
once, with no converge, and calls already queued still finish. For the
platform, set `faas_sandbox_tools: false` and converge. The workers stop, so
queued and running calls and publishes stay as they are until the switch is
back on, when they finish or time out; their sessions end at their expiry.
Turn the account flags off and let running calls drain first. Stored versions
keep their checkpoints (they count as sandbox storage) until their tools are
deleted.

# ADR-20261129120000: Sandbox secrets, git source and usage view

- Status: Accepted (owner decisions 2026-11-29; built dark)
- Date: 2026-11-29
- Relates to: ADR-20261027090013 (sandbox sessions), ADR-20261122132055 (persistent sessions), ADR-20261027090010 §3 (agent run checkouts), ADR-20261110210000 (secretd), ADR-20261117190000 (compute store grants)

## Context

Customers starting a sandbox for an agent do the same three things after
every create: they push API keys with `PUT …/env`, which guest-init keeps in
memory and so loses on every pause, resume and fork; they upload their
repository as a tarball through `workspace:hydrate`; and they cannot see what
a session used, because `sandbox_session_usage` has no route. `env` on create
answers `sandbox_unsupported`.

## Decision

### 1. Secrets at create (owner choice: inline, sealed per session)

- `POST /v1/sandboxes` takes `secrets: {NAME: value}`: at most
  `SandboxSecretsMax` names (env-name syntax, never a `GREGALE_*` or
  `FAAS_*` name), each value at most `SandboxSecretValueMaxBytes`, all of
  them at most `SandboxSecretsTotalMaxBytes`.
- apid seals the map as one runtime seal-domain envelope bound to the
  account, under namespace `sandbox_secrets`, and stores it in the new column
  `sandbox_sessions.secrets_sealed`. The response and every later read show
  only `secret_names`, never a value. Audit records the names.
- A fork inherits its source's sealed secrets.
- Compute nodes hold no runtime identity (ADR-20261110210000), so vmmd opens
  them through a new secretd RPC, `OpenSandboxSecrets(sandbox_id)`. secretd
  answers only the node the session is placed on (`node_id` or
  `placed_node_id`) while the session is `starting`, `ready`, `frozen` or
  `resuming`, checks the envelope's account binding and namespace, and writes
  `secret_open_audit` before any plaintext leaves.
- agentd sets `secrets: true` on the start frame when the session has them.
  After every boot (cold boot, warm restore, pause-capture restore and fork),
  vmmd opens them and sends guest-init a new `session_secrets` op before it
  reports `booted`. A session whose secrets cannot be opened or delivered
  fails to start; it does not run without them.
- guest-init keeps the secrets in memory, separate from `PUT …/env`, and
  layers them under the session env and the command's own env. No op returns
  them. They are in guest memory, so a pause capture or fork capture holds
  them, as it holds anything else the session read; captures are sealed as
  today.
- An N-1 guest-init refuses the op: the start fails, so a node that cannot
  deliver secrets never runs a session that asked for them.

### 2. Git source (owner choice: GitHub archive, read-only)

- `POST /v1/sandboxes` takes `source: {repository, ref?, installation_id?}`.
  `ref` is a branch, tag or full commit SHA (the default branch when empty).
  The installation is resolved at admission, like agent run checkouts: the
  named one or the account's most recent; none is `agent_checkout_unavailable`.
- It goes with an ephemeral session and not with `snapshot_id`: both seed
  `/workspace`. A persistent session keeps its files on its volume, whose
  first boot is not seeded in v1.
- agentd fetches the archive through githubd with the installation token
  (StreamSourceRef, bounded by `AgentCheckoutArchiveMaxBytes`), rewrites it
  without GitHub's top-level directory and stores it under
  `agents/workspaces/<account>/sources/<installation>/<repo sha256>/<commit>.tar.gz`.
  A full commit SHA that is already stored is not fetched again. The resolved
  commit is recorded on the session (`source.commit`).
- The session starts from that archive exactly as from a persisted workspace:
  vmmd unpacks it into `/workspace` through `archive_extract` before
  `booted`, within `SandboxWorkspaceMaxMB` and `SandboxArchiveEntriesMax`.
  No GitHub credential and no git history enter the VM.
- A refused fetch (unknown repository, ref or installation, too large) fails
  the session with outcome `source_failed` or `source_too_large`; others
  requeue it.
- agentd's sweep deletes stored sources older than
  `SandboxSourceRetentionDays` that no queued or starting session names.

### 3. Usage view (owner choice: usage plus estimated cost)

- `GET /v1/sandboxes/{id}/usage` returns the session's cumulative usage:
  `measured_ms`, `frozen_ms`, `billable_mb_ms`, `peak_private_mb`,
  `stored_bytes`, `final`, and `estimate: {compute_millicents, currency,
  basis}`.
- The estimate is `billable_mb_ms × SandboxEstimatedMillicentsPerGBHour /
  (1024 × 3,600,000)` in integer arithmetic, from a placeholder price in
  `pkg/api/limits.go`. `basis` is `estimate`: nothing bills sandboxes yet, and
  the price changes when billing lands. No floats.
- `GET /v1/sandboxes/{id}` shows the same block as `usage` once a record
  exists.

## Compatibility

- Expand only: nullable columns on `sandbox_sessions` (`secrets_sealed`,
  `secret_names`, `source_*`) with CHECKs added NOT VALID and validated in
  the next migration, and two new tables: `sandbox_sources` (the kept
  archives) and `sandbox_secret_open_audit` (secretd's record; compute logins
  cannot write it, as with `secret_open_audit`).
- An N-1 apid never writes them. An N-1 agentd ignores them: a session with
  secrets or a source would boot without them. Hence the apid switches stay
  off until agentd, schedd, vmmd, secretd and guest-init are released.
- New proto fields (`RunSandboxStart.secrets`, `SandboxRunStart.secrets`)
  and the new secretd RPC are additive.

## As built

- **Switches.** Secrets: `FAAS_VMMD_SANDBOX_SECRETS=secretd` on every agent
  node's vmmd first, then `FAAS_SANDBOX_SECRETS=1` on apid. Sources:
  `FAAS_AGENTD_SANDBOX_SOURCES=1` on agentd (it needs
  `FAAS_AGENTD_SANDBOX_WORKSPACES=1` and reaches githubd as checkouts do),
  then `FAAS_SANDBOX_SOURCE=1` on apid. Off, a request with `secrets` or
  `source` gets `sandbox_unsupported`. The usage route needs no switch.
- **Secrets.** apid seals with `secretbox.SealBound` to the runtime
  recipient (`runtimeSecretRecipient`), always bound to the account. Names
  follow `SecretKeyPattern` (upper case). vmmd fails a start whose secrets it
  cannot open or deliver with `capacity_unavailable`, so agentd requeues it;
  a reattach sends none, since its guest keeps them.
  `sandbox_sessions.secrets_sealed` is registered to the runtime seal domain
  (`pkg/sealdomain`, ADR 20261022111812). The runtime re-seal
  (`gregalectl seal-domain migrate --domain runtime`) does not walk it yet.
  Readers keep the legacy identities until the runtime contract step, so a
  row sealed to the fleet identity stays readable until then; a persistent
  session sealed before the switch must be closed, or the re-seal extended
  to this column, before that step drops the legacy identities.
- **Sources.** The archive is rewritten in agentd: GitHub's top directory
  and pax global header are dropped, and only regular files, directories and
  symlinks with clean relative names are kept, within the plan's
  `AgentCheckoutEntriesMax` and `AgentCheckoutExtractedMaxBytes`. A failed
  unpack in vmmd ends the session with `source_failed`. The sweep deletes a
  `sandbox_sources` row before its object, guarded by `last_used_at`, so a
  session never gets an archive being deleted.
- **Not yet.** Public docs, CLI and SDK fields, and the OpenAPI spec wait
  for the sandbox launch. A persistent session's first boot is not seeded
  from a source.

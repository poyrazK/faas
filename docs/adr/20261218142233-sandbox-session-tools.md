# ADR-20261218142233 · Publish a sandbox session as a versioned tool

- **Status:** proposed (owner decisions, 2026-12-18)
- **Date:** 2026-12-18
- **Builds on:** ADR-20261209094558 (sandbox checkpoints; cold fallback keeps the captured drive1), ADR-20261206154100 (disposable sandbox jobs), ADR-20261122132055 (forks: a restore gets a new identity), ADR-20261127191645 (MCP tool contract gate), ADR-20261128135329 (MCP tool safety scan), ADR-20261113100001 (scoped tool grants), ADR-20261208174206 (credential brokering).
- **Amends (when accepted):** ADR-20261209094558 §1.1 (a checkpoint may be owned by a tool version: hidden from the account's checkpoint list, count and names) and §1.4 (a start may ask for the disk only).

## Context

An agent writes a script in a sandbox session, installs what it needs and gets it working. Today the work ends with the session. To reuse it, the agent must build an MCP server project, deploy it and publish it through the tool registry (ADR-20261112210001). That is a different program, a build, and an app that scales to zero but still exists between calls.

The session already holds everything a call needs: the interpreter, the packages and the script. Main also has the pieces to run it again on demand: checkpoints keep a session's disk until deleted, a checkpoint whose memory cannot restore cold-boots its captured drive1, sessions start from a checkpoint in a few hundred milliseconds, and the guest runs commands with bounded output.

## Decision

Owner's choices, 2026-12-18:

1. **Freeze the disk only.** A version keeps the session's root filesystem and workspace, never its memory. A clean session is cold-booted from that disk, and its idle state is checkpointed as the version's **ready checkpoint**. Calls restore the ready checkpoint.
2. **The publisher sets the price** through the existing MCP seller billing (slice 5).
3. **Private by default.** Only the publishing account can call a tool; others need an owner grant (slice 3; amended in §7 as built: a grant to an account or org, owner pays, capped per day).
4. **JSON in, JSON out.** The input is the script's stdin and `/workspace/.gregale/input.json`. The result is the JSON object on stdout, or `/workspace/.gregale/output.json` when the script writes it. Files under `/workspace/.gregale/out/` come back as signed links (slice 2).

Nothing runs between calls: a call is one session started from the ready checkpoint and closed when the command ends.

### 1. Model

- A **sandbox tool** is an account-owned name (`^[a-z][a-z0-9_-]{0,62}$`, unique per account among live tools).
- A **version** is immutable once ready: `n` (1, 2, …), `state` (`publishing`, `ready`, `failed`), the frozen disk (its ready checkpoint), `command` (argv), `description`, `input_schema`, optional `output_schema`, `examples`, `timeout_sec`, the source session's shape (preset, RAM, vCPU, network mode, egress), and `error {code, message}` when failed.
- A tool's newest ready version is `latest`. A call may pin `name@n`.
- Secrets are never part of a version. A tool that needs one names secret groups or brokered credentials at publish (slice 2); the checkpoint refuses session env as ADR-20261209094558 §1.2 already does. A checkpoint start keeps its source's brokered credentials, so publish refuses a session that has any (`sandbox_tool_invalid`, 409): every call, a grantee's too, would otherwise use them. A start from a tool version's checkpoint never copies credentials either, so ones added to the source after the publish was checked never reach a version.

### 2. API (slice 1)

- `POST /v1/sandbox-tools {sandbox_id, name, command | entrypoint, description, input_schema, output_schema?, examples[{name, input}], timeout_sec?}` answers `202` with the tool and the new version, `state: "publishing"`. A tool of that name gets its next version; otherwise the tool is created.
  - `entrypoint` is a path relative to `/workspace`. Its interpreter comes from its extension: `.py` → `python3`, `.js`/`.mjs` → `node`, `.ts` → `bun`, `.sh` → `sh`. Any other file needs an explicit `command`.
  - Refusals: `sandbox_tool_invalid` (422, the field and why), `sandbox_not_checkpointable` (409), `sandbox_tool_publishing` (409: the tool's previous version is still publishing), `sandbox_tool_unsafe` (422: the safety scan's finding), `agent_limit_exceeded` (`SandboxToolsMax`, `SandboxToolVersionsMax`), `sandbox_unsupported` (`FAAS_SANDBOX_TOOLS` or `FAAS_SANDBOX_CHECKPOINTS` off).
- `GET /v1/sandbox-tools` lists the account's tools with their latest ready version.
- `GET /v1/sandbox-tools/{name}` returns the tool and its versions, newest first.
- `GET /v1/sandbox-tools/{name}/versions/{n}` returns one version, with each example's outcome.
- `DELETE /v1/sandbox-tools/{name}` deletes the tool and all its versions. Their checkpoints are deleted and swept as any checkpoint is.
- `DELETE /v1/sandbox-tools/{name}/versions/{n}` (`gregale sandbox tool delete NAME@N`) deletes one version the same way and frees its place under `SandboxToolVersionsMax`; the tool, its grants and its other versions stay.

### 3. Checks at publish (apid, before anything is recorded)

- `input_schema` and `output_schema` compile as JSON Schema 2020-12 (`santhosh-tekuri/jsonschema/v6`). The input schema's root is `type: object`, as MCP requires. Each is at most `SandboxToolSchemaMaxBytes`.
- One to `SandboxToolExamplesMax` examples. Each input validates against the input schema and is at most `SandboxToolInputMaxBytes`.
- The name, description and both schemas pass the MCP tool safety scan (`pkg/mcptoolscan`) as a listing does.
- `timeout_sec` is 1 to the plan's `SandboxExecTimeoutMaxSec`; it defaults to `SandboxToolTimeoutDefaultSec`.

### 4. Publish pipeline (apid worker, one leased step at a time)

Each step is recorded on the version before the next starts, so a worker that restarts resumes it.

1. **source_checkpoint:** a checkpoint of the source session (ADR-20261209094558 §1.3), owned by the version.
2. **clean_boot:** once that checkpoint is captured (amended below: publishing while captures upload), a session from it with **disk only** (§5). It boots the captured drive1 with no memory: no process, no shell history in memory, no variable of the agent's survives. The source checkpoint is deleted once this session is ready.
3. **ready_checkpoint:** a checkpoint of the clean session while idle, owned by the version. The clean session closes once the checkpoint is ready.
4. **examples:** for each example, a session from the ready checkpoint (a normal memory restore, exactly as a call starts), the input written to `/workspace/.gregale/input.json`, the command run with that file as stdin and the version's timeout. It passes when the command exits 0 and its result (§6) is a JSON object that matches `output_schema` when one is given. The session closes after each example.
5. **ready:** every example passed. The version is `ready` and becomes `latest`.

Any failure fails the version with a stable `error.code` (`source_checkpoint_failed`, `clean_boot_failed`, `ready_checkpoint_failed`, `example_failed`, `publish_timeout`) and the failing example's exit code and up to `SandboxToolExampleLogMaxBytes` of its stderr. Every session the pipeline started is closed and every checkpoint it owns is deleted. A version that is not ready within `SandboxToolPublishSec` fails with `publish_timeout`.

The pipeline's sessions and checkpoints are the account's, billed as sandbox time and storage as any other, and counted against the account's queued-session limit. They are labelled `gregale.tool=<name>` and `gregale.tool_version=<n>`.

### 5. Disk-only starts

A session from a checkpoint may ask for its disk only (`sandbox_sessions.checkpoint_disk_only`, set only by the publish pipeline in this slice):

- agentd sends `SandboxRunResume{fork: true, disk_only: true}` (new field 9).
- vmmd and fcvm skip the memory restore and cold-boot the capture's drive1 (`sandboxColdLayerKey`), the path ADR-20261209094558 §1.4 already takes when a restore fails.
- **Old nodes.** A node from before this change ignores the field and restores the memory. agentd checks the start: a disk-only session that reports `WAKE_RESTORE` is closed at once with outcome `unsupported_node`, which fails the version with `clean_boot_failed`. An agentd with that check also records the disk-only boot when it marks the session ready (`sandbox_sessions.checkpoint_disk_only_booted`), and the publish worker checkpoints a clean session only when it is set: an agentd from before this change never sets it, so a clean session it started, with the source's memory, fails the version with `clean_boot_failed`. Memory therefore never reaches a version, whatever the release mix. The check covers only the first start, from the checkpoint's capture: a later resume of the session restores its own pause capture, as any resume does.
- **Dirty pages.** The source checkpoint is captured without the session's memory being kept, so a write still only in the guest's page cache would be lost. Publish therefore runs `sync` in the session before it records the version, and refuses a session that is not running or that cannot be synced (`sandbox_tool_invalid`, 409).

### 6. Calls (slice 2)

`POST /v1/sandbox-tools/{name}[@n]/calls {input}`, the `gregale sandbox tool call` command and the MCP tool:

1. The input is validated against the version's schema (`sandbox_tool_input_invalid`, 422, with the schema error's path).
2. A session starts from the ready checkpoint (a fork restore: new identity and reseeded entropy, invariant 5).
3. The input is written and the command is run as in §4.4.
4. The result is `/workspace/.gregale/output.json` if the script wrote it, else stdout parsed as one JSON object. A non-zero exit, a timeout, output that is not a JSON object, or output that fails `output_schema` is an MCP tool error (`isError: true`) with the exit code and the stderr tail; the platform's own failures are JSON-RPC errors.
5. The session closes. Each call records a receipt (`pkg/toolinvocation`), so a lost reply is not run twice.

### 7. Discovery and access (slice 3)

- A `tools` toolset in the Gregale MCP: `sandbox_tool_publish`, `sandbox_tool_search`, `sandbox_tool_describe`, `sandbox_tool_call`.
- Every sandbox tool the caller may call is also listed in `tools/list` under its own name (`<name>` for the caller's own, `<owner-slug>.<name>` for granted ones), with `notifications/tools/list_changed` when versions or grants change.
- Other accounts and API keys call a tool only with an exact owner grant (`pkg/toolgrant`): tool, version range, expiry.

### 8. Fast starts (slice 4)

A call already restores memory: the ready checkpoint is a booted, idle guest. Slice 4 keeps that checkpoint cached on the nodes most likely to serve it, and measures `sandbox_tool_call_start_seconds` against the checkpoint start's p95.

### 9. Price (slice 5)

The publisher sets a per-call price through the MCP seller billing (listing, consumers, per-tool price, seller stats). The publisher's account pays the sandbox time of calls, as a seller pays for the app that serves its MCP server. A call from the publisher's own account is not charged a price.

### 10. Limits (`pkg/api/limits.go`)

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxToolsMax` | 0 | 5 | 50 | 200 |
| `SandboxToolVersionsMax` (live, per tool) | 0 | 5 | 20 | 50 |

`SandboxToolExamplesMax` 5, `SandboxToolSchemaMaxBytes` 64 KiB, `SandboxToolInputMaxBytes` 256 KiB, `SandboxToolOutputMaxBytes` 1 MiB, `SandboxToolTimeoutDefaultSec` 60, `SandboxToolPublishSec` 1800, `SandboxToolExampleLogMaxBytes` 4 KiB. Every example must fit in the publish window, so a version with examples has `timeout_sec` at most (`SandboxToolPublishSec` − `SandboxToolPublishSetupSec` 600) / examples − `SandboxToolExampleStartSec` 60 (`api.SandboxToolTimeoutMaxSec`; 1,140 s with one example, 180 s with five), and never more than the plan's command timeout. A longer timeout is refused at publish (`sandbox_tool_invalid`) instead of failing later with `publish_timeout`.

A version's ready checkpoint does not count toward `SandboxCheckpointsMax`; it is billed as checkpoint storage (GB-month).

### 11. Schema (expand only)

- `sandbox_tools (id, account_id, name, created_at, deleted_at)`, unique `(account_id, name)` among live rows.
- `sandbox_tool_versions (id, tool_id, account_id, n, state, step, source_session_id, source_checkpoint_id, clean_session_id, ready_checkpoint_id, example_session_id, example_index, command, description, input_schema, output_schema, examples, example_results, timeout_sec, error_code, error_message, lease_token, lease_expires_at, next_step_at, created_at, ready_at)`, CHECKs on `state` and `step`.
- `sandbox_checkpoints.tool_version_id` (nullable): set for checkpoints a version owns. The account's checkpoint list, count and name uniqueness skip them.
- `sandbox_sessions.checkpoint_disk_only boolean NOT NULL DEFAULT false`.

The previous release never writes the new columns, so it runs beside this one.

### Metrics

`sandbox_tool_publishes_total{outcome}` (`ready`, or the failure code), `sandbox_tool_publish_seconds`. Amendment 1 adds the calls' metrics, the alerts and the switch-on.

## Slices

1. Publish: checks, pipeline, disk-only starts, `GET`/`DELETE`, CLI `gregale sandbox tool publish|list|get|delete`. Dark behind `FAAS_SANDBOX_TOOLS`.
2. Calls: API, CLI, receipts, output files (built, see below).
3. Grants (3a) and the MCP toolset with tools listed by their own names (3b), built, see below.
4. Warm placement and the start measures (built, see below).
5. Prices (5a) and monthly statements exported to the owner's billing provider (5b), built, see below.

## Consequences

- An agent's working script becomes a tool without a server project, a build or a deployment, and nothing runs between calls.
- A version costs one checkpoint's storage, and each call costs one short session's time.
- Freezing the disk alone keeps the agent's memory out of every call. What the agent wrote to the disk ships: the docs say to keep secrets out of files and to use credential brokering.
- A call starts no faster than a checkpoint start (a few hundred milliseconds), not the tens of milliseconds of a warm app.
- The publish pipeline takes a capture, a cold boot, a second capture and one session per example: tens of seconds, reported per step.

## Alternatives considered

- **Restore the agent's session memory** (the source checkpoint as is): fastest to build and start, but every call would carry the agent's processes and anything held in memory.
- **Add a `sandbox` kind to the tool registry's publications:** that registry's records are built around a deployment, its runtime catalog and protocol checks. A sandbox version has none of them; it reuses the registry's grants and receipts instead (slices 2–3).
- **Workspace snapshot plus a template** (what jobs start from): it keeps `/workspace` only, so packages installed elsewhere in the root filesystem would be lost.

## As built (slice 1, branch `feat/sandbox-session-tools`)

- **Migration** `20261221232534100_sandbox_tools` (expand). It waives `index-build` on `sandbox_checkpoints`, which holds no rows on production while checkpoints are dark.
- **Store** (`pkg/state/agents/sandbox_tools.go`): `PublishSandboxTool` inserts the version and its source checkpoint (named `t-<version id>-s`, with `tool_version_id` set) in one transaction under the account's agent lock, so the version holds the session as it was at publish. Checkpoint reads, deletes and starts take a `tool_version_id`; the empty value selects the account's own.
- **Pure rules** (`pkg/sandboxtool`): publish checks, the guest wrapper, and result parsing. A schema's `$ref` may name nothing outside the schema (no file or URL loads).
- **Input** reaches the command through `exec_input` (stdin, then EOF), not a file write. The wrapper saves it to `input.json` and runs the command with it as stdin.
- **apid** (`pkg/apid/sandboxes/tools.go`, `tools_worker.go`): the routes, and `RunTools`, one worker that leases one version step at a time. Before dispatching an example's command the worker records a fence (`example_dispatching`) under its lease. A worker that finds the fence set fails the example rather than run it twice.
- **Capability** `sandbox-tools` (internal; hidden unless `FAAS_SANDBOX_PERSISTENT`, `FAAS_SANDBOX_CHECKPOINTS` and `FAAS_SANDBOX_TOOLS` are all on).
- **Disk-only starts:** `SandboxRunResume.disk_only = 9` and `RunSandboxStart.disk_only = 49` (48 is `dedicated_egress_ip`). fcvm skips the memory restore, boots the capture's drive1 (or the restored volume) cold, and does not mark the guest forked. agentd fails a disk-only session whose node reports `WAKE_RESTORE` with `unsupported_node`.
- **CLI:** `gregale sandbox tool publish|list|get|delete`.

Known gaps in slice 1:

- **Orphaned pipeline session.** ~~A worker that dies between starting a pipeline session and saving its id leaves that session running until its expiry: the publish window plus a minute.~~ Fixed, see amendment 2.
- **Metrics.** ~~The ADR's metrics are not emitted yet.~~ Built, see amendment 1.
- **Metal run.** The disk-only cold boot fetches the capture's drive1 from the snapshot store when no restore ran first; only a metal run proves it. Done 2026-12-20 on the nested-KVM test box: `TestMetalSandboxDiskOnlyStart` passes (a fork capture of a session without a volume, published to the shared store, starts disk-only by cold boot in 643 ms; its workspace file is there, its /tmp, its background process and the fork marker are not; the source runs on), `TestMetalSandboxFork` still passes, and leakcheck is clean before and after.

## As built (slice 2, calls)

- **API.** `POST /v1/sandbox-tools/{name}/calls {input, version?}` checks the input against the version's input schema (`sandbox_tool_input_invalid`, 422) and answers `202` with the queued call, or `409 sandbox_tool_not_ready` when the tool has no ready version (or the one named is not ready). `GET /v1/sandbox-tools/{name}/calls/{id}` reads a call. Both take `?wait=N` (at most `SandboxToolCallWaitMaxSec`, 25; it was 60, over the API's 30 s request budget, until the first production run on 2026-12-23): the answer comes once the call is done or after N seconds. A call is `queued`, `running`, `succeeded` (with `output`) or `failed` (with `error.code`, and the exit code and stderr tail when its command ran).
- **Failure codes.** `tool_error` is the command's own failure: a non-zero exit, a kill, or a result that is not one JSON object or fails `output_schema`. The MCP tool of slice 3 maps it to `isError: true`. The platform's failures are `start_failed`, `dispatch_failed`, `call_timeout` and `deleted`.
- **Receipts (amends §6.5).** A call is recorded in its own table, `sandbox_tool_calls`, not in `pkg/toolinvocation`. That journal is shaped for app-hosted MCP servers (deployment, catalog and endpoint digests), none of which a sandbox tool has. A repeated `Idempotency-Key` answers with the call the first request made, as it is now (unique per caller), so a lost reply is not run twice. The key is looked up before the version is resolved again, so a retry still finds its call after the version stopped being ready or the grant ended; a key the caller used on another tool, `OWNER.TOOL` included (the owner the handle names must own the call's tool), is `idempotency_key_reused` (409). The route does not use apid's response-replay middleware, which would answer a stale `queued` snapshot. The worker fences the command's dispatch as publish does, so a reclaimed call fails rather than run its command twice.
- **One run loop.** `pkg/apid/sandboxes/tools_run.go` runs a version's command once: start a session from the ready checkpoint (a normal fork restore, never disk only), send the command with the input on stdin, poll, judge, close. Publish runs each example through it and every call is one run, so an example passes exactly when the same call would succeed.
- **Worker.** `RunToolCalls` runs four workers, each leasing one call step at a time, so one slow step does not hold up the polls of the others. A run is looked at every 0.2 s for its first 3 s, every 0.5 s until 10 s, then every 1 to 2 s, and a new call wakes an idle worker at once. The first production calls (2026-12-23) took 5 s for a one-line program whose session was up within 0.5 s: each of a run's three waits was 1 to 2 s, rounded up to a 1 s tick. A call whose command was not sent within `SandboxToolCallStartSec` (300) fails with `call_timeout`, so a command that starts always has its whole timeout; one not yet seen to exit 30 seconds after `SandboxToolCallStartSec` plus its timeout fails the same way (the command's own timeout ends it at the budget; the 30 seconds let a busy worker poll it, inside the session's minute past the budget). These checks run before the account is read, so a call ends on time even when its account cannot be read. A command seen to end is judged on its output even when reading the rest of it and archiving its files runs past that: the archive step has `SandboxToolCallFilesSec` (600), during which the worker renews the call's lease, and a call fails `call_timeout` only two minutes after that. The call's session lives as long. A session that ends while a command's output is still being read fails the call (`tool_error`); one whose command already exited and was read is judged even if its token can no longer be minted. Each call empties `/workspace/.gregale/out` before its command runs, so files the publisher left there never come back as a call's. An input or result holding a NUL (`\u0000`) or invalid UTF-8 is refused (`sandbox_tool_input_invalid`, or a `tool_error` result), because Postgres jsonb cannot store it; a long error message is cut to its column's 4,096 characters. An `Idempotency-Key` is at most 255 bytes. A call of a deleted tool that has not sent its command fails with `deleted`; one already running finishes. Finished calls are kept `SandboxToolCallRetentionDays` (7), then pruned hourly.
- **Limits.** `SandboxToolCallsActiveMax` 0/5/20/100 bounds an account's queued and running calls, checked under its agent lock.
- **Reading the result.** A poll reads at most `SandboxMCPStreamMaxBytes` of each stream, so after the command exits the worker reads on until no stream fills its read, then judges: a result up to `SandboxToolOutputMaxBytes` is read whole. Only stdout that the guest's buffer dropped marks a result as overflowed; dropped stderr is only a shorter log tail. Each running call is also one ephemeral session, under the account's session limits.
- **CLI.** `gregale sandbox tool call <name>[@N] (--input FILE | --input-json JSON | --input -) [--key KEY] [--no-wait]` prints the output object; a tool error exits 1 with the exit code and the stderr tail.

- **Files (2b).** After a call's command ends, a foreground check looks for entries under `/workspace/.gregale/out`. When there are any, the directory is archived as a workspace snapshot through the sandbox jobs' archive path (`workspace:persist`), and the call records the archive (`sandbox_tool_calls.files`). Reading the call returns it with a download link signed for that read, as `archive-link` signs one; the link is empty once the archive expires. The archive's attempt id is recorded under the lease before it is requested; a reclaimed call looks up the snapshot that attempt made (`JobArchiveSnapshotID`) and fails with `files_failed` when there is none, so files are never archived twice. Examples at publish do not archive files.
- **CLI.** `call` prints the result on stdout and the archive's size, expiry and link on stderr.

Known gaps in slice 2:

- **Large archives.** ~~The archive is written within one step (45 s under a 60 s lease).~~ Fixed before release: the archive step has `SandboxToolCallFilesSec` (600) and the worker renews its lease meanwhile. Measured on 2026-12-23 with `TestMetalSandboxArchiveBench` on a nested-KVM test box (guest to vmmd only, without the upload to the store, so production will differ): a 1 vCPU sandbox reads 30 MiB/s of random data (17 GiB in 600 s), 15 MiB/s of CSV text (9.0 GiB) and 7 MiB/s of 4 KiB files (4.2 GiB); with 2 vCPUs, random data is 34 MiB/s (19.7 GiB) and text 18 MiB/s (10.7 GiB). The archive uses gzip level 3: the default level read text at 7 MiB/s (4.4 GiB) with 1 vCPU and 9 MiB/s (5.3 GiB) with 2, for an archive 6% smaller; random data and small files hardly change. So on this box a full session disk fits the step on Hobby and Pro (2 and 4 GiB; Free runs no tools), the last only just when it holds small files; a full 10 GiB Scale disk fits as text only with 2 vCPUs and does not fit as small files, and such a call fails.
- **Stale run state on a reclaim before dispatch.** ~~A worker that dies between starting a call's session and saving its id leaves that session until it expires (the call's budget plus a minute).~~ Fixed, see amendment 2.

Not in this slice: the MCP toolset and grants (slice 3).

## As built (slice 3a, grants)

Owner's choice, 2026-12-19: **accounts, owner pays, capped.** This amends §7's "exact owner grant (`pkg/toolgrant`)": that package grants an API key a delegated app tool, and a sandbox tool needs neither an app nor a key.

- **Grant.** `POST /v1/sandbox-tools/{name}/grants {grantee, min_version?, max_version?, calls_per_day, expires_in_days?}`. `grantee` is an account's email or an org's slug (an unknown slug is `sandbox_tool_grantee_not_found`, 404; slugs are public handles). A grant to an email answers the same whether an account has it or not, so the owner cannot learn who has an account: an email no account has proved (none has it, or its account has not verified it) is recorded as a pending account grant under a name-based UUID of the email, and the account that proves the email binds it on its first list or call of granted tools, so its calls and charges name that account. Granting the account replaces its email's pending grant. `calls_per_day` is 1 to `SandboxToolGrantCallsPerDayMax` (10,000) and required, because the owner pays for every call. A grant lasts `SandboxToolGrantDaysDefault` (30) days unless the owner says, at most `SandboxToolGrantDaysMax` (365). Granting the same account or org again replaces its grant. A tool has at most `SandboxToolGrantsMax` 0/10/50/200 live grants. `GET .../grants` lists them; `DELETE .../grants/{id}` revokes one (calls it already queued still run). Granting and revoking are audited in the owner's log.
- **Names.** A grantee calls the tool as `OWNER.NAME`, `OWNER` the owner's handle: the slug of the owner's personal org. Tool names cannot contain a dot, so the two never collide. `GET /v1/sandbox-tools-granted` lists the tools granted to the caller or to an org it belongs to, with the newest ready version each grant covers and its schemas. When both the caller and its org hold a grant of one tool, the caller's own grant applies.
- **Calls.** A granted call runs in, and is billed to, the owner's account: `sandbox_tool_calls.account_id` is the owner, `caller_account_id` the grantee, `grant_id` the grant. It counts against the owner's `SandboxToolCallsActiveMax`, against `SandboxToolGrantCallsActiveMax` 0/4/15/80 (the calls all grantees hold on the owner's account together, always below the owner's cap, so grantees can never lock the owner out of its own tools) and, under the owner's agent lock, against the grant's daily cap (calls of the last 24 hours, `SandboxToolGrantCallsPerDay`). A version outside the grant's range is `sandbox_tool_not_ready`; a tool with no live grant for the caller is `sandbox_tool_not_found`, the same answer as no tool at all. An `Idempotency-Key` is unique per caller. The grantee reads only its own calls (`GET /v1/sandbox-tools/OWNER.NAME/calls/{id}`); the owner reads every call of its tool. The call is audited in the owner's log and, as `sandbox.tool.called.granted`, in the grantee's.
- **Schema.** `sandbox_tool_grants (id, tool_id, account_id, grantee_kind, grantee_id, grantee_label, min_version, max_version, calls_per_day, expires_at, created_at, revoked_at)` with one live grant per tool and grantee; `sandbox_tool_calls.caller_account_id`, `grant_id`. The migration is still unreleased and carries these in place.
- **CLI.** `gregale sandbox tool grant <name> --to EMAIL|ORG --calls-per-day N [--min-version N] [--max-version N] [--expires-in-days N]`, `grants <name>`, `revoke <name> <grant-id>`, `granted`; `call OWNER.NAME` calls a granted tool.

Known gaps in slice 3a:

- **Existence of an email.** A grant to an unknown email answers 404, so an owner on a paid plan can tell whether an email has an account. A pending grant by email, matched when the account signs up, would close it.
- **Grantee-side caps.** A grantee's calls count only against the owner's caps and the grant's daily cap, not against any cap of the grantee's own.


## As built (slice 3b, MCP)

- **Toolset.** The management MCP gains the opt-in toolset `sandbox-tools` (`--tools sandbox-tools`), gated on the `sandbox-tools` capability under `agents`: `gregale_list_sandbox_tools` (own tools and granted ones), `gregale_describe_sandbox_tool`, `gregale_get_sandbox_tool_call`, and, on a connection that may write to sandboxes, `gregale_publish_sandbox_tool` and `gregale_call_sandbox_tool`. This renames §7's `sandbox_tool_*` to the server's `gregale_<verb>_<noun>` convention; search is the list, since an account's tools are few. Inputs, schemas and example inputs go to apid as the client sent them, so integers past float64's precision are not rounded.
- **Own names.** On a connection that names the `sandbox-tools` toolset (not through `all`, so other connections make no extra API call on `tools/list`) and may call tools, every tool the account may call with a ready version is also listed under its own name (`NAME`, or `OWNER.NAME` for a granted tool), its description and input schema those of the newest ready version (for a granted tool, the newest its grant covers). Calling that name is a call of `gregale_call_sandbox_tool` with the arguments as the input, with the same authorization, audit and error results. `tools/list` re-reads the set at most once a minute (and at once after a publish through MCP); adding or removing a tool sends `notifications/tools/list_changed`. At most `SandboxToolMCPListedMax` (50) are listed, own tools first; a name a Gregale tool already has is not listed. These tools are never deferred by the 128-tool catalog cap.
- **Results.** A call waits up to 20 s, below the API client's 30 s request timeout. A succeeded call answers its output object, a failed one an error result whose code is `sandbox_<error code>` (`sandbox_tool_error` for the command's own failure) with the exit code and stderr tail, and a longer call `done: false` with the call ID to read with `gregale_get_sandbox_tool_call`.

Known gaps in slice 3b: the own-name listing is per connection and refreshed on `tools/list`, so a client that never lists again does not see a tool published elsewhere until it reconnects or lists; grants and revocations are CLI and API only (built since, see amendment 3).

## As built (slice 4, warm starts)

Owner's choice, 2026-12-19: **prefer warm nodes**, no prefetch (changed on 2026-12-30, see the last amendment). This amends §8's "keeps that checkpoint cached on the nodes most likely to serve it": nothing pushes a capture to a node ahead of a call; placement follows the copies nodes already hold.

- **Where the copies are.** A node restores a checkpoint from its own cache or reads it through the shared store; the node's read-through disk cache (`pkg/storage` `LocalCacheBackend`, LRU) keeps what it read. So the nodes that lately started a checkpoint likely still hold it.
- **Placement.** When agentd claims a session from a checkpoint, it reads the nodes that started other sessions from that checkpoint within `SandboxCheckpointWarmWindowSec` (3600), newest first, at most `SandboxCheckpointWarmNodesMax` (3) besides the capture's node, and sends them as `SandboxRunResume.warm_node_ids` (new field 10). schedd adds them to the request's preferred nodes after the capture's node; a resume pinned to its capture's node ignores them. This holds for every checkpoint start, a tool call's included. A failed read prefers the capture's node alone, as before. An older schedd ignores the field. The lookup uses a new partial index, `sandbox_sessions_checkpoint_recent (checkpoint_id, created_at DESC)`, built concurrently in its own migration.
- **Measures (amends §8's metric name).** Rather than a new `sandbox_tool_call_start_seconds`, a session from a tool version's checkpoint counts in `sandbox_session_start_seconds` with source `tool`, beside the `checkpoint` source of the account's own checkpoint starts, so the two p95s compare on one metric. `sandbox_checkpoint_starts_total{outcome}` counts how each checkpoint start found its capture: `node` (the capture's node), `warm` (a warm node), `remote` (another node, from the shared store), `disk_only` (a §5 clean boot, cold on purpose) or `cold` (the memory did not restore; agentd logs the node and instance).
- **Not touched.** vmmd and the VM lifecycle are unchanged, so this slice needs no metal run of its own.

Known gap in slice 4: placement treats the capture's node and the warm nodes alike (any preferred node with room), and a node's cache may have evicted the capture since; `warm` versus `remote` in the counter shows how often that pays.

## As built (slice 5, prices and statements)

Owner's choices, 2026-12-19: **the owner's own provider** (Gregale never holds the money), **a version price with a per-grant override**, and **only succeeded calls are charged**. This amends §9: the per-call price and its statements reuse the statement invoice export (ADR-1502, ADR-1507), its handoff reservation and its payment status (ADR-1504), not the MCP plan and rate-card machinery. That machinery prices an app's API consumers; grantees are Gregale accounts holding grants, not consumers of an app.

- **Prices (5a).** A version has `price_millicents` (USD millicents per succeeded call, 0 free, at most `SandboxToolPriceMaxMillicents`, US$100), set at publish (`--price USD`) or later (`PUT /v1/sandbox-tools/{name}/price`, CLI `gregale sandbox tool price NAME[@N] USD`). A grant may carry its own `price_millicents`, which wins over the version's, a free one included. A grantee's call records the price agreed when it is made (`sandbox_tool_calls.price_millicents`), so a later price change leaves it alone; the owner's own calls record 0. A call reports `price_millicents` and `charged`, true once a priced grantee call succeeded. The granted list and the MCP tool listed as `OWNER.NAME` show the price; an MCP call result carries `charged_usd_millicents`. The owner still pays the calls' sandbox time, as before.
- **Charges.** Calls are kept 7 days, too short for a month's bill, so the call worker adds the charge to `sandbox_tool_charges` (owner, grantee, UTC month of the call's creation, tool, version, price → calls) in the transaction that records the call succeeded. The row lock on the call makes it exactly once: a repeated save of the final state adds nothing.
- **Statements (5b).** `GET /v1/sandbox-tool-statements?period=YYYY-MM` shows each grantee's month: open (the charges so far) until finalized. `POST /v1/sandbox-tool-statements/finalize {period}` freezes one `sandbox_tool_statements` row per grantee for a month that has ended, refusing while a priced grantee call of that month still runs (`sandbox_tool_period_open`, 409); finalizing again keeps the rows. `POST /v1/sandbox-tool-statements/{id}/invoice {provider, customer}` exports a finalized statement through the statement invoice export as source `sandbox_tool` (new value of `usage_statement_invoice_exports_source_chk`, replaced online in its own migration): one invoice item per tool version and price, labeled "Succeeded calls of TOOL version N", in USD. The provider invoice becomes the statement's `handoff_invoice_id`, once. CLI: `gregale sandbox tool statements|finalize|invoice`.
- **Where the code sits.** `statementinvoices.Service.ExportExternalStatement` takes a statement another apid package owns (kind, period, invoice items, handoff callback), so the sandboxes package keeps its tables while the export, review rules, reservation and payment-status polling stay in one place. `billing.LabeledStatementInvoice` builds the items.

Known gaps in slice 5:

- **No billing runs.** A month's statements are finalized and invoiced by hand (or from a script); ADR-1503's billing runs do not cover source `sandbox_tool` yet. Overdue blocking: see amendment 4.
- **USD only.** Prices are in USD; an owner whose provider bills in another currency converts there.
- **The grantee's view.** A grantee sees what each call charged, not a monthly total; the owner's statement is the record.
- **A revoked grant's calls stay billable.** Charges belong to the month they were made in, whatever happens to the grant later.

## Amendment 1 (2026-12-22): metrics, alerts and switch-on

- **Metrics**, on apid (`pkg/apid/sandboxes/tools_metrics.go`), counted once a step is saved, so a retried step is not counted twice. None names a tool or an account.
  - `sandbox_tool_publishes_total{outcome}`: `ready`, `plan_limit`, `start_failed` or `dispatch_failed` when we could not run an example (the version itself still says `example_failed`), or the version's error code. `sandbox_tool_publish_seconds`: publish to ready.
  - `sandbox_tool_calls_total{outcome}`: `succeeded`, `plan_limit`, or the call's error code. `sandbox_tool_call_seconds`: call to result, succeeded calls only. `sandbox_tool_call_queue_seconds`: how long a call waited for a worker to start its session, or until it failed without one.
  - `plan_limit`: the owner's plan limits refused the session, or it ran out of time still queued while the account's sessions filled its concurrency (`AgentRunConcurrentPerAccount`). The version's or call's own error code is unchanged.
  - `sandbox_tool_worker_errors_total{worker}`: steps that failed and are retried (`publish`, `call`).
- **Alerts** (`warn`, runbook `FaasSandboxToolsFailing`): `FaasSandboxToolCallsFailing`, `FaasSandboxToolPublishesFailing` and `FaasSandboxToolWorkerErrors`. The first two count only failures that are ours: `tool_error`, `example_failed` and `source_checkpoint_failed` are usually the tool's or its publisher's, and `plan_limit` the owner's.
- **Dashboard.** Three panels on the agent runs dashboard: publishes, calls, times.
- **Switch.** `faas_sandbox_tools` (`group_vars/control_plane/sandbox_sessions.yml`, default false) renders `FAAS_SANDBOX_TOOLS=1` into apid's production drop-in, only with `faas_sandbox_checkpoints` on. Runbook `SandboxToolsSwitchOn`.
- **Journey.** `TestSandboxTools` (`tests/journeys/sandboxes_tools_test.go`) publishes a tool, calls it over the CLI and MCP, calls it from a second account through a priced grant, reads the charge on the owner's statement, revokes and deletes. It has not run yet: the feature is off on production.

## Amendment 2 (2026-12-22): no leaked sessions

A worker that died between starting a session and saving its id left that session running, at the owner's cost, until it expired. The worker now chooses the session's id and records it under its lease before the session starts (`SandboxToolProgress.CleanSessionID`; `SandboxToolRun.SessionID` with `starting`). `StartSandboxCheckpoint` takes the reserved id and returns the session already started under it, if any, so whoever reclaims the step goes on with the same session and never starts a second. A publish or call that ends instead (deleted, timed out) closes the reserved session like any other; one never started is not found, which closing ignores.

## Amendment 3 (2026-12-22): call history and sharing from MCP

- **History.** `GET /v1/sandbox-tools/{name}/calls?caller=&state=&limit=&cursor=` lists the calls of one of the owner's own tools, newest first: id, version, state, error, times, price and charge, and who made it, as the owner named the grantee (`owner`/`me` for its own calls). A call through an org's grant shows the org, not the member. Input, output and files stay on the call's own read. `caller` is a grantee's email or org slug, or `me`. A page holds 50 calls, at most `SandboxToolCallsPageMax` (200); the cursor is the last call's id. The first page has `totals` over every state for that caller: calls, succeeded, failed, active, average duration, and what grantees owe. Calls are kept `SandboxToolCallRetentionDays` (7) after they finish, so totals cover that window; statements remain the record of what is owed. A grantee does not see the history.
- **Where.** CLI `gregale sandbox tool history NAME`; MCP `gregale_list_sandbox_tool_calls`.
- **Sharing from MCP.** `gregale_grant_sandbox_tool`, `gregale_list_sandbox_tool_grants` and `gregale_revoke_sandbox_tool_grant`, in the `sandbox-tools` toolset.
- **Approval.** A grant lets others spend the owner's money, so `POST .../grants` from an agent key is in the `billing` approval category (`pkg/agentapproval`), which asks a person by default. It was an unlisted write before, which asks only where the person chose `production`. A revoke asks under `delete`, like every DELETE.
- **What the person sees.** The approval page shows a request's URL and the agent's own reason, not its body. A grant's terms (grantee, daily cap, versions, expiry, price) are therefore repeated as query parameters, and apid refuses an agent's grant without them, or anyone's whose URL and body differ. The CLI, the Go client and MCP add them.

Known gap: an agent that sends its grant without the parameters is refused only after a person approved it.

## Amendment 4 (2026-12-22): spend caps and overdue grantees

The owner pays for every granted call, and until now only each grant's calls per day bounded that.

- **Spend cap.** `PUT /v1/sandbox-tools/{name}/spend-cap {monthly_millicents}` (at most `SandboxToolSpendCapMaxMillicents`, US$100,000) and `DELETE` bound what grantees' calls of one tool may cost its owner in a UTC month, across all its grants. No cap by default. CLI `gregale sandbox tool spend-cap set NAME USD | delete NAME`. The owner's own calls never count, so a cap cannot lock the owner out.
- **What counts.** Sessions are billed by measured use, so the cap counts that: a call's `sandbox_session_usage.billable_mb_ms` at the overage rate (`OverageMillicentsPerGBHour`), as agent budgets price sandbox use (ADR-20261209153953 §3). Included plan usage is not subtracted, so the owner's bill may be lower.
- **Held, then settled.** Measured use is known only once a session closed. A grantee's call therefore holds the most it may use (`sandbox_tool_calls.reserved_mb_ms`: its version's memory for `timeout_sec` plus `SandboxToolSpendGraceSec`, 60) from the moment it is recorded, under the owner's agent lock, and is refused when spent, held and its own hold together pass the cap. A pass every 15 seconds settles finished calls into `sandbox_tool_spend` (tool, month of the call) once their session closed and its last usage frame came, or after 10 minutes without one. So calls made at once cannot pass the cap together; a tool with a long timeout reaches it early instead.
- **The refusal.** `403 sandbox_tool_spend_cap_reached`, naming the day it resets. It does not carry the limit and observed amounts limit errors normally do: the caller is another account, and the owner's budget is not its business. The owner reads both on the tool (`spend_cap_millicents`, `grantee_spend`), in the CLI's `get` and in `gregale_describe_sandbox_tool`.
- **Overdue grantees.** `PUT /v1/sandbox-tool-statements/billing-policy {block_overdue_after_days}` (0 to 365), `GET`, which also lists whom it refuses, and `DELETE`; CLI `gregale sandbox tool billing-policy get|set|delete`. One rule per owner, off by default, like ADR-1315's for API consumers. While a grantee's exported statement invoice is open or uncollectible that many days past its due date, its calls of any of the owner's tools, free ones too, answer `402 sandbox_tool_invoice_overdue`. Calls already queued finish.
- **Getting back in.** The rule is read at each call, so there is no hold to lift. A refusal asks for the invoice's payment to be read again within `ConsumerOverdueHeldSyncInterval` (15 minutes), and a payment status older than `ConsumerOverdueStatusMaxAge` refuses no one (ADR-20261019180000).
- **Approval.** Both routes, their DELETE included, are in the `billing` category, since loosening either lets calls cost more; an agent's PUT repeats its value in the URL as a grant does (amendment 3).

Known gaps: archiving a call's files after its command ended runs past the grace minute when it is slow, so a call can use a little more than it held; no notice is sent as a cap nears; a deleted and republished tool starts a new month and has no cap.

## Amendment: publishing while captures upload (2026-12-24)

A publish took 26 to 31 s in production, with one example that runs for 50 ms. The two captures took 0.7 to 0.9 s each and the boots under half a second. Uploading each capture to the shared store took 4 to 6 s, and the rest was the worker's own pauses.

- **Starts before the upload.** A tool version's session may start from a checkpoint that is captured but still `saving`. As with same-node forks (ADR-20261122132055 §3), it starts on the capture's node, from that node's copy. If that node refuses it, it waits for the upload and then starts on any node; the claim now holds back refused checkpoint starts as it does refused forks. So the clean boot no longer waits for the source checkpoint's upload, and the examples run during the ready checkpoint's.
- **Ready still means uploaded.** A version becomes `ready` only once its ready checkpoint is in the shared store, because a call may start on any node. An upload that never completes fails the version with `ready_checkpoint_failed`.
- **What still waits.** A checkpoint with a workspace volume or named volumes waits for ready as before. So does every start from an account's own checkpoint.
- **Pauses.** The worker goes straight from one step to the next, and looks at a capture or boot every 300 ms in a version's first minute, then every 2 s.

## Amendment: a run's output bound fits every plan (2026-12-29)

On production, no Hobby account could publish: 6 of 6 versions failed their first example with "could not start the command in the sandbox", while the same publish passed on Scale. A run asked for `max_output_bytes` of the result bound, the stderr tail and one byte (1,052,673), and the gateway refuses a command above its plan's `SandboxExecOutputMaxBytes`, which is 1,048,576 on Hobby.

A run now asks for `SandboxToolOutputMaxBytes`. The guest applies that bound to stdout and stderr separately, so stderr needs no room of its own. A result over the bound is still refused: either the worker reads the extra bytes, or the guest dropped older ones and the read's offset shows the gap. A plan that offers tools must allow a command that much output; `TestToolRunsFitEveryPlansCommandLimits` publishes on each such plan against the limits in its session token. The worker also logs why a sandbox refused a command.

## Amendment: a version ships no credentials (2026-12-29)

Every file on the session's disk reaches every call, a grantee's included, and until now only the docs warned about it.

- **When.** In `clean_boot`, once the disk-only boot is confirmed and before the ready checkpoint: that session's disk is exactly what ships, and nothing of the publisher's runs in it.
- **How.** A shell command in the session, as root, lists the text files under `/workspace`, `/home` and `/root` that hold a known credential format. The worker reads only those and decides with `secretscan.ScanCredentials`. On production this added about 0.05 s to a session with few files; 20,000 files (240 MB) took 13 s from a cold disk.
- **What counts.** The formats that refuse a deploy (high severity: provider keys and private keys), but whatever is around them. The deploy scan reports a provider's key only under a name that mentions the provider, so it passes `Client(api_key="…")`, a comment or a CLI's login file; here such a file goes to other people. The `gregale:allow-secret` marker on a line excuses it. Entropy guesses are not used.
- **Not searched.** Files of `SandboxToolSecretFileMaxBytes` or more, binary files, git objects, and dependency trees (`node_modules`, `site-packages`, caches), whose test keys the publisher cannot fix. Files outside those three directories. The check is a safety net, and the docs still say to delete secrets first.
- **Outcomes.** `secret_found` names up to three files, lines and providers, never a value. `secret_check_failed` means the check could not finish: a search that runs out of `SandboxToolSecretScanSec` is tried again for `SandboxToolSecretRetrySec` after the publish, an image needs `find`, `grep`, `tr` and `wc`, and at most `SandboxToolSecretFilesMax` files may seem to hold a credential. A version is never published unchecked. When the session refuses the command, the metric's outcome is `dispatch_failed`, which alerts.
- **Existing versions** are not checked again.

## Amendment: a new version's saved state is copied ahead (2026-12-30)

Slice 4 chose no prefetch. A load test on production showed what that costs. The first 49 calls at once of a new version took 19 s, and the same burst again took 4 s. The node that did not publish the version got 13 of the 49 calls, and each waited 12 to 14 s for the capture from the shared store. Owner's choice, 2026-12-30: copy it.

- **When.** Once the shared store holds a version's ready checkpoint, agentd asks schedd's new `CopySandboxCapture`. Only a version being published uploads one, so older versions are not copied again. The account's own checkpoints, forks and pauses are not copied.
- **Where.** At most `SandboxCaptureCopyNodesMax` (3) active agent nodes besides the capture's own, with the same CPU, since another CPU cannot restore the memory; a capture goes only to nodes that take its sessions' shape (large ones) and base. schedd picks them and calls vmmd's `CopySandboxCapture`, which fetches the capture's objects into the node cache and starts no VM. vmmd accepts only a session capture key of the named account, and only from schedd.
- **Calls during the copy.** A read of an object being copied waits for the copy instead of fetching it again, for as long as the copy keeps writing; if it fails, or writes nothing for 10 s, the read goes to the store itself.
- **Disk.** A copy is an ordinary cache entry, as if a call had run there: it counts in the cache's budget and is evicted like the rest. A node takes `SandboxCaptureCopiesMax` (2) copies at a time, and each copy and its downloads end after `SandboxCaptureCopySec` (300 s).
- **Best effort.** The publish never waits for a copy or fails with one, and a failed copy is not tried again: the first call on that node reads the store, as before. An older schedd or vmmd answers Unimplemented, and nothing is copied there.
- **Measure.** `sandbox_capture_copies_total{outcome}` counts nodes: `copied`, `held` (it had the capture) or `failed`. A first start on a copied node still counts as `remote` in `sandbox_checkpoint_starts_total`, which tells where a session started and not how fast; `sandbox_session_start_seconds` with source `tool` shows the gain.
- **Not covered.** A burst that lands after the copy was evicted, or on a fourth node, still waits for the store.

## Amendment: deleting tools over MCP (2026-12-30)

An agent could publish, share and call tools, but only the CLI and the API could delete one, so an agent that reached `SandboxToolsMax` or `SandboxToolVersionsMax` had to stop. `gregale_delete_sandbox_tool`, in the `sandbox-tools` toolset, deletes a tool with its versions and grants, or one version.

- **The whole tool is asked for.** A call names `version` or `all_versions=true`. An empty, `null` or 0 version is refused, never read as the whole tool.
- **Says first what it breaks.** Without `confirm` it deletes nothing. It returns the versions with their states, the grantees whose grant has not expired, the calls still active, the version that calls naming none would run afterwards, and a `confirm` value.
- **Deletes what was shown.** `confirm` is a digest of the tool, the versions that go, the grants and that later default version. The delete works it out again and is refused (`delete_not_confirmed`) when they differ, so a version published or a grant made meanwhile is not lost unseen. A change in the instant between that check and the delete is not caught. Calls and version states change on their own and are left out.
- **Approval.** Both deletes are in the `delete` approval category, like every DELETE, so an agent key asks a person by default. `confirm` is for connections without that rule.
- **Calls.** As for a delete from the CLI: a call whose command has started finishes, any other active one fails with `deleted` (it may already read as `running` while its session starts), and a new call finds no tool or version.
- **The list.** The connection's next `tools/list` re-reads the tools instead of showing a deleted one for up to a minute. It tells tools apart by id (a granted one by its grant), so a tool published again under a deleted one's name is not listed with the old version 1's schema. Other connections catch up at their next refresh.

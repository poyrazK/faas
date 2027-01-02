# ADR-20261027090013 · Sandbox sessions: sandbox-as-a-tool for agent harnesses, and a GregaleSandboxClient

- **Status:** proposed.
  - The owner confirmed the §5 billing rule on 2026-10-18 (D15).
  - On 2026-10-19 the owner added three things to the first release (D18): root inside the guest (§10), exposed ports and preview URLs (§11), and an E2B-compatible shim (§12).
- **Date:** 2026-10-18; amended 2026-10-19
- **Amended by ADR-20261027090014** (when accepted): agentd owns session state and idle timers, sessions run on the agent node pool, `web` mode follows ADR-20261027090014 §4, and sessions gain `kind`.
- **Amended by ADR-20261027090019** (proposed), §2: a session's manifest may name a context instead of `gitRepo`.
- **Amends (when accepted):** ADR-20261027090014 §5. Exposed ports and preview URLs move from its phase 2 into the first release, for ephemeral sessions.
- **Builds on:**
  - ADR-20261027090010 (agent runs), ADR-20261027090011 (average used RAM), ADR-20261027090012 (pausing while waiting);
  - ADR-1151 (pause tiers);
  - ADR-230 and ADR-1037 (app tasks and the interactive attach data path);
  - ADR-171 (sanitized snapshots, durable intents under a lease) and ADR-1161 (image runs);
  - ADR-031, ADR-361, ADR-372 (egress);
  - ADR-226 and related (platform tenants);
  - ADR-005 (snapshots are a cache).
- **Decision:**
  - Add the **sandbox session**: a live microVM that an agent harness running elsewhere uses as its computer.
  - The harness, typically a seller's own loop in its backend, drives it through:
    - create;
    - exec, with an optional pseudo-terminal;
    - read, write and list files;
    - persist and hydrate the workspace;
    - close.
  - Sessions use the same images, presets, isolation, tenancy, limits and meter as agent runs.
  - Time between commands is paused and frozen, and is not billed.
  - Gregale publishes `GregaleSandboxClient`, which implements the OpenAI Agents SDK's sandbox client and session interfaces (openai/openai-agents-js `packages/agents-core/src/sandbox`, read at commit `9687b544c8`).
  - **Commands may run as root inside the guest** (§10). The VM stays the boundary, and every host-side control is unchanged.
  - **Sessions can expose HTTP ports** on preview URLs (§11). They are private by default, behind a preview token.
  - **An E2B-compatible shim** (§12) maps the E2B SDK's common calls onto this API, so code written for E2B moves by changing an import and a key.
  - Every surface is gated by the internal `agents` capability (ADR-20261023115741).
- **Why:**
  - **Sellers bring their own harness.** Agent sellers mostly build on frameworks (LangGraph, the OpenAI Agents SDK, the Claude Agent SDK, Mastra) rather than running Claude Code or Codex. They keep the trusted harness outside the sandbox (the loop, model calls, approvals, credentials) and send file and shell work into it.
  - **The SDK has formalized the split.** The OpenAI Agents SDK ships pluggable clients for E2B, Modal, Daytona, Vercel, Cloudflare, Blaxel, Runloop, Docker and local hosts. Gregale is absent from the place where those builders choose compute.
  - **This is where idle-free billing matters most.** A sandbox sits idle while the harness waits on the model between tool calls, often most of the session.
  - **Migration needs parity on the common cases** (owner, 2026-10-19). Sandbox users expect `sudo`, a URL for the dev server their agent starts, and code that already targets E2B. §13 maps today's sandbox workloads to Gregale.
- **Consequences:**
  - A new `sandbox_sessions` table and state machine.
  - A sandbox server mode in guest-init.
  - A vmmd `SandboxSession` bidi RPC that generalizes `AttachAppTask` (ADR-1037).
  - gateway routes for the data plane.
  - An npm package, and plan limits in `pkg/api/limits.go`.
  - Sandbox sessions become eligible for quiet pause between commands, which amends ADR-1151's exclusion of exec sessions.
  - **Root inside the guest.** Root needs a per-netns anti-spoofing rule and a guest kernel that cannot load modules (§10).
  - **Preview URLs.** Previews need a separate registrable domain, a vsock relay from vmmd to the guest port, and a gateway route keyed by host name (§11).
  - **The shim.** Two packages (TypeScript and Python), and a template import from `e2b.Dockerfile` (§12).
- **Rejected alternatives:**
  - **Only running whole harnesses (ADR-20261027090010).** Sellers' loops live in their own backends.
  - **Containers.** The VM boundary is the reason a seller would choose Gregale.
  - **Memory images as the workspace snapshot.** The SDK's snapshots are workspace contents. A per-session memory image writes the VM's whole RAM, because there is no diff-snapshot support.
  - **Carrying exec I/O through apid or schedd.** apid is not a data plane, and ADR-989 rejected schedd carrying request bodies.
  - **A Gregale-only harness protocol instead of the SDK interfaces.** Distribution comes from the SDKs.
  - **Cloning E2B's wire protocol** (its control API and in-sandbox daemon), so the stock E2B SDK would work unchanged. It would tie Gregale's API to another company's protocol changes. A shim over Gregale's own API keeps one contract.
  - **Root only through a sudo binary, with no `run_as`.** Harnesses and SDKs pass a user per command, and E2B's `user` option maps directly to it.

## Context

ADR-20261027090010 runs a harness to completion inside one VM. The 2026-10-18 review of the market found a second shape that is at least as common among agent sellers. The harness runs in the seller's backend and calls a sandbox API per tool call, keeping one sandbox per user session alive across turns.

The OpenAI Agents SDK's sandbox agents formalize that shape:
- the runner owns approvals, tracing and resume;
- the sandbox session runs commands and changes files;
- a `Manifest` describes the starting workspace;
- snapshots save and restore workspace contents;
- `SandboxClient` and `SandboxSession` are the provider contract.

Gregale already has every piece except a long-lived, multi-command session:
- microVMs restored from sanitized snapshots (ADR-171);
- one-shot commands in fresh VMs (ADR-230);
- a byte path from a client through the gateway and vmmd to guest-init (ADR-1037);
- pause tiers (ADR-1151);
- platform tenants (ADR-226).

## Decision

### 1. Session model

- **States:** `queued → starting → ready ⇄ frozen`, then one of `closed`, `expired` or `failed`, all terminal.
  - `ready` means the VM is up and guest-init's sandbox server is listening.
  - Quiet pause is vmmd-local inside `ready`, as in ADR-1151.
- **Owners:** apid inserts the intent. agentd claims it under a lease (ADR-171 pattern) and owns every later transition (ADR-20261027090014). schedd owns the instance.
- **Kind:** every session carries `kind: ephemeral | persistent`. `persistent` (volumes, memory pause, multi-day lifetimes) is refused with a clear error until its own ADR (ADR-20261027090014 §5).
- **Lifetime:**
  - A session ends at `close`, at `SandboxMaxLifetimeSec`, or after `SandboxIdleExpirySec` with no calls.
  - *Amendment 2026-12-24: the lifetime counts from the start.* It counted from creation, so on prod (2026-12-23) a Free session queued behind a full 30-minute one started and ended 27 seconds later. apid now stores the admitted lifetime (`sandbox_sessions.lifetime_sec`), and agentd's claim moves `expires_at` to the claim plus that lifetime. Until the claim, `expires_at` is how long the session may wait in the queue: one still queued then ends `expired` with outcome `lifetime`, as before. A session requeued from `starting` is re-based again, never past twice its lifetime after its creation. A lifetime change (`PATCH`) moves the end by the difference. Rows without the column's value (older sessions, forks and sessions from a checkpoint) keep the end they were admitted with.
  - Its workspace is discarded when it ends, unless it was persisted (§3).
  - Snapshots stay a cache (ADR-005): a session that fails to restore cold-boots the same image.

### 2. Images and workspace

- **Images:**
  - A session starts from the platform agent-base drive0 (ADR-20261027090010 §2), which has common tools and the preset harnesses, or from a seller image built and cached per account.
  - Presets are restored from sanitized snapshots taken before any tenant data enters.
- **Workspace:**
  - The workspace is `/workspace`. An ephemeral session's is on drive1, sparse-extended to its plan's `SandboxWorkspaceMaxMB` (amendment "workspace disk", rollout item 18); a persistent session's is its volume.
  - guest-init resolves every file path inside the guest. It confines paths to the workspace and rejects symlink escapes.
- **Manifest entries:**
  - `file`, `dir`, `localFile` and `localDir` arrive as one archive and are unpacked by guest-init.
  - `gitRepo` uses the ADR-20261027090010 §3 checkout path (githubd archive at a SHA, per-repository cache), so the session holds no git credentials.
  - `s3Mount`, other mounts, and `extraPathGrants` with a `hostPath` are refused with a clear error. Guests get block devices only, never shared host directories.

### 3. API

Control-plane routes are served by apid and gated. Data-plane routes are served by `gatewayd-internal` and forwarded to the owning node's vmmd.

| Route | Plane | Purpose |
|---|---|---|
| `POST /v1/sandboxes` | control | Create. Body: `{image \| preset, manifest?, ram_mb?, tenant?, network, idle_timeout_s?, snapshot_id?, env?, labels?, ports?}`. Returns `{id, state, expires_at, token}` |
| `GET /v1/sandboxes`, `GET`/`PATCH`/`DELETE /v1/sandboxes/{id}` | control | List (filter by label); read state (re-mints the token on resume); change the idle timeout or lifetime within plan limits; close |
| `POST /v1/sandboxes/{id}/exec` | data | `{cmd, workdir?, env?, tty?, background?, timeout_ms?, max_output_bytes?, run_as?, reseed_on_fork?, idempotency_key?}`. `run_as` is `user` (default) or `root` (§10). `reseed_on_fork`, background only, sends the command `SIGUSR2` in each fork of the session (ADR-20261122132055 §3). Returns `{stdout, stderr, exit_code, wall_time_s, pty_session_id?}` with SSE streaming, or a handle for background commands |
| `GET …/exec`, `GET`/`DELETE …/exec/{handle}` | data | List, read the output of, and kill background commands |
| `GET /v1/sandboxes/{id}/events` | data | Replay or wait for background command and named service activity |
| `POST /v1/sandboxes/{id}/exec/{handle}/input` | data | Write to a background command's stdin, end its input, or resize its terminal (step 12; replaces `…/stdin` and the WebSocket) |
| `POST /v1/sandboxes/{id}/exec/{handle}/ready` | data | Wait for a background command's loopback service over TCP or HTTP |
| `GET /v1/sandboxes/{id}/exec/{handle}/stats` | data | Read a background command's status and final usage, or sample a running process group with `?live=true` |
| `PUT /v1/sandboxes/{id}/services/{name}` | data | Define a named service with optional startup readiness, continuous health checks and automatic restarts |
| `GET …/services`, `GET …/services/{name}` | data | List services by name or read one status and command handle |
| `POST …/services/{name}/stop`, `POST …/services/{name}/restart` | data | Stop while keeping the definition, or launch a new run |
| `DELETE …/services/{name}` | data | Stop the service and forget the definition |
| `PUT`, `GET`, `DELETE /v1/sandboxes/{id}/stack` | data | Start a stack of named services, inspect dependencies or shut down in reverse dependency order |
| `GET`/`PUT /v1/sandboxes/{id}/files?path=`, `GET …/files:list?path=`, `POST …/files:remove`, `…/files:mkdir`, `…/files:rename` | data | Read, write, list, remove, create directories and rename inside the workspace |
| `GET /v1/sandboxes/{id}/files:range` | data | Read a byte range or the end of a workspace file |
| `POST /v1/sandboxes/{id}/files:search` | data | Find workspace files by filename glob, literal text, or both |
| `POST /v1/sandboxes/{id}/files:edit` | data | Preview or atomically replace literal text in one workspace file |
| `POST /v1/sandboxes/{id}/ports`, `GET …/ports`, `DELETE …/ports/{port}` | control | Expose, list and close preview URLs (§11) |
| `POST /v1/sandboxes/{id}/workspace:persist` | data | Archive the workspace to object storage. Returns `{snapshot_id, bytes}` |
| `POST /v1/sandboxes/{id}/workspace:hydrate` | data | Unpack an uploaded archive into the workspace |
| `POST /v1/sandboxes/{id}/workspace:baseline` | data | Record the current state of a directory in guest memory |
| `POST /v1/sandboxes/{id}/workspace:diff` | data | Compare files against the session's baseline and optionally return unified diffs |
| `POST /v1/sandboxes/{id}/workspace:restore` | data | Preview or restore one file from retained baseline text |
| `POST /v1/sandboxes/{id}/workspace:plan` | data | Preview ordered edits and capture the hashes for a later apply |
| `POST /v1/sandboxes/{id}/workspace:apply` | data | Preview or apply text file changes across up to 32 paths |
| `POST /v1/sandboxes/{id}/workspace:undo` | data | Preview or reverse one complete apply against retained baseline text |

- **Tokens:** apid mints the session token: short-lived, bound to sandbox, account and tenant, and revoked at close, like ADR-1037's attach tokens.
- **Gating:** a data-plane call without a valid token is indistinguishable from an absent route.
- **Exposed ports** follow §11.

#### Per-command resource limits

`POST /v1/sandboxes/{id}/exec` and `PUT /v1/sandboxes/{id}/services/{name}`
accept the same optional `limits` object. This example gives the entire
process tree half a CPU, 256 MiB of memory and up to 64 tasks.

```json
{
  "cmd": ["npm", "test"],
  "limits": {"cpu_millicores": 500, "memory_mb": 256, "pids": 64}
}
```

```sh
gregale sandbox session exec "$ID" --cpu-millicores 500 --memory-mb 256 --pids 64 -- npm test
gregale sandbox session service start "$ID" api --memory-mb 512 --pids 128 -- npm run dev
```

| Field | Range | Behavior |
| --- | --- | --- |
| `cpu_millicores` | 10–8000 | Linux throttles the group over 100 ms periods. 1000 represents one CPU. |
| `memory_mb` | 1–16384 | The guest sets `memory.max` in MiB, disables swap for the group where available and requests group termination on out-of-memory. |
| `pids` | 1–65536 | New tasks fail at the cap. Threads count toward this limit. |

Supply at least one positive limit. Omitted or zero-valued fields in the
API leave that resource at its existing ceiling. The CLI accepts positive
values only. Limits never increase the sandbox allocation or reserve
resources. Commands without `limits` keep the existing launch path.

Limits apply to foreground, background and terminal commands under the
session user. Requests with `run_as: "root"` are invalid because root can
modify cgroups. These controls help contain resource use within a session.
They do not isolate commands from privileged users or cover work handed
to an independent daemon.

Guest-init configures a fresh cgroup v2 leaf before `clone3` places the
command there. An image that lacks the requested controllers rejects the
start with HTTP 422. There is no retry without limits. When the leader exits,
guest-init kills remaining descendants, including detached workers, and
removes the leaf. Run servers in the foreground of the managed command.

Background command stats and service status include the configured `limits`.
Changing them conflicts with a retained idempotency key or service definition.
A service restart reapplies the saved caps to a new cgroup. To change them,
remove and recreate the service.

#### Named services

Use a session token to start a long-running background command under a
stable name. For example, send this body to
`PUT /v1/sandboxes/{id}/services/api`.

```json
{
  "cmd": ["npm", "run", "dev"],
  "workdir": "/workspace/backend",
  "readiness": {"port": 3000, "path": "/health", "timeout_ms": 15000}
}
```

The CLI accepts the program and arguments after `--`.

```sh
gregale sandbox session service start "$ID" api --workdir /workspace/backend --port 3000 --path /health --ready-timeout 15s -- npm run dev
gregale sandbox session service list "$ID"
gregale sandbox session service status "$ID" api --json
gregale sandbox session service restart "$ID" api
gregale sandbox session service stop "$ID" api
gregale sandbox session service rm "$ID" api
```

Names use 1–63 lowercase letters, digits and inner hyphens. `cmd` accepts
an argument vector or a shell line. Optional `env` overrides the current
session environment on each launch. `timeout_ms` and `max_output_bytes`
default to the session's command limits. A service uses a normal background
command slot. A session keeps at most 32 definitions, including stopped ones.

The response includes `name`, `state`, `handle` and `started_at_unix_ms`.
Pass `handle` to the command logs, input and statistics endpoints.
Service responses omit the command and its environment. Ordinary command
listings still include arguments. Keep secrets out of command lines.

* A start without a probe returns `running` while the command is alive.
  With `readiness`, the start waits for the existing guest loopback check.
  Give `port` for TCP, or add `path` for HTTP GET and optionally
  `expected_status` (default 200). The wait defaults to 30 seconds or the
  command lifetime, whichever is shorter, and cannot exceed 60 seconds.
  No port is published.
* During the check status reads report `starting`. A successful check
  produces `ready`. A timeout produces `unready` and leaves the command
  running. Read `readiness` for the startup result. Status reads never
  trigger probes.
* Retrying the same PUT returns the existing run, including after exit.
  A retry for an `unready` service checks the same process again. A different
  definition under the same name returns 409. Remove it before replacing it.
* Stop signals the command group and allows two seconds for the command
  to exit before escalating to a kill. The state moves from `stopping` to
  `stopped`. A command that ends on its own reports `exited` or `failed`,
  with its exit code and any signal or timeout. Use restart for a new handle
  and a fresh startup check. Restart checks the current limits first.
* Delete returns `removed`. Old handles follow normal command retention.
  Evicting logs does not erase a service's last status or definition.
  Removing a service releases its saved environment overrides. These count
  toward the session environment check for checkpoint capture even after stop.

Definitions live in guest memory. Pausing and resuming preserves them, and
closing the session discards them. Periodic health checks and automatic
restarts are off by default. Older guests return 422 through an updated
gateway. The Go client provides `StartSandboxService`, `ListSandboxServices`,
`GetSandboxService`, `StopSandboxService`, `RestartSandboxService` and
`DeleteSandboxService`.

#### Service stacks

Use a stack to launch up to eight named services in the same guest.
Each member uses the normal command and service limits. The guest
admits one stack per session. Other named services can run alongside it.

Save this as `stack.yaml` in a project that provides the sample programs.

```yaml
services:
  redis:
    cmd: ["redis-server"]
    readiness: {port: 6379}
  migrate:
    cmd: ["npm", "run", "migrate"]
    depends_on: {redis: ready}
  api:
    cmd: ["npm", "run", "dev"]
    depends_on: {redis: ready, migrate: completed_successfully}
    readiness: {port: 3000, path: /health}
    health_check: {interval_ms: 5000, timeout_ms: 1500, failure_threshold: 3}
    restart_policy: {mode: on_failure, restart_on_unhealthy: true}
  worker:
    cmd: ["npm", "run", "worker"]
    depends_on: {api: healthy}
```

```sh
gregale sandbox session stack up "$ID" --file stack.yaml
gregale sandbox session stack status "$ID" --json
gregale sandbox session events "$ID" --follow
gregale sandbox session stack down "$ID"
```

The CLI accepts a single YAML or JSON document up to 512 KiB. For the
HTTP API, send the equivalent JSON object with `PUT /v1/sandboxes/{id}/stack`
using the session token. Use an argument array for each `cmd`. To run a
shell line, use `["/bin/sh", "-c", "…"]`. Each definition accepts the
normal service settings, including `env`, `workdir`, `limits`, `timeout_ms`,
`max_output_bytes`, `readiness`, `health_check` and `restart_policy`.
Go clients use `StartSandboxStack`, `GetSandboxStack` and `StopSandboxStack`.

All conditions in `depends_on` must hold when the dependent first launches.

| Condition | When the guest can launch the dependent |
| --- | --- |
| `running` | The process is alive, even if its startup probe is still running. |
| `ready` | The startup readiness probe succeeded. Requires `readiness`. |
| `healthy` | Periodic health is healthy. Requires `health_check`. The first check runs one interval after the startup probe finishes. |
| `completed_successfully` | The command exited with code zero. Use this for one-time setup. Restart mode `always` is incompatible. |

The gateway and guest validate the graph, service names, conditions and
execution limits before launch. The guest checks for name conflicts and
available capacity, then reserves all member names. Cycles and missing
dependencies fail with 400. Name collisions or a different active stack
return 409. An identical PUT returns the current status without repeating
setup commands. To replace a definition, bring the stack down first.

By default, `up` returns `starting` after admission. Startup continues if the client
disconnects. Up to four independent starts can wait on readiness at once.
Pending members wake on service transitions. Dependencies waiting on a
scheduled restart can proceed on the replacement handle. After a member
launches, losing a dependency does not stop or restart it.

Read `GET /v1/sandboxes/{id}/stack` for `state` and `items` in dependency
order. Each launched item includes a `service` receipt with its current
handle, health and restart details. A waiting member reports `pending`.
A failed prerequisite leaves its dependents `blocked` with `blocked_by`,
`condition` and `reason`. The guest emits `service.blocked` for each such
member. Other branches keep running. A failed launch has state `failed`
and a fixed reason, such as `start_failed`. A stack with failed, blocked,
stopped, unready or unhealthy members reports `degraded`.

Use individual service status, stop and restart actions on launched
members. Removal belongs to `stack down`. It cancels pending starts and
automatic retries, then stops dependents before prerequisites and releases
the stack definitions. Unrelated services keep running. A failed stop
preserves the definitions and reports `stop_failed` so `down` can be
retried. With no stack, status and repeated down return `stopped` with
an empty `items` array. Older guests return 422 through an updated gateway.

##### Waiting for startup and recovering a branch

```sh
gregale sandbox session stack up "$ID" --file stack.yaml --wait
gregale sandbox session stack wait "$ID" --timeout 60s --json
gregale sandbox session stack retry "$ID" --service api --idempotency-key fix-api-1 --wait
gregale sandbox session stack retry "$ID" --failed
```

Use `GET /v1/sandboxes/{id}/stack/wait?wait_ms=60000` to wait for the
current stack. The guest accepts 1 to 60000 ms and defaults to 60000.
For `PUT …/stack` or `POST …/stack/retry`, include `wait_ms` in the JSON
body to wait in the same request. Omitting it or sending zero returns
after admission. The CLI accepts `--timeout` in whole milliseconds with
`wait` or `--wait`. A wait covers the entire stack, including independent
branches. An unrelated failure can therefore make a targeted retry's
wait fail. Inspect the member receipts to see which services recovered.

Each wait returns the stack status and a `wait_outcome`. The CLI prints
the receipt in all four cases and returns zero only for `ready`.

| Outcome | Meaning |
| --- | --- |
| `ready` | The stack is `running`. All required dependency conditions and startup probes have passed. Ongoing health checks gate startup only for `healthy` dependencies. |
| `failed` | The stack is `degraded` or `stop_failed`. Other branches can still be starting. |
| `timeout` | The stack is still `starting` at the deadline. Call `wait` again to continue observing. |
| `stopped` | The stack is absent, stopping or was removed during the wait. |

Up to four clients can wait concurrently. The guest wakes on service
transitions. A disconnect or timeout ends only the wait. A wait never
follows a replacement stack. Each member shows a one-based `attempt`
and `startup_ms` from admission or requeue through dependency waiting,
launch and the startup probe, or until blocked. For setup commands with
a `completed_successfully` dependent the clock runs through process exit.
This clock advances while the attempt is pending. Automatic supervisor restarts have their
own history in `service`.

After fixing a failed service, send `POST …/stack/retry` with
`{"service":"api","idempotency_key":"fix-api-1","wait_ms":30000}`.
Choose exactly one selector. `service` retries that member and rechecks
its blocked descendants. `{"failed":true}` selects every failed,
unready and blocked member. A failed process gets a fresh run under the
current session limits. An unready process keeps its handle and repeats
its readiness probe. A blocked member rechecks all of its dependencies.
Choose the failed prerequisite if it also needs a new run. For example,
retrying `api` after a failed migration leaves the migration untouched.
Retry the migration to resume both branches.

Running services, pending launches, automatic restarts in progress,
manually stopped members and successfully completed setup commands
keep their state. A retry never changes the definition. Use `down` and
`up` to replace it. Overlapping requests cannot launch a second copy of
an active member. A later unkeyed request may retry a fresh failure.
To safely repeat an uncertain request, reuse the same `idempotency_key`
(1 to 128 visible ASCII characters) and selector. The guest keeps the
last 32 distinct key digests until `down`. A repeat returns the current
status with `replayed: true` and may use a different wait duration.
Changing the selector for a retained key returns 409.

Go clients can set `WaitMillis` on `SandboxStackRequest` and
`SandboxStackRetryRequest`, call `WaitSandboxStack` or `RetrySandboxStack`,
and inspect `WaitOutcome` on the returned `SandboxStack`.

#### Continuous service health checks

Include `"health_check": {}` alongside `readiness` in the service PUT,
use `--health` in the CLI, or set `HealthCheck` on the Go client's
`SandboxServiceStartRequest`. The guest reuses the startup TCP port or
HTTP GET path and expected status. Use a lightweight, read-only path.
The guest checks its own loopback interface, even with networking disabled.
Checks do not publish a port or require calls from the host.

```json
{
  "cmd": ["npm", "run", "dev"],
  "readiness": {"port": 3000, "path": "/health"},
  "health_check": {"interval_ms": 30000, "timeout_ms": 3000, "failure_threshold": 3},
  "restart_policy": {"mode": "on_failure", "restart_on_unhealthy": true}
}
```

```sh
gregale sandbox session service start "$ID" api --port 3000 --path /health \
  --health-interval 30s --health-timeout 3s --health-failures 3 \
  --restart on_failure --restart-on-unhealthy -- npm run dev
gregale sandbox session service status "$ID" api --json
```

Each of these CLI options also enables monitoring. Zero numeric API
fields select defaults.

| Field | CLI flag | Range | Default |
| --- | --- | --- | --- |
| `interval_ms` | `--health-interval` | 5–300 seconds | 30 seconds |
| `timeout_ms` | `--health-timeout` | 100 ms to 10 seconds, up to the interval | 3 seconds |
| `failure_threshold` | `--health-failures` | 1–10 consecutive failures | 3 |

The guest waits one interval after startup readiness finishes, including
a startup timeout, and after each periodic check. Each check makes one
attempt. At most two periodic probes run at once per session. Time waiting
for a slot does not count toward the probe timeout.

The top-level `state` still describes lifecycle and startup readiness.
Read `health.state` for ongoing health. It begins as `unknown` on each
launch. A success sets `healthy` and resets `consecutive_failures`.
Failures leave the previous state in place until the threshold sets
`unhealthy`. A single success then restores `healthy`. The status includes
`last_checked_at_unix_ms`, `latency_ms`, the last HTTP status if available,
and a fixed `last_error` category on failure. Response bodies and headers
are discarded. `health.history` keeps the eight latest transitions across
runs, oldest first, with a handle and timestamp. Checks stop on exit,
manual stop, removal or session shutdown. A stopped run keeps its last result.

Monitoring alone leaves the process running. To replace it on transition
to `unhealthy`, set `restart_on_unhealthy` with `on_failure` or `always`.
The guest checks the shared restart budget and deadline before signaling
the process group. If blocked, it keeps monitoring and reports
`health.recovery_blocked_reason` as `budget_exhausted` or `timeout`.
`stop_failed` means the stop failed while the process was still running.
The guest makes one recovery attempt per unhealthy transition. A new
attempt requires a return to healthy and a new outage, or a manual restart.
Successful replacements mark the previous run `restarted_unhealthy` in
`restart_history`, including when the process handled TERM and exited cleanly.

#### Automatic service restarts

Include `restart_policy` in the service PUT or set `RestartPolicy` on the
Go client's `SandboxServiceStartRequest`. Ordinary background commands
have no restart policy. This example retries a failed API service up to
three times within one minute, checking readiness on every launch.

```json
{
  "cmd": ["npm", "run", "dev"],
  "readiness": {"port": 3000, "path": "/health"},
  "restart_policy": {
    "mode": "on_failure",
    "max_restarts": 3,
    "window_ms": 60000,
    "backoff_ms": 1000,
    "max_backoff_ms": 30000
  }
}
```

```sh
gregale sandbox session service start "$ID" api --restart on_failure \
  --max-restarts 3 --restart-window 1m --restart-backoff 1s \
  --restart-max-backoff 30s --port 3000 --path /health -- npm run dev
gregale sandbox session service status "$ID" api --json
```

| Field | Behavior |
| --- | --- |
| `mode` | `never` disables automatic restarts. `on_edit` restarts a live service after matching workspace edits. `on_failure` retries nonzero exits and unrequested fatal signals. `always` also retries clean exits. |
| `max_restarts` | Allow 1–10 automatic replacements per rolling window. Default 3. |
| `window_ms` | Count automatic starts within the previous 10,000–3,600,000 ms. Default 60,000. |
| `backoff_ms` | Delay the first retry by 250–60,000 ms. Default 1,000. Each recent automatic start doubles the delay. |
| `max_backoff_ms` | Cap the delay between `backoff_ms` and 300,000 ms. Default 30,000 or the first delay if higher. |
| `restart_on_oom` | Confirmed OOM kills stop retries unless this is true. The CLI flag is `--restart-on-oom`. |
| `restart_on_unhealthy` | Replace a running service on a transition to unhealthy. Requires `health_check` and defaults to false. The CLI flag is `--restart-on-unhealthy`. |

Zero numeric API fields select defaults. Budget and delay options work
with `on_edit`, `on_failure` and `always`. OOM and health recovery require
`on_failure` or `always`. The first launch and manual restarts start a
fresh budget and timeout. Automatic runs and their delays share that
deadline. Exhausting the budget stops the cycle until a manual restart.
Service stop, deletion and session shutdown cancel pending restarts.
A user-canceled command also stays down.

The guest waits for command exit and output drain. During exit backoff the
state is `restarting`, `handle` still identifies the completed run, and
`next_restart_at_unix_ms` gives the scheduled retry time. A replacement
uses a fresh handle, the same resource limits, the current session
environment and the saved overrides. It consumes a normal command slot.
Readiness runs again on the new handle. An `unready` result alone leaves
the process running. Repeating the original PUT returns the current
service without resetting its budget.

`restart_count` counts successful automatic launches across the life of
the definition and is omitted at zero. `restart_history` holds up to ten
previous runs, oldest first, with handles, start times, exit codes, signals
and termination reasons. `automatic` records whether the replacement was
automatic. The history survives normal log eviction and omits command
arguments and environment values.

When the guest declines a replacement, `restart_blocked_reason` explains
why. Possible values are `budget_exhausted`, `timeout`, `oom_killed`,
`capacity`, `previous_group_running` and `start_failed`. A failed launch
retains the prior handle. Inspect the cause before a manual restart. To
change the policy, remove and recreate the service.

#### Restarting services after workspace edits

Use `--restart-on-edit` once per file or directory to reload a named
service after a successful workspace apply or undo. For example, this
API restarts when a batch changes `backend/src/main.py`. Editing
`backend/src-old/main.py` alone leaves it running.
Creating or deleting a matching file also counts. A rename checks both
paths. A service that matches both receives one restart per batch.

```sh
gregale sandbox session service start "$ID" api \
  --restart-on-edit backend/src --restart-on-edit backend/config \
  --port 3000 --path /health -- python -m myapi
gregale sandbox session workspace apply "$ID" --file changes.yaml --json
gregale sandbox session service status "$ID" api --json
```

Set `"restart_on_edit":["backend/src","backend/config"]` alongside `cmd`
in the service PUT or a stack member. Go callers set `RestartOnEdit` on
`SandboxServiceStartRequest`. Supply up to eight distinct literal paths
(1 KiB of JSON in total), relative to the workspace root regardless of
the command's working directory. Matching is case-sensitive and covers
the exact path and its descendants. Omit trailing slashes. Globs, `.`
and `..` components are invalid.

Paths alone select `on_edit`. A service that exits stays down in this
mode. To also recover from exits, set `on_failure` or `always`. All
triggers share the restart budget, delay and original deadline. The
default allows three automatic launches per rolling minute, starting
with a one-second delay that doubles up to 30 seconds. Explicit `never`
conflicts with edit paths. Each stack member opts in independently.
Restarting a prerequisite leaves its running dependents alone.

The guest schedules at most one restart per matching live service per
batch. The old process runs during the delay. More matching batches
during that time share the pending restart and its original start time.
The guest stops the old process group before launching the replacement
and repeating readiness. A manual stop, removal, restart or stack
shutdown cancels pending work. Previews, rejected or rolled-back writes,
partial failures and replayed receipts schedule nothing. The guest uses
the workspace batch operation directly. Shell writes, uploads,
single-file edits and restores do not trigger restarts.

By default, apply and undo return `service_restarts` immediately. Each
entry names a service, includes its `restart_id` and reports `scheduled`,
`coalesced` or `blocked`. Coalesced batches share a restart ID.
A blocked entry gives `budget_exhausted` or `timeout` and leaves the
current process running. By default a later restart failure leaves the batch applied.
Save the complete receipt, including this field, for undo.

Read `edit_restart_history` in service status for the last four decisions,
including the operation (`apply`, `undo` or `mixed`), old and replacement
handles, timing and outcome. Each entry keeps up to four matching paths
within 512 bytes of JSON. `truncated` indicates omitted paths. Look for
`ready` or `unready` when using a probe and `running` otherwise.
`restart_history` marks the previous run with `restarted_on_edit`.

##### Verifying workspace restarts

Add `--wait-services` to apply or undo to wait for the replacements
triggered by that batch. For an undoable edit, capture a retained
baseline first and save the entire JSON receipt, even on a nonzero exit.

```sh
gregale sandbox session workspace baseline "$ID" --retain-text
gregale sandbox session workspace apply "$ID" --file changes.yaml \
  --require-undo --idempotency-key change-1 --wait-services --timeout 30s \
  --json > receipt.json
```

Use reviewed edits with `expected_sha256` or supply `--plan`. Check
`state` for the file result and `service_verification.outcome` for the
service result. Only a completed write with `state: "applied"` can have
verification. The guest releases the workspace lock before waiting.

| Outcome | Meaning |
| --- | --- |
| `ready` | Every replacement passed its startup probe or reached `running` without a probe. |
| `no_matches` | No matching live service requested a restart. The wait ended immediately. |
| `failed` | All restarts settled and at least one failed, was blocked or canceled, or could no longer be verified. |
| `timeout` | At least one restart was still pending at the deadline. The restart continues. |

`service_verification.items` pairs each service name and `restart_id`
with its state, replacement handle when launched and a reason when
available. An `unready` item with reason `timeout` means the startup probe
expired. A wait timeout instead shows unfinished items as `scheduled`,
`stopping` or `starting`. A newer run cannot satisfy an older wait.
`superseded` identifies a replaced or stopping run, and `unavailable`
means the service or its history entry is gone.

The CLI defaults to 30 seconds with `--wait-services`. Set `--timeout`
to a whole number of milliseconds from 1 ms to 60 s. The HTTP apply and
undo bodies accept `"wait_services_ms":30000`. In Go set `WaitServicesMillis`
on either request. Zero or omission skips the wait. Previews reject a
nonzero wait. One deadline covers all services, including restart delays.
The guest allows four concurrent verification requests and rejects excess
requests before writing any files.

The CLI exits nonzero and Go's `Success()` returns false on `failed` or
`timeout`. Without automatic rollback, the files remain applied. Retry the identical write with the
same key or plan to check the same restart IDs while the receipt is
retained. You may change the wait duration. A replay neither rewrites
files nor schedules another restart. To undo after reviewing a failure,
use the saved receipt.

```sh
gregale sandbox session workspace undo "$ID" --receipt receipt.json --dry-run
gregale sandbox session workspace undo "$ID" --receipt receipt.json \
  --idempotency-key undo-change-1 --wait-services
```

##### Automatic rollback on startup failure

Use `--rollback-on-failure` on a verified apply to attempt one guarded
undo if the new service fails to start. Capture the original files before
creating a plan. The following example assumes a service already has
`restart_on_edit` paths matching the files in `changes.yaml`.

```sh
gregale sandbox session workspace baseline "$ID" --retain-text
gregale sandbox session workspace plan "$ID" --file changes.yaml \
  --require-undo --out plan.json
# Review the preview before continuing.
gregale sandbox session workspace apply "$ID" --file changes.yaml \
  --plan plan.json --wait-services --timeout 30s \
  --rollback-on-failure --json > receipt.json
```

For direct writes, supply `expected_sha256` on every existing source and use an
idempotency key for retries. HTTP callers set `"rollback_on_failure":true`
and a positive `wait_services_ms` on `workspace:apply`. Go callers set
`RollbackOnFailure` and `WaitServicesMillis`. The policy implies
`require_undo`. Missing or mismatched retained originals reject the batch
before any file changes. Plans must include undo protection. Preview and
undo requests cannot enable this policy.

The guest waits for all matching replacements. A failed launch, an exit
during startup or a completed readiness check that timed out can trigger
recovery. An expired overall wait, a probe that could not run, or a
blocked restart alone leaves the edits in place. A shared restart, manual
service change, replaced baseline or concurrent workspace operation can
prevent automatic recovery. The guest rechecks the write receipt and
every published hash before restoring any files. The same per-file rename
and concurrent writer limitations as [batch undo](#undoing-a-workspace-apply)
apply.

The top-level `state` and `service_verification` preserve the original
write and startup diagnostics. Read `service_rollback.state` for the
subsequent file outcome.

| State | What happened |
| --- | --- |
| `not_needed` | Verification succeeded or no service matched. |
| `skipped` | No recovery write was attempted. Check `reason` for the guard or timeout. |
| `restored` | All original files were restored and the undo receipt was consumed. Check `service_rollback.service_verification.outcome` for the restored services. |
| `rejected` | A file check or staging step failed before any file was restored. |
| `rolled_back` | Restoration failed partway through and the guest put the edited versions back. |
| `partial` | Some files could not be put back. Inspect the workspace before continuing. |

Each `service_rollback.failures` entry gives a zero-based `index` into the
original `items` and a `reason`. The guest uses the remaining verification
time and the existing service restart budgets for recovery. Restoration
can succeed even if the supervisor cannot restart the service. A second
failure does not trigger another undo. The CLI exits nonzero and Go's
`Success()` stays false after a failed change, even if recovery succeeds.

After publication the guest continues the policy if the client disconnects.
While the receipt is retained, retrying the same key or plan during recovery
returns 409. Once complete, it returns the original decision, including any
timeout. Changing the wait duration on a replay cannot trigger another
rollback. Use service status for subsequent readiness updates.

#### Session activity events

Use a session token with `GET /v1/sandboxes/{id}/events`, or call the
Go client's `ListSandboxEvents` with a `SandboxEventQuery`. A service
filter follows its name across restarts. A handle filter follows one run.
The guest keeps the latest 256 events in memory independently of log
retention. No event includes arguments, environment values, logs or HTTP
response content. Foreground commands keep their existing output stream.

```sh
gregale sandbox session events "$ID" --follow
gregale sandbox session events "$ID" --service api --after 42 --follow --json
gregale sandbox session events "$ID" --handle "$HANDLE" --type command.exited --wait 20s
```

```http
GET /v1/sandboxes/sbx-1/events?service=api&after=42&limit=8&wait_ms=20000
```

```json
{
  "items": [
    {"seq": 44, "at_unix_ms": 1797501000000, "type": "service.unhealthy", "service": "api", "handle": "c0123456789abcdef", "http_status": 503, "reason": "unexpected_status"}
  ],
  "next_after": 45,
  "has_more": false
}
```

* Start with `after=0` or omit it. Each page returns up to `limit` matches
  in sequence order (1–64, default 64). Combine `service`, `handle` and
  `type` to require every filter to match.
* Save `next_after` after processing the page, even on an empty page.
  It includes skipped events. Pass it as `after` to continue or reconnect
  with the same filters. `has_more` means another match is already available.
  With `--follow --json` the CLI prints one JSON page per line.
* `dropped` counts overwritten events since the cursor, before filtering.
  On a gap, refresh service or command status to reconcile missed changes.
  A cursor ahead of this guest's history returns 400. Restart at zero after
  a cold boot. A marked fork clears the copied history. Closing a session
  discards its feed. The feed is independent of account lifecycle webhooks.
* Reads return immediately by default. Set `wait_ms` up to 30000 to wait
  for a match, a gap or the deadline. Four callers can wait concurrently
  in a session. Disconnecting releases the wait and leaves commands alone.
  The guest wakes readers on transitions without periodic status queries.
  An updated gateway returns 422 for an older guest without event support.

| Type | Meaning |
| --- | --- |
| `command.started` | A background command started, including a named service launch. Replaying a start does not duplicate this event. |
| `command.oom_killed` | Exit diagnostics confirmed an OOM kill. The normal exit event follows. |
| `command.exited` | The leader exited. Includes `exit_code` and termination `reason`. Output may still be draining. |
| `service.ready`, `service.unready` | Startup readiness succeeded or timed out. |
| `service.unhealthy` | A periodic check reached the failure threshold. Includes the failure category and HTTP status when available. |
| `service.recovered` | A periodic check succeeded after an outage, including on a replacement handle. |
| `service.restarting` | An automatic replacement was scheduled. `attempt` is the next automatic launch number for the definition. |
| `service.restart_blocked` | Recovery or replacement was declined. `reason` identifies the cause, such as `budget_exhausted`. |
| `service.blocked` | A stack member could not start because `dependency` failed. The event has no command handle. |

#### Command resource statistics

Foreground commands include a `usage` object in their JSON response and
in the final SSE `result` event. Background commands include the same
object in their list and output records after completion. The existing
`wall_time_s` in foreground responses remains in seconds.

To inspect a retained background command without downloading its arguments
or logs, use a session token with `GET /v1/sandboxes/{id}/exec/{handle}/stats`.
The Go client provides `GetSandboxCommandStats`. From the CLI, run
`gregale sandbox session stats ID HANDLE --json`. The dedicated response
places the measurements at the top level. For example,

```json
{
  "handle": "c0123456789abcdef",
  "running": false,
  "exit_code": 0,
  "termination_reason": "exited",
  "timed_out": false,
  "wall_time_ms": 8420,
  "cpu_user_ms": 3120,
  "cpu_system_ms": 480,
  "peak_memory_bytes": 268435456
}
```

By default, while a command runs the endpoint returns HTTP 200 with
`running: true` and omits the exit code and measurements. Wait for exit
with `wait_for=exit` on the output endpoint if needed. A timeout or signal
still produces final measurements. `signal` is present for a signal exit,
and `timed_out` indicates whether the command's timeout fired.

For one sample of a running command, add `?live=true` or run
`gregale sandbox session stats ID HANDLE --live --json`. In Go, call
`GetSandboxCommandStatsWithOptions(ctx, id, token, handle, api.SandboxCommandStatsOptions{Live: true})`.
If the command has already exited, the same request returns final usage.

```json
{
  "handle": "c0123456789abcdef",
  "running": true,
  "timed_out": false,
  "live": {
    "process_count": 3,
    "elapsed_ms": 12400,
    "cpu_user_ms": 2430,
    "cpu_system_ms": 320,
    "rss_bytes": 184549376,
    "partial": false
  }
}
```

`elapsed_ms` measures time since launch. The other live measurements cover
the command's current process group, including workers that stay in that
group. Detached processes and terminal jobs in other groups are excluded.
CPU times sum the active members' accumulated times and can decrease when
a member exits. `rss_bytes` sums current resident memory and can count
shared pages more than once. It is distinct from the final peak.

The guest checks the leader's original Linux process handle and scans up to
1,024 entries in `/proc` per request. The sample is approximate because
processes can change during the scan. `partial: true` flags a truncated scan
or unreadable entries. If the leader cannot be verified or sampled, the
guest returns 422. A session accepts two concurrent live scans and returns
429 for additional scans. Omitting `live` or passing `live=false` skips the scan.

The Linux guest collects per-command resource accounting at exit using
the existing process reaper. It records wall time from launch to exit,
excluding the final output drain. User and system CPU times are in whole
milliseconds, so a short command may report zero. Peak memory is the
kernel-reported high-water resident set converted to bytes. It cannot
measure the combined peak of a whole process tree or the entire VM.
Detached descendants may continue after an uncapped command exits.

There is no periodic sampling or separate metrics store. Statistics last
as long as the retained command. Unknown or evicted handles return 404.
The dedicated `exec_stats` operation requires updated gateway, vmmd and
guest-init binaries. The updated gateway returns 422 for unsupported
guests. Older command results can omit `usage`.

#### Command termination and diagnostics

Updated guests report `termination_reason` in the foreground response
(including the final SSE event), completed background list and output
records, command stats and the final state of a named service. Running
commands and older guests omit it. A completed command can report these
fields alongside its usual status and usage.

```json
{
  "exit_code": 137,
  "signal": 9,
  "termination_reason": "oom_killed",
  "diagnostics": {
    "peak_memory_mb": 256,
    "oom_kills": 1,
    "cpu_throttled_periods": 18,
    "cpu_throttled_ms": 1240,
    "pids_limit_hits": 0
  }
}
```

| Reason | Meaning |
| --- | --- |
| `timeout` | The execution deadline fired, even if the command handled TERM and exited cleanly. |
| `canceled` | The leader died from a signal matching a successful stop or kill request. |
| `oom_killed` | The leader died from SIGKILL and the command's cgroup recorded at least one OOM kill. |
| `signal` | The leader died from another signal or SIGKILL without OOM or cancellation evidence. |
| `exited` | The program returned an exit code. Check `exit_code` for success or failure. |

Timeout takes precedence over the other reasons. An explicit kill takes
precedence over the group's OOM count. The kernel counters cover the entire
group, so an OOM kill can involve a worker. Exit code 137 alone cannot
identify a memory failure.

Only commands launched with `limits` get a private cgroup. The guest reads
its counters once at cleanup and retains them with the command. A restart
uses a fresh group. Each unavailable reading is omitted, and a measured zero
is preserved. If no counters are available, `diagnostics` is absent.

| Field | Kernel reading |
| --- | --- |
| `peak_memory_mb` | `memory.peak` for the whole cgroup rounded up to MiB, including charged cache. The existing `peak_memory_bytes` measures peak resident memory from the reaper. |
| `oom_kills` | `oom_kill` in `memory.events`, counting processes killed for memory pressure. |
| `cpu_throttled_periods` | `nr_throttled` in `cpu.stat`, the number of throttled periods. |
| `cpu_throttled_ms` | `throttled_usec` in `cpu.stat` converted to whole milliseconds. |
| `pids_limit_hits` | `max` in `pids.events`, counting task creation attempts denied by the limit. |

#### Retrying a background command start

Choose an `idempotency_key` before starting a background command. If the
response is lost, repeat the same `POST /v1/sandboxes/{id}/exec` request
with that key in the JSON body. For example,

```json
{"cmd":"npm run dev","background":true,"idempotency_key":"start-dev-server"}
```

Use 1 to 128 visible ASCII characters without spaces. Foreground requests
reject the field. Omitting it keeps the original behavior of starting a
process for each request.

The first successful keyed start returns HTTP 202 with `handle`,
`replayed: false` and `running: true`. Concurrent identical requests and
later retries return the original handle with `replayed: true`. If the
command already finished, the response includes its exit status, even for
a successful exit. For example,

```json
{"handle":"c0123456789abcdef","replayed":true,"running":false,"exit_code":0}
```

Replaying a start preserves the command's original timeout, input and
output. To intentionally start a new process, use a fresh key. Reusing a
retained key for a different command, workdir, environment, user, terminal
setup, fork option or effective resource limit returns HTTP 409
`sandbox_command_conflict`. The comparison uses the resolved argument
vector, request environment and gateway defaults. Later changes to the
session environment leave the original handle intact.

The gateway binds the key to the authenticated sandbox ID. Refreshing the
token preserves the scope. A fork or a new session from a checkpoint has
its own scope. The guest keeps only the key and request digests with each
command. The command registry holds up to 32 entries, evicting the oldest
finished command when a replacement starts. An evicted keyed command leaves
its two digests and final status behind, so a later retry still replays
`{handle, replayed: true, running: false, exit_code}` (or conflicts) without
launching it again. The handle still answers wait, output and stats with
the final status; its output is gone and reads report it as skipped. The
handle leaves the command list. The guest remembers the
256 most recently evicted keys per session. **Protection ends when that
record is evicted too or the session state is lost.** A failed launch
neither reserves its key nor evicts another command. After an uncertain delay,
check the command list and any external side effects before retrying.

Use `StartSandboxCommand` with `SandboxCommandStartRequest.IdempotencyKey`
in Go. The CLI accepts
`gregale sandbox session exec ID --background --idempotency-key start-dev-server -- npm run dev`.
Plain output remains the handle. Add `--json` for the replay and process
state. Keyed starts require an updated gateway, vmmd and guest-init.
The updated gateway returns 422 `sandbox_unsupported` when an older
decoder refuses the new field. It never retries a keyed start without the key.

#### Waiting for command output or exit

`GET /v1/sandboxes/{id}/exec/{handle}` reads a background command's
output immediately by default. To wait, send both `wait_for` and `wait_ms`
once, with a duration from 1 to 45,000 milliseconds. For example,

```http
GET /v1/sandboxes/sbx-1/exec/c0123456789abcdef?stdout_offset=512&stderr_offset=17&max_bytes=4096&wait_for=output&wait_ms=30000
```

- `output` returns as soon as either stream has unread bytes or the
  command finishes. Retained output returns immediately. A cursor outside
  the retained range also returns immediately with its corrected offset.
- `exit` waits for the command to finish and its output to drain, even if
  the buffers already contain data. The command's own timeout still applies.

The deadline returns HTTP 200 with the current command state and output
page. A quiet command can still have `running: true` and two empty streams.
Pass both returned offsets on the next read. `max_bytes` still caps each
stream separately, so an exited command can have more pages. A slow
reader can lose older bytes, which sets `skipped_output`.

The guest wakes all readers at a stream's current offset on its next
write. It permits up to eight blocked command reads per session, then
returns HTTP 429. Immediate reads, input and kill remain available.
Disconnecting releases the wait and leaves the process running.

The updated gateway, vmmd and guest-init support these optional fields
on `exec_output`. The response echoes the accepted mode in `waited_for`,
including when the deadline expires. An older gateway ignores the new
parameters. If an older guest or vmmd rejects the new fields, the gateway
retries once as an immediate read with the same cursors. With no
`waited_for` in the result, clients can resume ordinary polling.
The CLI uses 30-second output waits for `logs --follow` and attached
terminals. Initial terminal attachment and one-shot reads remain immediate.

#### Service readiness

Start the command with `background: true`, then use its handle and the
session token to call `POST /v1/sandboxes/{id}/exec/{handle}/ready`.
The Go client provides `WaitSandboxCommandReady`. For a TCP listener send
`{"port":3000}`. To wait for a specific HTTP response, send

```json
{"port":3000,"path":"/health","expected_status":200,"timeout_ms":30000}
```

The guest connects on IPv4 or IPv6 loopback. Platform, browser, desktop and
registry mirror ports are reserved. Providing `path` selects a plain HTTP
GET. Use a safe endpoint that tolerates repeated requests. The path must
start with a single slash and contain at most 1024 UTF-8 bytes. Hosts,
queries, fragments, percent escapes, backslashes, whitespace and control
characters are rejected. The expected status defaults to 200 and may be
any exact status from 200 through 599. The probe sends no credentials,
ignores proxy settings, follows no redirects and discards response bodies.

The wait defaults to 30 seconds or the session's command limit, whichever
is shorter. An explicit wait may be at most 60 seconds and must fit the
session limit. The guest probes immediately, then retries after 100 ms,
doubling the delay up to one second. Each probe has at most two seconds
within the remaining budget. Four waits can run concurrently per sandbox.
Disconnecting or reaching the deadline ends only the wait. The command
keeps its own timeout and its logs remain available.

All three outcomes return HTTP 200 with `handle`, `port`, `ready`,
`reason`, `attempts` and `elapsed_ms`. For example, a service still
returning 503 at the deadline can yield

```json
{"handle":"c0123456789abcdef","port":3000,"ready":false,"reason":"timeout","attempts":3,"elapsed_ms":500,"last_status":503,"last_error":"unexpected_status"}
```

- `ready` means the check passed while the command was running. Another
  process can own the port. This is a single observation of availability.
- `timeout` means the wait expired. The last probe can report `last_status`
  and `last_error` (`connection_failed`, `probe_timeout`, `http_error` or
  `unexpected_status`).
- `exited` includes `exit_code`, even for zero, and `signal` when applicable.
  The probe stops on exit, including while an HTTP request is pending.

An unknown handle returns 404. Excess concurrent waits return 429. The
`exec_ready` operation needs updated vmmd and guest-init binaries along
with the gateway. An older decoder returns `sandbox_unsupported` (422)
through the new gateway. Start a session with an updated image.

#### Reading part of a file (amendment 2026-12-16)

Use the session token to read a regular file under `/workspace`. For example,
`GET /v1/sandboxes/{id}/files:range?path=server.log&tail=true&max_bytes=3`
on a six-byte file containing `abcdef` returns
`{"offset":3,"next_offset":6,"size":6,"data":"ZGVm"}`.
The `data` field is base64. The Go client method `ReadSandboxFileRange`
returns the decoded bytes in `Data`.

- `path` is required. `max_bytes` defaults to 65,536 and accepts 1 to
  65,536. All positions count bytes from zero.
- `offset` defaults to zero. Use `tail=true` without `offset` to read
  the last `max_bytes` once. A shorter file starts at zero.
- Continue with `offset` set to `next_offset`. At the observed end,
  `next_offset` equals `size`. Reading there returns empty data until
  the file grows. An offset beyond the end returns 400. If a log has
  been truncated, restart at zero or request a fresh tail.
- One read opens the path once and uses the same file descriptor for
  size and data. Later calls can see new content or a replaced file.
  The cursor does not pin a snapshot.

The guest operation `file_range` uses the same workspace confinement
as `file_read`. It reads only the requested bytes and returns one
bounded result frame. Normal session activity and resume rules apply.
Deploy vmmd and the gateway, then update guest-init in the images.
A new gateway reports `422 sandbox_unsupported` for a vmmd or guest
without range support. Whole-file reads and file links are unchanged.

#### Searching the workspace

Use the session token with `POST /v1/sandboxes/{id}/files:search`.
The request body keeps search text out of the URL. This example looks
for a literal function call in Go files under `/workspace/src`.

```json
{"path":"src","name_glob":"*.go","text":"Start(","limit":10}
```

One possible response is

```json
{
  "items": [
    {"path":"src/main.go","line":2,"offset":12,"preview":"Start(ctx)"}
  ],
  "entries_scanned":3,
  "bytes_scanned":71,
  "truncated":false
}
```

`path` defaults to the workspace root. Provide at least one of
`name_glob` and `text`. Each accepts up to 128 UTF-8 bytes on one line.
The glob uses Go `path.Match` syntax on the filename alone and is
case-sensitive. A glob alone returns only paths and reads no file contents.
With `text`, each matching line contributes one result at its first
match. Set `ignore_case` for Unicode case folding of the literal text.
Use `include_hidden` to include dot-prefixed entries. `max_depth` defaults
to 16 levels and accepts 1 to 16. A depth of 1 searches direct children.

Paths are workspace-relative even when `path` names a subdirectory.
Lines start at 1. Byte offsets start at 0 and can be passed to
`files:range` with the returned path. Previews contain up to 256 bytes
around the hit. A later read can see a changed file.

The guest runs one bounded walk without a shell or an index. It skips
symbolic links and special files and rejects a symlink in the starting
path. Text searches skip files over 1 MiB (`skipped_large`) and files
with a NUL byte or invalid UTF-8 (`skipped_binary`). `skipped_errors`
counts inaccessible or unrepresentable descendants. The starting
directory must be accessible. Check these counters even when the
result has no matches.

The default `limit` is 50 matches and the maximum is 100. A partial
report sets `truncated` and gives a `reason`. Narrow the directory
or filter before retrying.

| Reason | Bound |
|---|---|
| `limit` | An additional match exceeded the requested count |
| `entries` | 4,096 directory entries loaded, including filtered entries |
| `bytes` | Reading another file would exceed 8 MiB |
| `response_bytes` | The JSON response must fit in 96 KiB |
| `timeout` | Five seconds of search time |
| `cancelled` | The caller disconnected |

Two searches can run at once per session. Further calls get
`429 sandbox_busy`. Ordinary activity and resume rules apply.
Deploy the updated vmmd and gateway before the guest image. The new
gateway reports `422 sandbox_unsupported` for older nodes or guests.
The Go method is `SearchSandboxFiles` with `SandboxFileSearchRequest`.

#### Atomic file edits

Use the session token with `POST /v1/sandboxes/{id}/files:edit`. Send all
parameters in the JSON body. For example, preview a change with

```json
{"path":"src/config.go","old_text":"timeout = 30","new_text":"timeout = 60","dry_run":true}
```

The response includes `path`, `matches`, `applied`, `before_bytes`,
`after_bytes`, `before_sha256` and `after_sha256`. It contains no file
content. A preview reports `applied: false` and describes the proposed
result without writing or reserving the file. To apply that change, send
the same request with `dry_run` omitted and copy `before_sha256` into
`expected_sha256`. This optional check covers the entire file, including
text outside the match. A successful edit reports `applied: true`.

- `old_text` is a nonempty, case-sensitive literal. Include whitespace
  and line endings exactly. Supply a different `new_text` explicitly.
  An empty string deletes the match.
- The default requires one unambiguous match. For repeated edits, set
  `expected_matches` to the exact number of non-overlapping occurrences
  to replace, up to 1,000. Matches are counted from left to right.
- Each text field can contain up to 64 KiB. Both the original and the
  result must fit in 1 MiB. All text must be UTF-8 without NUL. Choose
  an existing regular file under `/workspace`. The guest refuses symbolic
  links, multiple hard links and files with special mode bits.
- A stale digest, unexpected match count, ambiguous single match or
  concurrent workspace mutation returns `409 sandbox_file_conflict`.
  Read or preview again before retrying. After a lost response, check
  the file first because the rename may already have succeeded.

The guest stages a complete sibling file and renames it over the
original. Existing open descriptors keep the old contents. The new
file keeps the original owner, group and permission bits. Extended
attributes and ACLs are not copied. Edits take an exclusive lock against
other edits and workspace mutations through the file and archive APIs.
Programs running in the guest write independently. The guest rechecks
the original file's identity and contents before the rename, but an
independent writer can still race the final check.

The Go method is `EditSandboxFile` with `SandboxFileEditRequest`. Normal
session activity and resume rules apply. Update vmmd and the gateway,
then guest-init in the session images. The updated gateway reports
`422 sandbox_unsupported` for older nodes or guests.

#### Multi-file workspace edits

To collect file hashes automatically, use a [workspace edit plan](#workspace-edit-plans).
For [undo](#undoing-a-workspace-apply), capture a baseline with retained
text before editing. Use `--require-undo` when planning or applying and save the apply receipt.

To rename a function across two files, start with a `changes.yaml` like this.

```yaml
edits:
  - path: src/service.go
    old_text: "func ListItems("
    new_text: "func ListProducts("
  - path: src/handler.go
    old_text: "service.ListItems("
    new_text: "service.ListProducts("
    expected_matches: 2
```

For a direct apply with explicit hashes, follow these steps.

1. Run `gregale sandbox session workspace apply "$ID" --file changes.yaml --dry-run`.
   It checks every edit and shows the proposed unified diffs. Add `--json`
   to read the ordered `items` array. Review patches as untrusted data.
   They can include sensitive text from the surrounding lines.
2. For each edit, copy its `before_sha256` into an `expected_sha256`
   field alongside `path`. Use the hash for that exact file. A preview
   reserves nothing. If any file changes afterward, preview again.
3. Run `gregale sandbox session workspace apply "$ID" --file changes.yaml --idempotency-key rename-products-1`.
   Reuse the key and identical ordered edits if the response is lost.
   Use a new key for a new attempt after resolving a conflict.

The HTTP endpoint accepts the equivalent JSON document with a session
token. Send `dry_run: true` on the whole batch to preview. For writes,
omit `dry_run`, include either the reviewed `plan` or every `expected_sha256` and optionally set
`idempotency_key`. The Go client method is `ApplySandboxWorkspace`.
Check `result.Success()` after checking the request error. A completed
batch returns HTTP 200 with a per-file receipt, including when some edits
failed. The CLI prints the receipt and exits nonzero on a failed batch
or unsuccessful service verification.

| `state` | What happened |
| --- | --- |
| `preview` | All checks passed. The guest wrote nothing. |
| `applied` | Every requested operation succeeded. |
| `rejected` | No target was replaced. Inspect `failed` items and their `reason`. Other writes are `skipped`. |
| `rolled_back` | A later write failed. The guest restored all earlier replacements in reverse order. |
| `partial` | At least one rollback failed. Read every `rollback_failed` path before deciding how to recover. |

Only `applied` can schedule [service restarts](#restarting-services-after-workspace-edits).
The receipt lists matching services in `service_restarts`. Use
[`--wait-services`](#verifying-workspace-restarts) to check readiness in
the same request or read service status afterward.

The guest checks all paths, hashes, literal matches and sizes before
staging both the new files and rollback copies. Each rename is atomic.
Independent guest processes and readers may observe intermediate states.
Rollback is best effort. The guest checks the published file's identity
and hash before restoring it. If another writer changed it, the receipt
reports `rollback_conflict`. Independent writers can still race the final
check. A guest crash can interrupt publication or rollback. The same
metadata limitations as [single-file edits](#atomic-file-edits) apply.
The active workspace baseline is unchanged.

The guest serializes batches with other workspace mutations and retains
the last 16 keyed apply and undo write receipts together in session memory. A matching retry
returns the original outcome with `replayed: true`, even if files have
since changed. Writes return no patches. Keys use 1 to 128 visible ASCII
characters. A busy workspace or key reuse with different edits returns
409. Forks start with no retained receipts. After eviction or a guest
restart, check the files before retrying.

Each batch has 1 to 32 distinct workspace-relative paths. The `edits`
form supports one literal edit per existing UTF-8 file. The [single-file limits](#atomic-file-edits)
apply, with a 4 MiB total for originals and 4 MiB for results. The JSON
request is limited to 512 KiB and encoded paths to 32 KiB in total. The
96 KiB response reserves 48 KiB for encoded patches. Files over 32 KiB
before or after editing report `patch_omitted: file_too_large`. A diff
that cannot fit reports `patch_omitted: patch_too_large`. Both cases
still return hashes. Update the gateway, vmmd and guest image for this
operation. Older guests return 422 through an updated gateway.

##### Creating, renaming and deleting files

Use `changes` for a batch that includes more than literal edits. Both
`workspace:plan` and `workspace:apply` accept either `changes` or `edits`.
For example, to add a module, update its caller, move a test and retire
an obsolete file in one reviewed change, save this as `changes.yaml`.

```yaml
changes:
  - operation: create
    path: src/auth.py
    content: |
      def enabled():
          return True
  - operation: edit
    path: src/main.py
    old_text: "import legacy_auth as auth"
    new_text: "import auth"
  - operation: rename
    path: tests/test_legacy_auth.py
    to: tests/test_auth.py
  - operation: delete
    path: src/legacy_auth.py
```

```sh
gregale sandbox session workspace baseline "$ID" --retain-text
gregale sandbox session workspace plan "$ID" --file changes.yaml \
  --require-undo --out plan.json
# Review the preview and the rename destination before applying.
gregale sandbox session workspace apply "$ID" --file changes.yaml \
  --plan plan.json --json > receipt.json
gregale sandbox session workspace undo "$ID" --receipt receipt.json --dry-run
```

Each source and destination counts toward the 32-path limit and can appear
only once. Splitting a rename into a chain or swapping paths in the same
batch is unsupported. Parent directories must already exist. The guest
accepts regular UTF-8 text files without NUL, special mode bits, symlinks
or hard links. Existing sources are limited to 1 MiB each. The request
and aggregate byte limits above still apply.

| Operation | Required fields and conditions |
| --- | --- |
| `create` | Supply `path` and `content`. Use `""` for an empty file. A new file uses the session owner and mode `0644`. |
| `edit` | Supply `path`, `old_text` and `new_text`. Optionally set `expected_matches`. |
| `rename` | Supply `path` and `to`. The guest moves the existing file within the same filesystem, preserving ownership and permissions. |
| `delete` | Supply `path`. The guest keeps the original entry until the batch completes so it can reverse a failed write. |

For a direct write without a plan, supply `expected_sha256` for each
edit, rename source and deletion. Omit the hash for a create. Both create
and rename require an absent destination. An existing target reports
`already_exists` during inspection. Publication uses an exclusive rename
so a file that appears later also blocks the write. Each rename is atomic.
Other processes can observe intermediate states across the batch.

Go callers set `Changes` to an ordered slice of `api.SandboxWorkspaceFileChange`
on the plan and apply requests. Use a string pointer for `Content` or `NewText`.
Each result item includes `operation` and the source `path`, plus `to` for
a rename. An absent side has an empty hash. An empty file has the SHA-256
of zero bytes. A rename has identical hashes. Preview patches use
`/dev/null` for creation and deletion. A content-preserving move reports
`patch_omitted: rename` and an empty create or delete reports `empty_file`.

#### Workspace edit plans

Start with the [edits document](#multi-file-workspace-edits) above. A plan
records the current and proposed SHA-256 hashes without changing files.
Review the diffs, then submit the same edits and the saved plan. No manual
hash copying is required.

```sh
gregale sandbox session workspace plan "$ID" --file changes.yaml --out plan.json
gregale sandbox session workspace apply "$ID" --file changes.yaml \
  --plan plan.json --json > receipt.json
```

To make undo available, first capture a baseline with `--retain-text` and
add `--require-undo` to the plan command. The guest carries this requirement
into apply. Replacing that baseline invalidates the plan even if all files
still match. Planning without this flag works without a baseline.

The CLI writes `plan.json` only after a successful preview. Choose a new
path each time. The private file contains IDs, expiry, an edits digest and
ordered pairs of hashes. It contains no paths, patches, literal edits or
session credentials. Keep the original edits document. With `--json` the
CLI prints the full preview, including the `plan` object, and `--out` is
optional. Preview patches can contain sensitive text. Check `patch_omitted`
and review the source separately when a diff is unavailable.

Send `edits` or `changes` and optional `require_undo` to
`POST /v1/sandboxes/{id}/workspace:plan` with a session token. Check for
`state: "preview"`. A rejected preview has per-file diagnostics and no
plan. Send the returned `plan` object alongside the same ordered input list to
`POST /v1/sandboxes/{id}/workspace:apply`. Keep any explicit hashes from
the original edits unchanged. A plan cannot be combined with `dry_run`.
The Go client uses the same flow.

```go
preview, err := client.PlanSandboxWorkspace(ctx, id, token,
    api.SandboxWorkspacePlanRequest{Edits: edits, RequireUndo: true})
if err != nil || !preview.Success() {
    // Inspect the error or preview.Items before continuing.
    return
}
// Review preview.Items before submitting the write.
receipt, err := client.ApplySandboxWorkspace(ctx, id, token,
    api.SandboxWorkspaceApplyRequest{Edits: edits, Plan: preview.Plan})
if err != nil || !receipt.Success() {
    // Check the error or per-file receipt before retrying.
    return
}
```

The guest retains at most 16 pending plan digests and their expirations
under the workspace write lock. Plans expire after ten minutes. A new
plan can evict the oldest one. Forks start with an empty cache. A plan
is bound to the sandbox, ordered edit fields, file hashes and any required
baseline. It reserves no files. The guest rechecks the current and proposed
hashes before staging the batch. A changed file rejects the batch with
per-file diagnostics. A changed edits document fails validation. An
expired, evicted or altered plan returns 409. Review a fresh plan after
resolving a conflict.

Each completed apply consumes the plan, including a rejected or rolled-back
batch. If the response is lost, resend the identical request. A planned
write uses its plan ID for retries unless an explicit `idempotency_key`
was supplied. Reuse that same key if supplied. The guest checks its
16-entry write receipt cache before expiry and returns `replayed: true`
for an exact retry. After receipt eviction, check the files before
planning again. A consumed plan cannot publish another write.

The normalized plan request is limited to 503 KiB to leave room for the
plan and retry key in a 512 KiB apply. Planning allows up to 40 KiB of
encoded patches within the 96 KiB response. Update the gateway, vmmd and
guest image for plan support.

#### Undoing a workspace apply

Use this workflow to revert a refactor after testing it. The undo targets
exactly the files in one successful apply. Changes elsewhere are preserved.

```sh
gregale sandbox session workspace baseline "$ID" --path src --retain-text
gregale sandbox session workspace plan "$ID" --file changes.yaml --require-undo --out plan.json
# Review the preview before applying.
gregale sandbox session workspace apply "$ID" --file changes.yaml \
  --plan plan.json --json > receipt.json

# After running tests, review the reverse diff before undoing the change.
gregale sandbox session workspace undo "$ID" --receipt receipt.json --dry-run
gregale sandbox session workspace undo "$ID" --receipt receipt.json \
  --idempotency-key undo-refactor-1
```

The CLI baseline defaults to the workspace root. Use `--path` to narrow
the scan and repeat `--exclude-dir NAME` to leave directories out. Capture
replaces the previous baseline and invalidates its undo receipts. Text
retention is opt-in and may include secrets. It covers at most 32 KiB per
file and 1 MiB total. Keep the receipt outside the sandbox.

If every original matches retained, restorable baseline text, a successful
apply includes `baseline_id` and `undo_id`. Set `require_undo: true` to
reject the whole apply before staging when any original is unavailable
(`text_not_retained`) or missing from or different from the baseline
(`baseline_mismatch`). Without this option, apply can succeed without an
undo receipt. A preview neither reserves files nor issues an undo ID.

Send the unmodified JSON result of apply as the `receipt` field of
`POST /v1/sandboxes/{id}/workspace:undo` with the same session token
authentication as apply. For example, use `jq '{receipt: ., dry_run: true}' receipt.json`
to build the preview body. To write, omit `dry_run` and optionally set
`idempotency_key` on the outer request. The Go method is `UndoSandboxWorkspace`
with `SandboxWorkspaceUndoRequest`. Check `Success()` on the result.

The guest stores a digest of the ordered write receipt for every affected
path. The digest includes the restart IDs and excludes
`replayed`, `service_verification` and `service_rollback`. A changed, shortened,
consumed or superseded write receipt
fails with `receipt_mismatch`. An expired baseline or one from a different
session returns 404. The guest checks the recorded hashes and expected
absences before restoring any files. A conflict blocks the whole batch.
The original baseline remains intact.

Undo of an edit preserves the file's current ownership and permissions.
Undo of a create removes the published file. Undo of a rename moves the
same file back. Both check the published file's identity, metadata and
contents. Undo of a delete recreates the original with the retained mode
and owner. This requires matching ownership and permissions at apply time.
New destinations must have been absent in the retained baseline and fall
within its tracked scope. The guest keeps up to 8,192 path guards per
baseline. If `require_undo` reports `undo_limit`, finish any pending undos
before capturing a new baseline. Automatic rollback uses the same checks.

The response uses the [apply states](#multi-file-workspace-edits).
`before_sha256` now describes the edited file and `after_sha256` describes
the retained original. `matches` counts the original replacements. Only
previews include patches. A successful undo returns `applied` and consumes
the receipt. A matching keyed retry returns the cached outcome with
`replayed: true`, even if the baseline later changed. Keys are scoped by
session and operation. Use a new key after resolving a rejection.

Undo uses the same staging and best-effort rollback as apply.
Other processes can observe intermediate states or race a final check.
Inspect `rollback_failed` paths on a `partial` result before recovering.
Update the gateway, vmmd and guest image to enable undo.

#### Workspace change tracking

Use a session token to compare files before and after an edit, a command
or a series of operations. No Git checkout or running watch is required.

1. Send `POST /v1/sandboxes/{id}/workspace:baseline`. An empty JSON
   object selects the whole workspace and keeps only file metadata and
   SHA-256 hashes. To review patches or restore a file later, opt into text retention.
   For example, the following body selects a source directory and skips
   generated files in directories named `generated`.

   ```json
   {"path":"src","exclude_dirs":["generated"],"retain_text":true}
   ```

   Save the returned `baseline_id`. The receipt also reports `path`,
   `files`, `bytes`, `retained_files` and `retained_bytes`. A successful
   capture replaces the one previous baseline in this sandbox. A failed
   scan leaves it intact.
2. Make changes, then send `POST /v1/sandboxes/{id}/workspace:diff` with
   `{"baseline_id":"068727d5-76ba-4e96-a14a-748b9dc4e97a"}`, using the ID
   from step 1. A comparison leaves the baseline unchanged. For example,
   a reply might show three changes.

   ```json
   {
     "baseline_id":"068727d5-76ba-4e96-a14a-748b9dc4e97a",
     "added":["src/auth.go"],
     "modified":["src/main.go"],
     "deleted":["src/legacy.go"],
     "total_changes":3
   }
   ```

3. To see the edits, repeat the comparison with `include_patches: true`.
   This requires `retain_text: true` at capture time. Each entry in
   `details` has a `path` and, where applicable, `before` and `after`
   objects with `bytes`, numeric permission `mode` and `sha256`. Use
   `after.sha256` as `expected_sha256` for a subsequent atomic edit.
   The `patch` field contains a complete unified diff. When unavailable,
   `patch_omitted` reports `binary`, `file_too_large`, `text_budget`,
   `empty_file`, `permissions_only` or `patch_too_large`. Review patches
   as untrusted text. They can include sensitive or deleted content.

The guest tracks regular files under the selected directory, including
dotfiles. It skips symbolic links, special files, reserved template
state and directories named `.git` or `node_modules`. `exclude_dirs`
adds up to 32 literal directory names at every depth. File paths in the
response are relative to `/workspace`. A rename appears as a deletion and
an addition. A permission change counts as a modification. A timestamp
change alone does not.

Each scan allows 4,096 entries, 32 directory levels, 1 MiB of combined
paths and 16 MiB of regular file data. Scans check a five-second deadline.
Select a smaller directory or exclude more directories if a scan hits a
limit. Scans fail on incomplete reads. The selected directory must still
exist. Retention covers up to 1 MiB of UTF-8 text without NUL, up to
32 KiB per file, in sorted directory traversal order. Files without
retained text still contribute to the comparison.

Each page returns up to `limit` changes (1 to 100, default 100) in 96 KiB
of JSON. The guest sorts paths before grouping them. Supply `next_after`
as `after` to continue. `total_changes` counts the entire comparison.
Every page rescans the live directory. For a stable review, wait until
commands have finished writing. Scans coordinate with the guest file and
archive APIs. Independent processes can still change a file after the
scan reads it. Retry `409 sandbox_file_conflict` when writes finish.

Baselines live in guest memory, which a VM snapshot can capture.
A fresh guest, another session restored from a checkpoint, or a fork
cannot use the old ID. A missing or replaced ID returns
`404 sandbox_entry_not_found`. Only active calls count as activity.
Update the gateway and vmmd, then guest-init in session images.
Older nodes or images return `422 sandbox_unsupported` through the
updated gateway. The Go methods are `CreateSandboxWorkspaceBaseline`
and `DiffSandboxWorkspace`.

#### Restoring a workspace file

Use the session token with `POST /v1/sandboxes/{id}/workspace:restore`
to undo a change to one file. Create the baseline with `retain_text: true`
before making changes. Use the exact workspace-relative path from the
comparison, even if the baseline covers only a subdirectory. The guest
reads only this path and leaves the baseline and other files unchanged.

First preview the restore with a JSON body such as

```json
{"baseline_id":"068727d5-76ba-4e96-a14a-748b9dc4e97a","path":"src/main.go","dry_run":true}
```

The response has `applied: false`. The `before` object describes the
current file, if present. The `after` object describes the baseline file.
Both include `bytes`, numeric permission `mode` and `sha256`. A preview
of a change includes a unified `patch` from current to baseline text or
a `patch_omitted` reason. The same text and response limits as workspace
comparisons apply. A patch may expose deleted or sensitive text.

Use the returned `action` to decide what to do next.

- **`replace`**. Send `before.sha256` as `expected_sha256` and
  `before.mode` as `expected_mode`. The hash is required. The mode is
  required when restoring would change permissions and checked whenever
  supplied. For example, if the current file contains `modified` followed
  by a newline and has mode `0644`, the request would be

  ```json
  {
    "baseline_id":"068727d5-76ba-4e96-a14a-748b9dc4e97a",
    "path":"src/main.go",
    "expected_sha256":"4487e24377581c1a43c957c7700c8b49920de7b8500c05590cee74996ef73f42",
    "expected_mode":420
  }
  ```

- **`recreate`**. Send `expected_missing: true` with the ID and path.
  Omit the hash and mode. The parent directory must still exist. If
  another writer recreates the file, the guest cannot overwrite it.
- **`unchanged`**. No write is needed. Repeating the request against the
  same contents and permissions returns `applied: false`.

A successful write reports `applied: true` without a patch. The guest
stages a complete file with the baseline permissions. A replacement
keeps the current owner and group. A recreation uses the baseline owner
and group. The same metadata and independent writer limitations as
[atomic edits](#atomic-file-edits) apply to replacements. A preview
reserves nothing. On `409 sandbox_file_conflict` or a lost response,
preview again before retrying.

Paths added after capture and expired or replaced baseline IDs return
`404 sandbox_entry_not_found`. The guest never deletes new files.
Hash-only baselines, files without retained text, special mode bits and
multiple hard links are unsupported. The guest rejects symlinks, including
parent links, and refuses current files over 16 MiB. Upgrade the gateway,
vmmd and guest-init to use this operation. The Go client method is
`RestoreSandboxWorkspaceFile`.

### 4. Ownership and data path

- **apid:** session intents, tokens, limits, gating.
- **agentd** (ADR-20261027090014): claims session intents under a lease, owns every session transition, and runs the idle timers. It asks schedd to place, freeze, thaw and tear down the instance.
- **schedd:**
  - admits a session as `KindAgentRun` on the agent node pool (ADR-20261027090014 §2);
  - boots it through the execution restore path, with cold boot as the fallback;
  - owns the instance's state, including ADR-1151's frozen state.
- **vmmd:** a `SandboxSession` bidi RPC that generalizes `AttachAppTask`. It carries:
  - exec, stdin, file operations and archive streams;
  - per-command timeouts and output caps;
  - the activity signal for pausing;
  - the ADR-20261027090011 memory integral.

  A call to a guest too busy to accept its connection keeps trying for `api.SandboxCallConnectSec` (added 2026-12-31). Only the connect is retried: the request is sent once, after the guest accepted. Passive watches keep one short try, since nothing holds their VM awake. The connections of one session action share that time, and a browser or desktop action's timeout covers it.
- **guest-init:** a sandbox mode that serves many commands over vsock, with or without a pseudo-terminal. File operations and archive creation and extraction all happen inside the guest. No host component parses guest filesystems (ADR-20261027090010 §3).
- **gatewayd-internal:** routes data-plane calls, by sandbox ID, to the owning node's vmmd, using the ADR-1037 transport.

### 5. Idle, pause and billing

- **Quiet pause.** When no command, stdin write or file operation is in flight for `QuietPauseAfterMillis` (2 s), vmmd quiet-pauses the VM. The next data-plane call resumes it through `beginActivity`. This amends ADR-1151, which never quiet-pauses exec sessions: here pausing happens only between operations.
- **Freezing.** After `SandboxIdleFreezeSec` with no calls, agentd asks schedd to freeze the session's instance (ADR-1151 frozen state). The next call thaws it; the thaw measured 115–194 ms in production on 2026-10-15.
- **Expiry.** After `SandboxIdleExpirySec` with no calls, the session expires.
- **Billing:**
  - The ADR-20261027090011 meter applies (average private memory, 256 MB floor).
  - **Quiet-paused and frozen seconds are not billed** (owner decision D15, 2026-10-18). This extends D7 ("not billed while waiting") from waits on the model to waits between tool calls. vmmd excludes the quiet-paused seconds from the run's integral, as in ADR-20261027090012. Frozen seconds have no VM activity to bill. The financial model must reflect this alongside `k`.
- **Admission.** Paused sessions count no active vCPU (ADR-1151 §3). Memory stays booked under measured admission.

### 6. Network

| `network.mode` | Egress |
|---|---|
| `none` | None. The ADR-989 relay is available only if the agent version grants integrations |
| `registries` (default) | Package registries and git hosts (npm, PyPI, crates.io, GitHub) on TCP 443, through a DNS-pinned name allowlist on ADR-373's DNS-gated egress under ADR-361 (step 6) |
| `web` | General web, through the agent egress gateway and politeness proxy under the acceptable-use policy (ADR-20261027090014 §4). Until those exist, it ships on the tenant egress gateway with app egress controls: TCP 80 and 443, a public-names resolver, and a per-session distinct-domain budget (ADR-20261112121456). Tier 1 managed fetch and search is reachable through the relay in every mode |

Model credentials never enter a session. The harness that calls the model runs outside it. Commands inside that need a model use the relay (ADR-20261027090010 §7).

### 7. Tenancy and limits

- **Tenancy.** Each session carries an account and a tenant.
- **Concurrency.** Sessions count against `AgentRunConcurrentPerAccount` together with agent runs, and against per-tenant limits.
- **Free plan.** Free is 0 everywhere (D9).

| Name | Hobby / Pro / Scale |
|---|---|
| `SandboxMaxLifetimeSec` | 3,600 / 14,400 / 86,400 |
| `SandboxIdleFreezeSec` | 30 |
| `SandboxIdleExpirySec` | 600 (equal to `FrozenTTLSeconds`) |
| `SandboxExecTimeoutMaxSec` | 300 / 1,800 / 3,600 |
| `SandboxExecOutputMaxBytes` | 1 MiB / 4 MiB / 16 MiB |
| `SandboxWorkspaceMaxMB` | 2,048 / 4,096 / 10,240: an ephemeral session's disk (amendment "workspace disk") |
| `SandboxWorkspaceArchiveMaxMB` | 2,048 / 8,192 / 20,480: one upload, persisted archive or unpack (the earlier `SandboxWorkspaceMaxMB`) |
| `SandboxSnapshotBytesPerAccount` | 1 GB / 10 GB / 50 GB |
| `SandboxSnapshotRetentionDays` | 7 / 30 / 90 |
| `SandboxExposedPortsMax` | 2 / 5 / 10 per session |
| `SandboxPreviewRequestsPerSec` | 20 / 50 / 200 per session |
| `SandboxPublicPreview` | off / on / on |

RAM per session follows `AgentRunRAMMBMax`.

### 8. `GregaleSandboxClient` (OpenAI Agents SDK, TypeScript)

- **Package.** `@gregale/agents-sandbox`, in its own package `sdk/agents-sandbox` (amended 2026-11-05; first proposed inside the `sdk/node` workspace), with `@openai/agents-core` as a peer dependency pinned to tested versions. It is not exported or packed until launch (the gating rule).
- **Interfaces.** It implements `SandboxClient` with `backendId: 'gregale'`, plus `create`, `delete`, `serializeSessionState`, `deserializeSessionState` and `resume`. It also implements `SandboxSession`.

| SDK | Gregale |
|---|---|
| `create({ manifest })`, `applyManifest`, `materializeEntry` | `POST /v1/sandboxes`, then an archive upload for files and directories, and a server-side checkout for `gitRepo` |
| `exec`, `execCommand` | `POST …/exec` |
| `writeStdin`, `supportsPty()` → true | `POST …/exec/{handle}/input`, then an output poll (step 12) |
| `readFile`, `listDir`, `pathExists`, `directoryExists` | `GET …/files`, `GET …/files:list` |
| `persistWorkspace`, `hydrateWorkspace` | `…/workspace:persist`, `…/workspace:hydrate` |
| `running`, `stop`, `shutdown`, `close`, `delete` | `GET`/`DELETE /v1/sandboxes/{id}` |
| `serializeSessionState` | `{backendId, sandboxId, apiBase}` only. The token is never serialized; `resume` re-mints it with the developer's API key |
| `resolveExposedPort` | `POST …/ports` with `private` visibility. Returns the preview URL and its token (§11) |

- **Mounts.** Unsupported mounts and host-path grants fail at `create` with an error that names the entry.
- **Distribution.** The package is published by Gregale first. It is offered upstream to `@openai/agents-extensions` once it is stable. A Python client follows if the Python SDK exposes the same contract (to be checked).
- **Example.** A sandbox agent doing PR triage, with the model call in the seller's process and the repository work in a Gregale session, is the acceptance example.

### 9. Security

- **Isolation.** Sessions have the same VM boundary as agent runs: jailer with a unique uid/gid, chroot, seccomp, cgroup v2 `memory.max`, block devices only, virtio-rng. Commands are untrusted.
- **Files.** Paths are confined to the workspace inside the guest.
- **Limits.** Output caps, per-command timeouts and PID limits apply, the same as for app tasks.
- **Tokens.** They are session-scoped and short-lived. Serialized SDK state carries none.
- **Network.** Egress follows §6. The same abuse controls apply as for web agents.
- **Root.** Root inside the guest follows §10. Host-side controls do not depend on the guest's user.
- **Inbound.** Preview traffic follows §11: its own domain, a token by default, and rate limits.

### 10. Root inside the guest

- **Option.** `exec.run_as` is `user` (the default: uid 1000, `app`) or `root`.
  - It applies to sessions only. Agent runs keep the harness as `app` (ADR-20261027090010).
  - The agent-base image gives `app` passwordless `sudo`, so tools that call `sudo` work.
  - A seller image can set `sandbox.default_user`.
- **What root can do:** anything inside its own VM. It can:
  - install packages;
  - change files outside `/workspace`, in the overlay, which is discarded at close;
  - bind any port and run services;
  - use raw sockets;
  - mount images inside the guest.

  The files API still confines its paths to the workspace, because those paths come from the host side.
- **What stays out of reach:** everything that enforces isolation runs outside the guest, so the guest's user does not change it:
  - the VM boundary: KVM, the jailer uid and chroot, seccomp, cgroup v2 `memory.max`;
  - host-side egress policy: nftables on the host side of the netns (ADR-361, ADR-372, ADR-20261027090014);
  - the billing samples, taken from the host cgroup;
  - credentials, held host-side by the relay;
  - snapshot sanitization, and the post-restore reseed and clock step, which run before readiness.
- **New requirements:**
  - **Anti-spoofing.** Each VM's netns accepts from `tap0` only source `10.0.0.2` and the VM's MAC. If the rule set does not have this yet, add it. A metal test sends spoofed packets as root and expects them dropped.
  - **No kernel code.** The guest kernel is built without loadable-module support, or with module loading locked, so root cannot load kernel code. Deferred until kernel artifacts are keyed by content ([ADR-20261112030000](20261112030000-guest-kernel-hardening-waits-for-kernel-keys.md)); sessions stay off in production until it ships.
  - **No platform secrets in session guests.** Guest-owned platform state (`/etc/faas`, guest-init sockets) is no more trusted than any guest message, which vmmd already assumes. Root can break guest-init only for its own session; health checks then fail the session and it is torn down.
  - **Only its own host channels (2026-12-24).** vmmd opens host vsock ports per VM. A session gets the read-only CLI port (1043) and, with Docker, the image cache port (1044). The ports apps use (events, workload identity, runtime configuration, outbound relay, crash capture, profiles, traces and the startup report) stay closed: guest-init dials none of them for a session except the outbound relay, which has always refused a session because it has no app. The rule is an allow-list (`Lease.opensHostPort`), so a port added for apps is closed to sessions until it is named there.
- **Registries.** Root makes OS package installs common. The `registries` network mode adds the Alpine, Debian and Ubuntu mirrors to its allowlist.
- **The security rule.** CLAUDE.md's "nothing runs as root except vmmd" is about host processes. Root inside a guest stays inside the VM boundary, and this ADR records that reading explicitly.
- **Metal tests.** As root, a session:
  - cannot reach RFC1918, link-local or metadata addresses;
  - cannot send mail ports;
  - cannot spoof its source address;
  - cannot exceed `memory.max`;
  - reaches no host vsock port but its own;
  - can run `sudo apk add` or `apt-get install` in `registries` mode.

### 11. Exposed ports and preview URLs

- **API.** `POST /v1/sandboxes/{id}/ports {port, visibility}`, or `ports` at create, returns `{port, url, token?, expires_at}`.
  - The URL is `https://<port>-<sandbox id>.<preview domain>`.
  - `visibility` is `private` (the default) or `public`.
  - Ports close when the session ends, or on `DELETE …/ports/{port}`.
- **Protocol.** HTTP/1.1 and WebSocket, with TLS at the upstream edge.
  - Raw TCP and UDP are not in this release.
  - Guest-init's own ports (the relay on 2774, profiles on 9191, and the metadata, identity and tracing listeners) are refused.
- **Path.**
  1. The upstream TLS edge sends the request to `gatewayd-public`, still the only public listener (ADR-070).
  2. `gatewayd-public` passes it to `gatewayd-internal`, which routes by host label `<port>-<id>` to the owning node's vmmd.
  3. vmmd opens a `SandboxCall` `port_connect` to the guest, and guest-init connects to the port on loopback. The connection is carried over vsock as data frames, so no netns rule changes per port and the guest port is never reachable on the host's network. (Amended 2026-11-05 by the owner: this replaces the per-port DNAT first proposed here, and works in every network mode, `none` included.)
- **Wake and billing.**
  - A request to a quiet-paused or frozen session resumes it, as a forwarded app request does (ADR-1151).
  - The request counts as activity for the idle timers.
  - It is billed by §5: unpaused seconds only.
- **Auth.**
  - **`private`.** It needs the preview token, a short-lived signed token returned by `POST …/ports`. A client sends it as `Authorization: Bearer`, or once as `?gregale_preview_token=`, which sets a host-only cookie on that preview host.
  - **`public`.** It needs no token, and is allowed on Pro and Scale only (`SandboxPublicPreview`).
  - **Header stripping.** gatewayd strips Gregale credentials and cookies from inbound requests before forwarding.
- **Domain isolation.**
  - Previews use their own registrable domain, listed on the Public Suffix List, so a preview page cannot read or set cookies for gregale.dev or for another preview.
  - Preview responses are not cached at the edge.
- **Abuse.**
  - Public previews are web-facing content under the acceptable-use policy (ADR-20261027090014 §4.5), with phishing and malware takedown.
  - Rate limits apply per session (`SandboxPreviewRequestsPerSec`).
  - Sandbox IDs are random, but a URL is not a secret: private ports rely on the token.
- **Metal tests:**
  - a dev server started as root answers on its preview URL;
  - a frozen session wakes on a preview request;
  - a private port without a token gets the absent-route response;
  - a closed session's URL stops answering.

### 12. E2B-compatible shim

- **Packages.** `@gregale/sandbox-e2b` (TypeScript) and `gregale-sandbox-e2b` (Python) expose the E2B SDK's common classes and method names on top of this API. Code moves by changing the import and the API key; supported calls keep their signatures.
- **Mapping:**

| E2B call | Gregale |
|---|---|
| `Sandbox.create({template, timeoutMs, envs, metadata})` | `POST /v1/sandboxes`: the template is a seller image or preset, `timeoutMs` the idle timeout, `envs` the session env, `metadata` the labels |
| `Sandbox.connect(id)`, `Sandbox.list()` | `GET /v1/sandboxes/{id}` (re-mints the token), `GET /v1/sandboxes` |
| `sandbox.setTimeout(ms)`, `sandbox.kill()` | `PATCH`, `DELETE /v1/sandboxes/{id}` |
| `commands.run(cmd, {background, cwd, envs, user, timeoutMs, onStdout, onStderr})` | `POST …/exec`. `user: 'root'` maps to `run_as: root`; output streams over SSE; `background` returns a handle |
| `commands.list()`, `commands.kill(pid)` | `GET …/exec`, `DELETE …/exec/{handle}` |
| `pty.create`, `sendInput`, `resize` | a pseudo-terminal command, `…/stdin` or the WebSocket |
| `files.read/write/list/exists/remove/makeDir/rename` | the files routes |
| `getHost(port)` | `POST …/ports`. The visibility comes from a shim option (default `private`); for private ports, `sandbox.previewToken(port)` returns the token to send |
| `betaPause`, `resume` | Not needed for idle time, which ephemeral sessions pause on their own (§5). Explicit long pauses need `persistent` sessions (ADR-20261027090014 §5) and fail with a clear error |
| `files.watchDir`, Code Interpreter `runCode`, the Desktop SDK | Unsupported in this release. Each fails with an error naming the call and the Gregale alternative |

- **Templates.** `gregale sandbox template publish` accepts an `e2b.Dockerfile`, and reads the start and ready commands from `e2b.toml`.
  - It builds in a builder microVM (ADR-003).
  - It runs the start command before the warm snapshot (ADR-20261027090015 §1), so sessions start ready. *Amended in step 10 part three: the start command runs at each session boot, and the session is ready once the ready command passes.*
  - The result is a per-account seller image (ADR-20261027090010). *As built, the image is the newest finished build of the template's build app.*
- **Documented differences:**
  - default egress is `registries`, not open internet;
  - mail ports are always blocked;
  - plan limits apply (§7);
  - `files.watchDir` is unsupported;
  - private preview URLs need the token.
- **Provenance.** The shim is written from E2B's public documentation, and copies no E2B code. "E2B" is used only to describe compatibility. The packages are not published until launch (the gating rule).

### 13. Workload coverage and migration

What sandbox users run today, and where it lands on Gregale.

| Workload on today's sandboxes | Gregale | Release |
|---|---|---|
| Coding agents: clone, install, edit, test, open a PR | Agent runs (ADR-20261027090010) with the per-repository checkout cache (ADR-20261027090010 §3), or sessions | first |
| A tool sandbox for a harness running elsewhere (OpenAI Agents SDK, LangGraph) | Sessions and `GregaleSandboxClient` | first |
| Code written against the E2B SDK | The E2B-compatible shim (§12) and template import | first |
| OS package installs at run time (`sudo`, `apt`, `apk`) | Root inside the guest (§10) in `registries` mode | first |
| Dev servers and previews: agents testing the web app they build | Exposed ports and preview URLs (§11) | first |
| Short untrusted code execution (playgrounds, judges, user scripts) | Sessions, or functions and image runs, which exist today | first |
| Headless browser agents | The tier 2 browser preset, Pro and up (ADR-20261027090014 §4.3) | first, after the egress gateway |
| Code interpreter: stateful Python cells and charts | A stateful kernel preset (open question 5); until then, `exec` with files | follow-up |
| Evals and RL rollouts, hundreds or thousands in parallel | Sessions or runs fanned out from one snapshot; needs a contract tier above `AgentRunConcurrentPerAccount` | first, by contract |
| Long-lived agents: days, memory-preserving pause, volumes | `persistent` sessions (ADR-20261027090014 §5) | phase 2 |
| Docker inside the sandbox (compose, testcontainers) | Not designed (open question 6) | later |
| Full desktop and computer use (VNC) | Not designed | later |
| GPU workloads | Out of scope: no GPU passthrough on Gregale's Firecracker hosts | — |
| Windows, or custom kernels | Out of scope | — |

**Migration path:**

- **Swap the client.** Use `GregaleSandboxClient` (OpenAI Agents SDK) or the E2B shim.
- **Rebuild the templates** with `gregale sandbox template publish`.
- **Choose a network mode per workload.** Most need `registries` or `web`.
- **Move persisted workspaces** with `workspace:hydrate`.
- **Compare before switching.** A pricing calculator reads a provider's usage export (sandbox-hours, vCPU, GB) and shows the Gregale bill, where waiting time is free. A shadow mode runs the same tasks on both providers and compares latency and cost.

## Metrics (§12 additions)

- `sandbox_sessions_total{outcome}`
- `sandbox_session_start_seconds`
- `sandbox_exec_total{outcome}`
- `sandbox_exec_seconds`
- `sandbox_session_paused_seconds_total`
- `sandbox_session_billed_gb_seconds_total`
- `sandbox_workspace_archive_bytes`
- `sandbox_exec_total{run_as}`
- `sandbox_ports_open`
- `sandbox_preview_requests_total{visibility,outcome}`
- `sandbox_e2b_shim_calls_total{method,outcome}` (from the SDK's own telemetry opt-in, never from guests)

## Rollout

Each step is one PR on a local branch until the owner asks for PRs, all behind the `agent_runs` switches. VM-lifecycle steps run `make test-metal` and `make leakcheck`.

1. This ADR. The owner confirmed §5's billing rule (D15); the financial-model update is still owed.
2. Migrations and the apid `sandboxes` domain: intents, tokens, gating.

   **Built (2026-11-02), on a local branch.**
   - **`sandbox_sessions`** (migration `20261110153935524`, expand) holds the intent:
     - §1's states, with CHECKs, and `kind`;
     - the preset, RAM, network mode, idle timeout, end and labels;
     - an outcome, `close_requested_at`, and `closed_at` on terminal states only;
     - lease and placement columns for agentd (step 5).
   - **Routes** (`pkg/apid/sandboxes`), under `agents`: `POST /v1/sandboxes`, `GET /v1/sandboxes` (filtered by state and by a label selector, newest first), and `GET`, `PATCH` and `DELETE /v1/sandboxes/{id}`.
     - Create takes a preset, `kind`, `ram_mb`, `tenant`, `network.mode`, `idle_timeout_s`, `lifetime_s` and labels.
     - The defaults are the preset's RAM within `AgentRunRAMMBMax`, `ephemeral`, `registries`, `SandboxIdleExpirySec` and the plan's `SandboxMaxLifetimeSec`.
     - These are refused with `sandbox_unsupported`, naming the field: `kind: persistent`; `network.mode: web`, until the egress gateway; and `image`, `manifest`, `snapshot_id`, `env` and `ports`, until their steps.
     - Free creates none, since its `SandboxMaxLifetimeSec` is 0.
     - Queued sessions share `AgentRunQueuedPerAccount` with queued runs, counted under the account's agent lock. Concurrency stays agentd's, at claim time.
     - Closing a queued session closes it. A claimed one gets `close_requested_at`, which agentd acts on (step 5).
   - **Tokens** (`pkg/sandboxtoken`) are signed and bound to the session, account and tenant. They were HMAC-signed (`sbx1`) as first built; step 5 moved them to Ed25519 (`sbx2`).
     - A token lives `SandboxTokenTTLSec` (900 s), never past the session's end.
     - Create and every read of a live session return a fresh one, so reading needs `deploy:write`; the list carries none.
     - The key derives from apid's session key. The data plane (step 4) verifies tokens without reading Postgres, and treats a session it no longer routes as revoked.
   - **Limits.** §7's table is in `pkg/api/limits.go`, with `SandboxIdleFreezeSec`, `SandboxIdleExpirySec` and `SandboxTokenTTLSec`.
3. guest-init sandbox server mode: exec (with `run_as` and background handles), pseudo-terminal, files, archives. The netns anti-spoofing rule and a guest kernel that cannot load modules come with the root metal tests (§10).

   **Built, part one (2026-11-02), on a local branch: the guest server.**
   - **Protocol** (`pkg/sandboxproto`), vsock port 1035. Each operation is one connection: a request frame, then any data, stdin, resize or kill frames from the host, and stream or data frames back, ending in one result or error frame. The framing is agentrunproto's.
     - The operations are `exec`, `exec_list`, `exec_output` and `exec_kill`; `file_read`, `file_write`, `file_list`, `file_stat`, `file_remove`, `file_mkdir` and `file_rename`; and `archive_create` and `archive_extract`.
     - The guest refuses an invalid request before acting on it. Its error codes are stable (`not_found`, `outside_workspace`, `too_large`, …), and it never reports internal details.
   - **Mode.** `/etc/faas/sandbox.json` (kind `sandbox`) selects sandbox mode, alone. guest-init brings up loopback and the relay and prepares `/workspace` and `/home/app` (uid 1000). It listens before the resume hook, so a preset snapshot can be captured there, and holds the restore-reseed contract like an agent run. It then serves up to 64 operations at once until vmmd stops the VM.
   - **Commands** run as `app` or, with `run_as: root`, as root, in their own process group, or their own session on a terminal.
     - A foreground command streams its output within `max_output_bytes`, shared by both streams, and drains the rest.
     - Its timeout sends SIGTERM, then SIGKILL after 2 s. A kill frame, or the host closing the connection, kills it.
     - A grandchild that keeps its output open delays the result by at most 500 ms.
     - A background command returns a handle and keeps the latest `max_output_bytes` of each stream, read by offset. At most 32 are kept, and finished ones are forgotten first.
     - As PID 1, guest-init runs a single `wait4(-1)` reaper that hands each command its own exit.
   - **Files and archives** resolve every path inside the workspace with `os.Root`, so an absolute path elsewhere, `..`, or a link that leaves the workspace is `outside_workspace`.
     - What the files API and extraction create is owned by `app`.
     - Archives are tar.gz, with links kept as links, never followed. Creation is capped in bytes, and extraction in entries and unpacked bytes.
   - **Not yet:** the anti-spoofing rule, the module-less guest kernel and the §10 root metal tests (part two), and the workspace scratch drive, which vmmd attaches in step 4.

   **Built, part two (2026-11-05), on a local branch.**
   - **No kernel code.** Every guest kernel build turns off `CONFIG_MODULES` and `CONFIG_KEXEC_FILE` (`CONFIG_KEXEC` is already off): the release build (`scripts/build-firecracker-kernel.sh`), which checks again after `olddefconfig` and refuses a config that builds anything as a module, as well as the Ansible fallback build and the packer build.
     - Firecracker's pinned 6.18 config builds nothing as a module, so no driver is lost.
     - The kernel digest changes, so runtime snapshots taken on the old kernel go stale. Apps re-snapshot lazily through cold boot (ADR-005).
   - **Anti-spoofing.** With `netns.Config.GuestMAC` set, a `netdev` table (`faas_guard`) hooks `tap0`'s ingress at priority -500, ahead of NAT and every other rule. It accepts only IPv4 from `10.0.0.2` and ARP for `10.0.0.2`, both from that MAC, and counts and drops everything else, IPv6 included (`faas_guest_spoof`).
     - Sandbox sessions in `registries` mode set the fixed MAC `netns.SandboxGuestMAC` (`06:00:0a:00:00:02`, identical across VMs like the guest IP, ADR-009), which Firecracker gives the guest as `guest_mac`.
     - `none` sessions have no network interface.
     - App, job and agent-run VMs get no guard yet. Their MAC is Firecracker's random choice, and restored snapshots carry whichever one they booted with, so a MAC rule would cut off every existing snapshot. Fixing their MAC first is a follow-up.
   - **Metal test** (`TestMetalSandboxRootStaysInsideTheVM`, run by `scripts/experiments/agent-runs/metal/run_sandbox_root_metal.sh` against a kernel built by the release script for the host's Firecracker). As root, a registries session:
     - finds `init_module`, `finit_module` and `kexec_file_load` answering `ENOSYS`;
     - has a spoofed source address and a spoofed MAC dropped and counted by the guard, while its ordinary traffic passes;
     - cannot connect to metadata, the bridge's SSH, RFC1918 or mail ports, even on an address the registries resolver answered, which stays open on 443;
     - stays under `memory.max` when it allocates past its RAM: the guest's own OOM killer stops the process at a peak just under the limit, and the session keeps running.
     - Passed on gregale-internal-test-1 (Firecracker 1.7.0, Linux 6.1.134 built by the release script with these edits; leakcheck clean before and after). Running ordinary traffic through it shows no false drops.
   - **Not yet:**
     - `sudo apk add` in registries mode needs gatewayd-internal's registries resolver, so it belongs to the full-stack native lane;
     - the agent base has no `sudo` for `app` yet (§10), so `run_as: root` is the way to get root.
4. vmmd `SandboxSession` and gateway routing, on the ADR-1037 transport.

   **Built (2026-11-02), on a local branch.** Nothing is reachable until step 5 boots sessions.
   - **vmmd `SandboxCall`** is a bidi stream that carries one sandboxproto operation, matching the guest's one connection per operation. §4 named it `SandboxSession`.
     - The first message names the instance and the session and carries the request. vmmd validates the request before it dials.
     - vmmd marks the instance active for the whole call, so ADR-1151 cannot quiet-pause it mid-operation, and resumes it if it is quiet-paused. A frozen instance is `Unavailable`.
     - It dials vsock port 1035 only on a live instance whose fcvm `SandboxID` matches, which step 5's boot path sets. Anything else is `NotFound`.
     - It relays the host's data, data-end, stdin, resize and kill frames to the guest and drops every other frame type. It relays the guest's frames back until the result or error. It parses nothing in them.
     - `SandboxCall` is a local data method (ADR-20261030230157). A certificate caller must be gatewayd-internal, by the caller policy of bug hunt H17.
   - **Placement rides in the token.** A read of a placed session mints a token with its node and instance, plus the plan's command timeout and output caps. Before placement the token routes nowhere: the data plane answers `409 sandbox_not_ready` with `Retry-After: 1`, and the caller reads the session again.
   - **Routes** (`pkg/gateway/sandboxdata`) are served by gatewayd-internal, ahead of the apid proxy. gatewayd-public treats `api.IsSandboxDataPath` (`exec`, `files`, `stdin` and `workspace` under a session; not `ports`) as compute-owned. The routes:
     - `POST …/exec` takes a command line, which runs under `/bin/sh -c`, or an argument vector. It answers JSON, or SSE (`stdout`, `stderr`, then `result` or `error`) under `Accept: text/event-stream`, or `202 {handle}` for a background command. The timeout defaults to 60 s within the plan cap. A value above a cap is refused with `agent_limit`, carrying the limit and the observed value. `tty` is `sandbox_unsupported` until the interactive attach.
     - `GET …/exec`, `GET`/`DELETE …/exec/{handle}`.
     - `GET`/`PUT …/files?path=`, `…/files:list`, `…/files:stat`, and `POST …/files:remove`, `:mkdir`, `:rename`.
   - **Credentials.** The token is the only credential. The gateway verifies it with apid's public key (see step 5's token keys), so no call reads Postgres. A missing, forged, expired or other-session token answers `404`, like an absent route.
   - **Problem codes.** Guest refusals get stable codes of their own: `sandbox_entry_not_found`, `sandbox_path_exists`, `sandbox_path_outside_workspace`, `sandbox_not_a_directory`, `sandbox_is_a_directory`, `sandbox_directory_not_empty`, `sandbox_too_large`, `sandbox_busy` and `sandbox_command_start_failed`. A session no longer on its node is `sandbox_not_found`.
   - **Not yet:**
     - the terminal (`stdin`, the WebSocket), which comes with the interactive attach; the archive routes came with step 7;
     - the workspace scratch drive and setting `SandboxID`, which come with step 5's boot path;
     - a token check in vmmd as well, like attach's, which comes with step 5: the boot path can hand vmmd a key derived for that session alone;
     - the memory integral, which comes with step 11;
     - OpenAPI and SDK entries, which come with step 9.
5. agentd session lifecycle (idle timers, freezing, expiry) and schedd placement from preset snapshots, with teardown.

   **Built, part one (2026-11-04), on a local branch.** The session lives for exactly one stream: agentd → schedd `RunSandbox` → vmmd `RunSandbox`. A restart of agentd, schedd or vmmd ends the session's VM, and agentd's sweep fails the session with `lease_lost`; ephemeral sessions accept that. Three switches gate it, each off by default: `FAAS_AGENTD_SANDBOXES`, `FAAS_SCHEDD_SANDBOXES` (next to `FAAS_SCHEDD_AGENT_RUNS`) and vmmd's agent-runs switch.
   - **agentd** (`pkg/agentd/sandboxes.go`) has its own slots, 64 by default.
     - It claims a queued session under a lease and opens a stream. On placement it sends proceed. On boot it records `node_id` and `instance_id` and marks the session `ready`, so the next read mints a token that reaches the VM.
     - Each lease renewal (every third of the TTL) also writes the last call vmmd reported to `last_activity_at`, so calls cost no write each. The renewal returns apid's close request and changes to the timeouts.
     - Timers:
       - after `SandboxIdleFreezeSec` without calls it asks for a freeze (state `frozen`);
       - after the session's idle timeout it closes the session as `expired`, outcome `idle`;
       - at the session's end it closes it as `expired`, outcome `lifetime`;
       - on a close request it closes it as `closed`.
     - Failures:
       - a refusal or broken transport before boot queues the session again;
       - a plan refusal fails it as `rejected`;
       - a VM lost after boot fails it as `vm_lost`.
     - The sweep queues expired `starting` sessions again, fails expired live ones with `lease_lost`, and expires queued sessions past their end.
   - **Shared limit.** `AccountAgentLoad` counts live sessions (`starting`, `ready`, `frozen`) with live runs, so the two share `AgentRunConcurrentPerAccount` (§7).
   - **schedd** (`pkg/sched/sandbox_runs.go`) admits a session the way `AgentRunner` admits runs: `KindAgentRun` on the agent pool, instance `sandbox-<id>`, with the plan's agent-run vCPU. It holds the reservation for the call, relays freeze and close, and keeps no session state.
   - **vmmd** (`pkg/vmmdgrpc/sandbox_run.go`; schedd's certificate only):
     - `fcvm.WakeSandbox` cold-boots the agent base with the new platform sandbox layer (`base/sandbox-layer-v1-<arch>.ext4`, holding `/etc/faas/sandbox.json`, published by imaged beside the agent layer). It sets `Instance.SandboxID` and returns once the guest's sandbox port answers.
     - It reports calls at most once a second (`calls_in_flight`, `last_call_ended`). It freezes in place without reclaim when asked; a call in flight refuses the freeze.
     - It destroys the VM on close and whenever the stream ends.
     - `SandboxCall` thaws a frozen session in place, waiting out a freeze in progress, and reports `thawed`. A call never waits on schedd or the database.
     - Session VMs are carved out of the guards that keep execution-only VMs from being quiet-paused (§5, 2 s between calls) and frozen; `ExecuteExecution` and `RunAgent` refuse them.
   - **Token keys (owner decision, 2026-11-04).** ADR-20261102191500 took the session key off every gateway, and compute nodes had held per-host session keys anyway, so step 4's HMAC tokens would not have verified on another node.
     - Tokens are now Ed25519-signed (format `sbx2.<key id>.<payload>.<signature>`). apid derives the private key from its session key.
     - Gateways fetch the public keys over the Auth gRPC (`SandboxTokenKeys`, on the channel `VerifySession` uses). They refetch every 5 minutes, and every 5 s until the first answer.
     - A gateway verifies tokens and cannot mint one. Until its keys arrive it refuses every token like an absent route.
     - Rotation follows apid's session key: a token signed under a retired key fails at the next refetch.
   - **Not yet:**
     - ~~preset snapshots for sessions (every session cold-boots)~~: built with template warm snapshots (step 10, part five);
     - ~~the workspace scratch drive (the workspace lives on drive1's 512 MB)~~: drive1 itself grows to the plan's workspace (rollout item 18);
     - memory reclaim on freeze;
     - backoff for a session that fails to boot again and again;
     - metrics.
6. Network modes `none` and `registries`.
   - **As built (local branch, no PR yet).** The mode rides the session from its row to the VM: agentd's claim → schedd `SandboxRunStart.network_mode` → vmmd `RunSandboxStart.network_mode` → `fcvm.SandboxWakeRequest.Network`. An empty mode, from a daemon of the previous release, is `none`. `web` is refused at schedd, vmmd and fcvm.
   - **`none`** boots without a network, as step 5 did.
   - **`registries`** uses a DNS-pinned allowlist on ADR-373's DNS-gated egress, not an ADR-031 CIDR list: registry CDNs change addresses too often for a CIDR list.
     - The VM gets the ordinary netns and `tap0` and stays execution-only. `Lease.AgentSized` keeps agent-run CPU sizing for it.
     - Egress: the DNS gate, new TCP on 443 only, and the plan's connection rates. The VM reaches no bridge service port, private service address, managed-database route or SMTP.
     - The guest's DNS is pinned to a third bridge resolver on port 5356 (`gateway.SandboxRegistriesDNSPort`, `netns.SandboxRegistriesDNSPort`). It forwards one A or AAAA question for a name in `api.SandboxRegistryDomains` or a subdomain of one, and answers REFUSED to every other query, private service names included.
     - Only answers to allowed names reach the egress gate. vmmd checks the name again (`AllowResolvedEgressRequest.name`): a registries VM admits no address for any other name, or for an empty one.
     - vmmd refuses to boot a registries session when DNS-gated egress is switched off.
   - **Domains.** `api.SandboxRegistryDomains` covers:
     - npm and Yarn;
     - PyPI;
     - crates.io;
     - the Go module proxy and checksum database;
     - GitHub, including `githubusercontent.com`;
     - the Alpine, Debian and Ubuntu mirrors over HTTPS.
   - **Known gaps:**
     - An allowed name on a shared CDN opens that CDN address to every host it serves, so domain fronting through it is possible.
     - Mirrors that serve only port 80 are unreachable. This affects many apt mirrors, so `apt` needs HTTPS sources.
     - Private registries and custom git hosts are not yet configurable.
7. Workspace persist and hydrate.
   - **As built (local branch, no PR yet).** Two switches gate it: agentd's `FAAS_AGENTD_SANDBOX_WORKSPACES` (next to `FAAS_AGENTD_SANDBOXES`), and vmmd's artifact store, which every node has.
   - **`POST …/workspace:hydrate?path=`** (gatewayd-internal) unpacks the uploaded tar.gz into the workspace through `SandboxCall` `archive_extract`. The unpacked size is capped at the plan's `SandboxWorkspaceArchiveMaxMB` (named `SandboxWorkspaceMaxMB` until amendment "workspace disk"), which the session token now carries (`wb`), and the entry count at `SandboxArchiveEntriesMax`. A token minted before the cap was added gets `409 sandbox_not_ready`, so the caller reads the session again.
   - **`POST …/workspace:persist`** (body `{path?}`) reaches the node's vmmd through `PersistSandboxWorkspace`, a gateway-only local data method. Before writing, vmmd asks agentd for a reservation over the session's `RunSandbox` stream: `persist_requested` → `persist_grant`. schedd relays each message both ways and keeps no state.
     - **Reservation.** agentd holds the account's agent lock and inserts a pending `sandbox_workspace_snapshots` row (migration `20261110153935557`, expand). The reservation is whatever is left of `SandboxSnapshotBytesPerAccount`, at most `SandboxWorkspaceArchiveMaxMB`. Pending rows count their full reservation against the quota, and ready rows count their actual size. A full quota is refused as `agent_limit`.
     - **Write.** vmmd streams the guest's `archive_create` straight into the artifact store at `agents/workspaces/<account>/<snapshot>.tar.gz`, then reports `persist_done`. agentd marks the row ready with its size and digest, and only for a reservation this session's stream made. agentd answers `persist_recorded`.
     - **Answer.** vmmd answers `{snapshot_id, bytes, sha256, entries, expires_at}` only after the snapshot is recorded, so every ID a caller holds can be used. If the write fails or the snapshot is not recorded, vmmd deletes the archive and tells agentd to drop the reservation.
   - **Starting from a snapshot.** `POST /v1/sandboxes` takes `snapshot_id`, which must be the account's own, ready, unexpired and not being deleted; otherwise it is `404 sandbox_snapshot_not_found`.
     - The claim carries the archive's key (`workspace_key` on both starts). vmmd unpacks it before `booted`.
     - A snapshot deleted after the create, or an archive that cannot be unpacked, fails the session as `workspace_unavailable`. vmmd returns `sandbox_workspace_unavailable`, which schedd maps to `DataLoss`. The session is never started empty and never requeued. vmmd also refuses a key outside the session account's prefix.
   - **Snapshots API** (apid, agents capability): `GET /v1/sandbox-snapshots` (newest first, paged with `before`), `GET` and `DELETE /v1/sandbox-snapshots/{id}`. A delete sets `delete_requested_at`, and the snapshot is hidden and unusable from then on.
   - **Retention.** agentd's sweep deletes the archive first, then the row, for three kinds of snapshot: those past `SandboxSnapshotRetentionDays`, those apid was asked to delete, and pending ones older than `SandboxSnapshotPendingSec` (1 h). The pending timeout outlasts `SandboxPersistTimeoutSec` (30 min). A delete that fails keeps the row, so the next sweep retries it.
   - **Known gaps:**
     - vmmd's artifact store is the node's read-through cache, so a persisted or restored archive also lands in that node's cache until LRU eviction.
     - A 20 GB archive streams for minutes; gatewayd-internal's response timeouts apply to persist and hydrate just as they do to long `exec` calls.
     - Snapshot bytes are not billed yet (step 11).
     - `sandbox_workspace_archive_bytes` is not emitted yet.
8. Exposed ports and preview URLs: the preview domain, the vsock relay, the gateway host route, tokens, and rate limits (§11).
   - **As built (local branch, no PR yet).** The owner chose three things on 2026-11-05: the preview domain is configuration, the transport is a vsock relay, and routing is a cached lookup.
   - **Domain.** `FAAS_SANDBOX_PREVIEW_DOMAIN` (apid and gatewayd-internal). While it is unset, previews are off: the port routes answer `503 sandbox_previews_off`, and gatewayd-internal serves no preview hosts. The domain's name was open question 3; since 2026-12-15 production uses the apps domain, `gregale.app`, whose wildcard DNS and certificate already serve apps (#8835).
   - **Store.** `sandbox_ports(sandbox_id, account_id, port, visibility)` (migration `20261110153935586`, expand). apid is its only writer. A port is added under the live session's row lock, within the plan's `SandboxExposedPortsMax`, and exposing an exposed port again changes its visibility. Rows go when the session row goes.
   - **API** (apid, agents capability): `POST /v1/sandboxes/{id}/ports {port, visibility}`, `GET …/ports`, `GET` and `DELETE …/ports/{port}`. A port's view carries `url`, and for a private port of a live session a preview token (`SandboxPreviewTokenTTLSec`, 1 h, at most the session's lifetime). The list carries no tokens. Ports in `SandboxReservedPorts` are refused. `public` needs `SandboxPublicPreview`; without it the request gets `402 plan_feature_gated`. Create takes `ports` (`[{port, visibility}]`, 2026-11-11): each is checked as the route checks it, once, and within `SandboxExposedPortsMax`, and the rows are written in the session's transaction. A list or a read of a port gives its token.
   - **Tokens.** A preview token is its own format (`sbxp1`), signed by the same apid Ed25519 key, and grants one port of one session. A data-plane verifier refuses one by its prefix, old gateways included, and the preview handler refuses data tokens.
   - **Guest.** `port_connect {port}` dials `127.0.0.1`, then `::1`, within 2 s. A port nothing listens on is `port_closed`, which the gateway answers as `502 sandbox_port_closed`. Each connection holds one of guest-init's operation slots.
   - **Gateway** (`pkg/gateway/sandboxpreview`, carved out ahead of the apid proxy by host):
     - The route (the session's account, plan, state, node and instance, and its ports) is read from Postgres once per `RouteCacheTTL` (5 s), misses included, with one read per session in flight. A removed port or an ended session stops answering within 5 s.
     - Unknown hosts, unexposed ports, ended sessions and missing or wrong tokens answer 404. `?gregale_preview_token=` sets the host-only `__Host-gregale_preview` cookie and 303s to the URL without it.
     - The preview cookie, a bearer preview token and `X-Faas-*`/`X-Gregale-*` headers are stripped. The app's own `Authorization` and cookies pass through. The `Host` header stays the preview host, with `X-Forwarded-Proto: https`.
     - Each request is its own guest connection, without keep-alive, so no idle pooled connection keeps the session busy. WebSocket and other upgrades are spliced over the same call.
     - Per session: `SandboxPreviewRequestsPerSec` (burst 2×) and `SandboxPreviewConnsPerSession` (32) open connections.
   - **Wake.** vmmd's `SandboxCall` already thaws a frozen session and counts the call as activity while it is open, so an open WebSocket keeps the session from idling.
   - **Known gaps:**
     - The path through `gatewayd-public` and the upstream TLS edge for a preview domain is not yet tested end to end.
     - The metal tests listed in §11 are not run yet.
     - `sandbox_ports_open` and `sandbox_preview_requests_total` are not emitted yet.
     - The `GregaleSandboxClient` and the shim (steps 9 and 10) do not call the port routes yet.
9. `GregaleSandboxClient` (with `resolveExposedPort`) and the PR-triage example.
   - **As built (merged in #6970).** `@gregale/agents-sandbox` lives in its own private package, `sdk/agents-sandbox`, not inside `sdk/node`, so the Node SDK takes no `@openai/agents` peer dependency. It implements `SandboxClient` and `SandboxSession` from `@openai/agents-core/sandbox` 0.21.0, which is pinned as the peer dependency. Its tests run under `make test-agents-sandbox`, which ci-light runs (shard 1) when the package, the Makefile or ci-light changes.
   - **Interface.** The Agents SDK's remote-session base class (`@openai/agents-extensions`, used by E2B, Modal and the others) is not exported, so the session implements the public interface directly. The client leaves `supportsDefaultOptions` unset, like the other remote providers: the SDK then passes no default `local` snapshot, and any other core snapshot is refused in favour of `persistSnapshot()` and `snapshotId`.
   - **Commands.** The shell tool's `execCommand` starts a background command and polls its output for up to `yieldTimeMs` (10 s by default). A command still running keeps an SDK session ID, and `writeStdin` with empty `chars` polls it. `supportsPty()` answers true so the SDK offers `write_stdin` for polling, but input is refused, because Gregale has no stdin route yet. `tty` is refused, and so is `runAs` other than `app` or `root`.
   - **Manifest.** `file`, `dir`, `local_file` and `local_dir` entries go up in one `workspace:hydrate` tar. A `git_repo` is fetched in the guest (`git fetch --depth 1 origin <ref>`, so `refs/pull/N/head` works) and needs a network mode that reaches its host. The manifest's environment is sent with every command and is never serialized. Mounts, users, groups, path grants, entry groups and a root other than `/workspace` fail before any session is created.
   - **State and tokens.** `serializeSessionState` is `{sandboxId, apiBase}`. `deserializeSessionState` and `resume` refuse a state for another API origin, so a forged state cannot send the API key elsewhere. The session token is re-minted from the API key near expiry, and once when the data plane rejects it. A private port's preview token is returned in the endpoint's `query` and is never stored in `state.exposedPorts`.
   - **Workspace.** `persistWorkspace` builds a tar in the guest and downloads it through `…/files`; `hydrateWorkspace` gzips the tar and uploads it. `persistSnapshot()` is Gregale's server-side `workspace:persist`.
   - **Tested.** There are unit tests against a fake API, a real `SandboxAgent` run through the SDK's runner with `ScriptedModel`, and the PR-triage example (`examples/pr-triage.ts`) run the same way.
   - **Not tested against a deployed Gregale**, where sandbox sessions are switched off. There is no journey for it yet. A journey needs the switches on in a test environment.
10. The E2B-compatible shim, template import, and a migration guide with the coverage table (§12, §13).
   - **As built, part one (merged in #6970).** `@gregale/sandbox-e2b` (TypeScript, private) lives in `sdk/sandbox-e2b` and has no runtime dependencies. Its tests run under `make test-sandbox-e2b`, which ci-light runs (shard 1) when the package, the Makefile or ci-light changes.
     - It is written from the E2B SDK's public interface (`e2b` 2.63.0: method names and option shapes) and copies no E2B code. The error classes keep E2B's names, so existing `catch` code still matches.
     - **Sandbox:** `create` (template = preset, `base` = the default), `connect`, `list`, `kill`, `getInfo`, `setTimeout`, `isRunning` and `createSnapshot` (`workspace:persist`).
     - **Commands:** `run` in the foreground (JSON, or SSE when `onStdout` or `onStderr` is set, with `CommandExitError` on a non-zero exit) and in the background (a handle polled for output). `list`, `kill` and `connect` work with numeric pids, which the client maps to Gregale handles.
     - **Files:** the files API inside `/workspace`. Reads, writes, `exists`, `makeDir` and `remove` on paths outside it go through commands and are capped at 256 KB.
     - **Ports:** `getHost(port)` is synchronous in E2B, so it answers only for ports exposed at `create` (`ports`) or with `await exposePort(port)`, and `previewToken(port)` returns a private port's token.
     - **Refused with `UnsupportedError`,** naming the call and the alternative: `pause` and `betaPause`, `pty`, stdin, `watchDir`, MCP and custom templates. `envs` go with every command, because create takes no session env yet (step 13 sets them in the session instead). `allowInternetAccess: true` asks for `web`, which apid still refuses.
   - **Migration guide:** `docs/sandbox-migration.md`, holding the coverage table, the E2B call mapping, the Agents SDK move, workspaces and network modes. It is not in `customer-pages.json` until launch.
   - **Not built yet:**
     - ~~The Python shim `gregale-sandbox-e2b`~~: built in part four.
     - ~~Template import~~: built in part three.
   - **As built, part two: seller-image sessions (local branch, no PR yet).** `POST /v1/sandboxes {"image": "<ref>"}` boots a customer OCI image in place of a preset.
     - **Amends §2:** the image is cached in ADR-1161's image-run cache, not a separate per-account seller-image store. apid gets or creates the image's runner job (`imagerun.Handler.EnsureSessionImage`), so sessions and image runs share one cache, one `ImageRunCachedImages` limit and one pull. Image sessions need image runs switched on; otherwise `image` is `sandbox_unsupported`.
     - **Any OCI image** boots as a full rootfs (imaged's job materialization) with guest-init's sandbox server as PID1, like a job image. The session records preset `image` and defaults to `SandboxImageDefaultRAMMB` (1024 MB). `preset` and `image` together are a validation error.
     - **A cold image queues.** Create answers 201 `queued`. agentd claims the session only once the runner job's image is ready. A queued session whose image failed or whose job was deleted fails with outcome `image_unavailable`, carrying the pull error (`FailImageUnavailableSandboxSessions`, run by the lease sweep).
     - **Eviction:** the image-run LRU skips a runner job with a queued, starting, ready or frozen session (`sandbox_sessions.image_job_id`), so a full cache answers `image_run_cache_full` instead of pulling a live session's image away.
     - **Data path:** agentd passes the image's storage key as `image_key` (schedd `SandboxRunStart` 9, vmmd `RunSandboxStart` 13). vmmd accepts only a job image key (`storagekey.IsJobLayer`), boots it as drive1 in place of the platform sandbox layer, and stages `/etc/faas/sandbox.json` on the VM's private copy of drive1, as job VMs get `job.json`. The cached image is never changed.
     - **Migration** `20261110153935627_sandbox_session_images` (expand): `image_ref` and `image_job_id` on `sandbox_sessions`.
     - **Metal test:** `TestMetalSandboxFromASellerImage` (pkg/fcvm, run by `scripts/experiments/agent-runs/metal/run_sandbox_root_metal.sh`) boots a Debian image packed as imaged publishes a job image over the Alpine agent base, and checks the image's root, the staged marker, uid 1000, a writable `/workspace`, root, and that the cached image is unchanged afterwards. It passed on internal-test-1 on 2026-11-09 with leakcheck clean.
     - **Private images and moved tags** (2026-11-11). Create takes `registry_auth` and `pull` with `image`, as image runs do (ADR-1790). The credential is stored sealed on the image's runner job for its registry host before imaged is told to pull, and every session that supplies it refreshes it; it is never returned. `pull: always` re-queues a cached image, so a moved tag resolves again. Either field without `image` is a validation error.
     - The pricing calculator and shadow mode from §13.
   - **As built, part three: templates (local branch, no PR yet; slices A–E).** `gregale sandbox template publish [dir]` builds a template from `e2b.Dockerfile` and `e2b.toml`; sessions start from it with `{"template": "<name>"}`.
     - **A hidden build app per template.** `PUT /v1/sandbox-templates/{name}` (`start_cmd`, `ready_cmd`, `ready_timeout_s`: default 60, at most `SandboxTemplateReadyTimeoutSecMax` 600) creates the template and its app: internal, execution mode `job`, slug `sbt-` plus 12 hex (reserved, `api.IsSandboxTemplateAppSlug`), marked `apps.sandbox_template`. The app counts in `SandboxTemplatesMax` (Free 0, Hobby 3, Pro 20, Scale 100) instead of `DeployedApps` and is left out of app listings. `GET` lists or reads templates with their newest build; `DELETE` deletes the app first, so a failure leaves the template whole. Migrations `20261110153935666_sandbox_templates` and `20261110153935695_sandbox_session_templates` (expand).
     - **Builds are deployments of that app** through the normal deploy path, in a builder microVM (ADR-003). A job-mode app skips the snapshot-prime boot. imaged publishes a template's build as a full rootfs (`publishSandboxTemplateRootfs`); an image with no command gets `/bin/sh`.
     - **Sessions** boot the newest `live` build's rootfs (`apps/sbt-…/<uuid>.ext4`, `storagekey.IsSandboxTemplateLayer`, which vmmd accepts beside job layers) like a seller image, recording preset `template`, `image_ref` `template:<name>` and `template_id`. Create answers `sandbox_template_not_found` (404) or `sandbox_template_not_ready` (409); a template deleted before the session starts fails it as `image_unavailable`.
     - **Amends §12: the start command runs at boot, not before a warm snapshot.** agentd passes `start_cmd`, `ready_cmd` and `ready_timeout_ms` (schedd `SandboxRunStart` 10–12, vmmd `RunSandboxStart` 14–16). fcvm stages `sandbox.json` version 2 with them; guest-init runs the start command in the background as uid 1000 (output in `/tmp/gregale-start.log`), polls the ready command each second (10 s per attempt), and listens only once it passes. A ready command that never passes powers the VM off, so the wake fails. Template warm snapshots can follow with ADR-20261027090015.
     - **CLI:** `gregale sandbox template publish|list|get|rm` (`sandbox-templates`; `build` also works). `publish` reads `template_name`, `dockerfile`, `start_cmd` and `ready_cmd` from `e2b.toml` (flags override; `cpu_count` and `memory_mb` are ignored), saves the template, packs the directory with the chosen Dockerfile at the archive root as `Dockerfile`, deploys it to the template's app, and waits for the build.
     - **Shim:** `Sandbox.create('<name>')` with a name that is not a preset or `base` creates the session from that template; `getInfo().templateId` is the template's name.
     - **Tested:** store, apid handler, imaged, agentd, vmmdgrpc, fcvm and CLI unit tests; guest-init tests and the metal tests `TestMetalSandboxFromASellerImage` and `TestMetalSandboxTemplateCommands` passed on internal-test-1 on 2026-11-10 with leakcheck clean. **Not tested** end to end against a deployed Gregale (build to session); that needs sandbox sessions switched on in a test environment.
     - **Not built:** ~~template warm snapshots~~: built in part five.
   - **As built, part five: warm session snapshots (local branch, no PR yet).** Presets and templates restore from a warm snapshot instead of cold-booting.
     - **Capture point.** A session VM is captured once guest-init's sandbox server and resume hook are up (console stage `sandbox-ready`), before any session identity, call, file or template command enters it. So the ADR-171 contract and invariant 5 hold as for agent-run presets. `fcvm.CaptureSandboxSnapshot` couples drive1 (v2 keys).
     - **Templates are captured before their start command** (owner decision, 2026-11-10). The alternative, a capture after the ready command, would have shared the start process's memory and userspace RNG state between sessions. A restored template session gets its commands by the new host-only sandboxproto op `template_start`. guest-init runs them once and answers when the ready command passes; vmmd's `SandboxCall` refuses the op from callers. A cold boot still runs them from `sandbox.json` version 2.
     - **Restore.** `RunSandboxStart.snapshot` (17) reaches `fcvm.WakeSandbox`. vmmd restores only a sandbox capture of the session's own kind: `snap/sandbox-preset/…` for a preset session, `snap/sandbox-template-<account>/…` for an image session (`storagekey.IsSandboxSnapshotKey`). So no account restores another's template. The snapshot is networked for `registries` and networkless for `none`. A failed restore cold-boots (ADR-005).
     - **schedd** (`pkg/sched/sandbox_snapshots.go`, behind `FAAS_SCHEDD_SANDBOX_SNAPSHOTS`, default off) keeps one slot per node, base, drive, machine shape and network mode. A template's slot is its build app (`storagekey.SandboxImageIdentity`) and its account. After a shape's first cold-booted session ends cleanly, schedd asks the node's vmmd to capture it (`CaptureSandboxSnapshot`, schedd's certificate only), under that session's reservation.
     - **Staleness.** A session restores a slot only when it holds the session's exact drive1, so a rebuilt template cold-boots and recaptures into the same keys. A session that cold-boots despite a snapshot drops it. Slots are bounded by `SandboxWarmSnapshotsMax` (512) and are per schedd process, like agent-run presets. *Slots now survive a schedd restart: ADR-20261128180407 amendment 3.*
     - **Metal** (internal-test-1, FC 1.7.0 / 6.1.134, leakcheck clean): `TestMetalSandboxWarmSnapshot`. Two preset restores are ready in 590–664 ms with distinct RNG streams, stepped clocks and an empty workspace. A template restore runs its start command once, after the restore. Two `registries` restores of one capture each get their own netns, a working network on 10.0.0.2, and the egress rules: 443 only to resolved addresses, with mail, metadata and private ranges closed. They are ready in 539–605 ms, and a `none` session refuses the networked snapshot.
     - **Restore under host I/O pressure.** One run on the shared test-1 timed out the 5 s resume-hook budget on a restore and fell back to a cold boot, as ADR-005 intends. The rerun passed.
     - **A deleted template's snapshots go** (2026-11-11). Every `SandboxTemplateSnapshotSweepSec` (300 s) schedd reads each template slot's build app. A slot whose app is deleted, or is no longer that account's template app, is dropped, and its objects are deleted on the node through vmmd's `DeleteWarmSnapshot` (schedd's certificate). A failed delete is logged; the slot is dropped anyway, since nothing restores it again. Slots are per schedd process, so a template deleted while schedd was down leaves its objects behind until an operator clears them.
     - **One capture per build.** A session that cold-boots while another session's capture of the same build runs finds that capture in the slot afterwards and does not capture again.
     - **Not built or not tested:**
       - `preset_residency_mb` for session snapshots (ADR-20261027090015 §1).
   - **As built, part four: the Python shim (merged in #6970).** `gregale-sandbox-e2b` (import `gregale_sandbox_e2b`, private, Python 3.12+) lives in `sdk/sandbox-e2b-python` and uses only the standard library. Its tests run under `make test-sandbox-e2b-python`, which ci-light runs (shard 1) when the package, the Makefile or ci-light changes.
     - It mirrors the TypeScript shim call for call, with the E2B Python SDK's names and arguments: `Sandbox(...)` and `Sandbox.create(...)`, `connect`, `list` (a paginator with `has_next` and `next_items()`), and `kill`, `get_info` and `set_timeout` on the class with an ID or on an instance. A `with` block closes the session. Times are in seconds, as in E2B's Python SDK. Exceptions keep E2B's Python names (`SandboxException`, `CommandExitException`, `NotFoundException`, `TimeoutException` and the rest), plus `UnsupportedException`.
     - **Synchronous only:** there is no `AsyncSandbox`. A background command's `on_stdout`/`on_stderr` run while the caller waits on the handle or iterates it, because the client starts no threads.
     - **Transport:** `urllib` with redirects refused, so the bearer never follows a redirect; tests inject a fake transport, and one test drives the real one against a local HTTP server.
   - **As built, part five: framework adapters (2026-12-16; open question 2).** Private packages wrap the shims, each tested against a pinned framework release. Each test run reruns when its package or the shim it wraps changes (ci-light shard 1).
     - **`langchain-gregale`** (`sdk/langchain-gregale`, import `langchain_gregale`). `GregaleSandbox(sandbox=…)` is a LangChain Deep Agents `BaseSandbox` (Deep Agents is LangChain's agent harness on LangGraph; LangGraph itself defines no sandbox interface). It implements `execute`, `upload_files` and `download_files` over `gregale_sandbox_e2b`, and Deep Agents derives `ls`, `read`, `write`, `edit`, `glob` and `grep` from those. A command's default timeout is 300 s, the Hobby cap, because apid refuses a timeout above the plan's cap. A timed-out command answers exit code 124. Output the guest cut at the plan's cap comes back `truncated` (both shims now carry `output_truncated` as `truncated`), and a file call on an ended session says the session ended rather than `file_not_found`. Tests (`make test-langchain-gregale`) pin `deepagents` 0.7.53 and drive Deep Agents' own file tools through the backend.
     - **`@gregale/mastra-sandbox`** (`sdk/mastra-sandbox`). `GregaleSandbox` extends Mastra's `MastraSandbox` (`@mastra/core` ≥ 1.80 < 2 as a peer, tested on 1.89.0) over `@gregale/sandbox-e2b`. `start()` creates a session or reconnects to one, and replaces a session it created that has since ended, `executeCommand` returns a failing or timed-out command as a result, and `writeFiles` uses the file API. `networking.getPortUrl` answers a preview URL, with a private port's token in the query. `stop()` pauses a persistent session and leaves an ephemeral one to freeze. `destroy()` ends the session. Added the same day: `processes` (a spawn is a background command followed from the start; it ends at the plan's command cap like any command), `filesystem` (a Mastra `WorkspaceFilesystem`: file API reads and writes, and a Python helper in the guest for metadata operations, with Mastra's errors), and `computer` for `template: 'desktop'` (computer-use tools over `gregale-desktop`; `streamUrl` is the view-only view). Tests (`make test-mastra-sandbox`) run Mastra's own execute-command, file and process tools through the provider.
     - **`@gregale/deepagents-sandbox`** (`sdk/deepagents-sandbox`, added the same day). The TypeScript twin of `langchain-gregale`: `new GregaleSandbox({ sandbox })` extends the `deepagents` npm package's `BaseSandbox` (≥ 1.17 < 2 as a peer, tested on 1.17.3) over `@gregale/sandbox-e2b`, with the same timeout default, exit code 124, `truncated` and ended-session answers. `execute(command, { timeout })` takes seconds, as Deep Agents' other backends do. Tests (`make test-deepagents-sandbox`) drive Deep Agents' own `ls`, `read`, `write`, `edit`, `delete`, `glob` and `grep` through the backend.
     - **`openai-agents-gregale`** (`sdk/openai-agents-gregale`, import `openai_agents_gregale`, added the same day). The Python twin of §8's `GregaleSandboxClient`: a `BaseSandboxClient` for the Agents SDK's Python sandbox agents (`openai-agents` ≥ 0.27 < 0.28, tested on 0.27.0) over `gregale_sandbox_e2b`'s `AsyncSandbox`. It follows the SDK's E2B provider: the SDK's path helper confines file calls to `/workspace`, `persist_workspace` and `hydrate_workspace` move a tar through the file API (so the plan's output cap does not bound them) and run it as root, so files a `user="root"` command made do not break a snapshot (restored entries go to the workspace's owner). A timed-out command raises `ExecTimeoutError`. A private port is exposed again on each `resolve_exposed_port`, for a preview token that has not expired. Since 2026-12-17 it also runs interactive commands (`pty_exec_start`, `pty_write_stdin`: background commands, on a terminal that `exec`s the command when `tty=True`), takes the TypeScript client's create options (`snapshot_id`, `checkpoint`, `volume_gb`, `vcpu`, `egress_proxy`, `browser`, `browser_profile`, `record`, `docker`) and has its `persist_snapshot`, `checkpoint`, `expose_tcp_port` and `release_tcp_port`. The serialized state holds the session id, the API origin and the options, never the token or the commands' `envs` (a client argument, like the key); `resume` reconnects (resuming a paused session) or replaces an ended one. `pause_on_exit` needs `kind="persistent"`; manifest users, mounts and PTY sessions are not supported yet. Tests (`make test-openai-agents-gregale`) pin `openai-agents` 0.27.0 and run the SDK's own manifest application and path checks through the client against a local shell.
     - **ACP and Harbor (added 2026-12-23).** Three more private packages over the shims.
       - **`@gregale/acp-sandbox`** (`sdk/acp-sandbox`) and **`acp-gregale`** (`sdk/acp-gregale`, import `gregale_acp`) run an Agent Client Protocol agent as one background command and connect the caller's ACP client to it: stdout is polled for JSON-RPC lines and stdin goes to `/exec/{handle}/input`. The client's file and terminal capabilities are always switched off in `initialize`, and `fs/*` and `terminal/*` requests are refused in the transport, so an agent in a session cannot touch the machine its client runs on. Lost output or an oversized message ends the connection rather than skipping a message.
       - **`harbor-gregale`** (`sdk/harbor-gregale`, import `harbor_gregale`) is a Harbor environment (tested on 0.31.0), loaded with `--env harbor_gregale:GregaleEnvironment`: one session per trial from the task's `docker_image` or a template. A Dockerfile-only task is refused with the `template publish` command to run, unless `build=true` (added 2026-12-27): then the first trial publishes a template with the `gregale` CLI and its login, named `harbor-` and a hash of the environment folder's content, and later trials and runs find it by that name. The adapter never deletes one, so the plan's template limit applies and its owner removes them. It publishes without waiting and polls the template, because the server reports only the newest build and two processes may publish the same one. `publish` names the dependency folders its packer leaves out, which `docker build` would send, and the adapter logs that warning. Commands run in the background and are polled, a cancelled one is killed, and a timeout is exit code 124. Harbor wants an allowlist kept exactly, and an `allow` rule covers a name's subdomains too, so a task that names hosts is refused unless `allow_subdomains=true` accepts the wider access; an empty allowlist becomes `none`. Files move as archives staged in `/workspace` and unpacked as root.
       - **For them the shims gained** `image`, and `allow`/`deny` domain rules, on create, and an argument list in `commands.run`, which skips the login shell. Both also decode polled output as a stream, so a character cut by a poll stays whole, and a background command's result carries `truncated` and its timeout. A dropped poll (network, timeout or 5xx) is asked again from the same offsets, up to six times in a row, a background start carries an `idempotency_key` so one whose answer was lost is repeated safely, and `stdout_truncated` tells lost protocol output from lost logs. The Python shim no longer reports a background command ended by a signal as exit code 0.
       - **`verifiers-gregale`** (added 2026-12-25, `sdk/verifiers-gregale`, import `verifiers_gregale`) is a custom runtime for verifiers' RL environments (tested on 0.5.2): one session per rollout from the task's image or a template. Setup runs open; `PATCH /network` applies the agent's policy before the agent starts, and the rollout stops unless the answer is `live`. A rule that Gregale would widen (a host without `allow_subdomains`) or cannot express is refused before a session starts. An empty allowlist becomes a rule that opens nothing, because an empty `allow` means everything here. Servers are detached from the command that starts them, so the plan's command limit does not end them. Its pins (`openai<3`, `mcp==2.2.0`) conflict with the other adapters', so the packaging check gives it an environment of its own.
     - **Distribution during the beta (amendment 2026-12-17).** The packages stay off npm and PyPI until launch. All ten share one version, `sdk/SANDBOX_SDK_VERSION` (`0.1.0-beta.1`, `0.1.0b1` for Python); `make sandbox-sdk-pack` builds the npm tarballs and wheels, the packed adapters depending on that version of the E2B client rather than the repository's `file:` link, and installs them in a clean project and virtualenv to import them (with `LIVE=1`, to run the adapters' live smokes). The release workflow packs them into one support file of the signed daemon bundle, `sandbox-sdk.tar` (a pack failure ships the release without it), and apid serves its members from beside its binary: `GET /v1/sandbox-sdk` lists the version and each file's kind, size and SHA-256, `GET /v1/sandbox-sdk/{file}` streams one, both under the agents capability and `sandboxes:read`. A release without the file answers `sandbox_unsupported`. `gregale sandbox sdk list|download [--kind npm|python] [--dir DIR] [NAME]...` downloads them and refuses a file whose checksum differs from the listing. Serving from the bundle keeps the files gated to beta accounts: the repository's release assets are public.
     - **Registries (amendment 2026-12-24).** With the beta open on every plan (ADR-20261222150000), a release tag also publishes the packed files to npm and PyPI while the repository variable `PUBLISH_SANDBOX_SDKS` is `true` (off until the PyPI publishers exist). The CLI download stays. `package.json` keeps `private: true` in the repository, where an adapter links the E2B client by path; the packed files drop it. See `sdk/README-publishing.md`.
11. Billing, with ADR-20261027090011.
   - **As built, part one: measurement, not billed (local branch, no PR yet).** Each session VM is measured by ADR-20261027090011's Measurement for its whole life, from boot to close.
     - **What is measured.** vmmd's `MeterSandbox` (pkg/fcvm) samples private memory (`anon` + `shmem`) every `AgentRunUsageSampleMillis`, as for a run VM, through the same meter. Quiet-paused and frozen seconds are paused time, which is never billable (§5, D15). A freeze first ends any quiet pause, so the two never overlap. fcvm keeps a frozen ledger for this (`Instance.FrozenTotal`, `Manager.FrozenTime`). The record is method 1, with `frozen_ms`, the frozen part of `paused_ms`.
     - **Reporting.** A session lives for hours, so vmmd sends a cumulative `usage` frame on `RunSandbox` every `SandboxUsageReportSec` (60 s), and a last one marked `final` before the stream ends on close. A vmmd that dies loses at most one interval. schedd relays the frame (`SandboxRunEvent.usage`), reusing `AgentRunUsage` with the new fields 11 (`frozen_ms`) and 12 (`final`).
     - **Record.** agentd keeps the latest record in `sandbox_session_usage` (migration `20261110153935721`, expand), fenced on the session's lease while it is `ready` or `frozen`. An older record never replaces a newer one, and nothing replaces the final one.
     - **Metrics:** `sandbox_session_billed_gb_seconds_total` (the billable measure; nothing bills it yet) and `sandbox_session_paused_seconds_total`, on the agent runs dashboard.
     - **Tested:** fcvm meter and frozen ledger, the vmmd stream (periodic and final frames), the schedd relay at both ends, the store's fence and ordering on scratch PG, and agentd recording the final record at close. **Not tested on metal.** The metal tests owed by ADR-20261027090011 cover the sampling itself.
   - **Not built yet:**
     - **meterd's `agent` meter kind and the conversion `k`.** These are shared with agent runs (ADR-20261027090011 rollout step 3), and wait on the financial model setting `k` and the floor.
     - **Snapshot storage pricing.** Persisted workspace bytes are counted against `SandboxSnapshotBytesPerAccount` but not billed; that needs a price.
     - Statement and tenant-statement lines.
12. Input for background commands, and terminals (2026-11-22). **Amends §3:** the `…/stdin` route and the interactive attach become one route, `POST /v1/sandboxes/{id}/exec/{handle}/input`, on a background command, and a terminal command runs in the background.
   - **Why.** A data-plane call is one HTTP request and response. A foreground terminal needs both directions open at once, which the ADR-1037 WebSocket attach was to carry; it is not built. A background command is already polled for its output (`GET …/exec/{handle}`), so its input can be one request per write.
   - **Protocol.** A new guest op, `exec_input` (`pkg/sandboxproto`), names a background command's handle and carries `input` (at most `MaxInputBytes`, 1 MiB), `close_input`, and `rows` and `cols`. The guest resizes the terminal first, then writes the input, then ends it: a pipe is closed, a terminal gets ^D, since closing it would close its output too. A canonical terminal reads ^D as end of input only at the start of a line, so the guest follows the terminal's line across calls: after a partial line, sent now or earlier, a second ^D follows, and input that already ends in an end-of-input ^D gets none, since one more would reach the shell behind the program. A terminal stays open for input after ^D until its command exits, because a shell outlives the program that read it. Calls for one command take turns, and each waits for its turn and for its write at most 5 s, so a command that stops reading cannot hold the session's operations; its exit is recorded without waiting for a write; the call then answers 409 `sandbox_input_stalled`, which is not safe to resend whole since part of the input may have been written. Input for a command that has exited, or a pipe whose input was ended, answers 409 `sandbox_command_ended`; a resize of a command with no terminal answers 422 `sandbox_unsupported`.
   - **Terminals.** `exec` with `tty: true` (and `rows`, `cols`) needs `background: true`; a foreground `tty` is still refused with 422 `sandbox_unsupported`. The guest validation that refused a background terminal is gone. A background terminal's stdin is not closed when it exits, since it is also its output: the output is drained first, as for a foreground terminal. `exec_list` and the input route report `tty`.
   - **Gateway.** `POST …/exec/{handle}/input` with `{data?, eof?, rows?, cols?}`, where `data` is base64. It answers the command (`handle`, `running`, `tty`, …). It is a data-plane path (`exec`), so `api.IsSandboxDataPath` already routes it to gatewayd-internal.
   - **Clients (a later PR; the SDKs stay unchanged until sessions launch).** The E2B shims (TypeScript and Python) will implement `pty.create`, `sendInput`/`send_stdin`, `resize` and `kill` as a background terminal running `/bin/bash -i -l`. They will also implement `commands.sendStdin`, `closeStdin` and `run(stdin: true)` for background commands, polling terminal output every 200 ms. The Agents SDK client's `writeStdin` will write its `chars`, and `execCommand` with `tty: true` will run on a terminal.
   - **Skew.** vmmd and the guest both validate the op. A node or guest-init of the previous release refuses `exec_input` and background terminals as invalid requests (400 `validation_failed`), so the feature works once the runtime release carrying the guest lands. Sessions are off in production until then.
   - **Tested.** Guest unit tests on Linux: stdin into a background `cat`, end of input, refusals, and a terminal that is resized, reads a line and ends on ^D. Gateway route and protocol tests. Metal (`TestMetalSandboxInputAndEnv`, 2026-11-25): stdin into a background `cat` and its end, input after the end refused, a background terminal resized to 30x100 that reads a typed line, and ^D on a terminal. **Not tested** against a deployed Gregale.
   - **Not built:** a pushed (WebSocket) terminal for lower keystroke latency; stdin for foreground commands.
13. The session's environment, kept in the guest's memory (2026-11-22, owner's choice). **Amends §3:** create takes no `env`. A data-plane route sets it once the session runs: `PUT /v1/sandboxes/{id}/env` with `{env}`.
   - **Why not at create.** A session queues before it boots, so an env given at create would have to be stored, and it may hold secrets. Storing it means sealing it to the runtime domain, a migration, writer signatures and account binding in vmmd, and a sandbox reference type in secretd. The owner chose the in-memory route instead: nothing is written at rest, and the env is plaintext only in transit (TLS to the gateway, then the node's gRPC and vsock) and in guest-init's memory.
   - **Protocol.** A new guest op, `session_env` (`pkg/sandboxproto`), replaces the session's environment, validated like a command's (`MaxEnvEntries`, names, value size, and at most `MaxEnvBytes`, 256 KiB, in all, so the two merged stay well inside execve's limit). An empty one clears it. guest-init keeps it in memory and merges it under each command's own env, which wins, and above the base environment. `GREGALE_OUTBOUND_URL` stays the platform's. The answer is `{names}`, sorted, and never carries values.
   - **Lifetime.** The env lives as long as the VM. It survives quiet pause and freezing, which keep memory. It is not in a persisted workspace, and warm snapshots are captured before any session data enters, so no snapshot holds it. A session that cold-boots again after a failure starts without it; ephemeral sessions do not do that today.
   - **Routing.** `env` is a data-plane resource (`api.IsSandboxDataPath`), so gatewayd-public sends it to gatewayd-internal, which forwards it to the node like the other data calls.
   - **Clients (a later PR).** The E2B shims will set `envs` from `Sandbox.create` with this route once the session runs, and add `setEnvs`/`set_envs`. Commands will no longer carry the session's envs, so `Sandbox.connect` from another process applies them too. `Sandbox.connect`'s own `envs` option stays client-side. The Agents SDK client is unchanged: it sends the manifest's environment with every command, and a resumed session re-resolves it from the serialized manifest.
   - **Skew.** A gateway or guest of the previous release does not know the route or the op (404 or 400). It works once the edge and runtime releases carrying it land.
   - **Tested.** Guest unit tests on Linux (a command sees the env, its own env wins, clearing empties it, bad names refused), and the gateway route. Metal (`TestMetalSandboxInputAndEnv`): a command sees the session's env under its own, the answer names variables without values, clearing empties it. **Not tested** against a deployed Gregale.
14. The code interpreter (2026-11-22; open question 5). Owner's choices: a real Jupyter kernel, and its own preset image.
   - **Image.** `images/sandbox-code-interpreter.Dockerfile`: Wolfi with Python 3.13, ipykernel, jupyter_client, numpy, pandas, matplotlib, scipy and scikit-learn, pinned with hashes (`requirements.txt`, compiled with `pip-compile --generate-hashes`), and the driver at `/opt/gregale/code-interpreter/driver.py`. The agent base does not grow.
   - **Preset.** `preset: "code-interpreter"` is turned by apid into an image session of `FAAS_SANDBOX_CODE_INTERPRETER_IMAGE`, the published image's digest. It reuses the image-run cache, the queue while the image is pulled, and the per-image warm snapshots (part five). Unset, the preset answers 422 `sandbox_unsupported`. It takes no `image`, `template`, `pull`, `registry_auth` or `browser`. The session records preset `image`.
   - **Driver.** guest-init starts the driver on the first code call, as the session's user with the session's environment (step 13), and starts it again if it exits. It listens on a Unix socket in `/run/gregale-code` (mode 0700, the user's). Each code context is its own ipykernel over Jupyter's IPC transport in that directory, so no kernel listens on a TCP port. The default context, `default`, is made on first use in `/workspace`. A session keeps at most `SandboxCodeContextsMax` (8) contexts. A run's timeout counts from when its context is ready, waiting behind an earlier run included; a run that waited its whole timeout never runs and answers `timed_out`. A run past its timeout is interrupted; a kernel that does not stop within 5 s is restarted and loses its state. A kernel that dies mid-run (out of memory, most often) ends the run at once with a `KernelDied` error and starts again. Restart and remove cancel a run in progress (`ContextRestarted`). A run whose caller has gone is interrupted, so its timeout still holds. Output past the run's cap (`SandboxExecOutputMaxBytes`) is dropped and reported; the exception is not counted against it (its traceback is cut to 64 KiB), and rich results are also capped at 3 MiB as guest-init encodes them, so the result fits one frame. The session's environment (step 13) goes with every request: the driver runs with the base environment and each kernel takes the session's as it is at each run, so `setEnvs` after the first run applies. Kernels run in sessions of their own and record their pids; if the driver exits, guest-init kills them before starting a new one. Rich outputs keep text, HTML, Markdown, LaTeX, SVG, PNG, JPEG, PDF, JSON and JavaScript; widgets are dropped.
   - **Protocol.** Guest ops `code_run` (code at most `MaxCodeBytes`, 1 MiB; stdout and stderr stream as frames; the result carries `results`, `error`, `execution_count`, `timed_out`, `output_truncated`) and `code_context` (`create`, `list`, `restart`, `remove`). An image without the driver answers `unsupported`.
   - **Routes** (gatewayd-internal; `code` is a data-plane resource): `POST …/code` with `{code, context?, language?, timeout_ms?}` answers `{results, logs: {stdout, stderr}, error?, execution_count?}`, or, with `Accept: text/event-stream`, streams stdout and stderr, then the execution. Amendment 2026-12-16: the stream also carries each rich output as an `output` event (`{data, is_main_result}`) as the kernel sends it, through the guest op `code_run_stream`; the execution still lists them all. A session image from before it answers `unknown op` before running anything, and the gateway then runs `code_run`, whose outputs come only in the execution. `POST …/code/contexts` (`{language?, cwd?}`, 201), `GET …/code/contexts`, `POST …/code/contexts/{id}/restart`, `DELETE …/code/contexts/{id}`. The timeout defaults to 60 s within `SandboxExecTimeoutMaxSec`. Only `python` is accepted as a language.
   - **Clients (a later PR).** Both E2B shims will add `runCode`/`run_code` with `Execution`, `Result` (`text`, `html`, `markdown`, `svg`, `png`, `jpeg`, `pdf`, `latex`, `json`, `javascript`, `formats()`), logs, errors and the E2B callbacks, and the four context calls. `template: 'code-interpreter'` maps to the preset. Per-run `envs` are refused in favour of `setEnvs`. Results and `onResult` arrive when the run ends.
   - **Billing.** A code-interpreter session is a sandbox session and is measured as one (step 11); a kernel's memory is part of the VM's.
   - **Tested.** The driver against a real ipykernel on Linux (state, streams, values, a matplotlib PNG, errors, a timeout, the output cap, separate contexts). guest-init relaying to the real driver. The gateway routes and the apid preset. The image built (890 MB) with the driver's tests run inside it, as CI's image workflow does. Metal (`TestMetalSandboxCodeInterpreter`, 2026-11-25, the image booted as an image session): state between runs, stdout as the session's user, the run's value, a matplotlib PNG, an error with its traceback, a run past its timeout interrupted with its state kept, and a second context with its own state and directory, then removed; the first run, starting the driver and kernel, took 1.9 s and a warm run 16 ms. **Not tested:** the image's publication and digest, and a deployed Gregale.
   - **Amendment (ADR-20270101094500):** JavaScript, TypeScript and Bash contexts, and per-run `envs`. Deno's kernel, for the first two, listens on loopback TCP ports.
   - **Not built:** R and Java, and counting the image in `preset_residency_mb`.
   - **Account flag (2026-12-31).** Naming the image used to open the preset to every account with image sessions. It now also needs the account's `sandbox-code-interpreter` flag (internal, under `agents`, off by default), so the owner account can try it first. Without the flag, create answers the same 422 `sandbox_unsupported`, and `GET /v1/capabilities` hides the capability while the flag is off or the image is unset. The flag covers the preset only: a session started from the public image by its own reference is an ordinary image session. The `code_interpreter` step of the `TestSandboxes` journey runs the preset on a deployed Gregale and logs its start times.
15. File links (2026-11-29; amendment "file links"). E2B's `downloadUrl`/`uploadUrl`: a short-lived signed URL that reads or writes one workspace file with no API key or session token, for a browser, a CI job or an end user. Owner's choices: the link streams through the data plane from the live VM (no copy in object storage), and a link's request resumes a paused persistent session.
   - **Mint.** `POST /v1/sandboxes/{id}/file-links` (apid, API key, deploy-write scope) with `{path, op?, expires_in_s?}` answers 201 `{path, op, url, expires_at}`. `op` is `read` (default) or `write`. The path must name a file inside `/workspace` and is at most `SandboxFileLinkMaxPathBytes` (512) once made workspace-relative. The lifetime defaults to `SandboxFileLinkDefaultSec` (900) and is at most `SandboxFileLinkMaxSec` (86,400). An ended or closing session answers 409 `sandbox_ended`. `url` is relative to the API origin. Each link is audited as `sandbox.file_link.created`. The route sits outside `files` so it reaches apid, not the data plane.
   - **Token.** Its own format, `sbxf1` (`sandboxtoken.FileClaims`: session, account, path, direction, expiry), so no data or preview verifier accepts one, and it is at most 2 KiB. It names no placement.
   - **Use.** `GET …/files:download?gregale_file_token=…` streams the file as an attachment (`Content-Disposition`, `Cache-Control: no-store`). `PUT` or `POST …/files:upload?gregale_file_token=…` writes the body, or a multipart form's first file, creating parent directories. The path is the link's own; a `path` parameter is ignored. A link for another session or direction, a forged or expired one, answers 404 like an absent route.
   - **Placement.** gatewayd-internal asks apid on every use: `Auth.ResumeSandboxForFileLink(file_token)` verifies the token and answers where the session runs, resuming a paused one as for a call (ADR-20261122132055 amendment "implicit resume"). A link therefore outlives a pause, an upload is never sent to a stale VM, and the gateway still reads no database. It costs one apid call per link request. A gateway without the apid client answers 503.
   - **Exposure.** The token rides in the query string, as an S3 presigned URL's does. The gateways log paths, not query strings. A link is scoped to one path and one direction, expires, and stops working when its session ends.
   - **Clients.** Both E2B shims add `downloadUrl`/`download_url` and `uploadUrl`/`upload_url` with `useSignatureExpiration`/`use_signature_expiration` (seconds), answering an absolute URL; a path outside `/workspace` is refused. The Agents SDK adds `session.fileLink(path, { op, expiresInS })`, answering `{url, path, op, expiresAt}`; the URL is never kept in the session state.
   - **Skew.** An apid of the previous release has no route (404) or RPC (Unimplemented: the gateway answers like a gateway without apid). The data-plane routes ship in the edge release.
   - **Tested.** The token's kind and expiry; the apid route's defaults and refusals; the gateway's download, raw and multipart upload, refusals and a paused session's link; the shims. **Not tested** on metal or a deployed Gregale.
   - **Not built:** links that outlive the session (a copy in object storage).
16. Batch create (2026-11-29; amendment "batch create"). An eval harness starts tens of sessions at once. One create per session costs a round trip each, and a cap reached partway leaves the client cleaning up the sessions it already started.
   - **Route.** `POST /v1/sandboxes:batch_create` (apid, API key, deploy-write scope, idempotent like create) takes a create's body plus `count`, and answers 201 `{sandboxes: [...]}` in creation order, each with its session token. Every session is alike: one preset, template or image, one shape, one set of labels and ports. The `:` keeps the path off `/v1/sandboxes/{id}/…`, so it reaches apid and never the data plane.
   - **Limit.** `count` is 1 to `SandboxBatchCreateMax` (`pkg/api/limits.go`: Free 1, Hobby 5, Pro 20, Scale 50 since ADR-20261226180000), the plan's `AgentRunConcurrentPerAccount`: the clients wait for every session of a batch to run, so a batch larger than the running cap would leave sessions queued until the clients' ready timeout closed all of it (review of PR #8302). It is checked first; a count over it answers 403 `agent_limit` with the limit and the count.
   - **Admission.** The request is checked once, as a create is (plan, shape, network, image, template); a seller image is cached once for the batch. The store then inserts every session in one transaction under the account's agent lock (`CreateSandboxes`). Each insert counts the sessions before it against `AgentRunQueuedPerAccount` and, for persistent sessions, `SandboxPersistentMax`, so a cap reached partway rolls the whole batch back: 429 or 403 `agent_limit` as for one create, and no session is admitted.
   - **After admission.** The sessions queue and boot like single creates; concurrency is still agentd's, so a batch larger than the plan's running cap waits in the queue. Each session is audited as `sandbox.created`.
   - **Skew.** An apid of the previous release has no route (404); the client creates one at a time.
   - **Tested.** The apid handler (sessions, refusals, a batch over the queued and persistent caps admits none) and the store on Postgres (a batch past either cap leaves no session).
   - **Clients.** `gregale sandbox session create [--count N]` (one create when N is 1, so it works against an older apid, a batch otherwise; tokens are never printed). `Sandbox.createMany(count, template?, opts?)` in the TypeScript shim and `Sandbox.create_many(count, template=None, **opts)` in the Python shim, Gregale-only names since E2B has no batch call: one request, then each session is waited for and given its envs and ports. `GregaleSandboxClient.createMany(count, args?)` in the Agents SDK builds each session's workspace from the manifest. When one session of an admitted batch fails to start, every client closes the whole batch and throws, so the caller never holds part of one. Tested with each client's fakes.
   - **Not built:** per-session differences within a batch.
17. Raw TCP ports (2026-11-30; open question 7; amendment "TCP ports"). An agent runs Postgres, Redis, a language server or sshd in a session, and a client outside needs the raw bytes, which an HTTP preview cannot carry. Owner's choices: a tunnel authorized by the session token by default, an opt-in public port as well, and a connection to a paused persistent session resumes it.
   - **Tunnel (slice 1, built).** `GET /v1/sandboxes/{id}/tcp/{port}` on the data plane (`tcp` is a data-plane resource) is a WebSocket of subprotocol `gregale.sandbox-tcp.v1` (`api.SandboxTCPSubprotocol`), authorized by the session token. It is a WebSocket, not a bare HTTP Upgrade, because Cloudflare in front of the public edge proxies only WebSocket upgrades. Each binary message carries stream bytes in order, each way. An empty binary message from the client half-closes its side, so the guest port reads EOF; the server closes the WebSocket once the guest port closes, with close code 4404 (`SandboxTCPClosePortClosed`) when nothing listens there. The gateway pings every 30 s so an idle tunnel outlives Cloudflare's 100 s idle cut.
   - **Transport.** The tunnel is guest-init's existing `port_connect` op, which previews already use: no guest, vmmd or protocol change. The `net.Conn` over a `port_connect` call moved from `sandboxpreview` to `pkg/gateway/sandboxstream` so both use it. Any port 1–65535 except guest-init's own (`SandboxReservedPorts`) may be reached: the token already runs any command in the session, so the tunnel grants nothing new.
   - **Placement and resume.** Before upgrading, the gateway makes one cheap `file_stat` call through the data plane's call path, so a paused session resumes as for any call (ADR-20261122132055 amendment "implicit resume") and a refusal is an HTTP answer rather than a closed WebSocket. A resume's fresh token rides on the upgrade response's `X-Gregale-Sandbox-Token`.
   - **Limits.** `SandboxTCPConnsPerSession` (32) tunnels per session per gateway, refused with 503 `agent_limit`; `SandboxTCPMaxMessageBytes` (1 MiB) per client message. Tunnel bytes are not billed apart: the session's VM time is. A client silent for 90 s (three missed pings, pongs counting), a failed ping, or a client that does not answer the gateway's close within 5 s ends the tunnel, so a client that slept or lost its network never holds a slot; the CLI closes the tunnel when its local connection resets.
   - **CLI.** `gregale sandbox session port-forward <id> <port> [--local-port N] [--address ADDR]` listens locally (on the session's port when free) and opens one tunnel per connection, refreshing the token from `GET /v1/sandboxes/{id}` before it expires and adopting one from the tunnel's answer.
   - **Skew.** A gateway of the previous release has no `tcp` resource; the public edge then sends the path to apid, which answers 404.
   - **Tested.** The gateway (echo, half-close, closed port, refusals before the upgrade, a session gone from its node) and the CLI (two connections, token adoption, half-close). **Not tested** on metal or a deployed Gregale.
   - **Public port (slice 2, built 2026-11-30).** Owner's choices: a range of its own, 50000–59999, apart from app TCP listeners' 40000–49999; a connection to a paused session is refused, never resumes it; `SandboxTCPPublicPortsMax` 0 / 2 / 10 / 50 per account by plan.
     - *Intent.* `POST /v1/sandboxes/{id}/ports` `{"port": 5432, "tcp": true}` also gives the port a public TCP port; the view carries `tcp_public_port` and `tcp_address` (`<FAAS_SANDBOX_TCP_HOST>:<port>`). The port is kept when the port is exposed again with `tcp` or with `tcp` left out (the SDKs' expose helpers send none, and dropping the port would hand its address to another session), and given up when it is exposed again with `"tcp": false`, when it is removed, and when the session ends. Ports at create take no `tcp`.
     - *Apart from the preview's visibility.* The TCP port is open to anyone who knows the address, whatever the HTTP preview's visibility, and the preview token does not apply to it. So Hobby, which has no public previews, can still take its two TCP ports without its previews becoming public.
     - *Allocation.* A nullable `sandbox_ports.tcp_public_port` with a partial unique index (migration `20261201173507100`, expand). apid allocates under a transaction advisory lock: it counts the account's ports held by sessions that have not ended, reclaims ports of ended sessions, then picks a free port at random so a port given up is unlikely to be handed out again soon. A full range is 503 `capacity_unavailable`.
     - *Serving.* gatewayd-public runs a second tcpd supervisor (`pkg/gateway/sandboxtcp`, `FAAS_SANDBOX_TCPD_ENABLED` beside `FAAS_TCPD_ENABLED`) over the same vmmd transport. It binds the ports of live sessions, read from the agents store every refresh; it admits a connection only to a session `ready` or `frozen` that still exposes the port and whose port still holds the public port reached (route read with a 2 s cache; a public port released by exposing the port again without `tcp` can go to another session at once, so a route from an older snapshot is refused), and carries it to the guest port over `port_connect` with half-close, at most `SandboxTCPConnsPerSession` per session per gateway. Since the ports are open to anyone, the supervisor shares one node-wide and per-account connection budget with the app listeners (`FAAS_TCPD_MAX_CONNECTIONS`, `FAAS_TCPD_MAX_CONNECTIONS_PER_ACCOUNT`, `tcpd.Capacity`), so the two together stay within the caps, and each connection their idle timeout and per-direction byte cap (`FAAS_TCPD_IDLE_TIMEOUT`, `FAAS_TCPD_MAX_BYTES`), so idle strangers cannot hold a session's slots. gatewayd-public reads the agents store, as gatewayd-internal's previews do; apid stays the only writer.
     - *Failure and load.* The sandbox supervisor never holds back the app edge: if the agents store cannot be read at startup it starts with no ports and binds them on a later refresh, and if it cannot start at all the edge serves without it. An accepted connection resolves its port from the snapshot of the supervisor's last refresh, not the store, and a burst of connections to one session reads its route once. On drain both supervisors stop accepting at once.
     - *Skew.* An apid of the previous release ignores `tcp`; a gateway of the previous release binds nothing in the range. Both are off until the operator sets `FAAS_SANDBOX_TCP_HOST` and `FAAS_SANDBOX_TCPD_ENABLED`. Ansible's `faas_sandbox_tcpd_enabled` (off by default, on top of `faas_tcpd_enabled`) sets the gateway flag, admits 50000–59999 from `faas_tcpd_allowed_cidrs` in nftables, and reserves the range from the kernel's ephemeral ports so an outbound connection cannot hold a session's port.
     - *Tested.* The store (allocation, reuse, the account limit, giving up, reclaiming), apid (the plan limits, the TCP host, create refusing `tcp`) and the gateway (echo and half-close through a real tcpd supervisor, a paused session refused without a dial, a port given up unbound, the per-session cap). **Not tested** on metal or a deployed Gregale.
   - **SDKs (2026-12-03).** The public port: the E2B shims' `exposePort(port, { tcp })` / `expose_port(port, tcp=)` send `tcp` only when it is set, and `getTcpAddress` / `get_tcp_address` read `tcp_address` (also from `GET …/ports`, so it survives `connect`); the Agents SDK client's `exposeTcpPort` and `releaseTcpPort` (which reads the port first, so it exposes nothing and keeps the visibility). A `tcp: true` answer without `tcp_address`, or a `tcp: false` answer that still has one (an apid of the previous release), is an error; `kill` forgets the addresses.
   - **Not built:** SDK clients for the tunnel (the E2B API has neither), and a CLI command for the public port.
18. Workspace disk (2026-12-03; amendment "workspace disk"). An ephemeral session had 512 MB of writable disk in all: imaged builds the sandbox layer (drive1) at 512 MB, and every write lands in its overlay upper, `/workspace` and installs alike. `SandboxWorkspaceMaxMB` capped only uploads, persist archives and workspace snapshots; the scratch drive step 5 deferred was never built. A `pip install torch` or a large `npm install` filled the disk. Owner's choices: grow drive1 rather than add a drive, caps of 2 / 4 / 10 GB, and a node free-disk floor in hot config instead of a reservation.
   - **Why drive1.** A separate scratch drive is not in a warm snapshot, so every ephemeral session would cold-boot (a session with a volume already does, ADR-20261122132055 §4), and pause and fork would have to capture a second drive. drive1 is already restored, captured and forked with extent-aware copies.
   - **Host.** `WakeSandbox` sets the session's drive1 size to its plan's `SandboxWorkspaceMaxMB` (none with a volume). Staging, cold boot or restore, sparse-extends the private drive1 clone to it before the jailer starts, while no guest code runs: opened without following symlinks, never shrunk, and left at its size when the clone was copied into the jail's tmpfs (its bytes would be host RAM; production clones beside the artifact on disk). Warm captures (`CaptureSandboxSnapshot`) keep the layer's 512 MB, so one warm snapshot serves every plan.
   - **Guest.** A cold-booted session's drive1 already has its plan's size, so guest-init grows the filesystem at boot, before a template's start and ready commands can fill it. After the sandbox listener answers, vmmd sends the host-only `grow_workspace` with the drive's staged size (`device_bytes`): guest-init mounts drive1 a second time on a private directory (the kernel hands back the overlay's superblock; the overlay's own mount went with `pivot_root`), grows ext4 online with `EXT4_IOC_RESIZE_FS` to the device's size and unmounts. After a restore vmmd first patches drive1 with its own path so Firecracker re-reads its length and raises the guest's virtio config interrupt. The guest kernel applies the new capacity from a workqueue, so guest-init polls the device until it reaches `device_bytes` (within the op's 10 s) instead of resizing to the old size. The layer's `mkfs.ext4` defaults (4 KiB blocks, `resize_inode`) allow growth far beyond 10 GB. A failure only logs; the session runs on with 512 MB, as with a guest-init of the previous release, which refuses the op.
   - **Caps.** `SandboxWorkspaceMaxMB` 2,048 / 4,096 / 10,240 is the disk. The cap on one upload, persisted archive or unpack keeps the earlier values, 2,048 / 8,192 / 20,480, as `SandboxWorkspaceArchiveMaxMB`: a session with a volume could persist archives that large, and lowering the unpack cap would make them impossible to start from. An ephemeral session's archive cannot outgrow its disk anyway. Persistent sessions keep their volumes (10 / 50 / 200 GB). A paused or forked session keeps the size it had; a plan change does not shrink a grown filesystem.
   - **Node disk.** Nothing reserves the space: a session costs only what it writes, plus what online resize and lazy inode-table initialisation write (tens of MB per GB of growth). vmmd refuses a new session with 503 `capacity` (`fcvm.ErrSandboxDiskLow`) while the filesystem holding its drive1 has less free than `sandbox_node_min_free_disk_gb` (hot runtime config, default 20, twice the largest workspace, 0 off, read by vmmd's runtime-config watcher), and schedd tries again elsewhere or later. A restore refused this way returns the refusal without the usual cold-boot fallback, which would stage the same drive and be refused again, and is not counted as a restore failure. Running sessions are not touched.
   - **Memory.** Writes to drive1 go through the host's page cache, and cgroup v2 charges those pages to the VM's scope. With only `memory.max` (plan + 32 MB) set, a 1.5 GB write in a 1 GB Pro session OOM-killed Firecracker on metal: dirty pages cannot be reclaimed before writeback. vmmd now sets a sandbox scope's `memory.high` to the billed RAM (plan + 8 MB, `memory.max` less the 24 MB VMM headroom), so the kernel throttles the writer and reclaims instead. On metal a 1.5 GB write then took about 14 s, peaking 20 MB under `memory.max`; gaps of 8 to 64 MB all passed, and filling guest RAM three times over showed no slowdown at any of them, since the guest's own pages stay charged and `memory.high` only bites on new page cache. A snapshot capture's wider limit raises `memory.high` with it and restores it after. Billing and admission are unchanged. ADR-20261116191801 amendment "app memory.high" then gave every app, job and sandbox VM the same `memory.high` from the pre-boot fence (native-launcher nodes excepted), replacing the sandbox-only setter.
   - **Private drive1 for networked sessions.** Building this showed that a networked session (registries or full egress) and a networked disposable execution hard-linked, or bind-mounted, the node's cached sandbox layer as its writable drive1: `ColdBootConfig` kept the builder hard-link path for every `SkipReady` guest that was neither networkless nor an app task. Every such session on a node wrote into one shared file, and the next session booted what the last one left. Growing drive1 turned that into ext4 corruption. Execution and sandbox guests (`ColdBootSpec.ExecutionGuest`) now always get a private CoW clone, as networkless ones and app tasks already did; only builder scratch images are linked.
   - **Skew.** A vmmd of the previous release keeps 512 MB. A new vmmd with an old guest-init extends drive1 and logs the refused op. apid's lower caps apply to new uploads and archives at once.
   - **Tested.** fcvm (plan sizes, sparse extend without shrink or symlink, the floor, the drive hint never reaching Firecracker), sandboxproto (host-only op) and vmmd (the floor key). Metal (`TestMetalSandboxWorkspaceDisk`, nested KVM test host, 2026-12-03): a cold Pro session grows to about 4 GB and writes 1.5 GB; restores of one 512 MB warm capture grow to about 2 GB (Hobby) and 10 GB (Scale) in 250–500 ms; a node below the floor refuses with `ErrSandboxDiskLow` and leaves no VM. Pause and resume, fork, volume, web and TCP sandbox metal tests pass with leakcheck clean.

Long-lived paused sessions (E2B-style memory pause) need their own ADR.

## Open questions

1. Whether sessions share the agent-run concurrency pool (proposed) or get their own.
2. ~~A Python client for the Agents SDK. Adapters for LangGraph and Mastra.~~ Built in rollout step 10, part five (2026-12-16): Deep Agents backends for Python and TypeScript, a Mastra workspace sandbox and `openai-agents-gregale`.
3. ~~The preview domain's name.~~ Decided for now (2026-12-15, #8835): previews use the apps domain (`gatewayd_apps_domain`, `gregale.app` in production). A dedicated zone, with its own Public Suffix List entry, remains the long-term choice.
4. Sessions that outlive `SandboxIdleExpirySec` with their memory kept, which depend on single-use per-VM snapshots.
5. ~~A stateful Python-kernel preset (Jupyter protocol) for code-interpreter users, and the shim's `runCode`.~~ Built in rollout step 14; JavaScript, TypeScript and Bash in ADR-20270101094500.
6. ~~Docker inside the guest, which needs the guest kernel's cgroup and overlay support for nested containers.~~ Built: `"docker": true` sessions and jobs (ADR-20261207161113).
7. ~~Raw TCP ports, for databases and language servers.~~ Built in rollout step 17 (amendment "TCP ports").

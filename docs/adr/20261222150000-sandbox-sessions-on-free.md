# Free accounts hold one plain sandbox session

Date: 2026-12-22
Status: Accepted (owner 2026-12-22)
Amends: ADR-20261027090013 (D9, "Free is 0 everywhere", and §7 limits);
ADR-20261214155209 amendment 1, decision 2 (the Free hard stop, now built);
ADR-20261213183141 (agent connection sandbox caps on Free)

## Context

Sandbox sessions were built for an invited beta on paid plans. Every
sandbox limit in `pkg/api/limits.go` is 0 or false on Free (D9), and the
`agents` capability is released account by account.

The owner's goal changed on 2026-12-22: the beta opens to every account,
Free included. Production held 450 active Free accounts, 2 Hobby and
5 Scale on that day, so a paid-only beta reaches almost nobody.

Three facts shape what Free can hold:

- **Compute is already bounded.** A session's running time is metered into
  `usage_minutes` (ADR-20261214155209 amendment 1, `live` since
  2026-12-21) and counts against the plan's included GB-hours. Free has no
  overage: meterd suspends an account that used its 20 GB-hours.
- **Stored state is not.** Paused sessions, checkpoints, volumes, saved
  workspaces, profiles and recordings cost disk every hour they exist, and
  Free has no storage allowance to charge them to.
- **Open egress from Free signups is the abuse path.** About 290 scripted
  signups arrived in two hours on 2026-12-08. `web` mode, a browser, an
  egress proxy or a customer image turn a Free session into a scraper, a
  scanner or a miner's downloader.

## Decision

### 1. One plain session

A Free account holds one ephemeral session from a Gregale preset on the
package registries. The arrays such a session reads are set on Free:

| Limit | Free | Why |
|---|---|---|
| `AgentRunConcurrentPerAccount` | 1 | one session at a time |
| `AgentRunQueuedPerAccount` | 2 | a retry may wait; a loop may not pile up |
| `AgentRunRAMMBMax` / `AgentRunVCPUMax` | 1024 / 1 | Hobby's shape: a Node harness does not fit in 512 MB |
| `SandboxMaxLifetimeSec` | 1800 | 30 minutes |
| `SandboxExecTimeoutMaxSec` / `SandboxExecOutputMaxBytes` | 300 / 1 MiB | Hobby's; the guest refuses 0 |
| `SandboxWorkspaceMaxMB` / `SandboxWorkspaceArchiveMaxMB` | 1024 / 1024 | 0 would leave the layer uncapped |
| `SandboxBatchCreateMax` | 1 | equals the concurrent cap |
| `AgentConnectionSandboxesDefault` / `Max` | 1 / 3 | an agent connection's share: concurrent, and concurrent + queued |
| `KeylessRunSandboxesDefault` | 1 | equals the concurrent cap |

At 1024 MB plus the 8 MB the meter adds, 20 GB-hours is about 19.8 hours
of session a month, shared with the account's apps.

Every other sandbox and agent limit stays 0 or false on Free. Hosted agent
runs stay off: `AgentsPerAccount`, `AgentRunsPerDay` and
`AgentRunTimeoutMaxSec` are 0, so no agent is defined and no run admitted,
though runs and sessions share the concurrent, queue, RAM and vCPU arrays.

### 2. A feature the plan lacks is refused at create

Several features had no plan check, because no plan ran sessions without
them. `planFeatureLimit` (`pkg/apid/sandboxes`) refuses a create that asks
for one, with 403 `agent_limit` naming the limit that is 0 or false:

| Asked for | Limit named |
|---|---|
| `browser: true` | `SandboxBrowserActionsMax` |
| `network.mode: web` | `SandboxWebDistinctDomains` |
| `docker: true` | `SandboxDockerEnabled` (new) |
| `template` | `SandboxTemplatesMax` |
| `image` | `AgentImageLayerMaxMB` |
| `snapshot_id` | `SandboxSnapshotBytesPerAccount` |
| `credentials`, `registry_credentials` | `SandboxBrokeredCredentials` (new) |

The template, image and snapshot checks also cover what an account kept
from a plan it left. Sandbox jobs go through the same admission, and their
sources (a repository, an upload, a snapshot) are all refused on Free.

Features that already refuse a zero keep their own checks: persistent
sessions, checkpoints, forks, volumes, tools, desktops, recordings,
profiles, live view, exposed ports, egress proxies, static egress and
address rules.

### 3. Guards that came first

- **Verified email** to start a session (#9187).
- **The hard stop** (#9168): a Free account suspended for a used-up
  allowance has its sessions stopped by apid's sandbox pass.

### 4. Rollout

The limits ship dark: the `agents` capability stays unreleased until the
owner turns it on. Opening is `gregalectl flags default --key agents` to
on. The flag takes plan rules, so `plan = free` can be denied alone if
Free sessions crowd the agent nodes.

## Consequences

- **Sandbox use can suspend a Free account's apps.** Both draw on the same
  20 GB-hours. The usage page and `gregale usage` show the sandbox line.
- **No workspace export on Free.** Export saves a workspace snapshot, and
  Free stores none; files still read and write one at a time.
- **Presets backed by an image** (code-interpreter, and ubuntu where it is
  not a base) are refused on Free with the image-cache limit.
- **A resume asked before a downgrade to Free is now claimed** and
  returned to paused by agentd's existing guard, instead of never being
  claimed.
- **Capacity.** An agent node admits about 60 sessions; Free sessions queue
  behind the same admission as paid ones. There is no Free-only fleet cap:
  the plan rule on the flag is the lever, and a fleet cap is follow-up work
  if the queue shows it.
- **The financial model** has no line for Free sandbox compute. It costs
  what a Free app's 20 GB-hours already cost, since the allowance is
  shared; the model needs the line before general availability.

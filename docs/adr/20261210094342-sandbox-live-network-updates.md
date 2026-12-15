# ADR-20261210094342 · Changing a running sandbox's network policy

- **Status:** proposed (owner decisions, 2026-12-10: first item "Runtime policy update", open connections "Cut them", widening "Yes, within account")
- **Date:** 2026-12-10
- **Amends (when accepted):**
  - ADR-20261117091026 §2: a session's effective policy is no longer fixed at admission. `PATCH /v1/sandboxes/{id}/network` replaces it while the session lives, still inside the account's policy.
  - ADR-20261208174206 §1 and §6: a session's brokered credentials can be replaced while it runs, and vmmd re-registers the broker and reinstalls the guest's trust.
- **Builds on:** ADR-20261112121456 (web mode, DNS-gated egress), ADR-373 (pinned DNS and timed `egress_resolved` grants), ADR-20261117185346 §4 (`agentproxyd` registrations), ADR-20261122132055 (persistent sessions, pause, resume, reattach).

## Context

Customers set a session's network when they create it. After that, nothing can change it. Every other agent sandbox lets a running sandbox change its egress rules: E2B (`PUT /sandboxes/{id}/network`), Vercel (`updateNetworkPolicy`, injection rules included), Daytona (`update_network_settings`) and Cloudflare (`setOutboundHandler`).

The common pattern is in phases:

1. Give the sandbox a GitHub token and the registries while it clones and installs.
2. Take the token away, and narrow the network, before running the code it fetched or before handing the sandbox to a model.

On Gregale the only way to do step 2 today is to start a second session, which loses the workspace and the warm process state.

## Decision

### 1. The API

`PATCH /v1/sandboxes/{id}/network`, scope `sandboxes:write` (like other session changes), with either field or both:

```json
{
  "network": {"allow": ["github.com", "pypi.org"], "deny": ["evil.example"]},
  "credentials": [
    {"env": "GITHUB_TOKEN", "hosts": ["github.com", "api.github.com"], "secret": {"group": "ci", "key": "GITHUB_TOKEN"}}
  ]
}
```

- **`network`** replaces the session's own `allow` and `deny`. The effective policy is computed exactly as at create (ADR-20261117091026 §2):
  - the account's `deny` is added;
  - `allow` must fall under the account's `allow` rules when there are any;
  - an empty `allow` takes the account's.

  So a live change may **widen** the session as far as the account policy, and never past it (owner decision). Rules apply to `web` mode only, as at create.
- **`credentials`** replaces the whole list. apid never holds the sealed values, so it cannot edit them one at a time.
  - `[]` removes every credential.
  - A new list gets a new credential set, a new broker CA and new placeholders, which the response returns.
  - The admission rules of ADR-20261208174206 apply unchanged: modes, host checks, secret groups, model-chosen limits and size.
- **Omitted fields stay as they are.** When only `credentials` is given, new credential hosts join a non-empty `allow` list, as at create. When the `allow` list names a host of a replaced credential that no new credential keeps, a credentials-only change is refused with 400. apid cannot tell a rule create joined in for the credential from one the caller wrote, so it neither keeps the host open nor drops the rule; the caller sends `network.allow` with the credentials.
- **What cannot change:** `network.mode` and `network.egress_proxy`. They decide how the VM's network is built, and changing them needs a new session. Sending them is a validation error.
- **Every change is logged** in the audit log as `sandbox.network.updated`: who made it, the new revision, rule counts, and credential variable names and hosts. Values are never logged.

### 2. What the answer waits for

The response says when the change took effect:

| Session state | Answer |
|---|---|
| `ready`, `frozen`, `starting`, `resuming` | Waits until the VM runs the change, then 200 with `applied: "live"`. |
| `queued`, `paused` | 200 with `applied: "next_start"` straight away: no VM runs, and the next start reads the row. |
| `pausing` | Waits like a live session. If it pauses first, the answer is `next_start`. |
| ended | 409 `conflict`. |

- **Bounded wait.** apid waits at most `SandboxNetworkUpdateWaitSec` (20 s). Past that, it answers 504 `sandbox_network_update_pending`. The change stays recorded: the VM applies it, or agentd closes the session (§4).
- **Older nodes are refused before anything changes.** A `ready` or `frozen` session whose node did not announce live updates gets 409 `sandbox_network_update_unsupported`, with the row untouched. Such sessions started before vmmd, schedd and agentd carried this ADR.

### 3. Transport

**apid.** It writes the new policy (and credentials) on the session row and increments `sandbox_sessions.network_revision` in the same statement, then nudges agentd (`NotifySandboxSessionRequest`).

**agentd.** The lease renewal returns `network_revision`.

- A held session that is ready and has no update in flight sends a new `network` frame when the revision is past the one its VM applied. The frame carries:
  - `revision`;
  - `egress_allow` and `egress_deny`;
  - `credentials_sealed` and `credentials_set`, which are always sent: an empty set means none.
- One update is in flight per session. A later revision waits for the earlier one's answer.
- When vmmd answers `network_applied{revision}`, agentd records `network_applied_revision` under the session's lease. It only ever goes up.

**On every boot, resume or reattach**, agentd records what the VM runs:

- A new or resumed VM booted from the row as it was when the session was claimed, so it runs `network_revision` as of the claim.
- A reattached VM still runs what it last applied (the row's `network_applied_revision`).

The renewal then catches up any later revision. This also covers a change made while a session was starting.

**schedd** relays the frame and the answer, as it relays forks.

**vmmd** announces `booted.network_update`. agentd records it on the row (`network_live_update`), and apid checks it (§2).

vmmd also announces `booted.credentials_update`: the VM is registered with the agent egress gateway, so an update can give it brokered credentials. agentd records it (`network_credentials_update`). apid refuses with 409 `sandbox_network_update_unsupported` a change that gives credentials to a running session without it, and the row's write checks it again. Both flags are reset when the session next starts, and they hold only under the lease that recorded them (`network_live_lease`), so an agentd that claims the session without recording them (release N-1) never inherits them. agentd records them before it marks the session ready or resumed, so a change made as soon as the session is ready is not refused as unsupported. A `pausing` session counts as running, because a refused pause leaves its VM running.

### 4. Enforcement in vmmd

vmmd applies an update in this order. Every network step runs under the instance's network-policy lock.

1. **Validate** the rules as at start, and open the new credentials as at start (`openSandboxCredentials`), before changing anything. A credential set that cannot be opened refuses the whole update.
2. **Swap the domain policy** on the instance. The DNS grant (`AllowResolvedEgressNamed`) checks it on the next lookup.
3. **Revoke addresses.** vmmd now records which names granted each address of a web-mode session.
   - An address none of whose names the new policy allows leaves the `egress_resolved` sets at once, rather than at its TTL.
   - An address that an allowed name also resolved to stays. The DNS gate already works that way when a session is created.
4. **Cut open connections.** Owner decision: open connections are cut, not left to finish.
   - vmmd deletes the conntrack entries in the VM's namespace for every revoked address.
   - It does the same for every address granted to a host of a credential that changed or was removed, so a kept-alive connection cannot keep using the old value.
   - The next packet of such a flow is a new flow to an address the guest was not granted, and the DNS gate drops it.
5. **Re-register the broker.** vmmd registers the VM with `agentproxyd` again, with the new broker or none.
   - A registration replaces the last one whole (ADR-20261117185346 §4).
   - Renewals carry the new broker from then on.
6. **Reinstall the guest's trust** when there are new credentials. vmmd thaws a frozen VM first, then runs `egress_trust` with the new CA and placeholders.
   - The op replaces the platform environment, so later commands see the new placeholders.
   - The new CA is added beside the old one, whose key is gone.
   - When every credential is removed, the guest is not touched: the old placeholders no longer reach any broker.
7. **Answer** `network_applied{revision}`, or `network_applied{revision, error}`.

**Fails closed.** A session never runs on wider access than its row says:

- vmmd answers with an error;
- no answer comes within `SandboxNetworkApplyTimeoutSec` (30 s), for example from a schedd that dropped the frame;
- the node did not announce live updates, but the session's revision moved while it booted.

vmmd runs an update to the end even when the stream that sent it drops, and answers a revision it already applied without redoing it, so a persistent session that reattaches and gets the revision again keeps running. An update that fails part way leaves the VM between two policies. vmmd marks the instance and refuses every later update to it, so a retry of the same revision cannot find its state half changed and skip the steps that failed.

In each case agentd closes the session `failed`, outcome `network_update_failed`. The workspace of a persistent session survives as on any failure.

### 5. Limits (`pkg/api/limits.go`)

| Limit | Value |
|---|---:|
| `SandboxNetworkUpdateWaitSec` | 20 s |
| `SandboxNetworkApplyTimeoutSec` | 30 s |

Rule and credential limits are those of create (`SandboxEgressRulesMax`, `SandboxCredentialsMax`, `SandboxCredentialsSealedPlainMaxBytes`).

### 6. Surfaces

- **API:** `PATCH /v1/sandboxes/{id}/network`.
  - `GET /v1/sandboxes/{id}/egress` also returns `revision` and `applied_revision`.
  - `GET /v1/sandboxes/{id}` shows the session's current `network` and `credentials`.
- **CLI:** `gregale sandbox session network <id>` with:
  - `--allow` / `--deny` (repeatable; `--clear-rules` for none);
  - `--credential ENV=GROUP/KEY@host,host` and `--clear-credentials`;
  - `--json`.
- **Go client** (`pkg/api`) and the TypeScript and Python SDKs (`updateNetwork` / `update_network`).

### 7. Rollout

- **Expand-only migration:** `network_revision`, `network_applied_revision` and `network_live_update` on `sandbox_sessions`, with defaults.
- **Order:**
  1. vmmd, then schedd, then agentd carry the frame and the answer.
  2. apid accepts the route behind `FAAS_SANDBOX_NETWORK_UPDATE` (default off), and turns it on only after that release.
- **Before the switch:** a metal check of narrowing a live web session. A host reachable before the change must be refused after it, and an open connection to it must stop.

## Consequences

- A session's policy now has a history. The audit log keeps it, and the domain log keeps what was reached under each revision, in time order.
- Cutting goes by address. A narrowed name that shares an address with an allowed one (one CDN edge) stays reachable on that address, as with a policy set at create.
- An agent that holds an old placeholder after a credential change gets it sent as is: the broker no longer swaps it.
- A browser or desktop session's Chromium pins the broker CA it was started with. After a credential change, a brokered host fails TLS in that browser until the browser restarts. Commands, curl and SDKs read the bundle on each connection and are not affected.

## Rejected alternatives

- **Narrow-only changes.** Rejected by the owner: setting up first and then opening the session further is common, and the account policy is the ceiling either way.
- **Letting open connections finish.** Rejected by the owner: a removed token would keep working on a kept-alive connection.
- **Flushing every grant on a change.** Simpler, but it would also cut connections to hosts that are still allowed and make the guest resolve everything again.
- **Editing one credential at a time.** apid cannot open the sealed set, and keeping values outside the seal is what ADR-20261208174206 forbids.
- **Changing `network.mode` live.** Registries and web modes build different resolvers and namespaces, so the change is a new session.

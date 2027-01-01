# ADR-20261224160000 · A code run may reach the hosts it names

- **Status:** accepted for a dark rollout (owner, 2026-12-24: do the internet allowlist before the release). Opening it in production is a separate owner decision, after the native check below.
- **Date:** 2026-12-24
- **Amends:** ADR-171 (network boundary: enabling outbound connectivity needs a follow-up ADR with an explicit allowlist contract).
- **Builds on:** ADR-20261112121456 (sandbox `web` egress), ADR-20261117091026 (domain policy), ADR-361, ADR-371 and ADR-373 (default-deny egress, flow log, DNS gating), ADR-20261117185346 (agent egress gateway).

## Context

A code run has no network. Its one way out is a managed integration
(ADR-989, ADR-990), which needs an outbound gateway integration set up first.
Common short jobs need less than that: fetch a public file, call one API with
nothing secret. Callers who need it today must use a sandbox session.

Untrusted code with open internet access can send its input anywhere. So the
contract has to be a list of hosts the caller names, never "the internet".

## Decision

### 1. The contract

- `network: {"mode": "allowlist", "allow": ["api.example.com"]}`.
- `none` stays the default and keeps its meaning: loopback only.
- `allow` holds 1 to `ExecutionNetworkAllowMax` (20) lowercase public domain names. A name matches itself and every name below it, as sandbox rules do. Addresses, ranges, ports and wildcards are refused.
- An allowed host is reached on TCP 80 and 443 only.
- Paid plans only: Free has no web egress (`SandboxWebDistinctDomains[Free] = 0`).
- The list is on the run's row and in its response, so a caller can see what a run could reach.

### 2. The path: a sandbox session's `web` egress

An allowlist run boots with the network a `web` sandbox session gets, and the
run's list as that session's `allow` policy. It inherits what is built and
tested there:

- the resolver for public names only, the blocklist and DNS-gated egress: an address opens only when an allowed name resolved to it;
- the deny ranges, ports 80 and 443, the plan's connection rates, the flow log and the abuse hold;
- the guest MAC guard, and no bridge service, database or private address;
- the node's egress route: the agent gateway where a fleet has one, else the node's address where the operator allowed it (`FAAS_SANDBOX_WEB_NODE_EGRESS`), else the wake is refused.

**A refused name is never looked up.** The queried name reaches whoever runs the
domain, so a forwarded lookup is itself a way out. The resolver asks vmmd before
it forwards (ADR-20261117091026 §3, amended the same day).

**What the list does not stop:** data sent to an allowed host. A host that
accepts writes from anyone, such as a public paste or object store, is a way out
that the caller opened.

### 3. It cold boots

Templates are captured without a network device, and Firecracker cannot add one
on restore. So an allowlist run never uses a template: vmmd refuses a snapshot
with a list, and schedd sends none. Such a run pays a cold boot. Networked
templates can follow if the use justifies them. (Amendment 1 adds them.)

### 4. Fails closed across versions

- schedd sends the list to vmmd (`RestoreExecutionRequest.egress_allow`). A vmmd that applied it says so (`egress_applied`). Without that answer schedd destroys the VM before the caller's code reaches it, and the run fails as a platform failure.
- The guest request carries `network_mode: allowlist`. A guest from before it refuses the request.
- The resolver change must be on every node before the switch is turned on; nothing else reports an old resolver.

### 5. What is recorded

A run can end between two flow-log polls. So when an allowlist run ends, vmmd
writes one log line (`execution egress`) with the account, the run and each
domain it was granted or refused. With the flow log, that maps an abuse report
to a run.

## Rollout

1. **PR 1:** this ADR, the vmmd and schedd transport. Nothing can ask for it yet.
2. **PR 2:** the request, the `executions` column, `FAAS_EXECUTION_NETWORK_ALLOWLIST_ENABLED` on apid (off), the capabilities answer, the CLI, the operator docs and the native check: a real guest reaches a named host and nothing else.
3. **Before the switch is on:** the native check passes on the release's guest, all units are released, and the owner decides.

## Consequences

- Runs share the node's egress address with web sandboxes, and on a node that also runs apps, with those apps. The controls above bound the abuse; the agent gateway separates the addresses.
- An allowlist run starts slower than a templated one.

## Rejected alternatives

- **An HTTPS proxy over the managed-integration relay.** The guest would stay without a network device and keep its templates. But the traffic would leave from the control plane's address, which also serves the API, and each client library would need proxy support.
- **Mode `web` without a list.** It would make every run an open client on the internet, which is what a sandbox session is for.
- **Address ranges and ports.** Names cover the use cases, and ranges need the platform deny-set checks sandboxes do at admission. They can be added later.

## Amendment 1 (2026-12-26): networked templates

An allowlist run paid a full cold boot (§3) while a plain run of the same shape
restored a template. The owner asked for faster starts on 2026-12-26.

**Decision.** A node may capture a second template of a shape, from a guest with
a network device. Allowlist runs restore only that one and plain runs only the
networkless one.

1. **Capture.** The guest boots like an allowlist run whose only name is also
   denied, and deny wins, so it reaches nothing. Like every
   template it holds no caller byte (ADR-171). Its fixed address and MAC are the
   ones every guest has (ADR-009).
2. **Restore.** Each run gets its own namespace, and its own names are the policy
   there before the guest resumes. Nothing of the policy is in the snapshot. The
   resume hook reseeds entropy, sets the clock and matches the guest's IPv6 to
   the node's, as for a sandbox session.
3. **Never mixed.** schedd, the vmmd request and vmmd's manager each refuse a
   snapshot whose network device does not match the run, so a plain run still
   has no network device.
4. **Catalog.** A networked template is catalog format 3: format 2's bundle, from
   the other machine. An older release reads such a row as valid and never
   selects it. No migration.
5. **Off by default.** `faas_execution_networked_template_shapes` lists the
   shapes. It is its own setting because an older schedd refuses to start on a
   shape field it does not know. Each shape costs one memory file per node.
6. **Fallback.** A missing, retired or failed template cold boots (ADR-005). A
   vmmd from before this amendment refuses names with a snapshot before it
   starts anything; schedd then asks again without one. The Run's `start_path`
   is what vmmd did, so each of these reads `cold_boot`.
7. **Not under native process recovery.** Its durable flight and capture records
   describe a networkless guest and their readers are pinned. vmmd refuses the
   capture there and those runs cold boot. Production does not use that profile.

**Rollback.** An older schedd may retire a node's networked templates, because it
sees another row of the same shape. A retired identity is not captured again, so
after rolling forward these runs cold boot until a release changes the runtime.

**Before a shape is set in production:** `TestSourceNetworkAllowlistMetal` passes
on the release: runs restored from one networked template reach their own names
and nothing else.

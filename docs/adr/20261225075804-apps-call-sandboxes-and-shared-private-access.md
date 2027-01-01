# ADR-20261225075804: Apps call sandboxes; private access for organizations and tenants

- **Status:** proposed (owner decisions 2026-12-25)
- **Amends:** [ADR-20261223130000](20261223130000-sandbox-private-calls.md)
- **Related:** ADR-576 (service addresses), ADR-226 (platform tenants), ADR-202610171901 (organization app access)

## Context

A sandbox can call internal apps, and sandboxes of a group reach each other.
Three gaps are left. An app cannot reach a server in a sandbox without a public
port. A session cannot name an organization's app. A platform tenant's session
cannot call apps at all.

Owner decisions:

1. App to sandbox needs both sides, as sandbox to app does.
2. It carries any TCP port, not only HTTP.
3. A paused session is not resumed by a connection.
4. An app opens itself to tenants' sandboxes with a setting of its own.

## Decision

### 1. Apps connect to sandboxes

`private.callers` on a session lists apps and environments (production when
omitted). An app lists in `sandbox_target_environments` the environments whose
code may connect to sandboxes. Both are needed. The app connects to
`<session id>.sandbox.internal`.

- **Address.** Each caller of a session gets an index in the service address
  block (198.19.0.0/16, ADR-576), unique for the app. Nothing changes in a
  guest, in nftables or in vmmd: the host already sends that block to the
  service TCP proxy in gatewayd-internal.
- **Split of the block.** Sessions take indices 32768 to 65534 and apps 1 to
  32767. An app that already holds a higher index keeps it, and sessions skip
  it. An app's session addresses are handed out in turn, so a client that kept
  an old address does not soon reach another session.
- **Names.** Service DNS answers the name only for an app both sides let in.
  Anything else under `sandbox.internal` does not exist, so an app cannot
  learn which sessions there are.
- **Connection.** The proxy names the calling instance by its source address,
  reads its deployment's environment, and checks both sides again. It then uses
  `port_connect` on the session's node, as a group's connections do. A session
  that is not `ready` or `frozen`, or whose machine has stopped renewing its
  lease, is refused. One past its end no longer has a name.
- **Ports.** All but 25, 53, 465 and 587, and 443, 10080 and 10081, which the
  service address block gives to the HTTP service proxy.
- **Caller identity.** The session sees a TCP connection and no caller.

### 2. Platform tenants

A tenant's session may use `private.apps` and `private.callers`. The apps must
be in the account that has the tenant.

- An app accepts them only for environments in
  `tenant_sandbox_caller_environments`. `sandbox_caller_environments` does not
  cover them, so an app open to the account's own sandboxes stays closed.
- The gateway sets `X-Faas-Platform-Tenant-Id` from the session's row and
  removes any the guest sent. The app can use it to choose the tenant's data.
- A suspended tenant's sessions lose access.
- Such a session has the protection of any session with app access: using it
  needs app read access, so a sandbox-only key cannot reach an app through it.
- What it saves is protected too. A snapshot or a profile records the tenant
  whose session saved it: that tenant's sessions and the account's own can use
  it, another tenant's cannot. A profile that also holds a protected save of
  the account's own, or of another tenant, is the account's own from then on.

### 3. Organizations

`private.apps` and `private.callers` may name a company organization's app that
the caller can read. App names are unique on the platform, so the request does
not change.

- Only the person reaches one: a browser session or the key of an interactive
  sign-in, as for every organization resource. Another API key does not.
- The gateway checks the session owner's membership and role on every request
  and every connection. Leaving the organization, or losing the role, ends
  access at the next one. An open TCP connection lasts until it closes.
- Suspending the account that holds the app ends the calls to it, as suspending
  the session's own account does.

### 4. Limits

In `pkg/api/limits.go`: 20 callers per session, 512 connections from one app to
sessions on a node, and 256 into one session from a node, from apps and other
sessions together. An app's connections also count toward its account's private
TCP limit on the node (`ServiceTCPSessionsPerAccount`), which bounds an account
with many apps.

### 5. Rollout

Three switches on apid gate new sessions, all off:
`FAAS_SANDBOX_PRIVATE_CALLERS`, `FAAS_SANDBOX_PRIVATE_ORG_APPS` and
`FAAS_SANDBOX_PRIVATE_TENANTS`. They go on only once every node's
gatewayd-internal carries this release. An older one refuses the calls. App to
sandbox also needs `service_tcp_dns` on the node, as private TCP between apps
does.

## Alternatives

- **An address block of its own.** Needs a new accept rule in every namespace
  and a new host rule, and does nothing for instances that already run.
- **One address per session for all apps.** Organizations' apps live in
  different accounts, so the index would have to be unique platform-wide.
- **HTTP only, through the service proxy.** Does not carry databases, and
  needs a name in the path or the Host header.
- **One setting for the account's and the tenants' sandboxes.** Adding tenants
  later would open every app that already takes sandbox calls.

## Consequences

- An app instance that started before its node had service addresses cannot
  resolve a session's name until it restarts.
- HTTPS on 443 to a session does not work; another port does.

## Amendment 1 (2026-12-31): calls fail when the session's machine disappears

A test with the session on another machine (`TestMetalSandboxHost`, run with
`FAAS_TEST_SANDBOX_HOST`) showed that calls hang when that machine drops off
the network. It sends no reset, and the gateways' connections to nodes had no
limit of their own, so a call waited for TCP to give up, about 15 minutes.

Both gateways now open connections to other machines with `wire.DialNode`.
Linux ends such a connection when nothing it sent is acknowledged for 10
seconds (`TCP_USER_TIMEOUT`, as uploads to object storage already do). A quiet
connection is probed after 5 seconds and then every 2, so a call that only
waits for an answer ends after about 11 seconds, and one lost probe ends
nothing. An attempt to reconnect takes at most 5 seconds, and attempts are at
most about 5 seconds apart. A forward that finds forwardd's connection dead
may then wait for one attempt to reach vmmd, about 16 seconds in all. Apps' HTTP, TCP and UDP traffic between machines shares these
connections, so a network loss of more than 10 seconds ends its requests in
flight too; before, they resumed if the network came back.

Only the calling side changes, so nodes can be updated in any order. gRPC
keepalive was not used: vmmd would have to allow the pings first, or it closes
the connection.

## Amendment 2 (2026-12-31): an account flag

The switches of §5, and the two of ADR-20261223130000 §5, turn private
networking on for every account at once. A create with `private.apps`,
`private.callers` or `private.group` now also needs the account's
`sandbox-private-networking` flag (internal, under `agents`, off by default),
so the owner account can try it first.

- One flag covers all three. They ship together, and the switches still turn
  each off alone.
- The flag is decided for the request, so a rule may name an organization. It
  is asked about the account that creates the session. An app's owner still
  agrees through the app's own setting.
- Without it, create answers the same 422 `sandbox_private_disabled`, and
  `GET /v1/capabilities` hides the capability while the flag or all three
  switches are off.
- Like the switches, it gates new sessions. One that already has private
  access keeps it until it ends.
- Connectors (ADR-20261226073706) keep only their own switch.

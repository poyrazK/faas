# ADR-20261223130000: Sandboxes call internal apps and each other privately

- **Status:** proposed
- **Date:** 2026-12-23
- **Related:** ADR-20261027090013 (sandbox sessions), ADR-206 (caller
  assertions), ADR-196 (wake on demand), ADR-20261207161113 (Docker in
  sandboxes, the vsock relay this copies), ADR-20261210094342 (live network
  updates)

## Context

Apps in an account call each other by name (`internal-services`). A sandbox
session cannot: its firewall refuses every bridge service, and web mode
refuses `.internal` and `.svc.gregale` names. An agent that needs an internal
app has to use its public URL, and two sessions that need each other have to
use preview URLs or public TCP ports.

Sandboxes run untrusted code as root. An internal app accepts calls from any
app in its account unless it sets an allowed-callers policy, so letting
sandboxes onto the service mesh as they are would open every internal app to
whoever holds a sandbox key.

Owner decisions, 2026-12-23:

1. Sandbox to app: both sides agree. The session names the apps, and each app
   turns sandbox calls on.
2. Any environment, named explicitly. No name means production. The app turns
   sandbox calls on per environment, so production is closed until opened.
3. Sandbox to sandbox: a named group, any TCP port, `<name>.sandbox.internal`,
   across nodes.
4. Every plan, behind switches that start off.

## Decision

### 1. API

`POST /v1/sandboxes` takes `private`:

```json
{"private": {
  "apps":  [{"app": "orders", "environment": "staging"}],
  "group": "build-42",
  "name":  "db"
}}
```

- `apps` needs a caller that may read the account's apps, as `cli_app` does,
  and refuses sessions of a platform tenant.
- `group` and `name` go together. A name is unique among a group's sessions
  that have not ended.
- It is independent of `network.mode` and works with `none`.
- A fork or a start from a checkpoint gets none of its source's private
  access: the platform finds access by session, never in guest memory.

An app takes `sandbox_caller_environments`, a list of environments whose
deployments accept sandbox calls. Empty, the default, accepts none. It is one
list for the whole app, not an environment's setting: a `PATCH` with
`?environment=` refuses it, and a promotion never changes it.

### 2. Data path

No firewall, bridge or tap rule changes. The session's VM stays as isolated as
today, and the path is a guest-initiated vsock stream, as for the Docker Hub
cache:

```
process -> 198.19.0.0/16 (guest-local) -> guest-init -> vsock 1045
        -> vmmd -> unix socket -> gatewayd-internal -> app | peer session
```

- **Names.** A production app is `<app>.internal`, another environment
  `<app>.<environment>.internal`, a peer `<name>.sandbox.internal`; so a
  session cannot name an environment called `sandbox`, nor `pr-preview`. vmmd
  gives guest-init the session's names (`private_start`). It answers DNS for
  those, and for `*.sandbox.internal` in a group, with an address from
  198.19.0.0/16 (RFC 2544, never routed), one per name. Every other query goes
  to the resolver the session already had; if none answers, an `.internal`
  name does not exist, because musl retries any other failure until its
  timeout. A peer's address says nothing
  about whether the peer exists; the platform decides at connect.
- **Resolver file.** guest-init covers `/etc/resolv.conf` with a bind mount
  and leaves the file itself alone, so a disk that later boots without the
  relay keeps its own.
- **Boot commands.** A cold boot that runs template commands reads the names
  from `/etc/faas/sandbox-private.json` on drive1 and removes it, because
  `private_start` comes only after them.
- **Ports.** The range is local to the guest. A `sk_lookup` BPF program sends
  a connection to any port in it to guest-init's one socket, which reads the
  name and port from the address dialled. The socket is plain TCP: a sockmap
  refuses Go's default MPTCP listener. This needs no iptables, so it works in
  customer images and from Docker containers. `TestMetalSandboxPrivateCalls`
  covers both, and pause and resume, on guest kernels 6.18.69 and 6.1.155.
- **Identity.** vmmd writes the session id, account, instance and its own node
  from the VM's lease ahead of the guest's bytes. The guest sends only a name and a port.
- **Socket.** gatewayd-internal accepts only root (vmmd) on the socket, by
  SO_PEERCRED.

### 3. Authorization, on every connection and every HTTP request

gatewayd-internal reads the session row and refuses unless the session is live
on this node under that instance and its account is active.

- **App:** the session's grant names the app and environment, the app is in
  the same account and not deleted, `sandbox_caller_environments` lists the
  environment, and the port is 80 or 10081 (the service proxy's). The call goes
  to a deployment of that environment by traffic weight, the session's id
  keeping it on one side of a split. The call then takes the service proxy's own admission, wake and
  forwarding. A grant is read again for each request on a kept connection, so
  turning an app's setting off stops the next request.
- **Caller headers:** the app sees `X-Faas-Caller-Sandbox` with the session id
  and no caller-app assertion, so a sandbox can never pass for an app. Any
  caller header the guest sends is removed.
- `allowed_service_callers` lists apps. It neither admits nor refuses a
  sandbox.
- **Peer:** both sessions are in the same group of the same account and the
  target is `ready` or `frozen`. A target that may call apps is reachable
  only from sessions that may too, so a group cannot lend that access. The connection is a `port_connect` call to
  the target's node. A paused target is refused, not resumed.

### 4. Limits

In `pkg/api/limits.go`: apps per session, sessions per group, and open private
connections per session, into one session from a node, and per account on a
node. Every request reads the database, so a session's requests to apps have a
rate (429 past it), and a gateway runs only a few of these checks at once: they
share its connection pool with public traffic.

### 5. Rollout

`FAAS_SANDBOX_PRIVATE_APPS` and `FAAS_SANDBOX_PRIVATE_GROUPS` on apid gate new
sessions. They go on only once every node's vmmd, schedd, agentd and
gatewayd-internal carry this release.

## Alternatives

- **Open the bridge's service ports to sandboxes.** The mesh names callers by
  address and every step assumes an app. It also puts root-in-guest code on
  the bridge, and does nothing for `none` sessions.
- **Rules between VMs for groups.** Needs per-pair nftables state on every
  node and a cross-node route, updated as sessions come and go. A mistake
  there breaks tenant isolation.
- **A caller identity as the linked app.** The target could not tell agent
  code from its own app.

## Consequences

- UDP and ICMP between sessions do not work, and HTTPS to `<app>.internal` is
  not offered in this version.
- A connection ends when either session pauses or moves.
- guest-init takes over the guest's `/etc/resolv.conf` in sessions with
  private access.
- Firecracker's vsock tells the host nothing about a half-closed stream, so a
  half-close ends the whole connection.

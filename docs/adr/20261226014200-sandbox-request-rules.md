# ADR-20261226014200 · Request rules for a sandbox's outbound HTTPS

- **Status:** proposed (owner decisions, 2026-12-26: rules Gregale runs first, forwarding to the customer's own endpoint second; only hosts a rule names are decrypted)
- **Date:** 2026-12-26
- **Amends (when accepted):**
  - ADR-20261208174206 §2 and §6: the egress proxy also terminates TLS for hosts a request rule names, with or without a credential, and the sealed blob can carry rules.
  - ADR-20261210094342 §1: replacing a running session's credentials keeps its rules.
- **Builds on:** ADR-20261117185346 (agent egress gateway), ADR-20261117091026 (domain rules).
- **Not to be confused with:** ADR-20261214102716, which controls the requests of a sandbox's *browser* from inside the guest. These rules hold for every program in the VM and are enforced outside it.

## Context

A session's network policy decides which domains it reaches. It cannot say what the session may do there. A customer who lets an agent read `api.github.com` also lets it delete repositories, if its token can.

The egress proxy already terminates TLS for hosts that have a brokered credential, with a CA made for that session and limited to those hosts. Rules can run at the same point.

## Decision

### 1. The API

`network.request_rules` on `POST /v1/sandboxes`, in `web` and `registries` mode:

```json
{"network": {"mode": "web", "request_rules": [
  {"hosts": ["api.github.com"], "methods": ["GET", "HEAD"], "action": "allow", "set_headers": {"X-Agent": "ci"}},
  {"hosts": ["api.github.com"], "path": "/repos/acme/*/issues", "methods": ["POST"], "action": "allow"},
  {"hosts": ["api.github.com"], "action": "block"}
]}}
```

- **Order.** The first rule that matches a request decides. A request to a named host that no rule matches is allowed, so a list ending in a bare `block` is an allowlist.
- **`hosts`** takes the forms credentials take: a name, or `*.` and a name.
- **`methods`** empty means any. **`path`** empty means any; otherwise it must match the whole path. `*` stands for one segment and a final `/**` for everything below.
- **`set_headers`**, on `allow` only, replaces the request's headers of those names. Values are shown back by the API, so a secret belongs in `credentials`. Headers that frame the request or name its host are refused.
- **Matching is on the path as the server would read it.** A request whose path holds an encoded slash or backslash, a dot segment or an empty segment is refused on a host with a path rule: servers disagree on what those mean, and a rule must not be sidestepped by spelling.
- Limits: `SandboxRequestRulesMax` rules a session (0/20/50/100 by plan), and the credential limits for hosts and header names.

A blocked request gets 403 from Gregale with `Gregale-Request-Rule: <index, from 0>` and a problem body, code `sandbox_request_blocked`.

### 2. What is decrypted

Only connections to a host that a rule or a brokered credential names. Every other connection passes through encrypted, as before. The session's CA is limited by name constraints to those same hosts.

- A named host joins the session's `allow` list and must fit the account's policy, as credential hosts do.
- Port 80 to a named host goes through the same rules. Otherwise `http://` would be the way round. Credentials are still never put on port 80.
- A client that pins certificates or ignores the system's trust store fails its handshake to a named host. That is the cost of a rule, and the docs say so.
- A request whose `Host` differs from the connection's name is refused, as for credentials. A connection upgraded to WebSocket is judged by its first request.

### 3. Transport

Rules travel in the blob apid seals with the session's credentials, so the row, forks, resumes and live updates carry them without new wiring. apid also keeps the rules readable in `sandbox_sessions.network_request_rules`, for the API's answer and to seal them again when a live update replaces the credentials.

`PATCH /v1/sandboxes/{id}/network` takes `request_rules` too. apid cannot reopen sealed values, so a session that has credentials must send `credentials` with new rules.

### 4. Failing closed

A component that does not know rules must not run a session as if it had none.

- **vmmd.** A blob with rules puts everything under `v2` and leaves the old fields empty. An older vmmd finds no credentials and refuses the session.
- **agentproxyd.** The registration answers how many rules it holds. vmmd drops the registration and fails the boot unless the number is right, as it does for credentials.
- **A node without an egress proxy** refuses the session, as for credentials.
- `FAAS_SANDBOX_REQUEST_RULES` on apid stays off until every node and gateway runs this.

### 5. Second slice: the customer's own endpoint

A rule with `"action": "forward"` and an HTTPS URL will send matching requests to a service the customer runs, which answers in the destination's place. It needs its own signing, timeout and failure rules, so it is not part of this change. The API refuses the action until then.

## Consequences

- The gateway parses HTTP for more connections. The broker's stream and connection caps apply unchanged.
- Rules cover ports 80 and 443. A session given another port of a host by an address rule reaches that port without them.
- The proxy knows a connection by the name in its TLS hello, or the first `Host` on port 80. A CDN that serves one site under another's name could still be reached that way, if the session may open that other name. Pair rules with an `allow` list.
- A rule is not a data-loss control: an allowed host can still be sent anything the rule lets through.

## Rejected

- **Decrypting every host of a session with rules.** It breaks pinned clients everywhere and shows Gregale traffic no rule asks about.
- **Blocking what no rule matches.** One header rule would then cut off the rest of the host.
- **Running the customer's code at the proxy.** The proxy carries every tenant's traffic.

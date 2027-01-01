# ADR-20261224140700 · IP allowlists on sandbox previews and TCP ports

- **Status:** accepted (owner decisions, 2026-12-24: the list is an extra check on both private and public ports; set per port, with an account default; it covers preview links, live views, desktops and public TCP ports; all paid plans, at most 8, 16 and 64 ranges a port). Off until the operator turns it on (§6).
- **Date:** 2026-12-24
- **Amends:** ADR-20261027090013 §11 (exposed ports and previews) and its item 17 (public TCP ports).
- **Builds on:** ADR-118 (the same check for apps), ADR-20261128180713 §1 (live view links), ADR-20261124075005 (desktop views).

## Context

A sandbox port is reached in one of three ways:

- a private preview, which needs a preview token;
- a public preview, which answers anyone;
- a public TCP port, which accepts anyone whatever the preview's visibility.

A preview token travels in a URL, so it leaks through chat, logs and browser history, and it then works from anywhere until it expires. A public preview or TCP port has no protection at all beyond an address that is hard to guess. Customers who show previews only to their office, or accept webhooks from one provider with published addresses, cannot say so. Apps have had this since ADR-118.

## Decision

### 1. The list

- `allowed_ips` is a list of IPv4 and IPv6 addresses and CIDR ranges on an exposed port. A bare address means that one address. An empty list, the default, restricts nothing.
- apid stores it in canonical form: ranges masked, sorted, without duplicates. It refuses a range of the whole internet (`/0`), because an empty list says that, and IPv4-mapped IPv6 forms.
- Private ranges are accepted. They match nobody on the public internet, but an installation may serve clients on its own network.
- **It adds a check and removes none.** A private port needs its token *and* an allowed address. A public port needs only an allowed address. Public previews stay on Pro and up; a list does not make a public port available on Hobby.

### 2. Where it is set

- **Per port:** `ports[].allowed_ips` when a session is created, `allowed_ips` on `POST /v1/sandboxes/{id}/ports`, and `allowed_ips` on `POST /v1/sandboxes/{id}/live` for the browser's live view port. Port views show it.
- **Left out, the port keeps the list it has.** SDK helpers expose a port again on every call, and that must not open a restricted port. `"allowed_ips": []` clears it.
- **Account default:** `GET` and `PUT /v1/sandbox-preview-policy`, `{"allowed_ips": [...]}`. The gateways check it on every port of every session *as well as* the port's own list: a client must be on both. So a port can narrow the account's list and never widen it, a change reaches live sessions, and nothing has to be compared when a port is exposed. A `PUT` without the field is refused, so a forgotten field never opens every port. It is written with the same key scopes as the account's egress policy.

### 3. Who may set it

- `SandboxPreviewAllowedIPsMax` in `pkg/api/limits.go`: Free 0, Hobby 8, Pro 16, Scale 64 ranges in one list.
- Clearing a list is always allowed. An account that moves to a smaller plan keeps its lists enforced: a plan change never opens a port.

### 4. Enforcement

The gateways enforce the list on every request or connection, from the session's cached route, so a change is in force within the cache's lifetime (5 s for previews, 2 s for TCP).

- **Previews, live views and desktops** (`pkg/gateway/sandboxpreview`): the client address is the one `gatewayd-public` pins, `gateway.TrustedClientIP`, the same one the WAF and the app allowlist use. The check runs before the token, the rate limit and any resume, so an address that is not allowed cannot wake a paused session. It answers 404, like a port that does not exist, so a scan learns nothing.
- **Public TCP ports** (`pkg/gateway/sandboxtcp`): the peer address of the connection. A refused connection is closed before the guest is dialed.
- **It fails closed.** A restricted port refuses a request whose client address is unknown, and a stored list the gateway cannot read admits nobody.
- A connection that is already open when the list changes stays open, as it does when a port is removed. Closing the port or the session ends it.

Requests with a session token (`…/tcp/{port}`, used by `port-forward`, and the data plane) are not previews and are not checked: they are authorized as the account.

### 5. IPv6

A client whose network has IPv6 usually arrives over IPv6, so a list with only the office's IPv4 address refuses it. The docs say to list both. The platform does not guess a pairing.

### 6. Rollout and skew

- Expand-only: `sandbox_ports.allowed_ips text[] NOT NULL DEFAULT '{}'` and the table `sandbox_preview_policies` (one row per account that set a list). An older apid leaves the column alone when it exposes a port again.
- **An older gateway ignores the list and serves the port to anyone.** So apid refuses a non-empty list as `sandbox_unsupported` until `FAAS_SANDBOX_PREVIEW_ALLOWLIST=1`, which is set only once `gatewayd-public` and every `gatewayd-internal` run this release. Rolling a gateway back past it needs the switch off and the stored lists reviewed first.
- The gateways always enforce stored lists, whatever the switch says. Turning it off stops new lists and opens nothing.

### 7. Surfaces

- CLI: `gregale sandbox preview policy get|set|clear` for the account's list. The CLI has no command that exposes a port, so a port's list is set through the API, the SDKs and MCP.
- SDKs: `allowedIps` / `allowed_ips` on the E2B clients' expose call and `portAllowedIps` on the Agents SDK client. They fail when the answer does not show the list, because a control plane that ignores the field leaves the port open.
- MCP: `allowed_ips` on `gregale_expose_sandbox_port`. The question before a public port names the addresses, and an answer given for one list does not carry to another.

## Rejected alternatives

- **The list replaces the token on a private port.** Everyone behind one office address or VPN would reach it, which is weaker than today.
- **403 instead of 404.** Clearer for a customer who mistyped a range, but it tells a stranger that the session and port exist.
- **One list for the whole session.** One session often serves an office-only app next to a webhook.
- **Copying the account default onto each port.** Live sessions would keep the old list, and removing an address after a leak would not take effect.

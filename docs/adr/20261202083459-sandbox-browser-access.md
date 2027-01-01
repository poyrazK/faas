# ADR-20261202083459 · Sandbox browser access: customer egress proxies, an ordinary browser, CAPTCHAs handed to a person, Playwright MCP through Gregale MCP

- **Status:** proposed (owner decisions, 2026-12-02: proxies "Paid plans + AUP", fingerprint "Ordinary browser, no evasion", CAPTCHA "Ask a human, with alert", Playwright MCP "Through Gregale MCP")
- **Date:** 2026-12-02
- **Amends (when accepted):**
  - ADR-20261027090018 §4: a customer egress proxy is open to every paid plan that accepts the AUP addendum, not only contract sellers, and it is built on the agent egress gateway's proxy.
  - ADR-20261117185346 §4: `agentproxyd` gains a chain mode.
  - ADR-20261128180713 §1: an action that lands on a challenge page says so, and the account is alerted.
  - ADR-20261112133503 §1: Playwright MCP, already in agent-base, is reachable through the management MCP server's `sandbox` toolset.
- **Builds on:** ADR-20261201180101 and the competitor comparison of 2026-12-01, ADR-20261128213000 (MCP sandbox tools, PR #8353), ADR-20261107140000 (agent approval notifications), ADR-20261201081510 (recording timeline).

## Context

Hosted browser products (Browserbase, Steel, Browserless, Kernel, Hyperbrowser) sell four things the Gregale browser lacks:

- residential or customer proxies;
- "stealth" fingerprints;
- CAPTCHA solving;
- a Playwright MCP endpoint.

Gregale's policy already rules out the evasive half:

- ADR-20261027090014 §4.4–4.5 and ADR-20261027090018 reject a Gregale-run proxy network, address rotation and CAPTCHA solving.
- The AUP forbids CAPTCHA bypass.
- Unmanaged agent traffic from Gregale's addresses caused the 2026-09-24 suspension.

What remains is what a well-behaved product can offer: customers bring their own egress, the browser looks like a normal desktop Chrome rather than an obviously broken bot, a person solves a CAPTCHA when one appears, and MCP clients drive the browser with Gregale's auth, caps and audit.

## Decision

### 1. Customer egress proxies

- **Who.** Hobby, Pro and Scale accounts. Registering a proxy records acceptance of the AUP addendum ("the proxy is yours or you are licensed to use it; Gregale's destination rules still apply; you answer for traffic leaving it"), with who accepted and when.
- **Proxy records.** `POST /v1/sandbox-egress-proxies {name, url, accept_aup: true}` registers a proxy.
  - The URL is `http://` or `https://` with optional `user:password`.
  - The URL is sealed at the source to the fleet recipient, like a browser profile's key (ADR-20261128180713 §2; registered in `pkg/sealdomain`). Only its host is stored in clear, for display.
  - `GET` lists proxies (name, host, created, accepted by). `DELETE` removes one. The URL is never returned.
  - At most `SandboxEgressProxiesMax` per account: 0/2/5/20.
- **Use.** `POST /v1/sandboxes {network: {mode: "web", egress_proxy: "<name>"}}`.
  - The SDKs and `gregale_browser` take `egress_proxy` the same way.
  - Only `web` sessions may name a proxy (`registries` sessions reach package registries only).
  - The proxy carries all of the session's port 80 and 443 traffic, browser or not: the gateway cannot tell them apart and does not try.
- **Path.** Nothing changes in the guest, and the credential never enters it.
  - agentd hands the sealed URL to the session's vmmd, which opens it with the fleet identity.
  - vmmd sends it with the VM's registration to `agentproxyd` over the agent tunnel (ADR-20261117185346 §4). WireGuard encrypts it there, and the proxy holds it only in memory for the registration's life.
  - For a registered VM with a proxy, `agentproxyd` does everything it does today first: deny ranges and ports, SNI or `Host`, blocklist, caps. Then, instead of dialing the destination, it dials the customer's proxy from the VM's agent address and sends `CONNECT <sni-or-host>:<port>`, with `Proxy-Authorization: Basic` when the URL has credentials. It continues only on a `2xx`. The proxy resolves the name itself, so geolocation follows the proxy.
  - The proxy's own address must be public IPv4 on a port other than 25, 465 or 587, checked at each dial after resolving it.
  - The connection log records `via_proxy: <host>` and the proxy's answer.
- **Fails closed.**
  - A session naming a proxy boots only where the agent egress gateway is on (`FAAS_AGENT_EGRESS_GATEWAY`) and its registration carried the proxy. Otherwise the wake fails with `egress_proxy_unavailable` and never falls back to Gregale's addresses.
  - A proxy that refuses or fails a CONNECT ends that connection (outcome `proxy_refused`, `proxy_unreachable`). There is no retry around it.
- **Unchanged:** DNS gating and per-VM rates on the node, the session's domain policy, the concurrent-connection caps, the blocklist. The proxy changes where traffic exits, not what may leave.

### 2. An ordinary browser, no evasion

- `gregale-browser` starts Chromium with a desktop Chrome user agent built from Chromium's own version (`Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/<major>.0.0.0 Safari/537.36`), not `HeadlessChrome/…`. It also drops the automation flag that sets `navigator.webdriver` (`--disable-blink-features=AutomationControlled`). Pages that refuse or degrade headless Chrome then render as they do for a person on Linux.
- Nothing else is disguised. There is no fingerprint spoofing (canvas, WebGL, fonts, timezone, plugins), no rotation of user agents or addresses, and no CAPTCHA tricks.
- The browser's identity is its source. It leaves from Gregale's agent addresses (published, with reverse DNS naming Gregale agents) or from the customer's own proxy, and every connection maps to one session in the connection log.

### 3. CAPTCHAs go to a person

- **Detection.** After every action and fetch, `gregale-browser` checks the page for a challenge:
  - Cloudflare Turnstile or interstitial, reCAPTCHA, hCaptcha, Arkose, DataDome or PerimeterX, recognized by frame origins, script origins and well-known interstitial titles;
  - it reads markers only and never interacts with the challenge.
- **Reporting.** The result carries `challenge: {kind: "captcha", provider}`. The recording timeline logs a `challenge` event. The HTTP actions API returns it as part of the result.
  - `gregale_browser` adds a line for the model: "A CAPTCHA is on the page. A person has been asked to solve it in the live view; take a snapshot later."
  - Agents still get no live link (ADR-20261128180713 §1).
- **Alert.** agentd, which records an action's end, inserts a `sandbox_browser_challenges` row for the first challenge in a session and again only after `SandboxBrowserChallengeNotifyIntervalSec` (900 s).
  - meterd's notifier, the ADR-20261107140000 pipeline, emails the account holder, or an org's owners and admins, and sends to the notification channels bound to the event.
  - The message carries the session, the page's origin, and how to open the live view: `gregale sandbox browser watch <id> --control`, the SDK, or the console.
  - It never carries a token.
  - When sandbox lifecycle webhooks ship (ADR-20261129090000), the same row also emits `sandbox.browser.challenge`.
- The person solves it under **Take control** and hands back. Agents already wait while control is held.

### 4. Playwright MCP through Gregale MCP

- After the `sandbox` toolset lands (ADR-20261128213000, #8353), it gains browser tools that mirror Playwright MCP's core tools for one session:
  - `sandbox_browser_navigate`, `_snapshot`, `_click`, `_type`, `_press_key`, `_select_option`, `_hover`, `_wait_for`, `_screenshot`, `_tabs`, `_file_upload`;
  - each takes `sandbox_id`.
- Each call is a browser action of kind `mcp` (`{tool, arguments}`), so it uses the actions API's path: the per-session action cap, audit, the recording timeline, the human-control refusal and challenge reporting.
  - In the guest, `gregale-browser act mcp` starts one long-lived `playwright-mcp --cdp-endpoint http://127.0.0.1:9221 --host 127.0.0.1 --port 8931` on first use.
  - It calls the tool over Streamable HTTP and prints the result.
  - The snapshot refs therefore stay valid between calls.
- Playwright MCP's code-running tools (`browser_evaluate`, `browser_run_code`, `browser_install`) are not exposed. A client that needs code runs it with the sandbox's exec tools.
- Consent: the toolset's existing "Run code in sandboxes" choice covers the browser tools.

### Amendment 1 (2026-12-23): an agent asks a person for help

A browser session told a person only when `gregale-browser` recognized a CAPTCHA. Agents stop at other places too, and since ADR-20261128180713 §4 they stop at every checkout: they do not type card details, and nobody was told. Desktops already have `request_help` (ADR-20261124075005 amendment 27 §1); browsers get the same, with the same rules for who is told and how often.

- **The action.** Kind `request_help` with a `reason`: `payment` (a browser's own), `sign_in`, `verification_code`, `captcha`, `confirmation` or `other`. It is one of these words, never the model's text, because it reaches a person's email and channels.
- **The guest is not changed.** vmmd checks the reason and runs a plain `snapshot`, so the answer is the page the person is asked about and any agent-base image works. While a person already holds control it is refused like any action (exit 75).
- **The notification.** When the action ends well, agentd inserts a `sandbox_browser_challenges` row of kind `browser_help` with the reason and the page's origin, at most once per session per `SandboxBrowserChallengeNotifyIntervalSec`. meterd sends it by the CAPTCHA alert's email and channels, saying what is needed, on which site, and how to open the live view. It never carries a token or the page's path. A CAPTCHA alert and a `captcha` request count as one ask; the other reasons and a CAPTCHA alert do not hold each other back.
- **The person** takes control in the live view, does what is needed and hands back (ADR-20261128180713 §1). Agents still get no live link. The answer tells the model to wait and take a snapshot later.
- **Surfaces.** `gregale_browser` (`request_help`, `reason`), the actions API, `gregale_sandbox_browser_request_help` on the hosted MCP server, `gregale sandbox browser action run <id> request_help --reason R`, and the SDKs' action calls. An agent run through the capability gateway does not get it: nobody watches a run.
- **Refused** on a plan with no live view (`SandboxLiveViewersMax` 0), and with `sandbox_browser_help_unavailable` while the switch is off.
- **Metric.** `sandbox_browser_help_requests_total{reason}` (agentd).
- **Rollout.** `FAAS_SANDBOX_BROWSER_HELP` on apid (`faas_sandbox_browser_help`, off), which also needs the live view on. Turn it on once meterd, agentd and vmmd on every node run this release: an older meterd would send the request as a CAPTCHA, and an older vmmd refuses the kind. The kind CHECK becomes v18.

### Amendment 2 (2026-12-24): an agent signs in with a credential it cannot read

A browser agent that had to sign in needed the password in its context, or a person in the live view. Desktops already type credentials the agent knows only by name (ADR-20261124075005 amendment 27 §2); browsers get the same.

- **The credential** is a session credential with `use: "type"`: a `name`, the `hosts` whose pages it may be typed into, a value (or a secret group key), and optionally `totp: true` for a seed. It is sealed with the session's other credentials. One a model asks for through `gregale_browser`'s `open` is a secret group value only, under the account's allow rules, as on a desktop.
- **The action.** Kind `type_secret` with `name`, the field's `ref` or `selector`, and an optional `submit`. The recorded action holds the name, never the value.
- **vmmd** opens the value for this action only, turns a seed into its current code, and passes it to `gregale-browser act type_secret` on standard input, with the credential's sites as flags. It is never in argv, a log, an action row or a result.
- **The guest** checks and types in one step, in an isolated world of the field's own frame, so page script cannot change the answer in between. The field must be an editable text, password, email, tel, search, url or number input that is long enough, and every page from the field's frame up to the tab must be https on one of the credential's sites. The payment frame rule (ADR-20261128180713 §4) still applies. Codes split over one-character boxes are refused; `request_help` covers them.
- **What agents read afterwards.** The field is drawn as dots in screenshots, recordings and the live view for as long as the page is open, also when the page shows the password, restyles the field or puts another field in its place. The browser's `start` process remembers what was typed, in memory only, and takes it out of every action result, capture read, HAR and recording event, however a URL, form, JSON, script or HTML escapes it, and inside base64 (a Basic credential, a body Chrome reports as base64). It is taken out before a text is cut to `max_chars` and before `network`'s URL filter or a `wait` for text or a URL looks at it, so neither returns a part of it or confirms a guess. Once a secret was typed, an answer that cannot be checked is not given. A TOTP code is taken out for five minutes, and values shorter than four characters are not searched for.
- **On disk.** The field has autocomplete off, so Chromium writes it into neither its form history nor its session file, and a saved browser profile leaves both files out. What the site itself stores (cookies, local storage) is saved as before.
- **What it does not do.** A value the page prints outside a field shows in pictures. A CSS selector on a field's `value`, a request rule's hit count and Playwright MCP's own wait for text can still confirm a guess. Code that runs in the session (a terminal command, a script over the DevTools port) can read the page, and so the field. The site gets the value, by design. The guarantee is that Gregale's browser actions and records do not hand the value to the agent, and that it goes to no other site.
- **Surfaces.** `gregale_browser` (`type_secret`, and `credentials` on `open`), the actions API, `gregale_sandbox_browser_type_secret` on the hosted MCP server (by CSS selector: its snapshot refs are Playwright's), `gregale sandbox browser action run <id> type_secret --ref N --name NAME`, and the SDKs. An agent run through the capability gateway does not get it: a run is handed no account secret to type.
- **Rollout.** `FAAS_SANDBOX_BROWSER_TYPE_SECRET` on apid (`faas_sandbox_browser_type_secret`, off), which also needs `FAAS_SANDBOX_CREDENTIALS`. Off, apid answers `sandbox_browser_type_secret_unavailable`. Turn it on once agentd, vmmd and the agent-base image on every node carry it: an older vmmd refuses the kind, and an older image has no such command. The kind CHECK becomes v19.

### Limits (`pkg/api/limits.go`)

| Limit | Free/Hobby/Pro/Scale |
|---|---|
| `SandboxEgressProxiesMax` | 0/2/5/20 |
| `SandboxBrowserChallengeNotifyIntervalSec` | 900 |

### Metrics

- `agent_egress_connections_total{outcome}` gains `proxy_refused` and `proxy_unreachable`.
- `sandbox_browser_challenges_total{provider}` (agentd).

## Rollout

Each slice ships dark behind the existing browser switches. Proxies also need `FAAS_SANDBOX_EGRESS_PROXIES` (apid) and the agent egress gateway.

1. Fingerprint (agent-base only).
2. Challenge detection, reporting and the alert: migration, agentd, meterd.
3. Egress proxies: migration and apid API, agentd and vmmd handoff, `agentproxyd` chain mode, SDKs and CLI, docs.
4. Playwright MCP tools, after #8353 merges.

Checks:
- unit tests for each piece;
- the agent-base node tests (user agent, webdriver, challenge markers on fixture pages);
- an `agentproxy` test against a fake CONNECT proxy;
- a metal check of a web session through a local CONNECT proxy;
- a journey that registers a proxy, browses through it and sees the proxy's address.

### Implementation notes (2026-12-02)

- The first CAPTCHA alert emails the account's own verified address only. Notification channels follow (see the follow-up notes below).
- Port 80 goes through the proxy as `CONNECT host:80` too, so the proxy must allow CONNECT to ports 80 and 443. Commercial proxy services do; a stock Squid allows only 443 (`deny CONNECT !SSL_ports`) and plain-HTTP fetches through it end `proxy_refused`. Sending port 80 as absolute-form HTTP would mean parsing every request on a kept-alive connection, which the gateway's byte splice does not do.
- Fail-closed across versions: vmmd reports `egress_proxy` in `RunSandboxBooted` (schedd relays it in `AgentRunBooted`), and agentd fails a proxied session that boots without it, as with `egress_policy`. vmmd also requires `agentproxyd` to echo the proxy in its registration response and unregisters the VM if it does not, so an older gateway never sends a proxied VM out directly.
- The proxy's own host is checked against the gateway's blocklist before it is dialed.
- A fetch task (`gregale_browse`) reports `challenge` in its result but raises no alert: its session closes when the fetch ends, so there is no live view to solve it in. Alerts come from browser actions on a live session.
- The Booted check catches an older vmmd only after the VM booted, and a cold boot has run the session's start commands by then. So `FAAS_SANDBOX_EGRESS_PROXIES` goes on only after every vmmd, schedd and agentd carries proxies (the env contract says so); the Booted check is the backstop, not the gate.
- The connection log records the proxy's answer to CONNECT as `proxy_status`, so a 407 (bad credentials) reads differently from a 403 or 502.
- Slice 3 ships the HTTP API (`/v1/sandbox-egress-proxies`, `network.egress_proxy`). `egress_proxy` in the SDKs, the CLI and `gregale_browser` followed (see the follow-up notes below).

### Implementation notes, slice 4 (2026-12-03)

- The tools are named `gregale_sandbox_browser_<Playwright suffix>` like the other Gregale MCP tools. `gregale_create_sandbox` gains `browser` and `egress_proxy` so an MCP client can start the session it drives.
- An `mcp` action carries `tool` and `arguments`. apid stores the arguments as canonical JSON text (keys sorted), so a retry with the same call matches its Idempotency-Key. `api.SandboxBrowserMCPTools` lists, per tool, the argument names that may pass. apid and vmmd check calls against it with `api.ValidateSandboxBrowserMCPCall`, which also applies the URL rules of `navigate` and the `/workspace` rule of `upload`. `filename`, which makes Playwright write files, is never allowed.
- `browser_take_screenshot` takes no arguments. gregale-browser calls it as a JPEG, writes the image to the action's screenshot path and leaves images out of the action's output. The MCP tool reads the image back from `GET …/actions/{seq}/screenshot`, so no image is stored in an action row.
- The Playwright MCP session is opened once and its ID is kept in the guest's state directory. No GET stream is opened, so playwright-mcp's heartbeat never closes it between calls. An unknown session (404) opens a new one. `--output-dir` points into the state directory, and act empties it after each call.
- Playwright MCP 0.0.83 writes the page snapshot that follows an action to a `page-*.yml` file and answers only a link to it. gregale-browser puts that file's content in place of the link before it empties the output directory, so each answer carries the page after the action, as an explicit snapshot does. playwright-mcp checks each request's `Host` header, so it runs with `--allowed-hosts 127.0.0.1:8931`. Its working directory is `/workspace`, the only place outside its output directory that it reads uploads from.
- Checked end to end against the real playwright-mcp 0.0.83 and a headless Chrome: navigate, then snapshot with refs, type and select on those refs in later calls, click, screenshot, an unknown ref, a CAPTCHA page, tabs, wait, and the whole `gregale-browser act mcp` command.
- A challenge is read from the most recently active page target, which is the tab Playwright acts on in practice; its URL becomes the alert's origin.
- An older guest refuses `act mcp`, and an older vmmd refuses kind `mcp`. Either way the action ends with its refusal, so the tools need no switch beyond the browser actions API's. They show only to connections with writes, since every call records an action.

## Consequences

- Sites that block Gregale's agent addresses can be reached through the customer's own egress without Gregale running or reselling one. Abuse through a customer proxy is still logged per session, and the AUP addendum puts it on the customer.
- The browser stops failing on sites that only refuse headless Chrome. Sites that refuse automation outright still refuse it, which is the intended outcome.
- A CAPTCHA becomes a short human step instead of a dead end, with no bypass.
- MCP clients get the Playwright tool surface they already know, metered and audited like every other browser action.

## Alternatives

- **Proxy in the guest (`--proxy-server`)**: no gateway work, but the credential enters the guest, and Gregale's blocklist, caps and connection log are bypassed. Rejected.
- **Contract-only proxies** (ADR-20261027090018 as written): owner chose paid plans with the AUP addendum.
- **Fingerprint spoofing or CAPTCHA solvers**: evasion, against the AUP and ADR-20261027090014; owner declined.
- **A raw Playwright MCP port on the preview URL**: less code, but no audit, cap or recording.

### Implementation notes, follow-ups (2026-12-03)

- `egress_proxy` is in the SDKs (`egressProxy` in the agents-sandbox and E2B TypeScript clients, `egress_proxy` in the E2B Python client), the CLI (`gregale sandbox session create --egress-proxy NAME` and `gregale sandbox browser proxies list|add|rm`) and `gregale_browser`'s `open`. A proxy name implies network `web`; any other mode is refused before the request. `proxies add` reads the URL from stdin, or a hidden prompt, never from an argument, because it can carry the proxy's password.
- CAPTCHA alerts also go to notification channels: `PUT /v1/sandbox-browser-challenge-channels` (`gregale sandbox browser captcha-channels set|list|clear`) binds the account's channels by name, and meterd sends each challenge to them once, beside the email. `channels_notified_at` keeps an email retry from sending to them again. A challenge counts as sent when a channel took it, so an account without a verified email is still told.
- There are no org owners or admins to tell: a sandbox session belongs to an account, which is a person, and never to an organization. If sessions become org resources, the notifier adds the org's owners and admins as the approval notifier does.
- A wake that vmmd refuses because the node cannot use the session's proxy ends the session with `egress_proxy_unavailable` instead of requeueing it forever. vmmd answers the Problem code `egress_proxy_unavailable` (FailedPrecondition), schedd relays the Problem, and agentd ends the session on its code. An agentd from before reads FailedPrecondition and ends the session as `rejected`, so it never loops either.
- Admission re-reads the proxy under the account lock that delete also holds, so a session never names a proxy deleted after apid resolved its name; it is refused as `sandbox_egress_proxy_not_found`.
- Port 80 stays `CONNECT host:80`. Absolute-form HTTP needs the gateway to parse requests, which its byte splice does not do; no customer has asked for a proxy that refuses CONNECT to 80.
- The journey `TestSandboxBrowserAccess` drives a browser session over Gregale MCP (create, navigate, snapshot with refs, screenshot) and, when the operator supplies a proxy (`GREGALE_E2E_EGRESS_PROXY_URL`, `GREGALE_E2E_EGRESS_PROXY_IP`), registers it with the CLI and sees its address from a command and from the browser.

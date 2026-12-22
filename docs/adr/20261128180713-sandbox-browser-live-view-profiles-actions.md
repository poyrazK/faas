# ADR-20261128180713 · Sandbox browser: live view and takeover, browser profiles, and the actions API

- **Status:** proposed (owner decisions, 2026-11-28: "Top 3 first", live view "View + takeover", profiles "Account-scoped, object store", delivery "ADR, then one PR"). Amendment §4, cross-origin frames (owner decisions, 2026-12-21: "Snapshot + ref actions", payment frames "Readable, typing refused", delivery "ADR amendment + code, one PR").
- **Date:** 2026-11-28
- **Amends (when accepted):** ADR-20261117065818 (new action kinds, actions outside agent threads, a human-control refusal), ADR-20261116182615 §1 (`browser` create options), ADR-20261027090013 §11 (a preview token mode).
- **Builds on:** ADR-20261112133503 (`gregale-browser` in agent-base), ADR-20261027090013 §11 (private ports and preview tokens) and step 7 (workspace persist and hydrate), ADR-20261122132055 (stored bytes billed per GB-month), ADR-20261110210000 (sealed captures, `crashcrypt`, keys by reference through secretd).

## Context

The sandbox browser runs Chromium in the session's microVM. SDK users drive it over CDP through a private preview port, and stateless agents drive it with `gregale_browse` and `gregale_browser` (snapshot, refs, screenshots). A feature review on 2026-11-28 compared it with dedicated browser products and found three gaps that matter most:

1. **No one can watch or step in.** A login, a 2FA prompt or a CAPTCHA stops an agent, and there is no way to see what the browser shows or to hand it to a person.
2. **Every session starts logged out.** Chromium's profile is deleted with the VM, so an agent logs in again on every session, which sites rate-limit and flag.
3. **The action set is narrow and only agent threads can use it.** There is no select, hover, wait or file upload, and only one tab: a link that opens a new tab leaves the agent on the old page. An app, MCP client or the CLI cannot use the snapshot-and-ref model at all, because actions exist only as `gregale_browser` tool calls.

## Decision

### 1. Live view and takeover

- **The viewer.** `gregale-browser` serves a live view on guest port **9223** (`SandboxBrowserLivePort`): a single static page plus a WebSocket. The page shows the active tab with CDP `Page.startScreencast` (JPEG, quality 60, at most `SandboxLiveViewFPS` frames a second, scaled to the 1280×800 viewport), its URL and title, and the tab list. It uses only Node built-ins and ships in agent-base, so no Gregale web app hosts it (faas-web is out of scope).
- **Getting a link.** `POST /v1/sandboxes/{id}/live {control?: bool}` exposes 9223 privately if it is not exposed and returns `{url, expires_at}`. The URL carries `?gregale_preview_token=`, so opening it once sets the host-only preview cookie (ADR-20261027090013 §11). It needs a browser session (`browser: true`) and the same credential as `POST …/ports`. The TS SDK adds `session.liveView({control})`.
- **View or control.** The preview token gains a mode claim, `view` or `control` (`PreviewClaims.Mode`, absent = control for tokens already issued). gatewayd-internal sets `Gregale-Preview-Mode` on the forwarded request after stripping every inbound `gregale-*` header, so the guest learns the mode only from the gateway. A `view` link can be shared without handing over the browser. The live port is refused on `public` visibility.
- **Taking control.** A `control` viewer shows a **Take control** button. Taking it writes a lease in the guest (`/run/gregale-browser/control`: holder, since) and lets the viewer send mouse, wheel, keyboard and paste events, which `gregale-browser` turns into `Input.dispatch*` and `Input.insertText` on the active tab. **Hand back** releases it. Only one viewer holds control; others watch. Control is released `SandboxLiveControlGraceSec` (60 s) after its viewer disconnects.
- **Agents pause while a person holds control.** `gregale-browser act` refuses while the lease is held, exit code 75, output `a person is controlling this browser in its live view; take a snapshot after they hand back`. vmmd reports it as the action's end like any failure, so the agent gets it as the tool result and the HTTP API as the action's result with `exit_code` 75 and that message (the action was accepted; it is its run that was refused). Agents are not told the live URL (owner chose takeover without a link in tool results); the account holder opens it from the API or SDK.
- **Activity and billing.** An open viewer WebSocket counts as activity for the idle freeze and `SandboxBrowserIdleCloseSec`, like a long preview request: it is a `port_connect` call in flight in vmmd for as long as it is open, which also keeps a persistent session from pausing under a viewer. The session is billed as sandbox compute; viewing adds no other charge. At most `SandboxLiveViewersMax` viewers per session.

### 2. Browser profiles

- **What a profile is.** A named, account-scoped copy of Chromium's user-data directory: cookies, local and session storage, IndexedDB and saved site settings. Caches (`Cache`, `Code Cache`, `GPUCache`, `ShaderCache`, `GrShaderCache`, `Crashpad`) are left out.
- **API.**
  - `POST /v1/sandboxes` takes `browser_profile: {name, mode?}`, with `mode` either `read_write` (default) or `read_only`. It needs `browser: true`.
  - `GET /v1/browser-profiles` lists `{name, bytes, created_at, updated_at, last_used_at, in_use_by?}`; `DELETE /v1/browser-profiles/{name}` deletes one that no session holds.
  - A profile is created the first time a session saves it; a session naming a profile that does not exist starts with an empty one.
  - `gregale_browser` `open` takes an optional `profile` name, with the same rules.
  - The TS SDK: `createSession({browser: true, browserProfile: {name}})` and `client.browserProfiles.list()/delete()`. CLI: `gregale sandbox browser-profile list|delete`.
- **One writer.** At most one live session holds a profile `read_write`; another is refused `409 browser_profile_in_use`, naming the session. Any number may hold it `read_only`; they start from the last saved copy and save nothing.
- **Load and save.** Chromium starts at boot, before a profile could be unpacked, so a session holding a saved profile is reported booted only once vmmd has unpacked it into a host-only guest area (`/run/faas/browser-profile`, outside `/workspace`, reachable only by vmmd's archive ops) and `gregale-browser profile-load` has restarted Chromium in place on it and restored its cookies over CDP. Every new VM loads, a cold resume (no capture left) too, so its first save never replaces the profile with an empty browser; a session restored from a capture (resume or fork) or reattached already has its browser in memory. A load is bounded by the largest plan's profile size, so a downgrade never makes a saved profile unloadable; a save is refused before its reservation when the copy is over the plan's profile size or the archive entry limit. A `read_write` session saves when agentd closes it (owner close, idle or expiry, waited for up to 2 minutes while the stream keeps relaying the save's reservation), when the data plane's `POST /v1/sandboxes/{id}/browser-profile:save` is called, and when a person hands back control in the live view (vmmd asks `gregale-browser profile-handback` every 15 s while the VM runs and never wakes a frozen one). `gregale-browser profile-save` takes the cookies over CDP (session cookies are not on disk) and copies the profile without caches, locks or links; vmmd archives the copy into a new generation; the previous generation is deleted by agentd's sweep only after the new one is recorded, and an hour later (a session that started on it may still be reading it), so a failed save keeps the last good copy. A session that fails or is lost saves nothing; actions wait while a save copies.
- **Reservation and storage.** A save reserves through agentd on the session's `RunSandbox` stream (`persist_requested` → `persist_grant`, kind `browser_profile`), like a workspace persist. The archive is written to `agents/browser-profiles/<account>/<profile id>/<save id>.tar.gz` (`crashcrypt` adds `.age`); vmmd refuses a start whose key is not under the session account's profile. Profiles count toward `SandboxSnapshotBytesPerAccount` with workspaces.
- **Sealed at rest.** A profile holds login cookies, so it is sealed like crash captures (ADR-20261110210000): `crashcrypt` v2 with a key of its own per save, bound to the save id. The key is sealed at the source to the fleet recipient (`sandbox_browser_profiles.sealed_key` is registered in `pkg/sealdomain`), never to the runtime domain's capture recipient, which only secretd opens, and stored with the profile's row; agentd hands it to the session's vmmd, which opens it with the fleet identity, so a profile loads on whichever node runs its next session. A node without the fleet identity neither saves nor loads profiles (`browser_profile_unavailable`). Storage never sees plaintext, and vmmd only opens a key for an archive under the session account's prefix. Opening by reference through secretd, as crash captures do, is a follow-up: secretd authorizes by app, and sessions are not apps.
- **Billing.** Saved profile bytes are metered hourly with paused sessions' captures and volumes: `sandbox_storage_hours.browser_profile_bytes`, recorded by agentd's sweep for every account with saved profiles, shown by `GET /v1/sandbox-storage` and counted in its GB-hours (ADR-20261122132055 §8). They are billed per GB-month at the stored-bytes price, so the open pricing decision covers profiles too; until then they are metered, not billed. Profiles also count toward `SandboxSnapshotBytesPerAccount`. A profile unused for `SandboxBrowserProfileIdleDays` is deleted by agentd's sweep; a notice 7 days before is a follow-up.
- **Limits.** `SandboxBrowserProfilesMax` per account and `SandboxBrowserProfileMaxMB` per profile. A save over the cap fails with the guest's `sandbox_too_large` and keeps the last copy; a save at close or hand-back that fails is logged by vmmd.

### 3. Actions: new kinds, tabs and an HTTP API

- **New kinds** (both `gregale_browser` and the HTTP API):

  | kind | fields | does |
  |---|---|---|
  | `select` | `ref`, `values` (≤ 20) | sets a `<select>`'s chosen options by value or visible label |
  | `hover` | `ref` | moves the mouse over the element (menus, tooltips) |
  | `wait` | one of `text`, `ref_gone`, `url_contains`, `load`, `ms` | waits, within the action's timeout, then snapshots |
  | `upload` | `ref`, `paths` (≤ 10, under `/workspace`) | sets a file input's files with CDP `DOM.setFileInputFiles` (HTTP API only: an agent thread has no workspace to put files in) |
  | `tab_open` | `url` | opens a tab and makes it active |
  | `tab_switch` | `tab` | makes a tab active |
  | `tab_close` | `tab` | closes a tab; the next one becomes active |

- **Tabs.** Every snapshot carries `tabs: [{tab, url, title, active}]`, at most `SandboxBrowserTabsMax` (10). `gregale-browser` records the tab order and the active tab's target ID in `/run/gregale-browser/tabs.json` (written by atomic rename); a page that opens a new tab (link `target=_blank`, `window.open`) makes it active, so the next action acts where the user would look. Further popups past the cap are closed and reported in the snapshot (`popups_blocked`).
- **The HTTP API.**
  - `POST /v1/sandboxes/{id}/actions {kind, …fields, max_chars?, screenshot?}` records an action and returns `202 {seq, state}`. It takes `Idempotency-Key`, so a retry records the action once.
  - `GET /v1/sandboxes/{id}/actions/{seq}?wait=<s>` already returns an action; `wait` (≤ 30) long-polls until it ends.
  - `GET /v1/sandboxes/{id}/actions` lists a session's actions.
  - It works on any running browser session of the account, not only those `gregale_browser` opened. A session that `gregale_browser` opened stays the thread's own: the HTTP API refuses it, so an app cannot act inside an agent's browser behind its back.
  - Credential: `deploy:write` (or `admin`) to act, the read surface to read. TS SDK: `session.browser.act({...})`, `session.browser.snapshot()`.
- **Storage.** `sandbox_actions.endpoint_id`, `thread_id`, `tool_call_id` and `issued_at` become nullable (expand); an API action has `idempotency_key` and no thread. Its end is not delivered to any thread; the delivery query skips rows without one.
- **URLs by network mode.** In `web` mode a navigate or `tab_open` URL must be a public host (`api.ValidSandboxBrowseURL`), as today. In `none` and `registries` mode it must be a loopback URL (`http://localhost:<port>`), so an SDK user can drive the app the session itself serves.
- **Guest commands.** vmmd still builds every command from validated fields; values travel after `--` as single argv entries. `select` values and `wait` text are capped at 256 characters each, `upload` paths must be clean paths under `/workspace` with no `..`.

### 4. Cross-origin frames (amendment, 2026-12-21)

Snapshots and actions ran as page scripts in the top document and walked only same-origin iframes: a cross-origin frame throws on `contentDocument`, so embedded checkouts, CAPTCHAs and third-party sign-in widgets were invisible to agents, who could reach them only by screen coordinates.

- **Which frames.** A *cross-origin root* is a frame whose origin is not its parent's (or either is opaque). `gregale-browser` finds them on the tab's own CDP connection: in-process ones in `Page.getFrameTree`, out-of-process ones (site isolation puts cross-site frames in their own renderer, and the parent's frame tree leaves them out) as `iframe` targets from `Target.setAutoAttach` (flat, without pausing them). It reaches each through an isolated world (`Page.createIsolatedWorld`), in its own session when it is out of process, so a third-party page's scripts cannot tamper with the snapshot script. A root's own same-origin iframes are the snapshot script's to walk, as before. At most `CROSS_FRAMES_MAX` (16) roots and `FRAME_DEPTH` (3) deep; a root whose owner element is not rendered is skipped. Out-of-process roots are listed by where their owners sit on the page, so refs keep their numbers from one snapshot to the next.
- **Snapshot.** After the page's elements, each root's elements are numbered on from the page's, within the snapshot's element limit, and carry `frame`: the frame's origin. Each root's text follows the page's under `[frame <url>]`, all within `max_chars`.
- **Actions.** Refs live in the frames' DOMs, so an action on a ref (`click`, `drag`, `check`, `hover`, `type`, `select`, `upload`) first finds the frame that has it, the page before the roots. A selector is tried on the page, then each root. The action's scripts run in that frame; its point is the element's centre in the frame plus the frame's offset in the tab (each owner's content box, summed up the chain of out-of-process frames), after scrolling the owners into view. Chromium routes mouse input to an out-of-process frame by where the compositor last drew it, so the action waits two animation frames after scrolling before it clicks. Keys and inserted text go to the focused frame through the page, as a person's do. `wait` for `text`, `selector` and `ref_gone` checks the page and every root. `extract`, `scroll`, `back`, `url_contains`, `load` and `network_idle` stay the page's.
- **Payment frames.** Frames on payment providers' card-entry hosts (`PAYMENT_FRAME_SITES`: Stripe, Adyen, Braintree, PayPal, Checkout.com, Square, Authorize.Net, Recurly, Mollie, Klarna, Worldpay, Global Payments, CyberSource, Chargebee, Paddle, Razorpay) are read like any other: agents see their fields and can click in them. `type` and `select` on an element in one are refused (`… is in a payment frame on <host>; agents do not type into payment frames unless the session allows them (allow_payment_frames); a person can fill it in the live view`) unless the session was created with `allow_payment_frames: true` (CLI `--allow-payment-frames`, SDK `allowPaymentFrames` / `allow_payment_frames`). It goes with `browser: true`; `sandbox_sessions.browser_payment_frames` keeps it, schedd and vmmd carry it, and vmmd puts `GREGALE_BROWSER_PAYMENT_FRAMES=1` in `gregale-browser`'s start command. `act` runs apart from start, so it asks start over start's local socket (`/settings`); no answer is no. Playwright MCP's typing tools (`browser_type`, `browser_select_option` on a frame ref, `f<N>e<M>`, while the tab has a payment frame; `browser_press_key` while a payment frame has the focus) are refused the same way. Snapshots never carry a payment frame's field values, whoever typed them. Before numbering, every listed frame's old refs are cleared, so a frame a snapshot does not number keeps none another frame now has. The hosted agent tools' `open` does not take it: the session's creator decides, never the agent. A person in the live view can always type there.
- **Hosted checkouts (2026-12-22).** A top-level page on a `PAYMENT_FRAME_SITES` host (a hosted checkout such as `checkout.stripe.com`, reached by navigating rather than embedded) gets the same rule for its card fields: fields whose `autocomplete` is a `cc-*` token, or whose name, id, label or placeholder reads as a card number (`cardNo`, `pan` too), CVC/CVV/security code or expiry (`expMonth`, `exp_year` too). `type` and `select` on one are refused (`… is a card field on <host>; …`) unless the session allows payment frames, and snapshots never carry their values. The rest of the page (email, address, country) works as anywhere else, and card fields on a merchant's own host are not touched: the rule follows the provider, not the field. Playwright MCP's `browser_type` and `browser_select_option` cannot be traced to an element from outside Playwright, so on such a page that has card fields they are refused whatever their target; `browser_press_key` is refused while a card field has the focus. Both look into same-origin iframes and open shadow roots. A check that cannot run on a provider's page counts as a card field.
- **Playwright MCP targets and snapshots (2026-12-22).** `@playwright/mcp` 0.0.83 names a tool's element `target`, which is a snapshot ref (`e<N>`, or `f<N>e<M>` in a frame) or any Playwright selector, and a selector can enter frames. With a payment frame on the tab, the typing tools are refused unless every element argument given (`target`, `ref`, `selector`) is a page ref `e<N>`. Playwright's selected tab is not known outside it, so the checks cover every tab (up to 16), and a tab that cannot be read refuses the call. Every MCP tool's text output is redacted, by what the tabs held both before and after the call (a click can navigate away from the page its snapshot shows): with a payment frame on a tab, the values of fields in cross-origin frames (`f<N>e<M>`: on the key's line, its `- text:` child, or a list's `[selected]` option) read `[redacted]`; with a tab on a provider's host, every field's does, since labels can be in any language. When the tabs cannot be read, every field's value is redacted. Playwright's frame refs are not tied to a frame's URL here, so other cross-origin frames lose their field values too while a payment frame is open.
- **Rollout.** The guest change ships with agent-base and needs no switch: an older vmmd never sets the variable, so payment frames are refused, the safe default, and an older guest ignores it. The column is an expand migration. A schedd or vmmd from before §4 drops `allow_payment_frames`, so until they are released a session that asked for it still has payment frames refused: the request fails safe.

### Limits (`pkg/api/limits.go`)

| Limit | Free | Hobby | Pro | Scale |
|---|---:|---:|---:|---:|
| `SandboxLiveViewersMax` | 0 | 2 | 5 | 10 |
| `SandboxLiveViewFPS` | — | 5 | 10 | 10 |
| `SandboxLiveControlGraceSec` | — | 60 | 60 | 60 |
| `SandboxBrowserProfilesMax` | 0 | 5 | 50 | 200 |
| `SandboxBrowserProfileMaxMB` | 0 | 100 | 250 | 500 |
| `SandboxBrowserProfileIdleDays` | — | 30 | 90 | 90 |
| `SandboxBrowserTabsMax` | — | 10 | 10 | 10 |

## Rollout

All dark behind `FAAS_SANDBOX_BROWSER` plus one switch per part, in one PR built in slices:

1. **Actions:** new kinds, tabs and `tabs.json` in `gregale-browser`; vmmd validation; the expand migration; `POST/GET …/actions`; `gregale_browser` gains the kinds. Switch `FAAS_SANDBOX_BROWSER_ACTIONS_API`.
2. **Live view:** the viewer and control lease in `gregale-browser`; `PreviewClaims.Mode` and `Gregale-Preview-Mode` in gatewayd-internal; `POST …/live`; the act refusal; viewer activity. Switch `FAAS_SANDBOX_BROWSER_LIVE`. Order: agent-base, then gatewayd-internal, then apid.
3. **Profiles:** the `sandbox_browser_profiles` table (expand), apid routes, agentd reservation and sweeps, vmmd load/save with `crashcrypt` and fleet-sealed keys, the gateway's `browser-profile:save`. Switch `FAAS_SANDBOX_BROWSER_PROFILES`. Order: migration, vmmd and gatewayd, schedd, agentd, apid.
4. **Clients:** TS SDK, CLI, docs.

Older components refuse what they do not know: an older vmmd answers an unknown action kind with its "kind must be" refusal, and apid admits profiles and live links only behind their switches, after vmmd and gatewayd are released. Metal checks before each switch: a takeover round trip with an agent action refused while held; a profile saved and loaded across two sessions with a login cookie surviving; a popup making a new tab active; an upload.

## Open questions

1. **Price.** Profiles bill at the stored-bytes price that is still undecided (ADR-20261122132055 §6).
2. **Agent-visible live links.** Not now (owner choice). A later amendment could let `gregale_browser` return a `view` link for a person to open.
3. **Hosted payment pages.** Resolved 2026-12-22: §4 *Hosted checkouts*.
4. **Playwright MCP snapshots.** Resolved 2026-12-22: §4 *Playwright MCP targets and snapshots*.
5. **Screenshots.** §4 keeps card details out of text only. A screenshot (`browser_take_screenshot`, an action's `screenshot`) shows a card a person typed, as Chromium draws it; blanking payment frames and card fields in screenshots, or refusing screenshots of them, is open.

## Rejected alternatives

- **A VNC server and noVNC.** A real display server in agent-base, more RAM per session, and a second input path besides CDP. Screencast needs nothing new in the image.
- **The live view on the CDP port (9222).** Whoever holds a CDP link can read every cookie, so a viewer link would carry full control. A separate port with a `view` mode can be shared.
- **Cross-origin frames through Playwright's frame model (§4).** Playwright handles out-of-process frames, but `act` is a short-lived process on raw CDP; loading Playwright into it for every action costs more than the dozen CDP calls that find the frames.
- **Hiding payment frames (§4).** Agents could not tell a checkout from a broken page; reading them and refusing only the typing keeps the page legible and the card entry a person's.
- **Profiles inside persisted workspaces.** Workspaces are not sealed and have no single-writer rule; a profile is a credential and needs both.
- **Agents queueing actions while a person holds control.** The action timeout is 30 s and a person takes minutes; a clear refusal lets the agent decide to wait.
- **Thread-scoped profiles.** Considered and not chosen: the owner chose account-scoped names, which agents name explicitly.

# ADR-20261206083500 · Sandbox browser sessions: network and console capture

- **Status:** proposed (owner decisions, 2026-12-06: when "always, bounded buffer", detail "metadata + headers + bodies (opt-in)", retention "live only + export on demand", surfaces "API + CLI, SDKs, agent tool + MCP")
- **Date:** 2026-12-06
- **Amends (when accepted):**
  - ADR-20261128180713 §3 (browser action kinds): four read kinds,
    `network`, `console`, `network_body` and `har`.
  - ADR-20261116182615 §1 (`browser` create options): `capture_bodies`.
- **Builds on:** ADR-20261204171327 §3 (settings travel in the start
  command's environment), ADR-20261201180101 §2 (files a browser writes
  land in `/workspace`).

## Context

A browser session shows what a page looks like (snapshots, screenshots,
the live view, recordings) but not what it did. Today, to see a failed API
call, a CORS error, a 404 asset or an uncaught exception, a developer or
agent has to attach its own CDP client before the page loads. Browser
products expose request logs, console output and HAR files, and agents
debugging a web app need them.

## Decision

### 1. Always on, in a bounded buffer in the guest

`gregale-browser start` watches every page the browser opens, in every
context, including contexts a client created. It does this on the
connection that already applies the session's locale and device
(ADR-20261204171327 §3), and enables the network, runtime and log domains
on each page before the page runs. Child targets get the same: iframes in
another process and dedicated workers.

It keeps in memory:

- the last `SandboxBrowserCaptureRequestsMax` (1000) requests. Each holds
  URL, method, resource type, status, MIME type, timing, sizes, from-cache,
  the failure text, the initiator type, the tab, and request and response
  headers.
- the last `SandboxBrowserCaptureConsoleMax` (1000) console entries: console
  API calls, uncaught exceptions and the browser's own log entries (network
  errors, interventions, deprecations).

Older entries roll off, and a read reports how many did (`dropped`). A
request in flight is listed with state `pending`. Each entry has a seq
that increases for the session's life and names it. Readers page with
`after` and `next_after`: for console that is the seq, and for network a
version that changes with the request (amendment 1).

The buffer is served on a unix socket in the guest's private state
directory (`/run/gregale-browser`, mode 0700). It is not a TCP port, so the
live view and preview routes never reach it. Nothing goes to disk or
leaves the VM, and nothing is billed beyond the session's compute and RAM.
The buffer is gone when the session closes. A fork or resume restores it
with the VM's memory, like any other browser state.

A Chromium restart in place (a profile load) keeps the buffer, and capture
resumes on the new browser.

### 2. Secret headers are redacted

The values of `Cookie`, `Set-Cookie`, `Authorization`,
`Proxy-Authorization`, `X-Api-Key`, `X-Auth-Token`, `X-CSRF-Token` and any
header whose name contains `token`, `secret`, `password`, `session` or
`api-key` are stored as `[redacted]`; only the name is kept.
This happens before the entry is stored, so no read and no HAR file can
return the value. Amendment 1 widens the names and redacts URL parameters
too. A header value is cut at 1 KiB, a URL at 4 KiB, and a console
text at 4 KiB, each with a `truncated` mark.

### 3. Response bodies only when the session asks

`POST /v1/sandboxes` with `browser: true` takes `capture_bodies: true`.
It is stored on the session (`sandbox_sessions.browser_capture_bodies`)
and travels to the guest as `GREGALE_BROWSER_CAPTURE_BODIES=1` in the
start command's environment. A guest older than this change ignores the
variable.

With it on, the watcher reads each finished response's body of at most
`SandboxBrowserCaptureBodyMaxBytes` (1 MiB). Bodies are kept in memory up
to `SandboxBrowserCaptureBodiesMaxBytes[plan]` in total (0 / 16 / 32 / 64
MiB by plan), and the oldest body is dropped first. The bytes count
against the session's own RAM, which is why bodies are opt-in. Request
bodies (POST data) are kept the same way, up to 64 KiB each, and only with
`capture_bodies`. Without it, a request records only that it had a body
and its size.

Bodies are never redacted. A session that captures bodies of a logged-in
site holds that data in its own VM, the same data its pages hold.

### 4. Four read action kinds

They are browser actions like `snapshot`
(`POST /v1/sandboxes/{id}/actions`), so they reuse its credentials,
ordering, idempotency, result long-poll and recording timeline. They count
against their own per-session cap, not the action cap (amendment 1). They
do not touch the page.

| kind | fields | result |
|---|---|---|
| `network` | `limit` (1–`SandboxBrowserCaptureReadMax`, default 100), `after`, `url_contains`, `errors_only` (status ≥ 400 or failed) | `{entries, next_after, dropped, pending}` |
| `console` | `limit`, `after`, `level` (`error`, `warning` or `all`, default `all`) | `{entries, next_after, dropped}` |
| `network_body` | `entry` (a request's seq) | `{entry, mime_type, encoding: text\|base64, body, truncated}`; refused when the session does not capture bodies or the body rolled off |
| `har` | `path` (a clean path under `/workspace` ending `.har`, default `/workspace/gregale-<unix-ms>.har`) | `{path, entries, bytes}` |

A result is at most `SandboxTaskOutputMaxBytes` (256 KiB). A page stops
before the entry that would pass that size, and `next_after` continues
from there. `network_body` returns at most
`SandboxBrowserCaptureBodyReadMaxBytes` (128 KiB) of a body, marked
truncated (amendment 1). `har` writes HAR 1.2 with every buffered request, with bodies
when they were captured. It writes to a temporary file and renames it, and
it is refused when the workspace would have less than 16 MiB free. The
file is then read with the files API like any other workspace file.

The fields travel in the action's stored arguments and in a
`capture` sub-message on the schedd and vmmd action frames. vmmd validates
them again, as it does every kind (ADR-20261117065818 §1). Older
components fail closed and need no switch: an older vmmd answers the new
kinds with its "kind must be" refusal, an older guest refuses an unknown act
kind, and an older vmmd or guest ignores `capture_bodies`.

### 5. Surfaces

- **CLI:** `gregale sandbox browser requests|logs|read|export <id>`, with
  `--limit`, `--after`, `--url-contains`, `--errors`, `--level`, `--entry`,
  `--follow` (requests and logs poll for new entries), `read --output FILE`
  (writes the body, a base64 one decoded), and `export --path`. The HAR file
  is read with the sandbox files API or an SDK, which hold the session
  token the CLI does not. `gregale sandbox session create --browser
  --capture-bodies`. The commands take the CLI tree's names
  (ADR-20261026145832) rather than the action kinds': `requests` is a read
  noun and `logs`, `read` and `export` are its verbs.
- **SDKs:** TS agents-sandbox `session.browserNetwork()`,
  `browserConsole()`, `browserNetworkBody()` and `browserHar()`, and
  `captureBodies` on create. The Python e2b shim gets
  `browser_network()`, `browser_console()`, `browser_network_body()`,
  `browser_har()` and `capture_bodies`. The TS e2b shim gets nothing,
  because it creates no browser sessions.
- **Agent tool and hosted MCP:** `gregale_browser` gains the `network`,
  `console` and `network_body` actions with the same fields, and open's
  `capture_bodies`, so an agent can see why a page failed without its own
  CDP client. It has no `har`: an agent thread has no workspace to read the
  file from, as it has no `upload`. The hosted MCP server gains
  `gregale_sandbox_browser_network`, `_console`, `_network_body` and
  `_har`; an MCP client reads the HAR file with
  `gregale_read_sandbox_file`.

## Consequences

- Every browser session enables the runtime domain on its pages. Some
  bot-detection scripts notice an attached DevTools runtime. Playwright
  and Puppeteer clients already do the same. This is consistent with
  ADR-20261202083459 §2, which rules out fingerprint evasion.
- The buffer costs a few MiB of guest RAM per busy session (1000 requests
  with headers). Bodies cost up to the plan's body budget, only on
  sessions that ask for them.
- Requests made by service workers and shared workers are not captured in
  this round. Requests made by a page and its iframes and dedicated
  workers are.
- A read is an action, and it counts against the session's capture reads
  (amendment 1). `--follow` in the CLI reads every 2 seconds while
  something changes and backs off to 30 seconds while nothing does.

## Rollout

1. agent-base (the watcher, the socket, the read commands).
2. vmmd and schedd (frame fields, validation, the start command's
   environment), then agentd.
3. Migration (kind CHECK v5, `browser_capture_bodies`), then apid.

Metal check before release: a session that loads a page with a failing
fetch and a `console.error` lists both. A `capture_bodies` session returns
a JSON body. A HAR file it wrote opens in a HAR parser. Secret headers read
as `[redacted]`.

## Alternatives

- **Opt-in capture only.** Rejected by the owner. The usual case is
  debugging a page that already failed, and capture that was not on
  cannot help.
- **Persist the log like recordings.** Rejected for now (owner chose live
  only). It adds storage, billing and retention for a log that a HAR
  export already preserves on demand.
- **A TCP port and a preview link for the log.** Rejected. It would add a
  new route into the guest and a token scheme, where the action path
  already carries credentials, ordering and the action cap.

## Amendment 1 (2026-12-06): review fixes

A review of the first implementation found these problems; each is decided
here.

1. **Capture reads have their own cap.** Counting reads against the
   session's action cap let `--follow` (a read every 2 seconds) use up a
   Pro session's 500 actions in about 17 minutes, and then every
   navigate or click was refused. Capture reads now count only against
   `SandboxBrowserCaptureReadsMax[plan]` (0 / 2000 / 5000 / 5000). Other
   actions count only against the action cap and the session's own
   `max_actions`. Both caps are checked in the statement that takes the
   action's seq, so two racing actions cannot both pass either one. The
   refusal names the cap that refused it (`SandboxBrowserCaptureReadsMax`
   or `SandboxBrowserActionsMax`). `--follow` doubles its wait, up to 30
   seconds, while reads come back empty.
2. **Network reads page by change, not by seq.** With a seq cursor, a
   request read while pending was never read again, and with
   `errors_only` one that failed after the read was never read at all.
   Each request now has a version, bumped when it starts, ends or gets its
   body. A network read lists requests in version order after `after`,
   and `next_after` is the last version it looked at. A request is
   therefore listed again when it changes. Readers keep entries by `seq`;
   the CLI's `--follow` prints a request once, when it has ended. Console
   entries never change and keep paging by seq.
3. **A body read fits the output cap.** The base64 of 192 KiB is exactly
   256 KiB, so a binary body read overflowed vmmd's output cap and came
   back unreadable. `SandboxBrowserCaptureBodyReadMaxBytes` is now 128
   KiB, and a text body whose JSON escaping would still pass
   `SandboxTaskOutputMaxBytes` is cut further.
4. **Chromium's body buffers follow the budget.** Chromium was given a
   64 MiB body buffer for every page, iframe and worker. A page now gets
   the session's body budget, and an iframe or worker a quarter of it
   (`SandboxBrowserCaptureChildBufferDivisor`), at least 1 MiB.
5. **Wider redaction.** A header or URL parameter whose name contains
   `token`, `secret`, `password`, `passwd`, `session`, `auth`, `key`,
   `signature`, `credential`, `csrf` or `xsrf` is redacted. So are the
   parameters `code`, `sig`, `jwt` and `otp`. URL parameters are redacted
   in the query and the fragment of request URLs, console source URLs and
   the URL headers (`Location`, `Content-Location`, `Referer`, `Refresh`),
   so HAR `queryString` holds `[redacted]` too. Some ordinary names match
   (`author`, `keyword`); their values are lost, and no secret is kept.
6. **Smaller fixes.**
   - The guest forgets a body's place in the budget when its request rolls
     off; before, a session kept every old request in that list.
   - A capture socket that cannot be served logs and leaves the browser
     running.
   - `gregale_browser` says when a capture read was too large to return,
     instead of returning nothing.
   - The guest's remaining bounds (header, URL and text cuts, the HAR free
     space reserve, the buffer divisor) moved to `pkg/api/limits.go` and
     are pinned by a test. The MCP tool descriptions take their numbers
     from there.

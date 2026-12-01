# ADR-20261201180101 · Sandbox browser: Python browser API, downloads, session length

- **Status:** proposed (owner decisions, 2026-12-01: Python "Add to sandbox-e2b", downloads "Into the sandbox", session cap "Follow sandbox lifetime", Playwright MCP "Skip this round")
- **Date:** 2026-12-01
- **Amends (when accepted):** ADR-20261117065818 (a `gregale_browser` session's lifetime; actions report downloads), ADR-20261116182615 §1 (the browser saves downloads).
- **Builds on:** ADR-20261128180713 (actions API, live view), ADR-20261201081510 (recording timeline), the E2B-compatible Python client (`sdk/sandbox-e2b-python`).

## Context

A comparison with hosted browser products (Browserbase, Steel, Cloudflare Browser Run, AgentCore Browser, Browserless, Kernel, E2B) on 2026-12-01 found three gaps every one of them has closed and that are cheap for Gregale:

1. **No Python entry point.** Only the TypeScript agents SDK has `startBrowser`. Most browser-agent code is Python (playwright-python, browser-use, LangChain), and the Python client cannot even create a browser session (`browser` is not a `create` option).
2. **Downloads are refused.** `gregale-browser` sets `Page.setDownloadBehavior: deny`, so an agent that fetches an invoice, export or report gets nothing.
3. **Agent sessions end early.** A `gregale_browser` session lives at most `SandboxBrowserLifetimeSec` (30/60/60 min), shorter than the sandbox it runs in (`SandboxMaxLifetimeSec`, 1 h/4 h/24 h). A browser started through the SDK already lives as long as its sandbox.

Stealth, proxies and CAPTCHA solving are left out on purpose: they wait for an owner policy decision. Playwright MCP stays unexposed this round.

## Decision

### 1. Python browser API (`gregale-sandbox-e2b`)

- `Sandbox.create(..., browser=True)` sends `browser: true`: the session boots with Chromium running, so `sbx.browser()` then returns at once. As in the TS SDK, it needs at least `SandboxBrowserRAMMBMin` (1024 MB) of RAM, and apid's `422` names the limit when the caller asks for less. `browser_profile=` and `record=` pass through the same way.
- `sbx.browser(timeout=30) -> BrowserEndpoint` is the Python twin of TS `startBrowser`: starts Chromium if it is not running (`gregale-browser`, `gregale-browser --wait N`), exposes the CDP port privately and returns `cdp_url`, `headers` (the preview token as `Authorization: Bearer …`) and `token_expires_at`. Calling it again mints a fresh token. A browser that does not start in `timeout` raises `SandboxException` with the guest's output.
- It is a Gregale extension: E2B's Python SDK has no browser call, so nothing is renamed. Standard library only, like the rest of the client.
- Docs and the README show `playwright.chromium.connect_over_cdp(b.cdp_url, headers=b.headers)` and browser-use's CDP option. `docs/sandbox-migration.md` lists it under Gregale-only calls.

### 2. Downloads land in the sandbox

- When Chromium starts (and again after it restarts for a profile load), `gregale-browser` sets `Browser.setDownloadBehavior` to `allowAndName` into `/workspace/downloads/.incoming` with download events on, in place of the old per-page `deny`. A CDP client that sets its own behavior for its own context (Playwright's `accept_downloads`) keeps it; Gregale does not override a client.
- A finished download moves to `/workspace/downloads/` under the name the site suggested, made a plain file name (no directories, control characters or leading dots, at most 200 bytes), with ` (1)`, ` (2)`… on a clash. They are ordinary workspace files: read with the files API, the SDKs (`sbx.files.read("downloads/…")`, TS `session.readFile`) or commands, persisted and restored with the workspace, and counted against `SandboxWorkspaceMaxMB`. Nothing new is stored outside the sandbox or billed.
- One download may be at most `SandboxBrowserDownloadMaxMB` (0/100/500/1024 MB by plan, new in `pkg/api/limits.go`; 0 denies downloads). vmmd puts the plan's value in the browser's start command as `GREGALE_BROWSER_DOWNLOAD_MAX_MB`, an environment variable rather than a flag, so a guest from before downloads ignores it instead of refusing to start. A browser started from an SDK, without it, uses `SandboxBrowserDownloadDefaultMB` (100). `gregale-browser` follows `Browser.downloadProgress` and cancels a download that passes the cap or would leave the workspace under 16 MB free (`Browser.cancelDownload`), deleting the partial file.
- `gregale_browser` and the HTTP actions API report downloads in an action's result: `downloads`, each `{state, bytes}` with `path` (workspace-relative) once `completed`, else the `name`, and a `reason` when `canceled` (`too_large`, `workspace_full`, `canceled`). An action reports every download not yet reported in a final state, so one that starts after its action ended shows up in the next one; it waits, within its timeout, for one still `in_progress`. The agent tool drops downloads from the end when a result would not fit the inbox (`result_url` keeps them all); `gregale-browser` keeps the last 100.
- A recording (ADR-20261201081510) logs `download` events (path, bytes, state) in its timeline.
- Pages reach the web only in `web` network mode, so only those sessions can download; the egress policy applies to downloads like any request.

### 3. Agent browser sessions live as long as their sandbox

- `AdmitBrowserSession` sets a `gregale_browser` session's lifetime to the plan's `SandboxMaxLifetimeSec`. `SandboxBrowserLifetimeSec` is removed from `pkg/api/limits.go` and its docs.
- The idle close stays `SandboxBrowserIdleCloseSec` (5/10/10 min): an abandoned session still stops in minutes, so the longer cap only bills sessions an agent keeps using.
- The per-session action cap (`SandboxBrowserActionsMax`, 200/500/500) is unchanged. A day-long session can reach it; raising it is a later call once usage shows it.

## Consequences

- Python agents get the browser with two calls; the E2B-compatible client stays standard-library only.
- Agents can complete flows that end in a file. Downloaded files are untrusted content inside an untrusted sandbox, which is already the model; nothing leaves the sandbox unless the customer reads it out.
- Longer agent sessions cost customers more compute when an agent really works that long; the idle close bounds the rest.
- Old guests keep refusing downloads until the agent-base image with the new `gregale-browser` is released; apid's lifetime change needs no guest change.

## Rollout

Behind the existing switches: downloads and the lifetime change ship dark with `FAAS_SANDBOX_BROWSER` (and the actions API's `FAAS_SANDBOX_BROWSER_ACTIONS_API` for its result field). The Python client is unpublished (ADR-20261027090013 §12). Order: limits + apid, agent-base (`gregale-browser`), Python client, docs. Checks: unit tests (limits, admission, action result shape, Python client against `sdk/fakeapid`), the agent-base node tests for download tracking, and a metal test that downloads a file in a `web` session and reads it from `/workspace/downloads`.

## Alternatives

- **A separate Python agents SDK** (twin of `@gregale/agents-sandbox`): more surface to publish and keep in step; deferred (owner choice).
- **Downloads copied to object storage with a URL** (like screenshots): works after the session ends, but adds retention, a meter and billing; deferred (owner choice).
- **Fixed higher session caps** (e.g. 60/120/240 min): a second table to keep beside the sandbox lifetime for no gain while idle close already bounds cost.

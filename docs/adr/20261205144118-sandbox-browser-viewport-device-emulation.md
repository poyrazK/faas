# ADR-20261205144118 · Sandbox browser sessions: viewport and device emulation

- **Status:** proposed (owner decisions, 2026-12-05: input "presets + explicit", user agent "yes, with override", scope "browser sessions only", contexts "same as locale")
- **Date:** 2026-12-05
- **Amends (when accepted):**
  - ADR-20261128180713 §1 and ADR-20261117065818: a browser session's pages
    render at the viewport and as the device it asked for, not a fixed
    1280×800 desktop.
  - ADR-20261202083459 §2: a session that names a device sends that
    device's user agent in place of the desktop Chrome one.
- **Builds on:** ADR-20261204171327 §3 (settings travel in the start
  command's environment and are applied to the default context's pages
  only).

## Context

Every browser session renders at 1280×800, as desktop Chrome on Linux.
Responsive sites serve different layouts, menus and sometimes different
content to phones and tablets. An agent that checks a mobile checkout or
takes a phone screenshot cannot do that today unless it drives its own
Playwright context. Competitors offer per-session viewport and device
presets.

This is a device the customer names, not fingerprint evasion.
ADR-20261202083459 §2 still holds: no spoofed hardware, no CAPTCHA solving.
A device user agent names the session's real Chromium version.

## Decision

### 1. Two ways to name a device, plus a user agent

`POST /v1/sandboxes` gains three optional fields, for browser sessions only:

- `device`: a preset from `api.SandboxDevicePresets`, for example
  `iphone-15`, `pixel-8`, `ipad` or `desktop-hd`. A preset sets the size,
  the device scale, whether the device is mobile (a mobile device also
  emulates touch), and the user agent.
- `viewport`: `{"width", "height", "scale", "mobile"}` for an explicit size.
  Width and height are CSS pixels in
  [`SandboxViewportMinPx`, `SandboxViewportMaxWidthPx`/`SandboxViewportMaxHeightPx`]
  (240–3840 × 240–2160). Scale is in [1, `SandboxViewportMaxScale`] (4),
  default 1. `mobile` defaults to false. An explicit viewport keeps the
  desktop user agent.
- `user_agent`: 1–512 printable ASCII characters. It overrides the preset's
  user agent, or the desktop one. `{chrome}` in it stands for the session's
  Chromium version (`131.0.0.0`).

`device` and `viewport` are exclusive. A desktop session, or any session
without `browser: true`, that names any of them is refused with
`400 validation_failed`: a desktop's screen is set by `resolution`.

What is stored is the resolved device: `sandbox_sessions.viewport_width`,
`viewport_height`, `viewport_scale`, `viewport_mobile`, `user_agent` and
`device` (the preset's name, for display), each with a CHECK. A resumed,
restored or forked session therefore starts as the same device, and a fork
copies it. The preset table can change later without changing existing
sessions.

### 2. Presets

| name | CSS px | scale | mobile | user agent |
|---|---|---|---|---|
| `desktop` | 1280×800 | 1 | no | desktop Chrome (today's) |
| `desktop-hd` | 1920×1080 | 1 | no | desktop Chrome |
| `laptop-hidpi` | 1440×900 | 2 | no | desktop Chrome |
| `iphone-15` | 393×852 | 3 | yes | Chrome on iOS (`CriOS/{chrome}`) |
| `iphone-se` | 375×667 | 2 | yes | Chrome on iOS |
| `pixel-8` | 412×915 | 2.625 | yes | Chrome on Android (`Pixel 8`) |
| `galaxy-s24` | 360×780 | 3 | yes | Chrome on Android (`SM-S921B`) |
| `ipad` | 820×1180 | 2 | yes | Chrome on iPadOS |

Adding a preset is a code change in `pkg/api`, documented in
docs/sandbox-migration.md.

### 3. Browser sessions

vmmd's start command (`fcvm.sandboxBrowserStartCommand`) prefixes
`GREGALE_BROWSER_VIEWPORT=WxH@scale`, `GREGALE_BROWSER_MOBILE=1` and
`GREGALE_BROWSER_USER_AGENT_B64` (the user agent, base64, so it never
carries shell syntax). It adds each one only when it is set and passes the
pattern checks, which apid runs and vmmd runs again. A guest from before
this ADR ignores the variables and starts at 1280×800.

`gregale-browser`:

- starts Chromium with `--window-size=W,H`;
- applies three overrides through the locale watch
  (ADR-20261204171327 §3), on every page of the browser's default context,
  before the page runs:
  - `Emulation.setDeviceMetricsOverride` (size, scale, mobile);
  - `Emulation.setTouchEmulationEnabled` for a mobile device;
  - `Emulation.setUserAgentOverride`, with `{chrome}` replaced by
    Chromium's version;
- leaves contexts a client creates alone, as for locale: a Playwright
  `newContext({viewport, userAgent, isMobile})` keeps its own settings;
- has the live view follow the active page's real size. Frames already
  carry it (`deviceWidth`/`deviceHeight`); the first frame's default and
  the input clamp use the session's viewport instead of 1280×800.

Screenshots (`--screenshot`, `gregale_browser`'s `screenshot: true`)
capture the emulated viewport at one image pixel per CSS pixel, so a
high-density device's screenshot stays within the action's size cap. The
override and the capture are on different DevTools sessions, where Chromium
already captures one image pixel per CSS pixel: the capture is not scaled by
the density (2026-12-22; scaling shrank a phone's screenshot threefold). The
live viewer takes each frame's shape.

An Android device's user agent override carries matching client hints
(`userAgentMetadata`: platform, version, model, mobile). Chrome on iOS
sends none, so an iOS device's override has none either.

### 4. Surfaces

- `gregale_browser` `open` gains `device`, `viewport` and `user_agent`.
- CLI: `gregale sandbox session create --device NAME | --viewport WxH[@scale] [--mobile] [--user-agent UA]`;
  `gregale sandbox browser devices list` lists the presets.
- SDKs: `device`, `viewport`, `user_agent` on create.
- Session reads return the stored values (`device`, `viewport`,
  `user_agent`).

## Consequences

- One snapshot still restores as many sessions (invariant 5): the device
  arrives with the start command, after the restore.
- Release skew: new proto fields and guest variables are ignored by older
  vmmd and guests, which start at 1280×800 as today.
- Six nullable columns, expand-only.
- The overrides cover the default context's pages. Out-of-process iframes,
  workers and service workers keep the desktop user agent. This is
  documented.

## Alternatives considered

- **Presets only.** Rejected: customers testing a breakpoint need an
  arbitrary width.
- **Explicit only.** Rejected: getting a phone's size, scale, touch and user
  agent right by hand is the part customers get wrong.
- **Never change the user agent.** Rejected: many sites pick their mobile
  site from the user agent alone, so a phone-sized desktop is not a phone.
- **Emulate every page, client contexts included.** Rejected for the same
  reason as locale (ADR-20261204171327): Blink lets one DevTools client hold
  a device override, and a customer's own Playwright context would lose its
  viewport.
- **Desktop sessions too.** Rejected for now: a desktop's screen is
  `resolution`, and resizing its X screen per device is a separate change.

## Rollout

Expand migration, then apid (accepts and stores), agentd/schedd/vmmd (carry
and run), then the agent-base image (applies), then CLI and SDKs. Nothing
is flag-gated: a session that names no device starts exactly as before.

# ADR-20261204171327 · Sandbox sessions: locale, timezone and geolocation

- **Status:** proposed (owner decisions, 2026-12-04: source "explicit, proxy as default", scope "browser + desktop sessions", geolocation "any lat/long, opt-in")
- **Date:** 2026-12-04
- **Amends (when accepted):**
  - ADR-20261128180713 §1 and ADR-20261117065818: a browser session starts with the locale, timezone and location it asked for.
  - ADR-20261124075005 §2: a desktop session's start command carries its locale and timezone.
  - ADR-20261202083459 §1: an egress proxy may name the country it exits in.
- **Builds on:** ADR-20261201180101 §2 (session settings travel in the start command's environment).

## Context

Every browser and desktop session runs as en-US in UTC, with no location.
Agents that test localized sites, compare regional prices or check a
consent banner see what a US visitor at Greenwich would see. A session that
leaves through a customer's proxy in Germany still says `en-US` and UTC,
which is inconsistent rather than private: sites see a German IP with an
American browser on London time.

Competitors offer per-session locale, timezone and geolocation. This is
configuration the customer states, not fingerprint evasion (ADR-20261202083459
§2 still holds: no spoofed hardware, no CAPTCHA solving).

## Decision

### 1. Three optional session settings

`POST /v1/sandboxes` gains, for browser and desktop sessions only:

- `locale`: a BCP 47 tag of 2–35 characters such as `de-DE` or `pt-BR`
  (`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`).
- `timezone`: an IANA zone such as `Europe/Berlin`, checked against the
  zone database apid embeds.
- `geolocation`: `{"latitude", "longitude", "accuracy"}`, latitude in
  [-90, 90], longitude in [-180, 180], accuracy in metres in [1, 100000]
  (default 100). Browser sessions only: a desktop's Chromium is the
  customer's, with no DevTools connection to set it (§4).

Any other session that names them is refused (`400 validation_failed`).
They are stored on the session (`sandbox_sessions.locale`, `timezone`,
`geo_latitude`, `geo_longitude`, `geo_accuracy_m`, each with a CHECK), so a
resumed, restored or forked session starts with the same values. A fork
copies them.

### 2. A proxy's country is the default

- An egress proxy may name the ISO 3166-1 country it exits in
  (`country` on `POST /v1/sandbox-egress-proxies`, stored on
  `sandbox_egress_proxies.country`). Only countries in
  `api.CountryDefaults` are accepted, each with a default locale and
  timezone; one with several zones takes its most populous.
- At admission, a session that leaves through a proxy with a country and
  leaves `locale` or `timezone` unset gets the country's default. Geolocation
  is never derived: a location is the caller's statement.
- The resolved values are what the session stores; nothing is derived later.
- Without a proxy country, unset values stay unset: Chromium keeps en-US and
  UTC, and no location.

### 3. Browser sessions

vmmd's start command (`fcvm.sandboxBrowserStartCommand`) prefixes
`GREGALE_BROWSER_LOCALE`, `GREGALE_BROWSER_TIMEZONE` and
`GREGALE_BROWSER_GEO` (`lat,long,accuracy`) when set. Values are validated
in apid and again in vmmd against the same patterns before they reach a
shell; a guest from before this ADR ignores the variables.

`gregale-browser`:

- starts Chromium with `TZ` (every page's zone), `--lang`
  (`navigator.language`) and `--accept-lang` (the `Accept-Language`
  header), and
- keeps a browser-level DevTools session, as downloads do, that grants the
  `geolocation` permission and, on every page of the browser's default
  context, sets `Emulation.setLocaleOverride` (headless Chromium formats
  `Intl` in en-US whatever `--lang` says) and
  `Emulation.setGeolocationOverride` before the page runs. Pages still ask
  through the Geolocation API and get the stated one.
- leaves contexts a client creates alone: Blink lets one DevTools client
  hold a locale or timezone override and refuses a second, so a customer's
  Playwright `newContext({locale, timezoneId, geolocation})` keeps its own.
  The zone is never an override, so it holds everywhere.
- reports ready (starts its relay) only once that session has attached,
  and finishes a profile load only once it has re-attached, so no page runs
  without the location.

### 4. Desktop sessions

agentd's desktop start command prefixes `TZ`, `LANG` (`de_DE.UTF-8` from
`de-DE`) and `LANGUAGE` when set, so the desktop's clock, Xfce and the apps
it starts, Chromium included, agree. The desktop image gains `tzdata` for
the clock; it compiles no glibc locales, so `LC_ALL` is left alone and
programs that format with glibc locales keep C formatting while Chromium and
translated apps follow `LANGUAGE`. Geolocation is refused for desktop
sessions.

### 5. Surfaces

- `gregale_browser` `open` gains `locale`, `timezone` and `geolocation`.
- CLI: `gregale sandbox session create --locale --timezone --geolocation lat,long[,accuracy]`,
  `gregale sandbox browser proxies add --country`. `gregale_desktop` keeps
  its arguments; a desktop session takes them on create.
- SDKs: `locale`, `timezone`, `geolocation` on create; `country` on proxy create.
- Session reads (`GET /v1/sandboxes/{id}`) return the stored values.

## Consequences

- One snapshot still restores as many sessions: the values arrive with the
  start command, after the restore, never in the capture (invariant 5).
- Release skew: new proto fields and guest environment variables are
  ignored by older vmmd and guests, which then start en-US/UTC as today.
- Five nullable columns and one on proxies, expand-only.
- A proxy country that is wrong gives a wrong default; the caller overrides
  it per session.

## Alternatives considered

- **Look the proxy's exit IP up in a geo-IP database.** Needs a database to
  ship and refresh, and a proxy's exit can change per request. The
  customer knows where their proxy exits.
- **Derive geolocation from the proxy country.** Rejected: a location is a
  statement the caller makes, not one Gregale invents.
- **Overrides on every page, timezone included**, as Playwright's own
  `locale`/`timezoneId` do. Rejected: Blink refuses a second client's
  override, so a customer's Playwright context with its own locale or
  timezone would fail on a session that set one.
- **Flags and environment only.** Rejected: headless Chromium's `Intl`
  stays en-US whatever `--lang` or `LANG` say (checked on metal), and
  there is no flag for a location.

## Rollout

Expand migration, then apid (accepts and stores), agentd/schedd/vmmd (carry
and run), the agent base and desktop images (apply), then CLI and SDKs.
Settings ride the existing browser and desktop switches.

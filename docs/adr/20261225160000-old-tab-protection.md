# ADR-20261225160000: Tabs opened before a deploy keep their release

- **Status:** accepted (owner decisions 2026-12-25); ships as preview, off
  except for allowed accounts
- **Date:** 2026-12-25
- **Related:** ADR-259 (revision pins), ADR-570 (public routing snapshot),
  ADR-1446 (default rollouts), ADR-20261124160000 (Next.js builds)

## Context

A single-page or server-rendered app loads parts of itself later: a script
when a page opens, an image when it scrolls into view. The file names carry a
hash, so a deploy removes the old names. A tab opened before the deploy then
gets 404 for a script and breaks until the visitor reloads. The same happens
during a canary, when a page comes from one release and its script request
reaches the other.

Gregale can already keep a replaced release reachable
(`revision_pin_ttl_seconds`, `X-Gregale-Revision`), but the app must send the
header itself. Browsers do not send headers for scripts, styles or images.

## Decision

1. **Opt-in per app, 24 hours by default.** `old_tab_protection` uses the
   existing pin window. Turning it on sets 24 hours when the window is 0; it
   can be up to 7 days.
2. **Missing files come from kept releases.** When an app instance answers a
   browser's script, style, image, font or worker request with 404, or with an
   HTML page, the gateway asks up to 3 other releases of the same scope,
   newest first, and sends the first answer that has the file. When none has
   it, the visitor gets the original answer. A path every release answered it
   lacks is remembered for a minute; one that a release could not answer for
   (busy, or out of time) for 5 seconds. `Sec-Fetch-Dest` identifies these requests: page
   code cannot set it, so an API call never matches.
3. **Next.js page data and server actions follow the tab.** The build sets
   `NEXT_DEPLOYMENT_ID` to the deployment ID, at build and at run time, for
   Next.js 14 and later. Next sends it back as `x-deployment-id` or `?dpl=`,
   and the gateway routes such a request to that release while it is kept.
   An unknown or expired ID routes as usual and never fails the request. When
   no instance of that release can take the request, the serving release does,
   unless a firewall check already read the request's body.
4. **Every other request, including the app's own API calls, goes to the
   serving release.** Old page code calling a new API is the app's contract
   to keep.
5. **A bad release is never kept for its tabs.** Releases that were aborted
   or rolled back, by any kind of rollback, are not asked, whatever their pin
   window.
6. **The app needs `max_concurrency` 2 or more.** The old release runs beside
   the new one. That leaves out Free, which runs one instance. An app that
   loses the room with its plan keeps the setting, and the gateway ignores it.

## Rejected

- **A cookie naming the release.** A cookie belongs to the browser, not the
  tab: opening a second tab would move the first one. Setting it on pages
  would also stop caches from storing them.
- **Copying files to a CDN at build.** Gregale does not know which paths an
  app serves as files, and it would add a second store to keep in step.
- **Sending every request of an old tab to the old release.** Only Next.js
  marks its requests, and old API code would run against new data for days.

## Consequences

- A kept release that answers wakes like any other and bills while it runs.
  Each attempt counts toward the app's traffic limits.
- Anyone can forge `Sec-Fetch-Dest` and ask for made-up paths, which wakes up
  to 3 kept releases. This adds nothing new: a revision pin already lets a
  client wake a kept release.
- A build that reuses an earlier build's output keeps that deployment's ID.
  Its requests reach the earlier release while it is kept, which runs the same
  code.
- A canary's customer stage is not asked for files: whoever is not one of its
  customers must not get its unreleased code. Its customers reach it by the
  identity on the request itself.
- Next.js apps built from a Dockerfile get files only, unless they set
  `NEXT_DEPLOYMENT_ID` themselves.
- **Version skew:** an older guest-init ignores the new build field, and an
  older gateway ignores the setting. Both leave today's behaviour.

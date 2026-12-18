# ADR-20261206194509 · Sandbox browser sessions: import and export logins (storage state)

- **Status:** proposed (owner decisions, 2026-12-06: "pass-through only", format "Playwright storageState", "applied on top" of a saved profile, surfaces "API + CLI, SDKs, agent tool + MCP")
- **Date:** 2026-12-06
- **Amends (when accepted):**
  - ADR-20261128180713 §3 (browser actions): two action kinds,
    `storage_state_import` and `storage_state_export`.
- **Builds on:** ADR-20261128180713 §2 (saved browser profiles: the guest
  reads and sets cookies over the browser target), ADR-20261027090013
  (the files API and file links stream a workspace path from the
  session's VM), ADR-20261206083500 (the `start` process's watch of every
  page).

## Context

A login lives in a browser's cookies and, for many apps, in its
`localStorage`. Saved browser profiles (ADR-20261128180713 §2) keep a
session's logins on the platform, but there was no way to bring a login
in from somewhere else (a developer's own browser, a Playwright test
setup, another provider) or to take one out. Playwright's
`context.storageState()` is the common format for this: Playwright,
browser-use and most agent frameworks read and write it, so a file made
anywhere could be loaded into a Gregale session and back.

The file holds credentials. The owner chose not to add a stored-credential
surface: Gregale moves the file but never keeps it.

## Decision

### 1. Format: Playwright `storageState`

```json
{"cookies": [{"name": "sid", "value": "…", "domain": ".example.com", "path": "/",
              "expires": 1798761600, "httpOnly": true, "secure": true, "sameSite": "Lax"}],
 "origins": [{"origin": "https://app.example.com",
              "localStorage": [{"name": "token", "value": "…"}]}]}
```

Cookies on every domain and `localStorage` per origin, as Playwright
writes them (`expires: -1` is a session cookie). Other keys (Playwright's
`indexedDB`, a cookie's `partitionKey`) are ignored on import and not
written on export. `sessionStorage` and IndexedDB are not carried.

### 2. Two browser actions

- **`storage_state_import`** `{path, remove?}` reads the file at `path` in
  `/workspace` and loads it into the browser's default context: each
  cookie is set (one with the same name, domain and path is replaced) and
  each origin's `localStorage` items are set (other items stay). With
  `remove: true` the file is deleted once read, whether the import worked
  or not. The result counts what was loaded: `{cookies, origins,
  skipped}`; `skipped` counts expired or malformed cookies, which do not
  fail the import.
- **`storage_state_export`** `{path?}` writes the default context's
  cookies and `localStorage` to `path` (default
  `/workspace/storage-state.json`), mode 0600, replacing a file there. The
  result is `{path, cookies, origins, bytes}`, never the values.

Both are page actions for counting (the session's action cap), take no
`dialog` and no screenshot, and act on the default context only: contexts
a CDP client created are its own, as with locale and device
(ADR-20261205144118).

### 3. Import

Cookies go in over the browser target (`Storage.setCookies`), as a saved
profile's do. `localStorage` is set per origin in a temporary tab in the
default context whose requests to that origin are answered inside the
browser (CDP `Fetch` fulfils them with an empty page), so the import
sends nothing over the network and works in any network mode. The tab
bypasses service workers, which would otherwise answer the navigation
past `Fetch` and run the site's code there. The tab is closed afterwards,
on a timeout too, and a later action closes one left behind; the
session's tabs and active tab do not change.

Each origin is a navigation, so the per-origin work stops 5 s before the
action's timeout (30 s on every plan). The cookies are always set; the
answer counts the origins applied and `origins_left`, those not reached.

With a saved profile the import is applied on top of it: the profile
loads at session start and the import overwrites what it names. A
read-write profile then saves the result at close like any login.

### 4. Export

Cookies come from the browser target (`Storage.getCookies`).
`localStorage` is read the same way as import sets it, for the origins
the session has seen: every origin a top-level page of the default
context navigated to since the browser started, most recent first (the
`start` process records them; iframes are left out, since they bring
ad and tracker origins), then the `https` origin of each cookie's
domain, at most `SandboxBrowserStorageStateOriginsMax`. An origin with no
items is left out. Like import, the reads stop 5 s before the timeout;
the answer's `origins_left` counts the origins not read, the least
recently visited ones, and the CLI says so. Origins seen only in an earlier session of a profile, with no cookie,
are not found; reopening the site finds them.

### 5. Pass-through: Gregale never stores the file

The actions carry a path, not the file. The file moves into and out of the
VM through the files API or a file link, which stream between the caller
and the session's VM without storing anything (ADR-20261027090013).
Action rows hold only `path` and `remove`; results hold only counts.
Recordings get a `storage_state` timeline event with the counts. Logs
never carry values. The file in `/workspace` is the session's like any
other: it goes with the session, a fork or a pause's capture.

"Import at create" is a client step, not a create field: the CLI's
`--storage-state FILE` and the SDKs' `storageState` option create the
session, write the file to `/workspace/.gregale-storage-state-<uuid>.json`
and import it with `remove: true`.

### 6. Surfaces

- API: `POST /v1/sandboxes/{id}/actions` with `kind:
  storage_state_import` / `storage_state_export` and `storage_state:
  {path, remove}`; files API and file links carry the file.
- CLI: `gregale sandbox session create --storage-state FILE`; `gregale
  sandbox browser load-state <id> FILE` and `gregale sandbox browser
  save-state <id> [--output FILE]` (stdout by default), over the files API;
  in the command tree, `gregale sandbox browser state import` and `state
  export`.
- SDKs: TS `storageState` on create, `session.loadStorageState(state)`,
  `session.storageState()`; Python `storage_state=` on create,
  `browser_load_storage_state(state)`, `browser_storage_state()`.
- Hosted MCP: `gregale_sandbox_browser_storage_state_import` and
  `_export` with a `/workspace` path; the file moves with
  `gregale_write_sandbox_file` / `gregale_read_sandbox_file`. Export
  answers the path and counts, so cookie values never enter the model's
  context unless it reads the file.
- Not the `gregale_browser` agent tool (decided while building, against
  the surfaces first chosen): an agent thread's browser session has no
  workspace the agent can write or read, the reason `upload` and `har`
  are not its actions either (ADR-20261128180713 §3). A path-based
  import or export there could only round-trip within one session, and
  carrying logins between sessions would need Gregale to keep them,
  which §5 rules out. A browser profile is the agent's way to keep
  logins.

### 7. Limits

In `pkg/api/limits.go`: `SandboxBrowserStorageStateMaxBytes` (4 MiB, the
file either way), `SandboxBrowserStorageStateCookiesMax` (3000, Chromium's
own cap per profile), `SandboxBrowserStorageStateOriginsMax` (200). A
larger file is refused before anything is loaded. No billing beyond the
action.

## Consequences

- Logins move in and out in the format the ecosystem already uses, with
  no new place where Gregale keeps credentials.
- The file sits in `/workspace` until removed. The CLI and SDKs remove it
  on import and read it then delete it on export; an API caller that
  leaves it there leaves a credential in the session's disk.
- Version skew: an older guest refuses the two kinds ("unknown kind"); an
  older vmmd refuses them the same way. The kind CHECK on
  `sandbox_actions` grows (v6), added NOT VALID then validated.

## Alternatives

- **Saved, sealed login states.** Convenient (named, reusable), but a new
  stored-credential surface to seal, list, audit and bill. Rejected by the
  owner; saved profiles stay the on-platform way.
- **A `storage_state` field on create.** Would put the file in the create
  request and the session row. Rejected for pass-through; the CLI and
  SDKs give the same one-step experience.
- **`localStorage` through `DOMStorage.setDOMStorageItem`.** Needs a frame
  of the origin to exist; the temporary fulfilled tab works for any
  origin.

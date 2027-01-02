# ADR-20261230093736 · Browser errors in Gregale Issues

- **Status:** proposed (owner decisions 2026-12-30); off behind the capability `issue-browser-errors`
- **Date:** 2026-12-30
- **Builds on:** ADR-380 (Issues), ADR-1113 (deployment source maps), ADR-20261205221000 (browser ingest keys), ADR-20261207194149 (Issues beta), ADR-20261223211542 (automatic capture).
- **Decision:** a small browser package, or one script tag, reports a page's unhandled errors to Issues with a public key that belongs to one app and works only from the site addresses the customer lists.
- **Owner decisions (2026-12-30):**
  1. The customer adds a package or a script tag. Gregale does not insert a script into pages.
  2. Hobby, Pro and Scale. Browser errors count toward the existing Issues limits and can use at most half of each.
  3. An event holds the error type, message, stack trace, page path without its query string, browser name and version, and the page changes and failed requests (method, path and status) just before the error. No IP address, cookies, clicks or form fields. The app may add its own tags and an opaque user ID.
  4. Source maps for browser bundles are built before the beta opens.

## Why the public key shapes the design

Anyone who opens the page can read the key and send any event with it from a script, because an `Origin` header is only trustworthy in a browser. So a browser event is treated as an unverified claim:

- It never joins a server-side issue. It has its own source kind (`browser`) and grouping version, so a forged event cannot regress, reopen or pad an issue the server reported.
- It never names a customer. The user ID is shown on the occurrence and is not used for customer impact, which stays based on verified requests.
- It cannot set its own fingerprint, request ID, trace ID or environment.
- The response counts accepted and dropped events. It holds no issue ID, limit or usage number.
- Draft fixes are refused for browser issues, because the evidence an agent would act on, with the source at hand, can be written by anyone. That includes a fix from an earlier explanation that read a browser error, even if the browser issue has since been split out. Explanations stay available: they open no pull request and already treat evidence as data.

## Keys

- `issue_browser_keys`: app, environment, name, the key, 1 to 10 allowed origins, last use, revocation. At most 10 active keys per app.
- A key is `gib_` and 32 random bytes. It is public by design, so it is stored as it is and can be read again later.
- The key does not expire: it is built into pages that may stay open for a long time. Revoking it stops it at once.
- Cloning an environment leaves the keys with production.
- `GET`, `POST` and `DELETE /v1/apps/{slug}/issue-browser-keys`; `gregale debug issue browser-key list|create|revoke`.

## Ingest

`POST /v1/issue-events/browser` with `Authorization: Bearer gib_…` and 1 to 10 events in at most 64 KiB. The preflight allows any origin, and the `POST` checks the key's origins, as `/v1/events` does.

- An event may name the deployment that built the page. It must belong to the key's app. Without one, the event is filed under the environment's live deployment (in production, the one that has traffic), so a page left open across a release can be filed under the newer one.
- An app without a live deployment gets `409`.
- The server removes the query string and fragment from the page path, request paths and script addresses, whatever the package sent. It reads the browser's name and major version from `User-Agent` and stores only those.
- An event ID is recorded once per app, so a retry after a new release went live does not count twice.
- One bad event is dropped and counted, and the rest of the batch is kept.
- A key sends at most 5 batches a second (burst 20) to each apid. An address that sent many wrong keys can still use a valid one.

## Limits

Browser events use at most half of the plan's issues, retained events and events per minute.

- At half of the retained events, the oldest **browser** event makes room. Server events are not removed to stay within the browser share.
- At half of the issues, a new browser issue is dropped and counted; events for known issues are still recorded.
- `issue_events.browser` marks the rows, and the triggers that count an app's retained events count these too.

## Grouping

`browser-v1` (version 6) groups by error type and failure site:

- With source maps, the first application frame's original file and function, and the message when the function has no name.
- Without them, minified names say nothing and change on every build. The group is then the message with its numbers and IDs removed, and the script's path without its content hash.

Browser extension frames are not application frames, and an error made only of them is dropped. So is "Script error.", which is all a browser shows of an error in a script from another site.

## Source maps (slice 3)

Browser maps attach to a deployment by the path a script is served at. Frames match on path, so the host or CDN does not matter. A page that is still open after a release runs older bundles: if the deployment has no map for a path, a map from another of the app's deployments is used only when every deployment that has that path has the same bundle digest.

- `PUT`, `GET` and `DELETE /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps`; `gregale debug issue browser-map publish|list|delete`. The command reads a build output and sends no source text.
- They have their own storage, because server maps' limits and format do not fit. A React and a Next.js app with large libraries had maps of up to 1.8 MiB without source text and 332,000 mappings; server maps stop at 512 KiB and 100,000. Next.js also writes maps in sections, which may overlap by a few columns.
- One map: 8 MiB without source text and 1,048,576 mappings. One deployment: 1,000 maps. One app: 20 deployments and 64 MiB compressed. Over that, the maps of the oldest deployments go, those without traffic first. Releases share a map that did not change.
- Mapping happens before the event is recorded, so reading a large map does not hold the app's lock. One map decodes at a time per apid, one error uses the maps of at most 8 scripts, and 64 MiB of decoded maps stay in memory. If maps cannot be read, the page gets a retryable `503`.
- A map names what is at a position, not the function around it. A frame's function is the name its caller uses, when the caller is the app's own code and called it directly. Without that name, the issue's group also uses the message.
- Maps published after an error arrived do not change it.

### Maps from Gregale's builds

`gregale.issue-source-maps.json` (ADR-1743) also takes the browser's directories, with or without the server's `directory`:

```json
{"version": 1, "browser": [{"directory": "/app/.next/static", "url_prefix": "/_next/static"}]}
```

- It works where ADR-1743 does: Node source builds on Gregale. The guest reads the same final filesystem that the image is made from, and the image is not changed. A site that must not serve its maps has to leave them out of its public files and publish them with the CLI.
- **A browser map never fails a build.** ADR-1743 fails a build without its server maps, because that build's maps are fixed once it is live. Browser maps can be added to a deployment at any time, so a missing or refused map is a line in the build log.
- Maps are collected only for an app with a browser key. Without one no page can report an error, and only accounts that have the capability can create one. `builderd` needs no flag of its own.
- The guest writes one compressed file beside the image: 32 MiB and 1,000 maps at most. `builderd` treats it as untrusted, because the VM ran the customer's code: it checks the build's IDs, every path, digest, size and map, and never reads past a fixed size.
- Maps are stored just after the build succeeds, so they do not delay a deployment. If `builderd` stops in between, they are missing and can be published with the CLI.
- A deployment that reuses a cached image copies the maps of the deployment that built it. The build cache keeps builds that collected maps apart from those that did not.

## Slices

1. Keys, ingest, limits, grouping, API and CLI, dark.
2. `@gregale/issues-browser` and the script tag.
3. Browser source maps: storage, mapping, API and CLI, and collecting them from Gregale's builds.
4. Dashboard and customer page, journey, capability to beta, flag on.

## Rejected

- **Inserting the script in the gateway:** it rewrites customer pages, breaks content security policies and caching, and adds work to every page.
- **Reusing the analytics browser key:** those keys belong to a project environment, not an app, and are already in pages whose owners never agreed to collect errors.
- **A separate allowance:** it needs new numbers per plan and more storage, for a source anyone can write to.

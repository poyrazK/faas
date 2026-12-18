# ADR-20261207225454 · Derived objects: public buckets render a missing object once, through the app

- **Status:** accepted (owner 2026-12-07: feature chosen over keyless
  bindings, jobs over a prefix and read-only bucket mounts; full scope)
- **Date:** 2026-12-07
- **Amends:** ADR-20261104221012 (public bucket active content: a rendered
  object obeys the same refusal), the public bucket reads of
  `docs/object-storage.md`.

## Context

Compute and object storage meet in four places today: bucket bindings (S3
credentials in app secrets, optionally key-scoped), upload triggers and
notification rules (a write calls an app or a queue), upload routes, and
public mounts (`--public --serve-at /assets` serves objects on the app's
hostname without waking it).

The pattern customers then build by hand is a derived object: a thumbnail, a
resized or re-encoded image, a PDF's first-page preview, a compiled asset.
Today they either render every size eagerly on upload (a trigger that cannot
know which sizes will be asked for, and that pays for all of them), or route
every view through the app (which wakes it on every request and gives up the
public mount). CDN image services and S3 Object Lambda exist for this reason.
Gregale holds both halves (the edge that serves the bucket and the app that
can render), so it can join them: serve what exists from the bucket with
the app asleep, and wake the app only for what does not exist yet.

## Decision

### 1. Derive rules on public buckets

A public bucket carries up to `api.MaxObjectDeriveRulesPerBucket` (20) derive
rules, stored in `object_derive_rules`:

| Field | Meaning |
|---|---|
| `name` | stable id, `^[a-z][a-z0-9-]{0,62}$`, unique per bucket |
| `pattern` | object key pattern the rule renders, e.g. `w{width}/{key...}` |
| `route` | app path Gregale calls to render, e.g. `/_derive/thumb`; never a platform path (`/v1/internal…`, `/v1/synthesize`, `/v1/invocations…`), which the app path serves ahead of the app, refused when set and again at render |
| `source` | optional key template of the object it renders from, e.g. `{key}` |
| `values` | optional allow-list per placeholder, e.g. `{"width":["100","200","400"]}` |
| `max_bytes` | largest rendered object stored, default 10 MiB, at most 32 MiB and the backend's single-PUT limit |
| `enabled` | off keeps the rule without rendering |

Only public buckets take rules: a derived object exists to be served from
the mount. A rule on a private bucket answers `409 object_derive_requires_public_bucket`.

### 2. Pattern syntax

A pattern is an object key with placeholders. `{name}` matches one or more
characters other than `/`; `{name...}` matches the rest of the key, `/`
included, and appears at most once. Literal text may surround placeholders
(`w{width}`, `{key...}.webp`). Names match `^[a-z][a-z0-9_]{0,31}$` and
are unique within the pattern. The pattern is anchored at both ends; it is
compiled once to a regular expression. `source` may use only the pattern's
placeholders. Every placeholder named in `values` must be in the pattern;
a value outside its list is a plain `404`, without waking the app.

When several rules of a bucket match a key, the one with the longest literal
prefix wins, then the lowest name; the API refuses two rules with identical
patterns.

### 3. Render on miss

The public read handler serves a key exactly as before. Only when the
provider answers `404` for a `GET` or `HEAD` of a key that a rule matches
(a `HEAD` renders too, so it agrees with the `GET` after it, and gets the
headers only), while the bucket's account is on a plan that runs app code
(the edge reads the rules with the account's plan, so a downgrade to Free
stops renders at once):

1. The placeholder values are checked against `values`.
2. A recent `404` from the app for the same key (60 s, in memory) is
   answered `404` again without waking the app or spending a limiter.
3. A per-bucket render limiter (5/s, bursts 20) and a per-client limiter
   (1/s, bursts 5) are spent; past either the viewer gets `429`. A
   per-gateway cap of 16 renders in flight answers `503` with `Retry-After`.
4. Concurrent misses for one bucket and key on a gateway share one source
   check and one render.
5. If the rule has a `source`, the gateway `HEAD`s the source object. A
   missing source is a `404` without waking the app, so random keys cannot
   wake it; it is not remembered, because the source may still be
   uploading.
6. The gateway sends the app `GET <route>?<placeholders>&source=<source>` (`source` is a reserved placeholder name)
   through the normal app path on the viewer's host, so the app wakes as for any
   request and the app's edge rules apply. The result is stored for every
   viewer, so the render request carries only an allow-list of the viewer's
   headers (the request ID and the edge's client-address and scheme headers):
   no `Accept`, `Accept-Language`, `User-Agent`, cookies, credentials,
   conditionals or `Range` that could make one viewer pick what all get. It
   asks for `Accept-Encoding: identity`, sends `User-Agent:
   gregale-derive/1`, and sets `X-Gregale-Derive-Rule`,
   `X-Gregale-Derive-Bucket`, `X-Gregale-Derive-Key` and
   `X-Gregale-Derive-Source`. A render times out after 30 s; storing it has its own 60 s budget.
7. The app's answer:
   - `200` with a valid, non-active `Content-Type` and a body within
     `max_bytes`: stored at the key, then served with the mount's
     `Cache-Control` and `X-Gregale-Derive: rendered`.
   - `200` with `Cache-Control: no-store` or `private`: served with
     `Cache-Control: no-store`, not stored.
   - `404` or `410`: the viewer gets `404`, remembered for 60 s.
   - Anything else, an active type (HTML, SVG, XML, JavaScript: the bucket is
     served on the app's origin, ADR-20261104221012), no type, a
     `Content-Encoding` other than identity (the bucket stores the object's
     bytes, not a compressed copy), or a body past `max_bytes`:
     `502 object_derive_failed`, without the app's body.
8. A served render is an anonymous public read like any other: it keeps the
   read's admission, its body is reserved against the anonymous egress
   ceiling (gateway safety) or recorded as egress after delivery, and it is
   paced by the edge's transfer limiter. Every viewer sharing a render is
   metered for its own copy; a miss that serves no body is refunded.

A request whose path the app serves directly (a viewer calling the route
itself) is an ordinary app request: only the gateway stores, so a forged
`X-Gregale-Derive-*` header writes nothing.

### 4. Storing the rendered object

The gateway writes the object through the same tracked gateway write the S3
gateway uses (`BeginTrackedGatewayUpload`, origin `gateway`, subject
`derive:<rule name>`), so it is admitted against the bucket, account and
organization ceilings, counted in stored bytes, recorded as a provider request,
receipted, recovered after a crash, and emits `object.created` like any other
write (upload triggers and notification rules see it). The bucket's default
encryption and write protection apply.

A refused write (`account_bytes`, a fence, an outage) still serves the
rendered bytes once, with `Cache-Control: no-store` and
`X-Gregale-Derive: rendered-unstored`, and counts
`faas_object_derive_renders_total{outcome="unstored"}`. The limiters bound
how often that can wake the app.

Two gateways may render the same key at once; both write and the last write
wins. Renders must be deterministic for their key, which the key names
(size, format) make natural.

### 5. Where it runs

Rendering needs the bucket-admin write path, so it runs on the control-plane
edge. A compute-node edge that serves public reads itself
(`object_storage.compute_public_reads`) forwards a miss that a rule matches
to the control plane instead of answering `404`; the forwarder already sends
every other mount request there.

### 6. Invalidation

A derived object is an ordinary object: delete it (or its prefix) and the
next view renders it again. `gregale bucket derive purge APP BUCKET RULE
[--source KEY]` deletes the objects a rule rendered, found through the
derive receipts (`subject_id = 'derive:<rule name>'`), optionally only those
rendered from one source. It lists only keys the render still owns: the
key's latest completed tracked write is the render and no completed deletion
came after it. Each key is deleted only while the object there still has the
ETag the render stored, so an object the customer wrote over a render, even
outside a tracked write, is kept (`skipped`). A call handles 100 keys in key
order and returns a cursor (`next`, passed back as `after`); the CLI follows
it. Receipts name the rule, so a deleted or renamed rule's objects can still be purged by its old name (without `--source`, which needs the pattern). Version the key (`w200/v3/cat.png`) when a renderer changes. Deleting a
rule keeps the objects it rendered.

### 7. Surfaces

- API: `GET|PUT /v1/apps/{app}/buckets/{bucket}/derive-rules` (whole set,
  like notification rules) and `DELETE …/derive-rules/{name}`,
  `POST …/derive-rules/{name}/purge`; `storage:manage` and the bucket write
  grant to change or purge, `storage:read` (or manage) and the read grant to
  list.
- CLI: `gregale bucket derive list|set|delete|purge`.
- `gregale.yaml`: `derive:` on a bucket entry; a deploy makes the rules the
  manifest created match the list, keeps hand-set rules, and fails on a
  name clash (the `triggers` contract).
- Metrics: `faas_object_derive_renders_total{outcome}` (stored, unstored,
  not_found, source_missing, refused_value, failed, limited, busy, no_store)
  and `faas_object_derive_render_seconds`.

### 8. Release

The `object-storage-derive` capability (preview, Hobby and up: a render runs
app code, like triggers) gates rule creation; an account without it gets
`403 object_storage_derive_unavailable`. A gateway renders only for rules
that exist; the edge does not read capabilities. Revoking the capability
therefore stops new rule writes but not renders for rules already saved, as
with Datadog destinations: to stop one account's renders, delete its rules
(`gregale bucket derive delete`, or `set` with an empty list). A plan that no
longer allows triggers stops renders at once, and the existing object storage
kill switch and restore fence close rendering with the rest of the mount.

## Consequences

- A thumbnail service is one rule and one route; the app sleeps on every
  hit and renders each size once, only when it is asked for.
- Rendered bytes count as stored bytes and app invocations, so they are
  billed and capped by what exists; there is no new meter.
- The render limits are constants in `pkg/api/limits.go`, beside the public
  read limits they extend; they can move to runtime config with them.
- Not in this ADR: rendering for private buckets through signed URLs,
  copying derive rules into full environment clones (a clone's bucket starts
  without rules), and automatic invalidation when a source is overwritten
  (the receipts make it possible later: an `object.created` on a source can
  purge its derived keys).

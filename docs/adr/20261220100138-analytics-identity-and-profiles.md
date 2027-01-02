# ADR 20261220100138 · Product analytics: end-user identity, profiles and erasure

- **Status:** proposed (owner decisions 2026-12-20; caps, anonymous visitors and subject-cohort flag targeting 2026-12-21)
- **Date:** 2026-12-20
- **Amends:** ADR-20261117084505 (product analytics), ADR 20261119102741
  (cohorts), ADR-20261205221000 (event sources), ADR-20261208165344 (cold tier)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Product analytics counts two kinds of unit: customers (a Gregale tenant of
the builder's app) and end-user subjects. A subject is an opaque string the
app attaches to an event; Gregale stores only
`sha256(environment_id ‖ 0x00 ‖ subject)` in `analytics_events.subject_hash`
and nothing else about the person.

That is enough for apps whose users are signed in from their first event. It
breaks for the common web case: a visitor browses, signs up, and from then on
is known by an account ID. Before sign-up the browser has only a random
identifier, so the visitor's pre-sign-up events and post-sign-up events are two
units. A landing → sign-up → first-order funnel cannot be measured, and
retention counts the same person twice. Builders solve this with PostHog's or
Amplitude's `identify`, which merges the anonymous history into the user, and
with person profiles that hold properties such as plan or company.

The owner chose before this record (2026-12-20):

1. **Merge model:** a link table from anonymous identifiers to users, resolved
   when a query runs. Stored events are never rewritten.
2. **Profiles:** small. Up to 10 string properties per user, with the same
   limits as event properties, usable in filters, breakdowns and cohorts.
   Gregale still stores only hashes of identifiers.
3. **Who links:** browser keys and server keys both may link. An anonymous
   identifier links to one user; the first link wins and a browser cannot
   re-point it. Server keys and `track()` may correct a link.
4. **Also in scope:** erasing one user's data, a browser SDK package that
   keeps an anonymous identifier, and a lookup view of one user.

## Decision

### 1. Identify

An **identify** says "anonymous identifier *A* is user *U*". It travels in
the existing batch, in its own `identities` array next to `events` (and
`exposures` on the runtime endpoint), so it shares the ingest key and the
rate limit:

```json
{"events": [{"name": "order_completed", "subject": "user_17", "customer_ref": "acct_42"}],
 "identities": [{"anonymous_id": "anon_7f3c…", "subject": "user_17"}]}
```

A batch may carry only identities. An older apid ignores the field instead of
counting the entries as invalid events, and links resolve at query time, so
their order relative to events does not matter. The runtime SDKs gain
`flags.identify(anonymousId, subject)` (Node, Python) and
`Identify(anonymousID, subject)` (Go), sent with the next event batch. Up to
`AnalyticsIdentitiesPerBatch` (100) identities ride in a batch. Like
exposures, identities do not count against `FlagEventsPerMonth`: the ingest
rate limit and the per-user bound below bound them, and the response counts
them by outcome (`linked`, `unchanged`, `conflict`, `limit`, `invalid`).
Profile properties (§4) arrive on identities in slice 2.

apid hashes both identifiers with the environment, as it hashes subjects
today, and writes:

```
analytics_subject_links (
  environment_id uuid,
  anonymous_hash bytea,      -- 32 bytes
  subject_hash   bytea,      -- 32 bytes, the user
  source         text,       -- app | server | browser
  linked_at      timestamptz,
  PRIMARY KEY (environment_id, anonymous_hash)
)
```

Rules, enforced in the insert:

- **First link wins.** A browser identify for an anonymous hash that already
  links to a different user is dropped and counted as `identity_conflict`.
  A server key or `track()` re-points it (`source` records who did).
- **One level only.** A user cannot be linked as someone else's anonymous
  identifier, and an anonymous identifier cannot itself have links. A hash
  that has a profile is a user too. Merging two known users is refused
  (`identity_conflict`). This keeps resolution a
  single lookup and stops a browser from folding one user into another.
- **Bounded.** A user has at most `AnalyticsAnonymousIDsPerSubject` (100)
  anonymous identifiers; later ones are dropped and counted
  (`identity_limit`).
- An identify whose two identifiers hash the same is a no-op.

### 2. Resolution at query time

Every query that counts subjects (event series, funnels, retention, paths,
saved insights, dashboards, release reviews) resolves the
unit as

```sql
COALESCE(l.subject_hash, e.subject_hash)
FROM analytics_events e
LEFT JOIN analytics_subject_links l
  ON l.environment_id = e.environment_id AND l.anonymous_hash = e.subject_hash
```

so a link applies to the whole hot window the moment it is written, and
re-pointing or erasing a link changes past results with no rewrite. Customer
queries are unchanged. A subject's flag breakdown value is still taken from its
earliest event carrying the flag, now across all of its resolved events.

Experiments do **not** resolve links. Their units are the exposure subjects
recorded at evaluation, and a browser link must never move a unit between
variants (ADR-20261205221000 already keeps browser events out of
experiments). Subject experiments read raw events by subject, so those reads
leave out browser events (slice 3): otherwise anyone holding a page's
publishable key could add conversions for a subject.

Archived days (Scale, ADR-20261208165344) answer only per-day counts and
downloads. A day's subject count resolves links as they stand when the day is
archived. Downloads keep each event's raw `subject_hash`; adding a resolved
column is left to the lookup slice (§7).

### 3. Anonymous visitors without a customer

Today an event must name a customer (`analytics_events.customer_id` is
`NOT NULL`, and the ingest API refuses events that name none). A visitor who has not signed up belongs to no customer.

An event from a **browser key** may therefore omit the customer if it has a
subject. `customer_id` becomes nullable. Customer-unit queries ignore such
events, as subject queries already ignore events without a subject. Server
keys and `track()` keep requiring a customer.

This is an expand change, but a release N-1 apid reading a row with a null
customer would mis-handle it. Events without a customer are accepted only
behind the `analytics_anonymous_visitors` platform flag, which is turned on
after every apid runs a release that reads them (docs/release-compatibility.md).
The owner confirmed this approach on 2026-12-21. meterd's exports read such
rows too, so it needs the release as well. While the flag is off the event is
counted `invalid`, as before; turning it off again keeps stored events
readable.

A CHECK keeps the rule in the table: a row without a customer has a subject
and came from a browser key. An event that names an unknown customer is still
dropped as `unknown_customer`, not stored as anonymous. An archived day's
event count and value cover events with a customer, and its subject columns
events with a subject, so archived and raw series agree. Exports leave
`customer_id` out of an anonymous visitor's event.

Such an event needs nothing but the browser key, which any page visitor can
copy, so it can take only part of what the environment shares (amended
2026-12-25):

- **Quota.** Anonymous visitors' events count against the monthly event quota
  and take at most `AnalyticsAnonymousEventsQuotaPercent` (50) of it.
  `flag_event_usage.accepted_anonymous` counts them; the ones over it are
  dropped as `quota`. The rest stays available for events that name a customer.
- **Names and property keys.** They register neither, because both are bounded
  per environment and never freed. An event whose name no other event has
  registered is dropped as `name_limit`; an unregistered property key is left
  off the event. The customer guide must say so when the flag is turned on:
  send each event name and property once from the server or for a signed-in
  visitor first.

### 4. Profiles

```
analytics_subject_profiles (
  environment_id uuid,
  subject_hash   bytea,
  properties     jsonb,          -- ≤ 10 string keys
  first_seen     timestamptz,
  last_seen      timestamptz,    -- last time the profile was set
  PRIMARY KEY (environment_id, subject_hash)
)
analytics_profile_keys (environment_id uuid, key text, PRIMARY KEY (environment_id, key))
```

- Set through an identity's `properties` (a merge: given keys are set,
  others kept) and through a batch's `profiles` array (`{"subject": …,
  "properties": {…}, "unset": ["k"]}`) for changes outside sign-in. At most
  `AnalyticsProfilesPerBatch` (100) ride in a batch, applied after its
  identities; like identities they do not count against the event quota.
  The SDKs send them with `setProfile` / `set_profile` / `SetProfile`.
- The table holds no customer: the lookup view (§7) reads the user's
  customers from their events.
- Keys and values follow event properties: `^[a-z][a-z0-9_]{0,63}$`, values
  up to 256 bytes, at most `AnalyticsProfilePropertiesMax` (10) per profile
  and `AnalyticsProfileKeysPerEnvironment` (50) distinct keys per environment.
  Over-limit keys are dropped and counted.
- Only the user's profile is kept; anonymous identifiers have none. A change
  for an anonymous identifier that links to a user writes the user's
  profile. An app or server key creates profiles, from an identity's
  `properties` or a `profiles` item. A browser key, which is public, only
  changes a profile that exists (its subject's or the user's it links to),
  so a page cannot fill the plan's cap with made-up users; otherwise the
  change is counted as `unknown_subject` (review 2026-12-21). An identity
  whose link is refused (`identity_conflict`, `identity_limit`) writes no
  profile.
- A profile is a current value, not history: filters and breakdowns use what
  the profile holds when the query runs, as PostHog's person properties do.
  Subject trends, funnels and retention filter with a `where` key
  `profile.<key>` and break down with `by=profile:<key>`; account queries
  refuse both. Ranges served from the archive take no filter or breakdown
  today, and so none by profile. Cohorts by profile are §5.
- A profile is deleted when its `last_seen` (the last time it was set) has
  left the plan's analytics retention and its user has no event inside
  retention, under its own hash or an anonymous identifier linked to it. The
  sweeper checks activity, so ingest adds no write per event and an active
  user keeps a profile set once at sign-up (review 2026-12-21).
- Profiles per environment are capped by plan (`Limits.AnalyticsProfilesMax`).
  New profiles over the cap are dropped and counted; existing ones keep
  updating.

### 5. Subject cohorts

A cohort (ADR 20261119102741) may now have `unit: subject`. Its rules may use
profile properties (`profile.plan = pro`) as well as events. Membership is
stored as subject hashes. Subject cohorts filter and break down analytics
queries, and they target flags (owner 2026-12-21):

- The runtime bundle carries each targeted subject cohort's member hashes,
  bounded by `AnalyticsCohortMaxMembers`, and the environment ID the hashes
  are salted with.
- The SDK hashes the request's subject (`withSubject`) exactly as apid does
  and checks membership locally; the raw subject never leaves the app.
- A new SDK capability, `subject-cohort-targeting-v1`, gates rules on subject
  cohorts. Older SDKs skip such a rule, as they do for `cohort-targeting-v1`
  rules today.
- Membership refreshes on the existing cohort schedule from hot-tier events
  and current profiles.

Slice 7 settles bundle size (32 bytes per member hash) and whether large
cohorts ship as a filter instead of a list. Cohort events on the bus
(ADR-20261218100941) stay customer-only.

### 6. Erasure

`DELETE …/insights/subjects/{subject}` (CLI `gregale insight user delete`,
needs `ManageProjectSecrets`-level permission like export destinations)
erases one user:

1. In one transaction: the profile, every link to or from the user, subject
   cohort memberships, and a row in `analytics_subject_erasures`
   (environment, subject hash, anonymous hashes, requested_at).
2. Hot events whose subject hash is the user's or one of its anonymous hashes
   are deleted in batches by the retention sweeper.
3. Archived days: downloads skip erased hashes immediately; a background job
   rewrites each affected sealed part without them and records completion.
   Per-day summaries are aggregate counts and are kept.

The request returns `202` with an erasure ID; `GET` on it reports progress.
Events already delivered to export destinations are outside Gregale; the docs
say so. The subject is given in the clear in the request path only to compute
the hash; it is not logged or stored.

### 7. Lookup view

`GET …/insights/subjects/{subject}` returns the profile, first and last seen,
the number of linked anonymous identifiers (hashes cannot be shown as raw
IDs), subject cohorts it belongs to, and its 50 most recent resolved events.
CLI `gregale insight user show`, and an MCP tool in the diagnose toolset.

### 8. Browser SDK

`@gregale/analytics-browser` replaces the paste-in snippet in the docs:

- keeps a random anonymous identifier in `localStorage` (cookie fallback),
  attached as `subject` until `identify()` is called;
- `track(name, properties?, value?)`, `identify(subject, properties?)` (sends
  the identify item, then uses `subject`), `set(properties)`, `reset()`
  (new anonymous identifier, for sign-out);
- batches, `keepalive` flush on `pagehide`, never throws, no dependencies,
  published with the other SDKs.
- sends its clock as `sent_at` with every batch. When that is more than a
  minute off, `POST /v1/events` moves the events' `at` by the difference
  before the age and skew limits apply, so a device with a wrong clock keeps
  its events;
- reads who the visitor is from storage at every call, so a sign-out in one
  tab holds in the others, and keeps one client per key and page;
- with `pageviews`, the first `page_viewed` of an arrival (not a reload or the
  back button) carries the other site's host as `referrer` and the link's
  `utm_source`, `utm_medium` and `utm_campaign`. Nothing else of the query is
  sent, and a tag with an `@`, encoded or not, is left out, because both can hold personal data
  or tokens. `gregale insight setup` registers the five properties.

The snippet stays documented for pages that cannot load a package.

### 9. Limits

New entries in `pkg/api/limits.go`:

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `AnalyticsProfilesMax` (per environment) | 0 | 1,000 | 50,000 | 500,000 |

(owner 2026-12-21; provisional until the financial model carries analytics
storage)

and constants `AnalyticsAnonymousIDsPerSubject` (100),
`AnalyticsProfilesPerBatch` (100), `AnalyticsProfilePropertiesMax` (10),
`AnalyticsProfileKeysPerEnvironment` (50), and
`AnalyticsAnonymousEventsQuotaPercent` (50, §3). Free refuses identify and set with the existing 402 plan problem, as it
refuses other analytics writes.

## Consequences

- Subject queries gain one indexed join. The link table is small next to
  events (one row per anonymous identifier); its primary key serves the join.
- Re-pointing a link changes past results. That is the intended trade for
  "no rewrite", and the lookup view shows when the link was made and by whom.
- A publishable key can still claim an unlinked anonymous identifier for any
  user. It cannot take over a linked one or merge two users, and browser data
  never reaches experiments.
- Anonymous visitors make subject-only rows; their count adds to the event
  quota as any event does.
- Hashes are unsalted beyond the environment, as today; a guessable subject
  (an email) can be confirmed by someone holding the hash. Unchanged by this
  record.

## Slices

1. Links: migration, `identities` in both event endpoints, SDK `identify`
   (Node, Python, Go), resolution in every subject query and the archived
   day summary, link expiry, docs.
2. Profiles: migration, identity `properties` and `profiles` items, SDK
   `setProfile`, `profile.<key>` filters and `profile:<key>` breakdowns,
   expiry, limits.
3. Anonymous visitors: nullable `customer_id`, browser events without a
   customer behind `analytics_anonymous_visitors`.
4. Browser SDK package and docs.
5. Lookup view: API, CLI, MCP.
6. Erasure: API/CLI, hot delete, archive rewrite.
7. Subject cohorts.

Each slice ships dark under the existing `product_analytics` platform flag.

## Rejected alternatives

- **Rewrite `subject_hash` on identify.** Exact and simple to query, but
  every identify becomes a bulk update on the largest analytics table, it is
  irreversible, and sealed archive days cannot be rewritten in place.
- **Forward-only identity.** No new reads, but the pre-sign-up half of every
  funnel stays split, which is the problem this record exists to solve.
- **Rich profiles (free-form JSON, email, name).** Would make Gregale store
  end-user personal data in the clear for every builder; small string
  profiles cover filters and breakdowns.
- **Last link wins for browsers.** Lets anyone on a page reassign another
  visitor's history.

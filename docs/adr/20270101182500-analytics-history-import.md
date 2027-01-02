# ADR-20270101182500: Import analytics history from another tool

- Status: proposed 2027-01-01
- Date: 2027-01-01
- Amends: ADR-20261117084505 (product analytics), ADR-20261205221000 (event
  sources and export)

## Context

A team that moves from PostHog or Mixpanel starts with empty reports. Our
events must be at most two days old when they arrive (`FlagEventMaxAge`), so
there was no way to bring history: a funnel or a retention report said nothing
useful for weeks, and the old tool had to stay paid for.

## Decision

1. **The CLI reads the files; the API takes batches.** `gregale insight import
   create FILE...` reads PostHog batch exports (JSON lines), Mixpanel raw
   exports, and JSON lines or CSV. No vendor credentials reach Gregale and no
   server fetches customer URLs. The CLI maps names to snake case, leaves out
   the tool's own `$` events except page views, and drops events exported
   twice by their PostHog `uuid` or Mixpanel `$insert_id`.
2. **An import can stop and go on.** An import is a row that expects numbered
   batches of up to 1,000 events. A batch it already holds adds nothing, so a
   retry never counts twice. The SHA-256 of the files identifies the import
   and the SHA-256 of the mapping its settings: the same command goes on where
   it stopped, and the same files with other settings are refused, because
   their events would count twice.
3. **The plan's retention, at most 90 days.** The range is fixed when the
   import starts. Older events would be swept at once, or belong in days that
   are already sealed in the archive (ADR-20261208165344), which an import
   must not change. The range stays one day clear of those, and every batch
   checks it again.
4. **An allowance of its own.** A month's imports may hold as many events as
   the plan's monthly event quota, on top of it. Taking history from the live
   quota would make a team lose live events in the month it moves. The
   allowance has its own row (`analytics_import_usage`), so an import and live
   events never wait for each other. A batch that does not fit is refused
   whole.
5. **Reports only.** Imported events carry the source `import`. They count in
   series, funnels, retention, paths and saved insights. Like browser events
   they never reach experiments, cohorts or rollout metrics: nothing here
   decided what those users saw. Webhook and bucket destinations leave them
   out, because the customer already has them; the raw export includes them.
6. **People and customers.** The tool's user identifier becomes the subject,
   hashed like a live one, so a person the site tracks under the same
   identifier is one person. An event may also name a customer by external
   reference. When the account has no such customer, the event is kept under
   its subject alone. A PostHog `$identify` event links the identifier from
   before the sign-in to its user (ADR-20261220100138 §1). Such a link follows
   the rule of a browser's: it never re-points an identifier that has a user.
   A batch carries at most 100 of them and records them before its events, so
   a batch that fails is sent again with its links.
7. **An import can be undone.** Every event carries its import's ID.
   `gregale insight import delete` removes them 10,000 at a time. An import
   that waited for a new allowance took events from several months, so
   `analytics_import_months` keeps what it took from each, and each gets its
   own back. Event names that only imports added and nothing uses any more are
   freed (`flag_event_names.imported`).
8. **Old names leave room for new ones.** An environment holds 100 event names
   and 50 property keys, and a live event over that is dropped. An import adds
   names only up to 80 and 40. The CLI reads what the environment holds and
   refuses files that do not fit before it starts.

`analytics_import` is a platform flag, off by default. An older apid or meterd
would count imported events in experiments and send them to destinations, so it
is turned on only once every node runs this release. Listing and undoing
imports work without it.

## Consequences

- Two sources for one day count twice. The CLI tells the customer to set
  `--until` to the time live events started; it cannot know whether two
  different identifiers are one event.
- On Scale, an imported day that later moves to the archive can no longer be
  undone.
- User profiles and feature flag decisions are not imported. Of identities,
  only PostHog's `$identify` is; `$create_alias` does not say which of its two
  identifiers is the user.
- An undo keeps property keys, because finding out whether one is still used
  reads every event of the environment, and sign-in links, which go with the
  identifier's last event.
- The importer knows two vendors' file formats, which can change. An unknown
  file is refused; CSV is the way around it.

## Validation

- Store tests on Postgres: resume, replay, order, allowance, undo, and that
  experiment units and conversions ignore imported events.
- API tests for the range, the flag, plans and every refusal; CLI tests for
  both vendors' formats, gzip, CSV, time zones and a resumed import.

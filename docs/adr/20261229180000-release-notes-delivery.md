# ADR-20261229180000: Release notes are sent when a release takes over

- Status: accepted (owner decision 2026-12-29: "Slack, email, webhooks")
- Capability: `release-notes` (preview)
- Extends: ADR-20261225190000 (release notes), ADR-20261020085706 (release
  notices to channels)

## Context

`gregale release notes` answers only when someone asks. Teams want the notes to
arrive by themselves where they already read about releases.

## Decision

1. **Per app, opt-in.** `app_release_notes_delivery` holds up to five Slack or
   email channels and the time delivery was turned on. Releases that took over
   earlier are not announced. Changing the channels keeps that time.
2. **When:** once per release, after it took over production: a completed
   rollout that got all traffic, or a project release activation that is not a
   rollback. The time of a canary is its completion and of a manual split its
   100%, not their first traffic. A release that a newer one replaced in between is announced
   too, because the newer release's notes start after it. Previews and other
   environments are not announced.
3. **Once:** `release_notes_sends` has one row per release. apid finds new
   releases every 30 seconds, claims rows under a lease, and queues the channel
   notice and the webhook deliveries in the same statement that marks the row
   sent. `attempts` fences a worker whose lease ended.
4. **Channels** use the release notice outbox that meterd already delivers
   (`release_approval_events`, event `release_notes`), with its retries. The
   notice is bounded: 12 items, a 700-byte summary, a Slack section under 3,000
   characters. PagerDuty is refused: a release is not an incident.
5. **Webhooks:** event `release.notes.ready`, for app and account webhooks. It
   is sent only when a filter names it, never through the all-events filter, so
   an existing receiver does not start to get it.
6. **GitHub Releases:** the docs give a workflow step that uses the customer's
   own workflow token. The Gregale GitHub App gets no `contents: write`.
7. **Cost:** none. An AI summary is included only if someone already asked for
   it. When GitHub cannot be read, five tries over about 15 minutes come first;
   then the notes go out without commits and say so. Any other error is tried
   18 times over about 13 hours; then the release is marked `skipped`.

## Consequences

- A meterd older than this change would render the notice as an approval
  request. The capability is in preview; turn it on only after meterd runs this
  release.
- Turning the capability off marks waiting releases `skipped`; they are not
  announced later.

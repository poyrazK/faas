# ADR-20261126190000 · Refresh on publish for exact cache routes

**Status** Accepted for the D13 beta
**Date** 2026-11-26

## Context

A purge removes the existing response immediately. For a content publish, the
app owner wants visitors to keep receiving that response while one replacement
is fetched and checked.

## Decision

The app-scoped API queues one refresh for the selected exact GET rule and
hostname. The gateway worker uses the public request admission path and the
existing cache response checks. A parked app waits for a ready target unless
the request explicitly permits a wake. An expired lease records an interrupted
attempt so a worker restart cannot silently repeat an origin dispatch.

A complete, cacheable 200 response up to 128 KiB can publish. The operation
allocates a revision in the response-cache ledger under the same lock as a
purge. The accepted public response is temporarily retained in PostgreSQL for
gateway replay. Its configured cache windows still determine expiry. A newer
publish for the same rule and hostname releases the previous replay payload.

Each gateway stages the replacement, then switches the exact cache key to
that revision and fences earlier in-flight fills. Versioned shared cache keys
isolate a newer replacement from writes by a gateway still applying it.
Gateway support and receipt acknowledgements are tied to the serving
process's current registration. An accepted receipt records confirmation
time once every serving gateway has applied the revision before freshness
expires.

## Grouped publications

An app may submit the primary rule and up to four additional exact paths on
one hostname. A single lease covers the group. The first route owns the wake
option, and each later route uses ready capacity. The worker publishes one
revision only after every member passes cache validation. An ineligible member
records its path on the receipt.

Each gateway stages all versioned responses before switching the keys under
one fill lock. Legacy workers cannot claim grouped jobs. A separate current
boot acknowledgement controls group admission during gateway rollouts.
Recovery after confirmation replays members that remain current, so a later
publish for one path can leave the other members' cache windows intact.

## Release verification

When a caller supplies an expected release ID, the worker verifies one
matching origin `X-Content-Version` header per selected route after the normal
cacheability checks. The expectation stays in the control plane and is never
sent to the guest. An absent, invalid or mismatched ID prevents the group from
allocating a cache revision. Receipts retain the expected ID and the failed
path, plus the observed ID when it is valid and different.
Verified jobs have their own queue states so only workers that understand
release checks can claim them during a rollout.

## Undo a verified publish

An opted-in request can copy the previous eligible confirmed payload for the
same hostname and exact rule set into a separate undo snapshot. Its normal
replay lifetime remains independent of the snapshot. The operator can use
the snapshot once after confirmation, for five minutes at most and within
15 minutes of the source publish. A purge deletes the app's snapshots.
Overlapping publications and rule changes invalidate them.

Undo uses the publication ledger lock, checks the current rules and active
gateways, and inserts a new revision with the entire snapshot. The app is
never contacted. Restored responses keep their original age and share an
expiry no later than the smallest configured max age or the snapshot
deadline. The existing gateway confirmation path acknowledges the restore.

## Refresh after production deploy

An app can opt into one verified hostname and a group of exact public GET
rules. Gateways discover committed, full production cutovers within the
admission window and create one receipt per deployment. The plan's save
time excludes retrospective work. The deployment identity and plan version
fence both publication and unconfirmed gateway replay. Each origin pick is
checked before the fetch. The deployment page reads the same receipt and
undo history as the manual flow.

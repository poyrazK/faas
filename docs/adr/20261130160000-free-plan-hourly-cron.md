# ADR-20261130160000: One hourly cron on Free; more delayed tasks on Hobby and Pro

Status: Accepted

Amends spec §4.4 (event-shaped primitives are paid-only) and the plan limits
in `pkg/api/limits.go` that CLAUDE.md lists as hard limits (financial model
§1 as amended by ADR-1430).

## Context

Free has no async at all: crons, queues, async invoke, delayed tasks and event
subscriptions are all 0. The most common thing a hobbyist wants to try is a
scheduled job, such as refreshing a cache or sending a daily digest. Today
they have to upgrade before they can see a cron run once. The async review of
2026-11-30 listed this as the largest Free gap.

Hobby allows 5 delayed tasks per app and Pro 50. A Hobby app can hold 10,000
queued messages, so the delayed-task cap is the outlier, low enough that a
simple "remind me in an hour" feature runs out with a handful of users.

## Decision

1. **Free gets one cron per account (and so per app), at most hourly.**
   - `CronLimitPerApp` and `CronLimitPerAccount` go from 0 to 1.
   - A new limit, `CronMaxRunsPerHour`, caps how often one cron may fire: the
     number of minutes of the hour its schedule selects
     (`cronexpr.RunsPerHour`). Free is 1; 0 (no cap) on the paid plans.
   - Every write checks it: the cron create and update API, `gregale.yaml`
     and CLI deploys (deployment cron staging), source-ref deploys and
     project apply (crons found in a repo scan). A
     too-frequent schedule is refused with `402 plan_cron_too_frequent`,
     which carries the limit and the observed runs per hour. A restore of
     the previous cron set is exempt so a rollback never fails on it.
   - schedd's plan gate also refuses a too-frequent schedule, so a cron
     written on a paid plan pauses after a downgrade to Free, as over-quota
     crons already do. `gregale cron list` shows it as paused by the plan.
     A manual run (`gregale cron run`) is still allowed: it is one wake.
   - A Free cron run is an ordinary wake, billed against the Free GB-hour
     allowance like visitor traffic. Every other Free async limit (queues,
     async invoke, delayed tasks, event subscriptions, triggers) stays 0.
2. **Delayed tasks per app: Hobby 5 → 100, Pro 50 → 1,000.** Pro moves with
   Hobby so a higher plan never allows fewer delayed tasks. Scale keeps the
   1,000,000 cap-check ceiling.

## Consequences

- Cost: at most 24 extra wakes per Free account per day. With the default 60 s
  idle timeout and Free's 256 MB, that is about 0.1 GB-h a day (3 GB-h a
  month), inside the 20 GB-h monthly allowance the financial model already
  prices for Free.
- `plan_crons_not_allowed` is no longer returned for Free. It remains the
  answer for an unknown plan.
- docs/plans.md and docs/error-codes.md are regenerated from the code;
  docs/crons.md describes the Free cron.

# ADR-20261223220000 · Larger and repeated AI model evaluations

- **Status:** accepted (owner 2026-12-23: extend evaluations, no live mirroring)
- **Date:** 2026-12-23
- **Amends:** ADR-1431 (evaluations).

## Context

`gregale ai evaluate` judges a route's candidate model on up to 50 captured
calls, once. That is few calls for a small difference in quality, and says
nothing about next week's traffic. Mirroring live calls to the candidate would
answer both, but doubles the provider cost of all traffic and puts a second
call on the serving path.

## Decision

- A sample may have 200 calls. The default stays 20. An evaluation counts as
  interrupted after 90 minutes, or its sample size plus 10 minutes when that
  is longer: that many calls at the four-at-a-time limit, each at its timeout.
- `PUT /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}` repeats
  an evaluation every 6 to 168 hours (default 24). `GET` lists a route's
  schedules and `DELETE` ends one. A target has at most one schedule.
- outboundd starts the due runs as ordinary evaluations, so caps, accounting,
  retention and the limit of 20 per route and UTC day apply unchanged.
- A run judges only calls captured after the last run that finished and
  before it started. A failed run's calls are left to the next one.
  With no such call it is skipped, so a quiet route costs nothing.
- A schedule keeps the integration and model it was set for. When the target
  at its position is another one, or the judge is gone, it pauses until it is
  set again. It is never moved to a different model by itself: a queued run
  whose target has changed fails as `outbound_ai_evaluation_target_changed`.
- A run is skipped, and the schedule goes on, while its last evaluation is
  still open, at the daily limit, or while the account cannot use the gateway.
- Schedules cannot start a canary. Nobody is watching a run at 03:00.
- outboundd runs up to four evaluations at once and two per account, so a
  200-call one does not hold up other accounts. An evaluation somebody asked
  for is claimed before scheduled ones of an account with as many running.
- Setting a schedule again with the same target keeps its next run, so
  applying the same configuration twice does not spend twice.

## Alternatives rejected

- **Live mirroring.** Rejected by the owner; see Context.
- **A customer cron that calls the API.** It would judge the same calls again
  on a quiet route, and hold a key only for that.
- **An alert on a failed verdict.** Left out: the results are in the
  evaluation list. It can be added as an ordinary alert rule later.

## Consequences

- The evaluation checks are widened under new constraint names. A release
  before this one still writes valid rows. An older outboundd judges at most
  50 calls and starts no scheduled runs.
- Rolling the migration back needs the evaluations over 50 calls deleted
  first.

# ADR-20261228160000 · Customers rate the agents they buy

- **Status:** proposed (owner decisions 2026-12-28)
- **Date:** 2026-12-28
- **Extends:** ADR-20261222164500 (agents sold to customers), ADR-20261227203000
  (the public agent page), ADR-20261222121500 amendment 7 (scores of a run)
- **Capability:** `agent-offers` and the platform flag `agent_run_scores`. Off
  until both are on.

## Context

A seller sees whether a run succeeded, not whether its customer could use the
result. A stranger on the public page sees a price and a description, and nothing
from the people who paid.

## Owner decisions (2026-12-28)

1. A customer answers with thumbs up or down and an optional comment.
2. The public page shows the share of happy customers only if the seller turns
   it on, for all its agents at once, and only after enough customers rated. The
   seller cannot remove a single rating.
3. Every customer can rate. Only customers who were charged count publicly.

## Decision

1. **A rating is a score of the run.** It is stored in `agent_run_scores` as
   `customer_rating`, 1 or 0, from the new source `customer`, with the tenant as
   rater. So version statistics, `score_below` and the redaction and retention of
   comments work on it without new code. A key or a visitor cannot write that
   name, and deleting scores skips that source.
2. **The run's customer rates it** once it has finished, on the hosted page or
   with `PUT /v1/platform-tenant-self/agent-runs/{id}/rating`. A new rating
   replaces the earlier one; `DELETE` takes it back. It needs the scope that
   starts runs. Failed runs can be rated too.
3. **The seller reads all of them** with `GET /v1/agent-offers/{agent}/ratings`:
   the newest 100 with their comments, and the summary the public would see.
4. **The public number counts customers, not runs.** Each customer has one vote per
   agent, its newest rating of the last `AgentRatingWindowDays` (365), and only if
   it had a run of that agent charged above zero. Below
   `AgentRatingPublicMinCustomers` (5) nothing is shown. A waived charge still
   counts: otherwise waiving it would remove a bad rating. Comments are never
   public.

## Known limits

- A seller can delete an agent and create it again under the same name. Only the active
  agent's ratings count, so this starts from zero: it loses the good ones too.
- A seller can create tenants, charge them on paper and rate through them. Gregale
  does not see the seller's money, so it cannot tell. The page therefore says
  "charged customers" and not "verified buyers".
- Runs that a plan includes cost nothing by themselves, so a customer that only
  used included runs does not count publicly.

## Rejected

- **Stars.** Fewer people answer, and an average of mostly 1s and 5s says less.
- **A table of its own.** Two places for the same thing, and the version
  statistics would need both.
- **Public comments.** They would need moderation.
- **Showing a number from the first rating.** One customer would be recognizable,
  and 100% of one says nothing.

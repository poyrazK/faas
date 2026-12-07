# ADR-20261207081550 · Settled AI calls carry cost below a millicent

- **Status:** accepted
- **Date:** 2026-12-07
- **Amends:** ADR-990 (AI price lists and cost caps), ADR-1120 (pipelined
  settlement: the settled cost is worked out inside the existing second round
  trip).

## Context

The gateway priced every settled AI call rounded up to a whole millicent, so
a budget never under-counted. A call is often worth less than a millicent or
a few, so the rounding inflated what `ai usage`, the cost caps, end-user and
tag budgets and the request log reported. The prod load test of 2026-12-06
settled 12,046 calls of 4.2 millicents each as 5: 60,230 millicents for
50,593 worth, 19 % over. A real Gemini Flash-Lite call (9 input and 4 output
tokens) is worth 0.25 millicents and was settled as 1, four times over. The
owner chose (2026-12-07) to keep the remainder durably rather than in memory
or by storing every cost in a finer unit.

## Decision

1. A settled call keeps its exact cost: whole millicents and the remainder
   below one millicent, in 1/60,000,000 millicent, the scale the price sum
   already uses (`AIUsageRecord.CostMillicents` and `CostFraction`).
2. The caller/model day row (`outbound_ai_usage_daily.cost_fraction`) holds
   the remainders. Settling a call adds its remainder; each time the sum
   reaches a millicent, the call settles at its whole millicents plus one and
   the row keeps the rest. Otherwise it settles at its whole millicents.
3. That settled cost is what every total of the call adds: the caller/model
   day, the daily and monthly counters the cost caps read, the end-user, tag
   and trace rollups, the deployment, route and prompt minute rows, the
   request-log row and the log-export line. Over a caller and model's day
   they add up to the exact cost, rounded down, less than one millicent short.
4. The row is the first one the second settlement round trip already writes
   and locks, so the change adds no round trip and no lock. The row returns
   the call's settled cost and stores it in a transaction-local setting
   (`faas.ai_call_cost_millicents`); the statements after it in the same
   batch read the setting. The request-log row is inserted in the first round
   trip with the whole millicents and corrected in the second only when the
   call has a remainder; the log-export line is now written in the second.
5. Reservations, admission's remaining-budget sizing, agent run spend caps
   and prompt-cache savings still round up, so a hard cap is never
   under-reserved. Batch settlements keep rounding up at the batch price: one
   record per model per batch, so at most a millicent each.
6. The backend reports the cost it settled the call at. The
   `outbound_ai_cost_millicents_total` metric, the span's
   `gregale.ai.cost_millicents` and a replay or evaluation candidate's cost
   use it, so they match the usage totals and the request log a baseline is
   read from.

## Consequences

- Daily totals and caps match the price list to within a millicent per
  caller and model a day. The remainder left at the end of a day is not
  counted: the platform under-counts by less than a millicent per caller and
  model a day instead of over-counting by up to a millicent per call.
- A cap can be crossed by at most the millicent a carry adds, which settlement
  already allows for any call that settles above its reservation.
- An individual call's logged cost is its whole millicents or one more, so a
  log reader sees 4, 4, 4, 4, 5 for calls worth 4.2 each.
- Release N-1 beside N: a gateway without this change leaves `cost_fraction`
  at zero and rounds up as before; the column is additive.

## Alternatives considered

- **In-memory carry per gateway process.** No migration, but each restart and
  each gateway instance loses up to a millicent, and per-call values would
  differ by process.
- **A finer stored unit everywhere.** Exact in every table, but an
  expand/contract migration of about nine tables and every reader of them.

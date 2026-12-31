# ADR-20261230092924 · Customers pay for checked results, and can dispute a charge

- **Status:** proposed (owner decisions 2026-12-30)
- **Date:** 2026-12-30
- **Extends:** ADR-20261222164500 (agents sold to customers), ADR-20261225110748
  (outcome checks), ADR-20261223121730 (what a run's model calls cost)
- **Capability:** `agent-offers`; outcome checks have their own switches. Off
  until both are on.

## Context

A customer pays when a run succeeds. Since ADR-20261225110748 a run with
required outcome checks succeeds only when they pass. Two things were missing.
A seller could not say what a run costs whose checks failed: it did the work
and used models, yet the result is not what was sold. And a customer that got a
bad result which passed could only ask outside Gregale.

## Owner decisions (2026-12-30)

1. Checks decide the charge automatically, and the customer can also dispute a
   charge for the seller to review.
2. For each offer the seller chooses whether a run whose checks failed is free
   or charged for what it used. The customer sees the choice before it starts.

## Decision

1. **`charge_failed_checks` decides for `outcome_check_failed` alone.** Every
   other failure still follows `charge_failed_runs`. Under usage pricing an
   absent value follows `charge_failed_runs`, which is what happened before.
   Under a per-run price it is false.
2. **A per-run offer that charges failed checks also names the two usage
   prices**, the markup and the memory price. The run is then charged what it
   used, and at most the per-run price: a failure never costs more than a
   success, and the maximum a customer was shown holds.
3. **`outcome_check_unavailable` stays free.** Gregale could not check, so nobody
   pays.
4. **The charge keeps its reasons.** A charged failed check is `unsuccessful`
   and a free one `not_succeeded`. Such charges have no unit price, so a
   statement puts them on the revision's line at price 0, as it does for usage
   pricing. Free trial runs and included runs cover them as they cover any
   charge.
5. **The customer sees the rule and the outcome, not the checks.** Its pricing
   has `charge_failed_checks`, and its run `outcome_check_status` (`passed`,
   `failed` or `unavailable`). Names and queries stay the seller's.
6. **A customer disputes a charge once**, with a reason, within
   `AgentChargeDisputeDays` (30) of the run's end, if it cost something and is not
   waived. The scope that starts runs is needed.
7. **The charge stays billed until the seller decides.** Accepting is the
   existing waiver, in the same transaction: an open draft is superseded, and a
   finalized statement gives credit. Rejecting needs a reply. A seller that
   waives a disputed charge directly has accepted. A decision is final, but a
   rejected charge can still be waived.
8. **Both sides hear of it**: the account's receivers get
   `agent_charge.disputed`, the tenant's get
   `platform_tenant.agent_charge.dispute_decided`.

## Known limits

- A conversation's runs skip outcome checks, so nothing here applies to them;
  they can be disputed.
- A seller that never answers keeps the charge. Gregale does not see the
  seller's money and does not arbitrate.
- A meterd from before this change charges by `charge_failed_runs`. Turn on
  offers with outcome checks once every meterd runs this version.

## Rejected

- **Taking a disputed charge off the bill until it is decided.** Disputing would
  then delay any payment.
- **Letting Gregale or a model decide disputes.** The seller answers for its
  agent.
- **A separate price for failed checks.** What was used already has a price.
- **Changing the rule for runs already started.** They keep their revision.

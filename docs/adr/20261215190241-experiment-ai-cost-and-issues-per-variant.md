# ADR 20261215190241 · Experiments see AI cost and issues per variant

- **Status:** proposed (owner decisions 2026-12-15)
- **Date:** 2026-12-15
- **Amends:** ADR-20261115163113 (flag experiments),
  ADR-20261116190208 (guardrails and numeric metrics)
- **Builds on:** ADR-20261212122309 (AI spend per customer)
- **Amendment 1 (2026-12-17):** issue events fold once their customer
  attribution has settled (§2)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

A flag experiment allocates customers (platform tenants) to variants and
compares a conversion or value metric, with server error and latency
guardrails read from request telemetry. Since ADR-20261212122309 the AI
gateway records each customer's AI use per UTC minute
(`platform_tenant_ai_usage_minutes`), and Issues has recorded the verified
customer of each exception event (`issue_events.verified_platform_tenant_id`)
for longer. Both are keyed by the same customer an experiment's units are.

Nothing joins them. A variant that converts 3% better can double what the
owner pays an AI provider per customer, or throw exceptions the server error
rate never sees (the app catches them and answers 200). The owner finds out
from the provider's bill or the Issues inbox, after the variant has shipped.

The owner chose before this record:

1. **Scope:** results report AI cost, tokens and issues per variant; an
   AI cost guardrail can roll the rule back to control; and AI cost can be an
   experiment's primary metric.
2. **Attribution:** all AI gateway use a customer has after its first
   exposure counts for its variant, as conversions do. No SDK change.
3. **The AI cost guardrail is opt-in:** many experiments change AI use on
   purpose, so it acts only when the owner sets a tolerance.
4. **Issues are reported, not guarded.** Server errors already have a
   guardrail.

## Decision

### 1. What counts

For a customer-unit experiment, a unit's **AI use** is the sum of
`platform_tenant_ai_usage_minutes` rows that

- belong to the unit's customer and the experiment's account,
- were made by an app of the experiment's project (`app_id` in the
  project's apps; AI usage minutes carry an app, not a deployment, so the
  environment cannot be told apart; calls from outside Gregale, with no app,
  are left out because no flag of the project could have shaped them), and
- start at or after the minute of the unit's first exposure (the exposure
  minute counts, as the exposure day does for values).

It is all of the customer's AI use after exposure, not only calls a flag
evaluation preceded: the owner's choice, and the same rule conversions follow.

A unit's **issues** are the `issue_events` of its customer
(`verified_platform_tenant_id`) from an app of the experiment's environment,
received at or after first exposure: the number of events and the number of
distinct issues.

Subject-unit experiments (ADR-20261119173702) have no AI or issue
attribution: AI usage and issue events name a customer, not a subject. Their
results omit both parts, and the new metric and guardrail are refused for
them (422 `validation_failed`).

### 2. Accumulation

Minute rows outlive request telemetry, but unit rows outlive both
(ADR-20261115163113 §3), so the reconciler folds into the unit row, as it
folds values:

- `flag_experiment_units` gains `ai_requests`, `ai_tokens`,
  `ai_cost_millicents`, `issue_events` and `issue_days` (each issue counted
  once per customer and UTC day).
- `flag_experiments` gains `spend_through`, the last folded minute of both.
  A fold advances it only from the value it started from, in the same
  transaction, so two reconcilers never fold one window twice.
- Each pass folds closed minutes up to `now − FlagExperimentSpendFoldLag` (5
  minutes, so late settlements land) and never past the telemetry cursor, so
  every unit exposed in a folded minute already exists. Folding is
  idempotent per window (the cursor advances in the same transaction).
- Results read folded values only; they lag by at most the fold lag plus a
  reconciler pass.
- **Amendment 1 (2026-12-17).** Issue events fold over the same cursor
  window moved `FlagExperimentIssueFoldLag` earlier (67 minutes:
  `IssueAttributionRetryWindow` plus two `IssueMaintenanceInterval`s). An
  occurrence's verified customer is attributed by issue maintenance, or
  removed on conflicting evidence, for up to an hour after ingestion
  (ADR-380), and a window folds only once: folded 5 minutes after it closed,
  a late-attributed occurrence would never count and a removed attribution
  would stay counted. Issue figures therefore trail live traffic by about
  70 minutes, and the last hour of a stopped experiment's issue events is
  not folded. AI minutes keep the 5-minute lag: the gateway names the
  customer when it records the call.

AI cost is USD millicents at each integration's price list, as the gateway
records it. Calls with no price count tokens and requests at no cost.

### 3. Results

Results of a customer-unit experiment carry `spend`, one entry per variant,
control first, whatever its metric, and `spend_through`:

```json
{"variant": "new", "exposed": 1000,
 "ai": {"customers_with_ai": 812, "requests": 40311, "tokens": 9120345,
        "cost_millicents": 1824069, "mean_cost_millicents": 1795,
        "change_vs_control": 0.42},
 "issues": {"customers_with_issues": 31, "events": 77, "issue_days": 12,
            "events_per_customer": 0.076}}
```

- Means are per **exposed** customer (customers without AI use count 0), so
  they compare like for like across arms.
- `change_vs_control` is the relative change of the mean against control,
  absent on control and while control's mean is 0.
- These blocks are descriptive: no p-value. They are present for every
  customer-unit experiment: they describe data the account already has, and
  show zeros when it has none.
- `gregale flag experiment result get` prints an "AI cost / customer" and an
  "Issue events / customer" column, and the MCP results tool returns the
  blocks.

### 4. AI cost as the primary metric

`metric_kind` gains `ai_cost`: the mean AI cost per exposed customer, in
millicents, compared with the existing numeric machinery (ADR-20261116190208
§2: winsorized at the 1st and 99th percentile, normal mSPRT on the
difference of means, mixing standard deviation `mixing_lift` times the
pooled standard deviation, `FlagExperimentMinUnitsPerArm` per arm and
`FlagExperimentMinConversionsPerArm` customers with AI use per arm). It needs
no metric event; the API stores `metric_event = "ai.cost"` and the CLI takes
`--metric-kind ai_cost` without `--metric`. CUPED uses the customer's AI cost
in the 14 days before the start, from the same minute rows.

**Lower is better** for `ai_cost`. Each metric kind gets a direction (every
existing kind: higher is better), and recommendations use it: `ship_variant`
names the variant significantly *cheaper* than control, and `keep_control`
applies when every significant variant costs more.

### 5. AI cost guardrail (opt-in)

`guardrails.ai_cost = {"max_increase": 0.2}` (CLI `--max-ai-cost-increase
20%`) turns it on for one experiment; it is off unless set, and
`--no-guardrails` turns it off with the others.

- **Statistic.** The guardrail compares mean AI cost per exposed customer,
  winsorized as in §4. It is breached when, for any variant, the lower bound
  of the 99% always-valid confidence sequence on (variant − control) is above
  `max_increase` × control's mean (the normal mSPRT of ADR-20261116190208 §1,
  α = `FlagExperimentGuardrailAlpha`, mixing standard deviation equal to the
  tolerance times control's mean).
- **Floors.** Both arms need `FlagExperimentMinUnitsPerArm` customers and
  `FlagExperimentAICostGuardrailMinCustomers` (new, 50) customers with AI use,
  and control's mean must be above 0.
- **Action.** The existing breach path: serve control, stop with
  `stop_reason = guardrail_breach`, record and audit the breach
  (`guardrail: ai_cost`, observed means, bound) and notify. Bounds:
  `max_increase` from 0.05 to 10 (`FlagExperimentAICostMaxIncreaseMin`/`Max`).

### 6. Release

The results blocks ship with the change: they only describe data the owner
already has. The `ai_cost` metric kind and guardrail ship dark behind the
platform flag `flag_experiment_ai_cost` (hot, per account, default off);
while off, apid refuses them with 422 `validation_failed`. The CLI shows the
options with "in preview" in the docs rather than hiding them, since the
flag is per account. Flags and experiments stay behind `customer_flags`.

## Slices

1. Unit columns, cursors and the fold (AI and issues), results blocks, CLI
   columns, MCP, docs.
2. `ai_cost` metric kind: direction-aware recommendations, CUPED pre-period,
   CLI/API/SDK reference.
3. AI cost guardrail: create/validation, breach check, notification text,
   docs; journey extension of `TestAICustomerSpend` once released.

## Consequences

- One expand migration adds five unit columns and two experiment columns
  (all with defaults and CHECKs `>= 0`), and widens the `metric_kind` CHECK.
- The reconciler reads minute rows and issue events once per pass per
  running experiment, bounded by the fold window; no new background loop.
- A customer whose AI use rises for reasons unrelated to the variant (a
  bigger month) raises its arm's mean; allocation is random, so this washes
  out across arms, which is the same assumption conversions make.
- Owners can see that a variant is better but dearer; Gregale still only
  recommends, and acts on its own only through the opt-in guardrail.
- New limits in `pkg/api/limits.go`: `FlagExperimentSpendFoldLag`,
  `FlagExperimentIssueFoldLag` (amendment 1),
  `FlagExperimentAICostGuardrailMinCustomers`,
  `FlagExperimentAICostMaxIncreaseMin`, `FlagExperimentAICostMaxIncreaseMax`.

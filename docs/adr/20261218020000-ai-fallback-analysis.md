# ADR-20261218020000 · AI fallback analysis

Status · dark development, 18 December 2026

## Decision

Show how often an assigned task used a backup and how much of the observed cost difference depends on one model’s price. The [task canary](20261217234800-ai-task-rollouts.md) already records assignments, logical calls, per-target charges and app outcomes. Reuse those records in the live review. No migration, additional model requests, new prompt collection or extra review queries are needed.

Keep `ai_gateway_fallback_analysis` disabled by default with a false fallback in apid. It requires the existing gateway entitlement, `ai_gateway_task_canaries` and the same account and app permissions as the task review. It is independent of [cost per quality pass](20261218010000-ai-quality-cost.md) and [agent trials](20261218013000-ai-agent-trials.md). When enabled, the private rollout list GET advertises `fallback_analysis_enabled` and the private rollout review GET includes `fallback_analysis`. The dashboard requires both. Turning off this flag removes both fields on subsequent reads. No public schema changes or writes are involved.

## Reading the evidence

Open **Task canaries**, select a canary and review **Fallback use by task**. Only control and candidate assignments count. Exclude normal traffic and assignments made after promotion. Read each side separately.

- **With fallback** means at least one charge recorded a target after position one. Count each logical call and each task once even if multiple backups were reached. Later targets include failed attempts and cache hits. A positive verdict after fallback cannot establish what the primary alone would have done.
- **Primary only** requires settled calls with charges and no later target. A retry at the same target stays at the same position. Zero provider attempts on a charge identify a cache hit.
- **Unverified** means no observed fallback and insufficient evidence to confirm primary-only routing. Missing calls, missing charges, open calls, settlement mismatches and uncertain spend count toward incomplete settlement even when another call proves fallback use.
- The three groups add up to all measured assignments. Count passes only for completed tasks with a positive app verdict. Unreported includes pending and overdue outcomes, independently of routing.
- Task spend includes every recorded charge for that group, including failures. Backup charges are the subset for target positions after the primary. Partial amounts remain visible when settlement is incomplete.

## Price scenario

The browser changes the recorded spend of one integration ID and model by the entered percentage, at every matching position on both routes. Hold volume, token mix and verdicts fixed. For each route, divide total revised spend by its quality passes. Remaining savings per pass equal control cost per pass less candidate cost per pass. Percentage savings use the revised control as denominator and are omitted when that cost is zero.

For example, 20 of 500 calls can touch four or twenty of 100 tasks. At 95 passes, a candidate with $30 primary and $8 backup spend costs $0.40 per pass. Against $40 for 95 control passes with no exposure to this backup, savings are 5%. A 25% backup price increase brings both totals to $40. Shared model exposure changes the break-even point.

Compute break-even from the difference in recorded cost per pass divided by the opposing difference in selected spend per pass. Equal exposure per pass gives either permanent parity or no crossing. A reduction greater than 100% is infeasible. Suppress scenarios when a route lacks passes, outcomes are missing, work is unsettled, amounts cannot be reconciled or there is no spend to reprice.

These estimates affect neither the safety stop nor the live recommendation, the cost per quality pass comparison or manual approval. Refresh the review to see new evidence. Disabling the flag requires no data rollback.

## Optional job summary

The task canary review script includes aggregate task and pass counts and recorded backup spend only when apid returns the breakdown and the job explicitly sets `GREGALE_AI_FALLBACK_ANALYSIS=true`. The summary omits model and integration identities. The price calculator stays local to the dashboard. This change installs no workflow and publishes no comments.

## Verification

Use `TestFallbackDistribution` and `TestFallbackEvidence` for the synthetic example and missing evidence. Run `TestRolloutJourney` against disposable PostgreSQL for retries, cache hits, multiple targets, assignment scope and promotion. Check `TestAIGatewayFeaturesDefaultOff`, `TestRolloutFallbackVisibility` and `TestRolloutSpecHidden` for visibility. The dashboard tests in `fallback-analysis.test.tsx` cover both gates, shared prices, exact parity and unavailable estimates.

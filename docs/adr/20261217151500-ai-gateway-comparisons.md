# ADR-20261217151500 · Compare AI route targets before a manual canary

17 December 2026 · Dark development · Amends ADR-1340, ADR-1431 and ADR-20261114180740.

## Release boundary

The operator flag `ai_gateway_model_comparisons` defaults to disabled with a false fallback. Keep it off in every environment. The account must independently have paid AI Gateway entitlement, access through `ai_gateway`, and the new flag. No AI access token or public AI host is needed. The dashboard relies on the authenticated route list's optional `comparison_enabled` field. The API checks access independently. The worker skips queue polling when disabled and checks entitlement, the destination account and the flag before inference.

Apply the comparison migrations in order before updating apid and outboundd. They add a short-lived comparison queue, nullable rollback thresholds and counters. The route and prompt migrations add wider checks separately. A later migration validates both replacements before the final step retires the old checks. Existing canaries retain their original rules. Turning the flag off hides the playground, rejects comparison operations, stops new comparison calls and disables the extended rules. Calls in flight may finish. The switch does not undo traffic an operator has already approved. Stop any pilot canaries separately before disabling. Pending jobs may run if re-enabled before expiry.

## Operator flow

1. Choose the first route target as baseline, another target as candidate and an enabled account-owned judge. Enter the model for unpinned targets.
2. Submit up to ten text examples or select individual captures from the latest 100 matching the route, integration, logged model, visible app and optional `feature` tag. The recorded baseline answer, time and cost are reused. Review exclusion counts, destination providers and estimated charges. The preview makes no provider calls.
3. Review the estimate and approve the exact comparison. POST requires deploy-write and AI content read access. Reading answers requires AI content read access. Both operations use MFA and the gateway gates. Changes to the cases, targets, estimates, assertions or budget invalidate the quote. Duplicate submissions of the same pending or running job share the run ID.
4. For a passing comparison, separately approve a 5% canary. The route lock protects the comparison ID, current target positions and models, expiry and absence of a conflicting canary. Promotion is a separate manual operation. The existing standalone canary API remains available.

## Text compatibility

| Source | Supported input |
| --- | --- |
| OpenAI and Azure OpenAI | Chat Completions text turns, Responses text input or text turns and instructions |
| Anthropic | Messages with text content and optional system text |
| Gemini | generateContent and streamGenerateContent with text parts and optional system instruction |
| Dashboard fixtures | One user turn per example. Paste recorded tool results as plain text. |

Only text roles and content reach the comparison translator. Provider-specific sampling settings are discarded. Exclude tools, tool history, media, provider-side state, missing content, truncated inputs and failed calls. The worker executes no tools. Supported destinations use the gateway's existing provider translators and configured model prices. The legacy evaluation API retains its original capture formats.

## Spending, evidence and retention

The separate test budget is at most USD 10. Each generated answer has a 1,024 token limit. The worker runs calls sequentially and checks each gateway reservation against remaining test spend as well as normal provider limits. Costs use configured prices in USD millicents. Reservations are estimates. The provider's final usage can differ and a settlement exhausting the budget blocks further calls. The route allows 20 runs per rolling day. A claimed job is never retried automatically.

An optional JSON object check can require matching top-level fields. Candidate errors and failed assertions are losses. Missing baselines, judge failures and unparseable judge decisions do not count as scored cases. At least 80% of cases must be scored. Compare losses against scored cases only. The same decision rule applies to existing model and prompt evaluations for pilot accounts. Insufficient evidence blocks automatic canary creation on those older APIs.

Extended model and prompt rules wait for the configured minimum calls on both sides. Roll back if mean cost per call increases beyond both the configured percentage and one millicent, or the share of calls with quality flags rises beyond both the configured margin and one percentage point. Error and latency rules remain available. The playground defaults to 50 calls per side in 30 minutes.

Inputs are removed on completion. Comparison reads expire after 30 minutes. The next usage prune clears any remaining comparison content and removes records older than one day. Normal provider and gateway logging policies still apply. The dashboard keeps examples and answers out of its shared query cache.

## Verification

Use an isolated migrated PostgreSQL database and local HTTP test providers. Exercise the disabled response, quote changes, budget refusal, provider translation, capture selection, coverage, explicit rollout, rollback and expiry with the comparison tests in `pkg/apid/outboundai` and `pkg/outbound`. The dashboard integration tests exercise the default hidden state and both approvals.

## Amendment 1 (2026-12-23): beta

The feature is beta and its flag defaults to on; an estimate-only route joins the API. This replaces the release boundary above; see
[ADR-20261223120000](20261223120000-ai-evaluation-beta.md) for the evidence and the rollout.

# ADR-20261224143815 · An agent run's model call is sized to the run's spend cap

- **Status:** proposed
- **Date:** 2026-12-24
- **Amends:** ADR-20261027090010 §7 (per-run spend caps), ADR-20261128190000 §3 (a ceiling the caller named is never changed).

## Context

- outboundd holds each call's worst-case cost against its run's cap. That includes the longest answer the call can get.
- The harness, not the customer, chooses that length. Codex 0.169.0 names no output ceiling, so the call holds the model's longest response. Claude Code 2.1.358 names `max_tokens: 128000`.
- With the default caps, a run's first call was refused before anything was spent: Codex on its default model (USD 1.31 held) on Hobby, and Claude Code on its default model (USD 3.27 held) on Hobby and Pro. Raising the cap was the only way out.
- ADR-20261128190000 fixed this for integration caps by writing a ceiling that fits. It does not apply to a run's cap, and it leaves a named ceiling alone, which is Claude Code's case.

## Decision

1. When a run's call does not fit what the run's cap leaves, outboundd lowers the call's output ceiling to one that fits and holds that instead. This applies to a ceiling the harness named too. A call that fits is not changed.
2. The call takes a share of the room (`api.AgentRunAICappedCallShare`, one half) when that allows an answer of at least `api.OutboundAIDefaultOutputReserveTokens` (4,096), and otherwise all of it. The run's parallel calls then find room too.
3. With no other call in flight, the ceiling can go down to `api.OutboundAIBudgetOutputCapMinTokens` (256). Below that the call is refused.
4. An Anthropic body's fixed thinking budget is lowered with the ceiling, because the Messages API refuses a budget that is not under `max_tokens`. The same holds for a Claude budget in a Bedrock Converse body's `additionalModelRequestFields`.
5. A capped call carries `X-Gregale-AI-Output-Capped`, as in ADR-20261128190000.
6. A call refused only because the run's other calls hold the cap answers 429 `outbound_agent_run_budget_held` with `Retry-After: 1`. That room comes back when they settle. A spent cap stays 403 `outbound_agent_run_budget_exhausted`.

## Consequences

- The cap stays a hard cap: the provider cannot answer past the ceiling, and the hold covers it.
- An answer can stop early near the end of a run's cap (`stop_reason: "max_tokens"`). Before, the harness got a refusal there.
- Integration caps are unchanged. They still never lower a ceiling the caller named.
- The integration's own reservation keeps the call's original size until it settles.

## Alternatives

- **Raise the default caps.** A default that holds one call of the largest model would be several dollars a run, more than most runs spend.
- **Hold an average answer instead of the longest.** Parallel calls could then pass the cap.
- **Set the harness's own output limit.** Each harness and version names it differently, and an image the customer supplies has none we know.

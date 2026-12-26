# ADR-20261223121730: AI evaluation is beta

- **Status:** proposed (owner decision 2026-12-23: beta with public SDK and MCP)
- **Date:** 2026-12-23
- **Amends:** ADR-20261217151500, ADR-20261217191000, ADR-20261217222500,
  ADR-20261217234800 (release boundaries), ADR-20261208115402 (AI gateway beta)

## Context

Four AI gateway features shipped dark in December: model comparisons, expiring
development credentials with CI suites, task studies and task canaries. Each
was invisible: 404 without its flag, absent from the public specification and
the SDKs. They have a CLI, and on production they ran end to end for one
account.

## Decision

1. **Four beta capabilities**, children of `ai-gateway` on Hobby, Pro and
   Scale: `ai-model-comparisons`, `ai-development-credentials`,
   `ai-task-studies`, `ai-task-canaries`. Each owns its routes in the catalog.
2. **The four flags default to on** and stay as switches:
   `ai_gateway_model_comparisons`, `ai_gateway_dev_credentials_and_ci`,
   `ai_gateway_task_outcomes`, `ai_gateway_task_canaries`. The account's plan
   must still include the AI gateway. The Free credential pilot stays off by a
   rule in the default.
3. **The API is public**: the served specification and the Node and Python
   SDKs carry the routes. Fields of features still in private testing are
   removed from both (`darkAIFields`).
4. **`POST /v1/outbound/ai-routes/{route}/comparisons/preview`** estimates and
   never starts a run; it refuses a request with a quote. The existing route
   both estimates and starts, so an agent approval on it would have to cover
   estimates too. The preview needs no approval (ADR-20261116120000).
5. **Management MCP** gets four read tools and two plan tools, in the `release`
   toolset. The plan tools change nothing. `gregale_apply_reviewed_change` runs
   the comparison, launch, promotion or stop, and those calls ask a person under
   the account's agent approval policy. A promotion plan is refused unless the
   review suggests the candidate, and carries that review's revision. Issuing a
   development credential is class `credentials` and has no tool. Comparisons
   show prompts and answers, so their tools need `secrets:read` or `admin`,
   which the OAuth consent does not offer; the tools say so. The account-wide
   tools refuse connections limited to some apps or made for an organization.
   Runs, launches and decisions honor `Idempotency-Key`, so retrying a plan
   replays its first result. Estimates and refusals are not stored for
   replay: a refusal started nothing, and its cause can clear.
6. **CLI**: a canary launch can cite CI evidence (`--ci-run`, `--ci-suite`,
   `--ci-version`, `--ci-file` or `--ci-digest`).

Still in private testing, off and unpublished: canary planning, agent
rehearsals and pins, simulated tool trials, quality cost, fallback analysis and
the Free credential pilot.

## Evidence

The feature ADRs list what to qualify before external rollout. On production
rc.420, 2026-12-23, for one account:

| Asked for | State |
| --- | --- |
| Real app relay and approved spend | met: `TestAITaskCanaries`, `TestAITaskCanaryPromotion` (promotion on 124 measured tasks) |
| Automatic stop | met: a failing candidate stopped its canary |
| Real provider | met: `TestAIEvaluationRealProvider` on Gemini |
| Comparisons, studies, credentials | met: one journey each |
| Deployment changes during a canary | local tests only |
| Failover while streaming, across gateway hosts | **not measured** |
| Overhead and database contention under load | **not measured** |

The last two block general availability, not beta. A canary keeps the control
route for 90% of tasks, stops by itself and never edits a route, prompt or
deployment.

## Rollout and rollback

Stored flag values win over these defaults. Production stores rows that turn
the four flags on for one account only, so the release changes nothing for
other customers. After it, an operator with step-up writes the four flags,
first for Pro and Scale, then for Hobby.

Turn a feature off with its flag: the routes answer 404, and calls in flight
settle. Stop running canaries first; an app must keep its own path for a
refused canary call.

## Consequences

- The routes and schemas now follow the public API compatibility rules.
- Where model comparisons are on, the older `ai evaluate` and prompt
  evaluations also need 80% of their cases scored before they start a canary,
  as ADR-20261217151500 decided for pilot accounts.
- The catalog, the capability gate and the flags name the same four features.

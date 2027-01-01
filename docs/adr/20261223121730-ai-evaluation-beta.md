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
| Failover while streaming, across gateway hosts | measured locally 2026-12-25 (Amendment 1); its two gaps are closed (Amendment 2), and production runs one gateway host |
| Overhead and database contention under load | measured on a laptop 2026-12-25 (Amendment 1); not yet on production-like hardware |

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

## Amendment 1 (2026-12-25): host loss and load

`pkg/outbound/ai_gateway_hosts_test.go` runs real gateway processes on one
Postgres. The runbook `docs/runbooks/FaasAIGateway.md` has the commands and the
load numbers.

**Losing a host mid-stream** (`TestAIGatewayHostLoss`, SIGKILL with four calls
streaming):

- Every caller saw a broken stream, never one that looked complete.
- A second host continued at once, or after the lost calls' leases expired when
  they filled the integration's in-flight limit. A lease lasts the request
  timeout, at least 15 seconds.
- A canary task kept its arm on the second host and finished there.
- **Gap: the lost calls' spend is not counted.** Their expired leases are
  deleted with their reservations, so what the provider bills for them never
  reaches usage or the caps. A planned stop settles such calls at their
  reservation (ADR-996).
- **Gap: the canary cannot be promoted.** Its interrupted calls stay open,
  nothing closes them, and an open call blocks promotion. The operator can only
  stop that canary and launch another.
- **Production has no second host.** outboundd runs on the control plane and
  vmmd takes one relay target, so AI calls fail until outboundd is back.
  ADR-989 amendment 1 has vmmd wait out a restart and accept several targets.

**Under load** (`TestAIGatewayLoad`, two hosts, 32 callers of one integration):
no failed call, no lost or double settlement. The gateway added about 10 ms to
the median first byte. A canary task added 35 to 78 ms, which includes its
enrollment, and carried about 40% fewer calls per second than plain calls:
calls of one canary share its row as well as the integration's.

General availability still needs the two gaps closed, a decision on a second
outboundd, and the load test on production-like hardware.

## Amendment 2 (2026-12-26): calls of a lost host are settled

This closes the two gaps of Amendment 1.

1. **The lease says how to settle its call.** Admission of a billable AI call
   stores the caller, model, estimated usage, and the canary call or task study
   it belongs to in `outbound_admission_leases.ai_call`. It is part of the same
   insert, so admission costs no extra round trip.
2. **A lost call settles at its reservation, once.** Every 30 seconds outboundd
   settles the leases that expired more than 60 seconds ago, as unknown usage,
   like a planned stop (ADR-996). Usage, caps, budget alerts, supplied-model
   credit and an agent run's spend cap all count it. The lease ID is the
   settlement key (ADR-1120), so two sweeps, or a sweep and a slow host, never
   count a call twice.
3. **The reservation holds until then.** An expired AI lease frees its in-flight
   slot as before, but its tokens and cost keep counting against the caps until
   it is settled. A host that was only cut off from Postgres renews its lease
   and keeps its call, and a realtime session renews its open responses with
   it. A call that cannot be settled for an hour is dropped, with a warning and the `lost_dropped` event.
4. **The canary call is closed as failed**, with status -1, once no attempt of
   it is left to settle. Losing a host is not the candidate's fault, so these
   calls do not count toward the automatic stop.

A lost call's real cost is unknown: the reservation is an upper bound. So a
canary that lost a call of a measured task still cannot be promoted. Its review
says `incomplete_spend` instead of `unsettled_calls`, as after a planned stop or
any other answer without usage. Whether such tasks may be left out of the
comparison is a separate decision.

A call that died before its request reached the provider is charged too, because
the lease cannot tell. A call the gateway refuses releases its lease, and retries
that for a minute, so it is not taken for a lost one. A call whose settlement
failed keeps its lease, and the sweep settles it. A usage-priced agent run is
billed only after its lost calls settle. Provider batches keep their own
reservation (ADR-1431).

General availability still needs a decision on a second outboundd and the load
test on production-like hardware.

## Amendment 3 (2026-12-28): a few lost tasks do not end a canary

Amendment 2 left open whether tasks that lost their gateway host may be left out
of the comparison. One such task blocked a promotion for good, so one gateway
crash threw away a canary of thousands of tasks.

1. **Up to 2% of each arm's measured tasks is left out**
   (`api.AITaskMaxLostPercent`). A task counts as lost when the only unknown
   spend it has is in calls closed with status -1. It is left out whole,
   whatever outcome the app reported, so the outcome cannot decide which tasks
   count. The other limits, including 50 tasks per arm, apply to the rest.
2. **Above 2% in either arm nothing is left out**, and the review says
   `incomplete_spend` as before. Long tasks are likelier to lose their host, so
   leaving many out would favor the arm that has them.
3. **The review shows the counts** as `control_lost_tasks` and
   `candidate_lost_tasks`, below and above the cap.
4. **The calls are still charged** at their reservation, and stay in the
   review's targets and fallback analysis, which describe what was served.

Any other unknown spend (a planned stop, an answer without usage, a settlement
that failed) still blocks a promotion.

## Amendment 4 (2026-12-29): a refused call costs nothing

A canary call that the gateway refused, for example at a rate limit, had no
charge, and the review read that as unknown spend. One refusal blocked the
promotion for good, even if the app retried the call and it succeeded. A call
whose first target was cooling down and whose second one answered had the same
effect.

1. **An attempt must settle only if a provider or the cache may have served
   it.** The gateway counts it just before it calls the provider, no longer at
   admission. A connection that failed before the request was sent is not
   counted. If fewer or more attempts settled than were counted, the call is
   closed with status 599 as before, and its spend is unknown.
2. **A finished call without charges cost nothing**, unless its status is 599
   or -1 (amendment 2). An open call is still unknown.
3. **A task whose calls were all refused counts at zero cost if it did not
   complete.** If the app reports it completed, something the gateway did not
   see did the work, so the review still says `incomplete_spend`.

Refused calls still count as failed calls for the automatic stop: three in the
last ten candidate calls stop the canary. A moderation check that blocks a call
is charged to its own integration and is not part of the canary's spend.

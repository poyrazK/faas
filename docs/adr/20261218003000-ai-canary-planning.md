# ADR-20261218003000 · AI canary planning

Status · dark development, 18 December 2026

## Access and behavior

Keep `ai_gateway_canary_planning` off. The switch and its fallback default
to false. Planning is a read-only extension to [task canaries](20261217234800-ai-task-rollouts.md).
It requires the existing paid gateway entitlement, `ai_gateway`, `ai_gateway_task_canaries`,
an app the caller can read, MFA and read scope. Agent rehearsals have a separate switch.
The rollout list omits `planner_enabled` while disabled. The private plan
endpoint returns 404. Existing launches and reviews keep their original rules.

Use **Estimate sample and spend** on a new canary or POST to
`/v1/apps/{slug}/ai-rollouts/plan` with a JSON object. Put the proposed
task canary launch configuration in `config`, without offline evidence.
Supply `eligible_per_day`, `expected_completion_percent` (both groups)
and `quality_failures` (candidate completions). Optional `control_millicents`
and `candidate_millicents` are average USD millicents per assigned task
including failed work. Leave them out for unknown costs. One USD is
100,000 millicents. The dashboard accepts USD. Neither a forecast nor a
simulation calls a provider, reserves funds, enrolls traffic or approves a
release. The basic forecast validates input shape only.

## Interpreting estimates

Enrollment uses the existing seven-day limit and 50,000-task cap including
ordinary traffic. Counts round down to whole tasks at 5% per measured group.
Spend uses the unrounded expected number of measured assignments. The review clock includes
the full configured enrollment and the outcome deadline. Actual random
assignments vary. A forecast near the cap should leave room for follow-up
traffic.

The planner uses the production 95% Wilson lower bound. Candidate
completion divides completed by assigned tasks. Quality divides passes by
completed tasks. Both groups need 50 assignments and 10 completions. At
95% quality, 73 perfect completions qualify and 72 do not. One failure
raises the requirement to 110. A 100% confidence-bound threshold is
unattainable at a finite sample size. The estimate distinguishes this case
from insufficient volume or an optimistic completion goal. Try an offline
rehearsal for low-volume workflows. A plan never relaxes a live threshold.

## Historical sensitivity

Supply an optional `history_id` to select a representative prior rollout.
It must belong to the same account and app, match the task, outcome rule,
deadline, deployment, prompt and both route revisions, and still be within
retention. A mismatch is rejected. The planner omits simulation for an
immature or operationally stopped cohort, open calls, missing outcomes,
uncertain charges or fewer than 50 observations per group.

100 reproducible simulations redraw assignment and resample measured
tasks with replacement within each group. Observed spend, latency,
completion and quality travel together. Historical values replace manual
assumptions for the simulation. The reported count uses the live statistical
decision function. It assumes representative independent tasks and stable
operation. It cannot predict operational stops, later drift or approval.
Control and candidate observations exclude ordinary and promoted tasks.

## Amendment 1 (2026-12-21): CLI command

`gregale ai task-canaries plan` sends the forecast request: the proposed
launch configuration as the same flags `launch` takes, plus
`--eligible-per-day`, `--expected-completion`, `--quality-failures` and the
optional `--control-cost` and `--candidate-cost` in US dollars. Like the
endpoint it enrolls nothing and calls no provider, and it answers 404 while
`ai_gateway_canary_planning` is off. A simulation from history
(`history_id`) and `control_quality_failures` are not in the CLI yet.

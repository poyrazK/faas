# ADR-20261224201600 · Failure insights for hosted agents

- **Status:** proposed (owner decision 2026-12-24 in §4)
- **Date:** 2026-12-24
- **Extends:** ADR-20261222121500 (timeline and recorded content), ADR-20261223120000 (agents as code)

## Context

A seller can open one failed run and read its timeline. Nothing says that forty
of last week's failures are the same one, or what to change. The later steps are
mostly built: replay, tests captured from runs and gradual rollout are in PR
#9337, and `draft_with` already asks a customer's model for a diff. Finding and
grouping failures is missing.

## Decision

1. **Group by rule first.** A failed run's group is a fingerprint of the agent, its
   state, its outcome code, the last tool that failed or was refused, and the
   exit code. It uses only metadata every run has, so it needs no recorded
   content and no model call. A group has a count, first and last time, affected
   versions and tenants, and sample runs. Cancelled, dev and
   test runs are not failures. Groups are read from the runs on request, over the
   last 7 days or up to 30, so there is no table to keep in step.
2. **Success that was not success is out of scope.** A run that ended `succeeded`
   with a wrong answer needs a judge; captured tests cover the cases a seller
   knows.
3. **Explaining is asked for, not automatic.** A person or an agent with write
   access asks for an explanation of one group. A model reads up to
   `AgentInsightSamplesMax` samples' recorded content and the prompt template,
   then returns a cause, the evidence by run and event, and whether the prompt
   can fix it, with a new prompt to review when it can. With no recorded content the
   answer is metadata only and says so. It is an ordinary agent run without tools, like
   an issue's explanation (ADR-20261223090000), so the customer's integration pays and
   nothing new calls a model. Its inputs copy recorded content, so they are cleared
   once the run has ended.
4. **A suggestion becomes a pull request, or else a draft** (owner decision). An
   agent declared in a connected repository gets a draft pull request that
   changes its prompt file, with replay results of the group's samples and of
   recent successful runs. An agent made through the API gets a draft version.
   Nothing goes live by itself, and a suggestion can only change the prompt:
   never tools, budgets, integrations or `taint_mode`.
5. **Outside content cannot write the fix.** Samples from tainted runs are marked as
   untrusted in the request, and a suggestion made from any of them says so in
   the pull request or draft.
6. **A group closes by evidence.** It is `resolved` when a newer version has had
   `AgentInsightResolveRuns` runs without it, and opens again if it returns.

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `AgentInsightDaysMax` | 30, 7 by default |
| `AgentInsightRunsMax` | the latest 2 000 failed runs of the window |
| `AgentInsightGroupsMax` | 100, most runs first |
| `AgentInsightSamplesMax` | 5 failed runs, and 5 successful for replay |
| `AgentInsightExplanationsPerDay` | 0 / 5 / 25 / 100 by plan |
| `AgentInsightSampleMaxBytes` | 24 KiB of recorded content per sample |
| `AgentInsightAIBudgetMillicents`, `AgentInsightTimeoutSec` | $0.50 and 5 minutes per explanation |
| `AgentInsightResolveRuns` | 20 |

## Rollout

1. Groups: `GET /v1/agents/{agent}/failures` and `gregale agent failure list`. They
   read what the owner can already read run by run, so they need only hosted agent
   access. An MCP tool follows.
   Steps 2 and 3 are dark behind an internal capability `agent-insights`.
2. Explanations: `/v1/agents/{agent}/failures/{group}/explanations` and
   `gregale agent failure explain`.
3. Suggestions as a pull request or draft, with replay. Needs PR #9337. The draft pull request reuses
   `pkg/environmentgitops/proposal`.

## Rejected

- **Grouping by embedding the output.** It needs content few runs record, costs a
  model call per failure and cannot say why two runs are together.
- **Applying a suggestion automatically behind a canary.** The owner chose a person's
  decision.
- **Reusing Issues.** Its fingerprints are stack traces of an app's errors, and a run
  has neither an app nor a stack.

# Gregale route release review

Add these steps after a deploy step with `id: deploy` in a workflow whose
candidate serves traffic alongside a baseline. The runner needs Python 3.8
or newer and a trusted Gregale CLI that supports `api route reviews prepare` and
`api route compare --budgeted --save-review --evidence-sha256` with
`--require-current` for release gates.

```yaml
- name: Prepare Routes review window
  id: route-window
  uses: poyrazK/faas/.github/actions/route-release-review/prepare@<pinned-commit>
  with:
    app: checkout
    environment: staging
    candidate: ${{ steps.deploy.outputs.deployment-id }}
    api-key: ${{ secrets.GREGALE_ROUTE_REVIEW_TOKEN }}

- name: Check budgeted routes
  id: route-review
  uses: poyrazK/faas/.github/actions/route-release-review@<pinned-commit>
  with:
    app: checkout
    environment: staging
    baseline: ${{ steps.route-window.outputs.baseline }}
    candidate: ${{ steps.route-window.outputs.candidate }}
    from: ${{ steps.route-window.outputs.from }}
    until: ${{ steps.route-window.outputs.until }}
    api-key: ${{ secrets.GREGALE_ROUTE_REVIEW_TOKEN }}
    mode: report-only
```

Use `environment: default` for a standalone app. Provide a credential
authorized to read the window and save reviews for the app and environment.
Enable route budgets in the selected environment before running preparation.
Either step accepts an optional `api-base` for a trusted alternate API and
`cli` for an installed executable outside the runner's PATH. For an
alternate API, the release link uses that installation's origin.

Preparation allows 20 minutes for the remaining rollout, plus 33 minutes
for requests admitted during the rollout to finish and for their telemetry
to arrive. Set `rollout-timeout-seconds` on the preparation step to allow
more rollout time. Preparation requires complete retained coverage of the
rollout's whole UTC minutes and traffic from the candidate and a single
baseline in a shared minute. It returns the full closed window so the review
can apply the current budgets to all retained canary evidence. The review
records routes with insufficient samples and applies the selected gate mode.
When the window is open, unavailable, missing a baseline, or ambiguous,
preparation fails with the corresponding `status`.
To make an explicit comparison, supply the deployment IDs and RFC3339
bounds aligned to whole UTC minutes directly to the review step.

The check polls for up to 33 minutes for the exact requested window to
settle and any pending telemetry to arrive. It pins the save to the digest
from the polling read. Gated saves revalidate that digest against current
budgets and telemetry, including when the review is already saved. If the
evidence changes during a gated save, the check reads the same window
again within that time limit. It saves the review on the candidate release
before applying the selected gate.
Both steps retry temporary API failures within their polling deadlines.
A temporary save failure retries the same pinned digest.
The job summary shows the mode, release link, and each route's verdict and
reasons.

For each route, both releases' error rates and p95 use the same traffic mix.
The combined request volume of both releases determines each shared minute's
weight. The displayed request counts reflect the requests observed for each
release. WebSocket handshakes count toward 5xx rates when accepted or refused.
Other stream outcomes count when the response completes. Latency uses only
minutes in which both releases have non-session latency samples. Each signal also
requires enough weighted sample support to keep a
few heavily weighted requests from dominating its verdict.
An unclassified request can leave the affected signal unknown, including
when the response succeeded. Session-only uncertainty affects 5xx evidence.

| Mode | Release behavior |
| --- | --- |
| `report-only` | Records findings and allows the release to continue |
| `regression-only` | Blocks on confirmed regressions |
| `strict` (default) | Blocks on confirmed regressions or incomplete evidence |

The `status` output is `passed`, `blocked`, or `failed`. Both `blocked`
and `failed` fail the step. A successful `report-only` run returns `passed`
and displays **Reported** in the job summary. Every mode fails if the Action
cannot obtain and save the requested review. When Gregale saved a review, its
`evidence-sha256` output and JSON artifact are available even if the gates
blocked the release. The action uploads the JSON for 14 days.

Use the exact candidate and evidence digest from the job summary to read
the saved review after the artifact expires. Set `--scope default` for a
standalone app.

```sh
gregale api route reviews list checkout --candidate "$CANDIDATE" --environment staging
gregale api route reviews show checkout --candidate "$CANDIDATE" --environment staging --digest "$EVIDENCE_SHA256" --json
```

If the environment has been deleted or recreated, use the original environment
ID from the job summary to read the saved review.

```sh
gregale api route reviews show checkout --candidate "$CANDIDATE" --environment-id "$ENVIRONMENT_ID" --digest "$EVIDENCE_SHA256" --json
```

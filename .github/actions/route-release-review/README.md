# Gregale route release review

Add this step to an app release job after the baseline and candidate have
served traffic together. Supply the deployment IDs and RFC3339 bounds from
the canary. The runner needs Python 3 and a trusted Gregale CLI that supports
`api route compare --budgeted --save-review`.

```yaml
- name: Check budgeted routes
  id: route-review
  uses: poyrazK/faas/.github/actions/route-release-review@<pinned-commit>
  with:
    app: checkout
    environment: staging
    baseline: ${{ steps.canary.outputs.baseline-id }}
    candidate: ${{ steps.canary.outputs.deployment-id }}
    from: ${{ steps.canary.outputs.window-from }}
    until: ${{ steps.canary.outputs.window-until }}
    api-key: ${{ secrets.GREGALE_ROUTE_REVIEW_TOKEN }}
    mode: report-only
```

Use the outputs of your canary step or supply the same values explicitly. Use
`environment: default` for a standalone app. Provide a credential authorized
to read and save reviews for the app and environment. Use the optional
`api-base` input for a trusted alternate API and `cli` for an installed
executable outside the runner's PATH.

The check polls for up to five minutes for the exact requested window to
settle. It saves the review on the candidate release before applying the
selected gate. The job summary shows the mode, release link, and each route's
verdict and reasons.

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

# Gregale PostgreSQL restore drill verification

Generate the receipts a release policy needs. The Action runs
`gregale postgres drill policy verify` with the checksummed CLI from a
pinned Gregale release bundle. It uploads passing receipts and their policy
as `postgres-drill-verification`, ready for the existing
[release gate](../postgres-restore-drill-check/README.md).

Use the [verify-and-check workflow](../../../examples/postgres-restore-drill-gate/verify-and-check.yml)
with the [gate workflow](../../../examples/postgres-restore-drill-gate/github-actions.yml).
Copy both to `.github/workflows`, name the gate file
`postgres-restore-drill-gate.yml`, and replace each
`PINNED_RELEASE_COMMIT_SHA` with the full commit SHA of a Gregale release
bundle containing these Actions. The workflow checks out the reviewed plan
and policy, verifies the databases, and runs the live gate using a key with
`postgres:read`. Make deployment depend on the reusable workflow job.

```yaml
jobs:
  postgres_restore_evidence:
    permissions:
      actions: read
      contents: read
    uses: ./.github/workflows/verify-and-check.yml
    with:
      plan: release/restore-drill-plan.json
      policy: release/recovery-gate.json
      organization: ${{ vars.GREGALE_POSTGRES_ORG }}
      max-new-drills: 2
      concurrency: 2
    secrets:
      postgres-verify-token: ${{ secrets.GREGALE_POSTGRES_VERIFY_TOKEN }}
      postgres-read-token: ${{ secrets.GREGALE_POSTGRES_READ_TOKEN }}
```

For a direct Action step, use a trusted checkout on Linux x64 with
`actions: read` for checkpoint downloads. Set `plan`, `policy`,
`max-new-drills`, and `api-key`. Omit `organization` for personal
databases. Receipt paths must be relative to the policy and stay inside
the evidence bundle. The Action derives artifact names from the reviewed files.
When several jobs verify identical files, give each job a distinct `artifact-key`
that stays the same across retries. Use the `artifact-id` output to pass the exact
published evidence to the gate. `max-new-drills` accepts 0 through 32 and counts
admission attempts, including replays of unresolved starts. A cap of 0
allows reads and joins with a read key. New starts require
`postgres:manage` and use the normal branch allowance and billing.

Set `concurrency` from 1 through 8 to overlap waits across databases in
verification and recovery. It defaults to 1. Each attempt shares one
`max-new-drills` cap across all workers and reports results in policy order.

## Resume a failed verification

Use **Re-run failed jobs** on the same workflow run to resume an interrupted
verification. The producer restores
the previous attempt's checkpoints and verifies the workflow run, commit,
organization, and exact plan and policy contents before starting the CLI.
The CLI looks up the saved request or run IDs before trying another admission.
A tracked run can be resumed without using the admission cap. GitHub increments
the attempt number when a workflow is rerun. [GitHub retry behavior](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs)

A drill that finished with a failed verdict keeps its original receipt.
Review the failure, resume any pending requests, and start a new workflow
run with the reviewed plan and policy if fresh evidence is still missing.
If a completed drill is stale, start a new workflow run to request a fresh
drill. The existing request key still identifies the completed run.

Each attempt that reaches the upload step saves its report and checkpoints
as `postgres-drill-checkpoint-<review-hash>-<attempt>`. If the download fails or the
runner died before upload, the retry switches to read-only recovery. It
reconstructs the admission identities from the workflow run, commit, exact
reviewed files, organization, database, and schedule revision. It looks up
the matching runs, waits for their cleanup, and recreates passing receipts.
Where a target reused evidence, fresh passing evidence can still satisfy
verification. The release gate checks live evidence before deployment.

The report includes `recovery_only` and zero admissions in this mode.
`restore_drill_recovery_run_missing` means the expected run was absent
and fresh evidence was missing. `restore_drill_recovery_run_unavailable`
means the run lookup failed and can be retried. Later retries stay
read-only after recovery starts. Start a new reviewed workflow run
when additional drills are needed. A downloaded checkpoint with
mismatched metadata or receipts blocks verification.

## Preview a policy in CI

Set `dry-run: 'true'` and use a `postgres:read` key for an advisory
preflight job. For a binding-pinned policy, give the key
`project_environments:read` or `apps:read` on the reviewed destination.
It reads the reviewed files and current evidence. It skips
checkpoint downloads and submits zero admissions. The job summary shows
each database's decision and the projected number of admission requests
within the configured cap. The local JSON report is available through
`report-file` for downstream automation. A ready preview succeeds. A
blocker or projected demand above the cap fails the step.

```yaml
- uses: poyrazK/faas/.github/actions/postgres-restore-drill-verify@PINNED_RELEASE_COMMIT_SHA
  with:
    plan: release/restore-drill-plan.json
    policy: release/recovery-gate.json
    organization: ${{ vars.GREGALE_POSTGRES_ORG }}
    max-new-drills: 2
    dry-run: 'true'
    api-key: ${{ secrets.GREGALE_POSTGRES_READ_TOKEN }}
```

Preflight generates a report. Run verification to publish passing receipts
for the live release gate.

## Outputs

| Output | Meaning |
| --- | --- |
| `status` | `passed` for verification, `ready` for a successful dry run, or `blocked` or `error`. |
| `code` | Stable verification, preflight, or checkpoint reason. |
| `artifact-id` | ID of the uploaded evidence on a passing verification. |
| `report-file` | Local JSON report with each database's verdict or preflight decision, receipt path, and run identity when available. |

The job summary shows the verdict and run origin for each database.
The example runs one producer per workflow run and publishes release
evidence only after every database passes.

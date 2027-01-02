# Gregale PostgreSQL restore drill check

Require current restore proof before a release. The Action reads a completed
`gregale postgres drill schedule verify --receipt-out` receipt, pins the
reviewed schedule revision, and checks live evidence against the release
workflow's own `max-age`. It uses a credential with `postgres:read` and a
checksummed Gregale CLI from the pinned release bundle.

Use the [reusable workflow](../../../examples/postgres-restore-drill-gate/github-actions.yml)
in a trusted release workflow on Linux x64. Copy it to
`.github/workflows/postgres-restore-drill-gate.yml` and replace
`PINNED_RELEASE_COMMIT_SHA` with the full SHA of a Gregale release bundle
containing this Action. In the verification job for the same workflow run,
save a passing receipt as `verification.json` and upload it as
`postgres-drill-verification`. Use the same database and organization when
creating the receipt and checking it. See the
[schedule verification guide](../../../docs/postgres-restore-drill-schedules.md#verify-a-reviewed-schedule-revision).

Add this step after verification in the producing job.

```yaml
- name: Upload the reviewed verification receipt
  uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
  with:
    name: postgres-drill-verification
    path: verification.json
    if-no-files-found: error
```

Call the reusable workflow from the release workflow. Set the deploying
job's `needs` to include `restore_evidence`.

```yaml
jobs:
  restore_evidence:
    needs: verify_schedule
    uses: ./.github/workflows/postgres-restore-drill-gate.yml
    with:
      database: ${{ vars.GREGALE_POSTGRES_DATABASE }}
      organization: ${{ vars.GREGALE_POSTGRES_ORG }}
      max-age: 48h
    secrets:
      postgres-read-token: ${{ secrets.GREGALE_POSTGRES_READ_TOKEN }}
```

Omit `organization` for a personal database. When using the Action
directly, supply `verification-receipt` as a path relative to the runner
workspace or as an absolute path, and supply the read key as `api-key`.

## Gate several databases

Use a [reviewed JSON policy](../../../docs/postgres-restore-drill-schedules.md#check-every-database-required-by-a-release)
with one receipt and freshness limit per database. Upload the policy and
receipts together as `postgres-drill-verification` and keep their relative
paths intact. The Action resolves the policy path in the runner workspace
and the CLI resolves each receipt path relative to the policy file.

The [restore drill verification Action](../postgres-restore-drill-verify/README.md)
can generate and upload this bundle from a reviewed plan and policy.
Its example workflow passes the exact uploaded artifact ID to this gate.
If you call the reusable gate directly for an artifact from the verification
Action, set `verification-artifact-id` to the verifier’s `artifact-id` output.

```yaml
jobs:
  restore_evidence:
    needs: verify_schedule
    uses: ./.github/workflows/postgres-restore-drill-gate.yml
    with:
      organization: ${{ vars.GREGALE_POSTGRES_ORG }}
      policy: recovery-gate.json
    secrets:
      postgres-read-token: ${{ secrets.GREGALE_POSTGRES_READ_TOKEN }}
```

The reusable workflow resolves its `policy` input inside the downloaded
artifact. For a direct Action step, give `policy` the workspace-relative
file path and use it in place of `database`, `max-age`, and
`verification-receipt`. The key needs read access to every listed database.

To enforce coverage, use `gregale postgres drill policy plan --pin-bindings`
to draft the policy. Its `scope` records the reviewed project environment
and bindings. The gate checks that coverage before checking receipts.
Give the key access to read the destination's PostgreSQL inventory as well.
If a database is added or rebound, rerun the planner and review the new
scope before updating the policy.

## Results

| Output | Meaning |
| --- | --- |
| `status` | Live verdict such as `passed`, `stale`, `blocked`, or `unavailable`. A receipt, input, or request error yields `error`. |
| `code` | Stable reason such as `restore_drill_fresh`, `restore_drill_schedule_revision_changed`, or `restore_drill_verification_receipt_target_mismatch`. |
| `report-file` | Path to a version 1 JSON report with the verdict, next action, and revision, age, and run metadata when available. |
| `report-id` | Unique suffix for the report artifact, including when several gates read the same evidence artifact. |

Only `passed` succeeds. A policy produces `restore_drill_policy_passed`
or `restore_drill_policy_blocked` and includes each database verdict in the
report's `databases` array. The job summary shows the reviewed and live
revisions and evidence age when available. The reusable workflow uploads the
report on passing and failing checks. It contains selected verdict fields
and guidance suitable for release logs and artifacts.

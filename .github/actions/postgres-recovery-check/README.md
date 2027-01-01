# Gregale PostgreSQL recovery check

Get fresh retry guidance for a promotion that the PostgreSQL backup policy
blocked. Use `gregale postgres recovery-record` to build the saved record
from the original promotion review and the admitted linked recovery. The
check reports the reviewed destination's backup blockers and next action.
Authenticate with GitHub OIDC or an MCP access token.
[Build the saved release record](../../../examples/postgres-recovery-webhook/README.md#resolve-the-ci-context-from-a-saved-release).

Run the Action on a Linux x64 runner. Pin `uses` to a release bundle commit
that contains this Action. Replace `PINNED_RELEASE_COMMIT_SHA` with that
commit's full SHA. The Action sets up Node and verifies the bundled Gregale
CLI against the release checksum.

```yaml
jobs:
  postgres_recovery:
    needs: release_review
    runs-on: ubuntu-latest
    steps:
      - id: recovery
        uses: poyrazK/faas/.github/actions/postgres-recovery-check@PINNED_RELEASE_COMMIT_SHA
        with:
          release-record: ${{ needs.release_review.outputs.release_record }}
          project: ${{ vars.GREG_PROJECT }}
          project-id: ${{ vars.GREG_PROJECT_ID }}
          mcp-url: ${{ vars.GREG_MCP_URL }}
          mcp-access-token: ${{ secrets.GREG_MCP_ACCESS_TOKEN }}
          wait-seconds: '90'
      - if: ${{ !cancelled() && steps.recovery.outputs.report-file != '' }}
        uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
        with:
          name: gregale-postgres-recovery-${{ github.run_id }}-${{ github.run_attempt }}
          path: ${{ steps.recovery.outputs.report-file }}
```

Use a trusted release workflow whose `GITHUB_SHA` matches the commit in the
saved record. The original MCP connection needs access to the linked recovery
lookup and promotion retry guidance. The server must support the
`promotion_environment_id` destination guard. The check reports guidance
through the existing approval flow.

## Use GitHub OIDC

From the original OAuth connection, use [`gregale postgres recovery-ci bind`](../../../docs/cli-reference.md#postgres-recovery-ci-bind)
to authorize the saved record for the GitHub workflow. Set
`GREG_MCP_ACCESS_TOKEN` locally to that connection's token and run:

```sh
gregale postgres recovery-ci bind --record release-record.json --project shop \
  --repository example-org/shop --workflow release.yml \
  --ref refs/heads/main --event workflow_dispatch --github-environment production
```

The CLI looks up the immutable repository and owner IDs using `gh`, shows the
exact binding for review, and prints the job permission and Action inputs.
You can supply both IDs with `--repository-id` and `--repository-owner-id`.
Use `--yes --json` to authorize a reviewed input in a script and read
`binding_id`, `expires_at`, and `action_inputs`. Use the binding before it
expires and omit `mcp-access-token` from the Action step.
[Register a binding over HTTP](../../../docs/mcp.md#authorize-a-github-workflow-to-check-the-recovery).

The Action exchanges GitHub's signed identity for a short-lived credential
that can read this recovery's handoff. The binding ID can be passed as an
input or job output. The check reports specific identity failures, including
`recovery_oidc_repository_mismatch`, `recovery_oidc_workflow_mismatch`, and
`recovery_oidc_commit_mismatch`.

Before dispatch, use [`gregale postgres recovery-ci preflight`](../../../docs/cli-reference.md#postgres-recovery-ci-preflight)
with the binding ID and saved release record. It reads the workflow at the
reviewed commit and reports wiring errors and values that need a runner check.
For a manual workflow, add `--dispatch-plan --json` to compare the current
branch with that commit and prepare the verified dispatch inputs for review.
Then use [`gregale postgres recovery-ci dispatch`](../../../docs/cli-reference.md#postgres-recovery-ci-dispatch)
with the same binding and record and `--yes` to submit the verified inputs
and get the exact run ID for its report.
Add `--wait-for-run 5m` to read the verified report in the same invocation.
Use `--receipt-out recovery-run.json` to save the exact run before waiting.
The dispatch adds the verified attempt to the file when it becomes available.
Resume with `report --receipt recovery-run.json --record release-record.json`.

Inspect the binding with [`gregale postgres recovery-ci status`](../../../docs/cli-reference.md#postgres-recovery-ci-status)
using the original OAuth connection. A verified workflow receives specific
codes for a revoked or expired binding or when the original authorization
has ended. Use [`gregale postgres recovery-ci revoke`](../../../docs/cli-reference.md#postgres-recovery-ci-revoke)
to withdraw the binding and its issued credentials.

## Use a read-only recovery credential

From the original OAuth connection, run `gregale postgres recovery-ci
issue-credential --record release-record.json --out recovery-credential.json`.
The file's `access_token` is the Action's `mcp-access-token` input. Use the
same `mcp-url` and saved release record. Supply the token through a trusted
secret source. Local recovery checks and report refreshes can read the file
directly with `--credential-file`.
[Issue a scoped recovery credential](../../../docs/mcp.md#issue-a-read-only-recovery-handoff-credential).

## Results

`wait-seconds` accepts 0 through 180 seconds and defaults to 0 for a single
read. A positive budget includes the first lookup and respects the server's
polling deadline.

| Output | Meaning |
| --- | --- |
| `outcome` | `retry`, `wait`, `replan`, `renew_approval`, or `error`. |
| `code` | Stable reason for the decision or request failure. |
| `retry-until` | Retry deadline for a `retry` decision. Empty for other outcomes. |
| `report-file` | Path to the versioned JSON report in the runner's temporary directory. |

The check passes for `retry` and exits 1 for the other handoff decisions.
Configuration and request errors exit 2. The summary and report include the
decision on failed checks as well. The report contains exact recovery coordinates,
the destination, and any applicable retry or polling window.

## Read a GitHub run report

Upload the report with a name scoped to the run and attempt, as shown above.
Use an Action bundle that records the GitHub run identity in the report.
Then read a completed attempt with the saved release record:

```sh
gregale postgres recovery-ci report --repo example-org/shop --run RUN_ID \
  --attempt 2 --workflow release.yml --record release-record.json --json
```

The CLI uses `gh` to verify the repository, workflow, commit, and run attempt,
then matches the artifact to the saved recovery record. It picks the latest
attempt when neither `--attempt` nor a saved receipt selects an attempt.
With `--receipt`, the CLI also checks the saved repository ID and release
record digest. Use `--artifact` for a different exact name, such as when a
workflow uploads a distinct report per recovery job.

Add `--wait-for-run 5m` to follow the first verified attempt and wait for its
artifact. A pending response includes the pinned run and attempt so a later
invocation can resume with `--attempt`. The separate `--refresh --wait` budget
starts after artifact verification.

An open retry window exits 0. A reported wait, replan, approval renewal, or
expired retry window exits 1. An Action error exits 2. A run that fails before
reading a valid record can still report its error with `record_verified: false`.
The report retains the Action's `decision_code` when an expired retry has a
current `code` of `recovery_ci_report_stale`.

### Refresh the live decision

Use `report --refresh` to read the current recovery handoff for the same saved
record. Set `GREG_MCP_URL` to the management endpoint and
`GREG_MCP_ACCESS_TOKEN` to the original OAuth token or a current read-only
recovery credential.

```sh
gregale postgres recovery-ci report --repo example-org/shop --run RUN_ID \
  --record release-record.json --refresh --json
```

The command uses the project slug in the verified GitHub report. Supply the
original promotion's slug with `--project` when the report has no project slug.
The GitHub outcome stays in the report's existing fields. The fresh decision,
check time, and any retry deadline appear under `live`. In refresh mode, a
live retry with an open window exits 0, a decision that needs more work exits 1,
and a failed live lookup exits 2 with a code and next step under `live`.

Use `--refresh --wait 90s` to poll for a live decision after the artifact is
verified. The budget can be up to 3 minutes and includes the first live
read. Polling follows the server's interval and deadline. The report keeps
the GitHub outcome alongside the latest verified live decision and includes
the live read count, elapsed time, and stop reason under `live.polling`.

To read the live decision directly from a terminal or another CI runner, run
[`gregale postgres recovery-ci check`](../../../docs/cli-reference.md#postgres-recovery-ci-check)
with the same release record and the original promotion's project slug. Use
`--wait 90s` to poll within the server's recovery window.

# Receive linked PostgreSQL recovery completions in CI

The receiver accepts signed JSON and CloudEvents deliveries of
`postgres.backup.schedule_recovery.finished`. It commits one SQLite job per
verified delivery ID before acknowledging the webhook. A separate worker reads
the exact linked recovery and prints a JSON decision for CI. The ingress process
needs the webhook secret. The worker needs a Gregale token with project and
PostgreSQL read access.

## Run the receiver and worker

Use Node 22.13 or later. Build the SDK from this checkout, then install the
example's local SDK dependency.

```sh
cd sdk/node
npm ci
npm run build
cd ../../examples/postgres-recovery-webhook
npm install
```

Set `GREG_PROJECT` to the project slug and `GREG_PROJECT_ID` to its canonical
UUID in both processes. Set `GREG_ORGANIZATION` for an organization-owned
project. Set `GREG_RECEIVER_DB` to the same absolute SQLite path on a persistent
local volume. Keep the database and its WAL across restarts and keep completed
rows for as long as Gregale can retry or replay the deliveries.

Inject `GREG_WEBHOOK_SECRET` into the receiver and run
`node receiver.mjs serve`. It listens on `PORT` (8080 by default). Point the
webhook at the receiver's HTTPS `/gregale` URL. Select that app webhook when
approving a linked recovery in the reviewed project.
[Register the webhook and link it to the approval](../../docs/environment-promotion-backup-schedules.md#notify-ci-when-a-linked-recovery-finishes).

Inject `GREG_API_BASE_URL` and `GREG_API_TOKEN` into the worker. Run
`node receiver.mjs work` from a job runner on the same host to process one
pending delivery. Use `node receiver.mjs work DELIVERY_ID` to process or read
the decision for a specific delivery. A failed API read exits nonzero and
keeps the job pending. With an empty queue, the worker returns
`{"outcome":"idle"}`. The JSON decision includes `checked_at` and the exact
project, schedule plan, database, and operation IDs.

| Outcome | Meaning |
| --- | --- |
| `verified` | The exact recovery finished successfully and the reviewed environments' current backup recheck was ready. |
| `gate_blocked` | The recovery finished successfully and the recheck reported a blocker, was incomplete, or was missing. Inspect `reason`. |
| `recovery_failed` | The exact linked recovery failed. Inspect `reason` when present. |

## Resume the original promotion plan

Save the original `plan_id` and destination `environment_id` from
`gregale_plan_environment_promotion` when the promotion is refused by the backup
gate. Associate them with the linked recovery in the CI job. The delivery ID
is available on the exact recovery's `recovery.webhook_delivery` receipt. CI
can resolve it from the saved release record with the context command below.

On the host with the receiver database, put the `gregale` CLI on `PATH` and set
`GREG_MCP_URL` to the hosted management MCP endpoint. Provide the access token
for the original connection through `GREG_MCP_ACCESS_TOKEN`. The connection
needs access to the recovery lookup and environment promotion apply tools. The
MCP server must support the `promotion_environment_id` destination guard.

```sh
node receiver.mjs handoff "$DELIVERY_ID" \
  --promotion-plan-id "$PROMOTION_PLAN_ID" \
  --environment-id "$DESTINATION_ENVIRONMENT_ID"
```

Run `handoff` once the receiver has accepted the delivery. It reads the signed
recovery coordinates from SQLite and requests a fresh MCP decision for the
saved destination. An aggregate `gate_blocked` result from `work` can coexist
with a ready destination. The output includes that destination, its current
database blockers, and `promotion_handoff`.

| `promotion_handoff.action` | What CI can do |
| --- | --- |
| `retry` | Offer the original plan's `tool` and `arguments` for retry before `retry_until`, subject to the existing approval flow. |
| `wait` | Inspect `code` and the destination's blockers. Poll again only when both `poll_after_seconds` and `poll_until` are present. |
| `replan` | Review a fresh promotion plan. |
| `renew_approval` | Return to human review for the required approval. |

The handoff command reads status and returns guidance. A mismatched destination,
operation, or plan produces a nonzero exit and a JSON error code on stderr.
`npm test` exercises the receiver and CLI against a local HTTP fixture.

## Resolve the CI context from a saved release

After approval admits the linked recovery, save a version 1 JSON record with
the original promotion plan, the reviewed commit, and the admitted recovery's
identifiers. Use `gregale postgres recovery export` with the saved original MCP
promotion and the linked recovery status. The command accepts either the
structured JSON or a successful `gregale mcp client call --json` exchange. It checks
the project, reviewed destination, and admitted operation before emitting
one line of JSON.

```sh
gregale postgres recovery export --promotion-file original-promotion.json \
  --recovery-file linked-recovery.json --commit "$REVIEWED_COMMIT_SHA" \
  --json > release-record.json
node receiver.mjs context release-record.json
```

Pass the commit retained by the release review. The producer reads local
files and emits the exact identifiers. With `--json`, rejected inputs report a
stable problem code on stderr, such as `project_mismatch`,
`promotion_destination_mismatch`, or `recovery_not_admitted`.

The command uses the configured read token and scoped status endpoint for
that operation. It matches the receipt's delivery ID and event coordinates
against the durable receiver queue. A matching event can arrive before CI
looks it up, including while its HTTP acknowledgment is in flight.

| Outcome | What it reports |
| --- | --- |
| `ready` (exit 0) | A verified delivery matched the original operation. The JSON includes `delivery_id`, `promotion_plan_id`, `environment_id`, and `reviewed_commit_sha`. |
| `waiting` (exit 1) | Recovery is running, the verified delivery is pending, or the dispatcher has scheduled a delivery retry. |
| `blocked` (exit 1) | Recovery failed, webhook delivery ended unsuccessfully, or the dispatcher acknowledged a delivery missing from this receiver's store. |
| `error` (exit 2) | The saved record, project, commit, destination, or operation failed validation, or the status request failed. |

The JSON includes a specific `code` and the available delivery state. Rerun
the context command to refresh it.

## Add a GitHub release check

Copy [github-actions.yml](github-actions.yml) to
`.github/workflows/gregale-postgres-recovery.yml`. Run it on a trusted Linux
self-hosted runner labeled `gregale-postgres-recovery` with access to the
receiver's persistent SQLite database. Install this example with its built SDK
dependency and put Node and the Gregale CLI on the runner's `PATH`. Set
`GREG_RECOVERY_RECEIVER_DIR` to the installed example directory. Supply the
receiver database path, project scope, API base URL, and MCP URL through the
repository variables in the workflow. Pass the project and PostgreSQL read
token and the original connection's access token as secrets.

Call the workflow with the saved release record. A release job that saves the
file above can set a step output with
`printf 'release_record=%s\n' "$(cat release-record.json)" >> "$GITHUB_OUTPUT"`
and expose that value as a job output.

```yaml
jobs:
  postgres_recovery:
    needs: release_review
    uses: ./.github/workflows/gregale-postgres-recovery.yml
    with:
      release_record: ${{ needs.release_review.outputs.release_record }}
    secrets:
      GREG_API_TOKEN: ${{ secrets.GREG_API_TOKEN }}
      GREG_MCP_ACCESS_TOKEN: ${{ secrets.GREG_MCP_ACCESS_TOKEN }}
```

Use a trusted release workflow associated with the reviewed commit. The check
compares `reviewed_commit_sha` with `GITHUB_SHA` before requesting the handoff.
GitHub creates a check from the named job and shows it on the pull request for
eligible caller events.
[GitHub status check rules](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/troubleshooting-required-status-checks).

The job resolves the release context and shows its waiting or blocked reason
if the verified delivery is unavailable. When the context is ready, it
continues into the fresh promotion handoff. Existing callers with a verified
delivery ID can use the four direct inputs in the workflow.

The job summary shows the destination, database blockers, next action, and
retry deadline when available. The `gregale-postgres-recovery` artifact contains
the same decision as versioned JSON, including `commit_sha`, the exact identities,
and `promotion_handoff`. The check exits 0 for a current `retry`, 1 for
`wait`, `replan`, or `renew_approval`, and 2 for configuration, identity,
or request errors. Rerun the check after resolving a blocker. When CI is ready
to submit the retry, get a fresh handoff and use the existing approval flow.

## Run the release check on a hosted runner

The [Gregale PostgreSQL recovery Action](../../.github/actions/postgres-recovery-check/README.md)
packages receipt mode with the release CLI. Its step outputs expose the
decision, reason code, retry deadline, and report path.

For a hosted runner, copy [github-actions-receipt.yml](github-actions-receipt.yml)
to `.github/workflows/gregale-postgres-recovery-receipt.yml`. Keep
`ci-check.mjs`, `context.mjs`, and `handoff.mjs` at
`examples/postgres-recovery-webhook/` on your trusted default branch. The job
checks out those scripts and installs the CLI release pinned by the
`GREGALE_CLI_VERSION` repository variable. Set `GREG_PROJECT`,
`GREG_PROJECT_ID`, and `GREG_MCP_URL` and pass the original connection's
`GREG_MCP_ACCESS_TOKEN` secret.

```yaml
jobs:
  postgres_recovery:
    needs: release_review
    uses: ./.github/workflows/gregale-postgres-recovery-receipt.yml
    with:
      release_record: ${{ needs.release_review.outputs.release_record }}
      wait_seconds: 90
    secrets:
      GREG_MCP_ACCESS_TOKEN: ${{ secrets.GREG_MCP_ACCESS_TOKEN }}
```

The hosted job uses receipt evidence. It reads the exact schedule plan,
database, and recovery operation from the saved release record. It verifies
the reviewed commit and uses the original MCP connection to check the
destination and report the promotion handoff. The report marks its source
as `receipt` and includes the current recovery status. A retry decision
depends on verified recovery, current backup evidence, and the original
valid promotion plan and approval.

Set `wait_seconds` to opt into polling. The input accepts 0 through 180
seconds and defaults to 0 for a single read. A positive budget includes the
first lookup. The check polls only while the latest handoff supplies
`wait`, `poll_after_seconds`, and `poll_until`. Both the waiting interval
and the next read are bounded by the remaining budget and the current
server polling deadline.

The report includes `polling.reads`, `polling.elapsed_ms`, and
`polling.stop_reason`. A completed decision uses `decision_returned`.
If the next poll cannot start or finish within the window, the check
reports the latest `wait` with `wait_budget_exhausted` or `poll_window_closed`.
A `wait` handoff without a usable polling window returns
`polling_unavailable`. If the first read times out before yielding evidence,
the check exits 2 with the budget error.

To select the same mode on another runner, put Node and the Gregale CLI on
`PATH` and run the check with the same saved record and MCP configuration.

```sh
node examples/postgres-recovery-webhook/ci-check.mjs \
  --evidence-source receipt --release-record release-record.json --wait-seconds 90
```

Receipt mode uses the authenticated MCP response as its evidence and runs
without a webhook receiver, SQLite database, or separate API token.

# Repair a failed production release

After a failed production check or an aborted canary, Gregale can help you
prepare a fix, test it against the original request, open a draft pull
request, and promote the merged fix while it checks the same request in
production. Proposed repairs and hosted patch checks support FastAPI
workloads; local repairs support GitHub-backed HTTP releases with one
workload.

## Propose a repair from the passing release

For a saved-preview canary abort with an attributed FastAPI GET failure,
Gregale can restore the matching `@app.get` handler from the GitHub commit that
returned a successful response after rollback. The proposal targets the pinned
production base and retains edits outside that handler. It uses the same
isolated before-and-after GET check as an uploaded patch.

```sh
gregale release repair --app shop-api --from-promotion ATTEMPT_ID --propose
gregale release repair --app shop-api --from-promotion ATTEMPT_ID --patch-run RUN_ID
gregale release fix submit --app shop-api --from-promotion ATTEMPT_ID --patch-run RUN_ID
```

The run records the original request and passing deployment. A verified
proposal leads to the draft review and its existing approval. If the
handler changed on the production base or the workload needs a fix across
multiple files, use a supplied patch.

## Request a repair from GitHub

With the GitHub App subscribed to **Issue comment**, a repository maintainer
or administrator can post `@gregale repair` on the original merged pull request.
Gregale uses the saved canary abort for that PR's exact candidate. The command
requires one eligible rollout match.

Gregale updates one reply with proposal progress and a link to the signed-in
rollout review. Check the verified diff, production base, and tested Git tree,
then select **Approve and open draft**. If GitHub interrupts publication, select
**Resume draft publication** to recover the same draft. If the production base
moves before publication starts, select **Revalidate on current base**. Gregale
reapplies the saved patch and checks the original GET against the new base.
Review the refreshed diff and tested tree before approving the draft.
If the patch needs manual edits, Gregale reports the conflict in the rollout
review and in the original GitHub reply.

Start or reopen the same validation from a terminal with
`gregale release repair --app shop-api --from-promotion ATTEMPT_ID --revalidate`,
or use `gregale_revalidate_repair_patch` in hosted MCP.
The CLI and hosted MCP can reopen the same draft. Once the private preview is
verified, Gregale updates the original reply with the exact preview and its
HTTP result.

## Validate a patch in a hosted sandbox

For an attributed saved-preview canary abort, submit a Git unified diff for
a FastAPI workload with `requirements.txt` and a `main:app` or `app:app`
entry point. Hosted validation requires an account with sandbox access and a
configured Ubuntu sandbox. An optional fixture is a JSON object containing
synthetic test values.

```sh
gregale release repair --app shop-api --from-promotion ATTEMPT_ID \
  --patch repair.diff --fixture synthetic.json
gregale --json release repair --app shop-api --from-promotion ATTEMPT_ID \
  --patch-run RUN_ID
```

Gregale pins the failed GitHub commit and the current production branch.
The sandbox replays the original GET on the failed source, applies the
patch to the pinned base, and checks the same route with the same fixture.
A passing run records the exact tested Git tree. It continues after a CLI
or hosted MCP disconnect.

Use the saved run to review the diff, production base, and tested Git tree.
Gregale retains eligible patch changes for seven days. Managed publication
supports up to 32 changed files and 256 KiB of changed file content. Larger
patches can use the pushed-commit workflow after validation.

```sh
gregale release fix submit --app shop-api --from-promotion ATTEMPT_ID \
  --patch-run RUN_ID
gregale release fix submit --hosted --app shop-api --from-promotion ATTEMPT_ID \
  --apply REVIEW_ID
```

After approval, Gregale creates a dedicated repair branch and opens a draft
pull request. The installation needs **Contents** and **Pull requests** write
access. If the connection drops, run the same command with
`--recover REVIEW_ID` in place of `--apply REVIEW_ID`. A changed production base
requires fresh validation. The registered draft's exact private preview gets
a separate check of the original GET.

For a fix you already pushed, pass `--remote-branch repair/catalog` and
`--fix-commit FIX_SHA` with `--patch-run RUN_ID`. Gregale checks the pushed
tree and current production base against the saved run.

## Submit the verified repair

Commit the tested changes in the repair checkout. Review the draft pull
request before approving it.

```sh
gregale release fix submit --app shop-api --from-promotion ATTEMPT_ID --path ../shop-repair
```

The review shows the bound GitHub production branch, its exact head, the
fix commit, and the diff. The commit must match the tested Git tree. If
the production branch advances, update the repair checkout and rerun
`--check-fix` before reviewing the new submission.

Run the emitted `apply_command` to push the reviewed commit to a repair
branch and open a draft PR. Repeat that command to recover an interrupted
submission. The command uses local Git and GitHub CLI credentials and requires
Gregale access to read the app's GitHub connection. Enable draft PR previews
for the app to build the private preview automatically.

For a failed promotion, the reviewed apply command also registers the draft
on that promotion. Recover the draft and its exact private preview with
`gregale release fix submit --app APP --from-promotion ATTEMPT --status`
or reopen the original rebuild watch if the promotion began there.

Pass the returned `tracking_url` as `repair_tracking_url` to
`gregale_get_incident_bundle` with the original app and promotion attempt.
For a first-failing repair, use the `promotion_attempt_id` from
`first_failing_repair` for submission and tracking.
The result links to the draft PR and its exact private deployment when ready.
Call the returned `verify` tool with its supplied arguments to run the
original GET on that deployment, then refresh the incident bundle to read
the recorded status. A preview at a different commit reports `commit_changed`.

## Review an already-pushed repair

Run `release repair --check-fix`, commit the tested tree, and push the commit
to a repair branch. Submit its local check for hosted review.

```sh
gregale release fix submit --app shop-api --from-promotion ATTEMPT_ID \
  --path ../shop-repair --remote-branch repair/catalog
```

The rebuild watch shows **Review fix** with the pinned base and head,
the CLI-reported GET result, and a GitHub link to their exact diff. It
uses the app's existing GitHub installation to open an approved draft.
This step needs GitHub **Pull requests: Read and write** on that installation.

From a terminal, add `--hosted` to read the saved review and
`--apply REVIEW_ID` to open its draft. If the GitHub response is interrupted,
use **Resume draft submission** or `--hosted --recover REVIEW_ID` to reconcile
the approved draft. If GitHub still reports no draft, `--hosted --apply
REVIEW_ID` explicitly retries the same review and checks the base and head
again before creating a draft. Once attached, the same watch verifies the
original GET against the exact private preview.

## Recover and verify a comparison repair draft

Base the repair checkout on the current production head and rerun the local
`--check-fix` with the original comparison ID. Commit the tested tree, then
review and apply the draft plan.

```sh
gregale release fix submit --app shop-api --from-comparison COMPARISON_ID --path ../shop-repair
```

Gregale saves the reviewed base, fix commit, tested tree, and fixture digest
before creating the draft. Run the emitted `apply_command` to publish.
Each comparison records one reviewed draft plan.
After an interruption, use the comparison ID to recover the draft even from
a different checkout. Enable private draft PR previews for the bound app.

```sh
gregale release fix submit --app shop-api --from-comparison COMPARISON_ID --status
gregale release fix submit --app shop-api --from-comparison COMPARISON_ID --verify-preview DEPLOYMENT_ID
```

Use the preview deployment ID returned by status. Gregale runs the original
GET in a disposable sandbox booted from that exact preview artifact and
injects the original synthetic fixture. Poll with `--status` to see the
source preview deployment ID, responding sandbox deployment ID, and HTTP
status. A new PR head or replacement preview makes the previous proof stale.
The check uses one developer app slot while the sandbox is active.

## Verify the merged repair in production

Start with `gregale alert incident get INCIDENT_ID` or the core hosted MCP
tool `gregale_get_incident_repair`. Both show the repair's next step and
recover an approval or saved plan from their own connection state.

After verifying the original GET on the registered draft's private preview,
merge the approved head. For a regression incident, use the incident ID
to reopen the recorded merge and find its exact staged production release.

```sh
gregale release fix verify --from-incident INCIDENT_ID
gregale release fix verify --from-incident INCIDENT_ID --promote
gregale release fix verify --from-incident INCIDENT_ID --check
```

In hosted MCP, reopen `gregale_get_incident_repair` with the incident ID and
follow the returned promotion action. When the approved traffic switch
commits, Gregale queues the original GET against the exact promoted
deployment. It continues if the CLI or MCP connection closes. Use
`gregale alert incident get`, `gregale release fix verify --check`, or the MCP
incident lookup to read
the result. If a newer release takes traffic before the GET can be
verified, the queued check reports `superseded`. A completed proof stays
attached to the original release.

For a replay comparison, reopen the same comparison ID after the verified
PR merges. Gregale reads the retained preview verification and the exact
production candidate from the merge record, including after the preview is
removed.

```sh
gregale release fix verify --app shop-api --from-comparison COMPARISON_ID
gregale release fix verify --app shop-api --from-comparison COMPARISON_ID --promote
```

The promotion checks the original GET on the staged deployment, reviews the
serving predecessor, and goes through the production approval gate. After
cutover, Gregale queues the same GET on the canonical production URL. Use
the comparison ID again to recover the accepted promotion and the exact
serving receipt. The synthetic fixture stays in the isolated preview check.

## Release a repair gradually

To release the repair gradually, select the balanced rollout during review.

```sh
gregale release fix verify --app shop-api --from-comparison COMPARISON_ID --promote --rollout balanced
```

Approval pins the candidate, predecessor, and original GET. The candidate
starts at 1%. Gregale checks the original GET on both exact deployments
before advancement. An inconclusive response holds the stage. Repeated
attributed 5xx responses on the candidate, with a passing predecessor,
trigger an abort to the predecessor. Gregale verifies the original GET
against the canonical production URL after the abort or full promotion.
Reopen `release fix verify` with the comparison ID to see the accepted rollout,
traffic, and retained evidence after a disconnect.

The canary health view shows the observation window and the exact release
pair. It reports the stage's configured traffic, the candidate's share of
sampled requests, each release's 5xx count and p95, and any separately
recorded synthetic probes. A prior stage or an old observation appears as
stale. Once the pair stops serving together, its observation remains
historical alongside the current production split.

Run `gregale rollouts status shop-api` to find its active production
comparison canary. The app dashboard shows the same candidate and split
under Recent deployments. Add `--wait` to follow the selected release
through the final production GET. Use `--release ID|vN` to inspect a
specific release's rollout state.

The dashboard and app-name status also retain the last completed or aborted
comparison rollout. They show its outcome, the deployment that answered the
original GET when available, and current production traffic. A failed
candidate offers a guarded rollback review while it still serves production.

Open **Rollout history** on the app dashboard or use
`gregale rollouts history shop-api --status failed --json` to find older
production comparison rollouts. Omit the status filter to see all outcomes.
Use `--before` with the returned `next_before` for more results, or
`--attempt ID` to reopen one promotion. Each outcome retains its traffic
transition and exact GET evidence while the promotion receipt is retained.
Current traffic and rollback eligibility are evaluated when you read history.

## Investigate an aborted canary

When repeated 5xx responses abort a canary started from a saved preview,
Gregale opens one investigation for that promotion attempt. Rollout history
shows the candidate failure, the last passing predecessor check and release
diff, and the restoration GET when it finishes. When the failing request's
telemetry is retained, the dashboard, CLI, and hosted MCP link to its logs
and trace. The history entry remains readable after the telemetry expires.

Open **Start or resume repair** from the rollout history to continue from that
attempt. The repair starts at the exact failed GitHub commit and uses the
original GET. After checking the fixed tree, review the pushed branch with
`release fix submit --remote-branch` and use its hosted review ID to open or
recover the draft. Use `release fix submit --status --from-promotion ATTEMPT_ID`
to resume from a fresh terminal. In hosted MCP, follow the history item's
`repair` action to `gregale_get_promotion_repair`. It returns the saved review,
draft, and verification for the current private preview. For newly registered
approved drafts, Gregale runs the original GET automatically when the single
private workload is live, targeting that exact deployment. The result appears on the
repair commit's existing GitHub preview check with links to the failed
rollout and exact fix deployment. The dashboard, CLI, and hosted MCP read
the recorded result after a disconnect. A rebuild of the approved commit
gets a fresh check. A different PR head cannot inherit the earlier result.

The failed revision's GitHub production check links to this exact rollout
attempt. The check updates when the restoration GET records its result.
Subscribe a signed app webhook to `rollout.investigation.ready` to receive
the same attempt when evidence collection finishes, including partial results
when request telemetry is unavailable. The event carries the candidate status,
the restoration response when attributed, and the repair lookup when available.
Retries keep the same `event_id`. Open the signed-in history to read logs and traces.

## Advance or abort a comparison canary

Review the next stage of an active comparison by ID. The review includes
the exact pair, the original GET results, the latest recorded health, and
the proposed traffic split.

```sh
gregale rollouts recover shop-api --action advance --from-comparison COMPARISON_ID
gregale rollouts recover shop-api --action advance --from-comparison COMPARISON_ID --expected-step 0 --yes
```

The first command reads status. The second confirms the first reviewed
advance from 1% to 10%. Supply the zero-based step from the review.
After a disconnect, repeat the command with the same step to recover its
committed audit receipt. A different step or traffic split invalidates an
outstanding review. At 100%, comparison status follows the queued production
GET and identifies the release that answered.

When an agent credential requires approval, open the approval link in a
signed-in browser to review the same release IDs, original GET results,
health, and proposed split. **Approve and advance** queues the change in
Gregale. Use `gregale --wait-for-approval …` to follow it in the terminal,
or reload the approval page to see the committed audit ID. After a
disconnect, repeat the command with the original step to recover the receipt.
The GitHub production verification check links to the candidate's release
timeline, where you can review the same rollout evidence.

Review an active comparison canary by comparison ID.

```sh
gregale rollouts recover shop-api --action abort --from-comparison COMPARISON_ID
```

The review shows the exact canary, stage, traffic split, predecessor, and GET
path. Use `--yes` for non-interactive confirmation. If the stage or serving
pair changes, review the current traffic before trying again. After a
disconnect, rerun the same command by comparison ID to recover the committed
audit receipt. Add `--wait` to wait for the original production GET and its
serving deployment. Current traffic is reported alongside the saved receipt.

## Roll back a failed comparison repair

If the promoted comparison repair returns an attributed production failure,
review a rollback by comparison ID.

```sh
gregale release rollback --app shop-api --from-comparison COMPARISON_ID
```

The review pins the failed serving release, its exact predecessor, and the
original GET. A newer serving release makes the review stale. After approval
or a lost response, rerun the command with the comparison ID. Gregale
reopens the accepted rollback and waits for the original GET to return
2xx from the restored predecessor. `release fix verify --from-comparison`
also shows the saved rollback and its verification status.

## Promote a repair registered on a failed promotion

For a repair registered against a failed promotion, use the app and the original
attempt to follow it through production.

From the original rollout page, select **Review repair promotion** after the
verified pull request merges. Review the pinned staged deployment and currently
serving release. Check the original GET at zero traffic, then select **Approve
and promote repair**. The original `@gregale repair` reply links to this
review and reports the production result with the deployment that answered.

```sh
gregale release fix verify --app shop-api --from-promotion ATTEMPT_ID
gregale release fix verify --app shop-api --from-promotion ATTEMPT_ID --promote
```

The saved draft pins the reviewed PR head and the original GET. After the preview
is retired, Gregale follows its retained verification receipt and the exact
recorded merge. The repair must pass the original GET at zero traffic. A
passing staged check for the same path counts. The review pins the serving
predecessor and the staged candidate. If either changes, reopen the review.
If an agent approval is required, resume with the printed
`release traffic promote --resume` command.

When the reviewed promotion commits, Gregale queues the original GET on the
canonical production URL. Reopen the original rebuild watch or run
`release fix verify` again to recover the attempt and its result, including
which release actually answered. Older repairs without a saved draft can
still use their original `--tracking-url` and `--check` workflow.

In hosted MCP, reopen **Continue repair** in the same rebuild watch and
use **Review repair promotion** when ready. Text clients pass the
`review_repair` tool reference and apply the reviewed plan with
`gregale_promote_deployment`.

## Related

- [Diagnose a failed production check](github-production-checks.md)
- [Promote and roll back staged production releases](github-production-promotion.md)
- [Stage production releases from GitHub](github-staged-production.md)
- [PR preview environments](preview-environments.md)

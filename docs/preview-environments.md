# PR preview environments

Every pull request against a connected GitHub repo gets an
ephemeral app for the bound workload and its declared transitive
`depends_on` workload dependencies (every callable project service under the
`project` service policy), deployed on push and routed at
per-PR subdomains. They are torn down on PR close (or after the TTL —
whichever comes first). No CI configuration required; the integration is
triggered by the GitHub App the customer installed via
`gregale connect`.

## Guides

- [Create and follow a pull-request preview](pr-preview-create.md)
- [PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md)
- [Choose which pull requests get previews](pr-preview-settings.md)
- [Environment variables and secrets in PR previews](pr-preview-environment-variables.md)
- [Reach other services from a PR preview](pr-preview-service-calls.md)
- [Protect and share a PR preview](pr-preview-access.md)
- [PR preview status on GitHub](pr-preview-github-status.md)
- [Wait for a PR preview in CI](pr-preview-ci.md)
- [Verify a PR preview's response](pr-preview-verify.md)
- [Find where a preview check began failing](pr-preview-regressions.md)
- [Run Playwright browser checks on PR previews](pr-preview-browser-checks.md)
- [Fix a failed preview browser check](pr-preview-browser-fix.md)
- [Debug a PR preview request](pr-preview-debug.md)

## CLI workflow

Create a preview from the CLI with `gregale preview create`, wait for the
whole workload set with `gregale preview wait`, look one up by pull request
number with `gregale preview get --pr 42`, and review route changes with
`gregale preview report`. See
[Create and follow a pull-request preview](pr-preview-create.md).

## Verify a protected PR preview

### Use a verification contract

With verification contracts enabled for the account, GitHub app-mode PR
previews can verify each workload as part of its release. Commit
`gregale.verify.yaml` at the workload's source root and select a required GET.
The selected check uses the default 2xx assertion.

```yaml
version: 1
preview_response_check: health
checks:
  - name: health
    http:
      path: /healthz
```

From a checkout containing the contract, run:

```sh
gregale github setup shop-api --repo OWNER/REPO --native-preview-verification
```

Setup reads the contract at the workload's source root, validates the
selected GET, and checks whether the account can use verification contracts.
Setup records an app-level requirement so a preview with a missing contract,
missing selection, or missing exact-release receipt cannot pass the GitHub
App check. The handoff shows the contract file and the check name prefix.
Changing the requirement refreshes the GitHub checks on open previews. The
preview-only invocation preserves production workflows and CI gates. When
you also configure a preview browser check, setup writes it to a separate
`.github/workflows/gregale-preview-<app>.yml` file by default. Keep any required
Actions check until the native check has passed on a test PR. Clear the
native requirement with `--native-preview-verification=false` before switching
the project to branch previews. A project using branch previews can enroll
with `--preview-mode app`.
A dry run validates the local file and prints the handoff without contacting
Gregale. The selected GET also gates other deployments that use the contract.
When the preview reaches readiness, Gregale checks the candidate itself. The
same check runs when a configuration retry builds the same PR head. The
`gregale-preview` check, `gregale preview wait`, and MCP's
`gregale_get_preview` report the result for the exact SHA and deployment ID.
A passing check includes the signed-in **Open verified deployment** link.
A failed response includes the HTTP status and the exact deployment's logs.
On debugger-enabled plans, **Diagnose failed request** opens the original
response and its correlated runtime logs in the signed-in dashboard. The link
stays tied to the failed deployment after a new push. For a single-workload
preview, `gregale preview wait --json` returns the diagnostic lookup at
`environment.diagnosis.verification.diagnostics.lookup`. Pass those fields to
`gregale preview trace` to read the same evidence.

For a multi-workload PR, `environment.diagnosis.workload_verifications`
lists the required checks and the exact deployments and contract hashes they
ran against. The PR check stays failed if a workload's required check fails.
An unchanged workload kept on a pinned release retains the result for that
release and its committed contract. With diagnostic access, the workload
entry's `result.diagnostics.lookup` identifies the failed request. Use it
with `gregale preview trace` or hosted MCP's
`gregale_get_preview_request_evidence` to reopen the original failure after
a later push.

To migrate from the generated Actions verifier, add the contract and confirm a
passing `gregale-preview` check on a test PR. If branch protection requires
**Gregale preview verification**, update it to require **gregale-preview**.
Then remove the `verify-preview` job and its unused `pull_request` trigger
from the generated workflow. Preview verification through the contract
continues on each build, including same-head retries.

### Use GitHub Actions

`gregale github setup shop-api --repo OWNER/REPO --verify-preview /healthz`
generates a workflow that checks a protected route on each new PR head with
GitHub OIDC and records the SHA and HTTP status on the GitHub check. See
[Verify a PR preview's response](pr-preview-verify.md#verify-every-new-pr-head-with-github-actions).

### Verify from the CLI or your own CI

`gregale preview wait --commit` waits for the exact head, and
`gregale preview verify --head --path` checks one route on its root
deployment; a 2xx verifies it. See
[Verify a PR preview's response](pr-preview-verify.md#verify-from-the-cli-or-your-own-ci).

### Find where a check began failing

`gregale preview regression` checks up to 100 previous revisions of the PR
for the same recorded HTTP check and reports the last passing and first
failing deployments. See
[Find where a preview check began failing](pr-preview-regressions.md).

### Check a fix before pushing

**Check fix locally** on the regression page gives a command that runs the
recorded GET against your working tree. See
[Find where a preview check began failing](pr-preview-regressions.md#check-a-fix-before-pushing).

### Verify a fix from recorded checks

`gregale preview fix verify` compares a failed check with the commit that
contains a fix, using stored receipts, and can publish the comparison to the
pull request. See
[Find where a preview check began failing](pr-preview-regressions.md#confirm-a-pushed-fix).

## Run browser checks on private previews

Add `--browser-checks tests/preview.spec.ts` to `gregale github setup` to run
a Playwright spec on each protected PR deployment. See
[Run Playwright browser checks on PR previews](pr-preview-browser-checks.md).

### Require a browser check for the preview environment

`--require-preview-browser-check` makes a passing browser run part of the
preview's readiness, once a first run has passed. See
[Run Playwright browser checks on PR previews](pr-preview-browser-checks.md#require-a-browser-check-for-the-preview-environment).

### Rerun a failed browser job

`gregale preview browser retry` reviews and reruns a failed or cancelled
browser job for the same deployments. See
[Run Playwright browser checks on PR previews](pr-preview-browser-checks.md#rerun-a-failed-browser-job).

### Verify a browser fix

`gregale preview fix verify --failed-browser-check` pins the first later
browser run for the fix commit and compares the two. See
[Fix a failed preview browser check](pr-preview-browser-fix.md#confirm-the-fix-on-the-preview).

### Reproduce a failed browser check locally

`gregale preview checkout --reproduce` checks out every recorded workload and
the spec, starts them locally, and reruns the failing test. See
[Fix a failed preview browser check](pr-preview-browser-fix.md#reproduce-the-failure-locally).

### Submit a browser-tested fix

`gregale preview fix submit` pushes a commit that matches the locally tested
tree. See
[Fix a failed preview browser check](pr-preview-browser-fix.md#submit-the-tested-fix).

## Share a verified response

Pass the GitHub PR URL to `gregale_get_preview` in an MCP client to open a
review card for the preview. See
[Protect and share a PR preview](pr-preview-access.md#review-a-preview-in-chat).

### Open the private deployment in a browser

An app administrator can choose **Create browser link** on an exact
deployment to give a browser GET and HEAD access to a protected preview for up
to 30 minutes. See
[Protect and share a PR preview](pr-preview-access.md#open-the-private-deployment-in-a-browser).

### Share one verified route

**Share verified preview** creates a link to one verified GET route for up to
30 minutes. See
[Protect and share a PR preview](pr-preview-access.md#share-one-verified-route).

### Inspect a protected preview route

`gregale preview request` sends one request through the preview's gates to an
exact deployment, from a preview URL, a dashboard link or a PR number. See
[Debug a PR preview request](pr-preview-debug.md#send-a-request-to-a-protected-preview).

### Diagnose one preview request

`--trace` captures a request's status, timing and correlated runtime logs, and
`gregale preview trace` reopens them after the PR moves on. See
[Debug a PR preview request](pr-preview-debug.md#trace-a-request-and-read-its-logs).

### Verify a captured route on another release

`gregale preview route compare` runs a captured GET on a later release of the
same PR and compares the two. See
[Debug a PR preview request](pr-preview-debug.md#run-the-same-get-on-a-later-release).

## Reproduce a preview locally

`gregale dev --local --from-preview` runs an open preview's current head on
your machine. See
[Debug a PR preview request](pr-preview-debug.md#run-the-previews-code-locally).

## URL shape

```
https://pr-{N}-{slug}.<zone>
```

- `{N}` — GitHub PR number, stable across `synchronize` and
  `reopened` events on the same PR.
- `{slug}` — the parent app's slug (the production app the PR
  targets).
- `{zone}` — the platform's apps zone; `gregale.app` on the
  hosted product.

The wildcard cert at `*.<zone>` covers previews for free —
no per-PR cert provisioning, no DNS work.

## Which app a pull request previews

A pull request previews the production app bound to its repository; with
several production branches, the app whose production branch is the PR's base
branch. See
[Create and follow a pull-request preview](pr-preview-create.md#which-app-a-pull-request-previews).

## Lifecycle

A preview is **Open** while its PR is open, stays live for 24 hours after the
PR closes, and is then torn down; its URL returns `404`. See
[PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md).

## Quota

Each open pull request uses one PR preview environment: Free 1, Hobby 2,
Pro 5, Scale 20. Preview builds use at most half of the hourly deploy limit.
See [PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md#how-many-previews-a-plan-runs).

## Fork PRs

Pull requests from forks get no preview; their `gregale-preview` check is
neutral. See
[Choose which pull requests get previews](pr-preview-settings.md#pull-requests-from-forks).

## Dashboard

A preview is an app in the dashboard, with a **Tear down preview** action, and
`gregale release open URL` opens an exact deployment. See
[PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md#tear-a-preview-down-early).

## Pull request feedback

Gregale keeps one status comment per pull request, a `gregale-preview` check,
and a `preview/<app>` environment in GitHub's Deployments timeline. Reviewers
can leave notes on a deployment with **Preview feedback**. See
[PR preview status on GitHub](pr-preview-github-status.md).

### Recover a preview blocked by configuration

When required preview secrets or a declared database are missing, repair the
production app's preview configuration and run `gregale preview retry --head`.
See [Environment variables and secrets in PR previews](pr-preview-environment-variables.md#when-a-preview-is-blocked-by-missing-configuration).

## Mocking API routes

Preview apps can serve a fixed JSON response before the backend route is ready.
Create a `respond` edge rule for the preview app, then disable or delete it when
the implementation is deployed:

```bash
gregale edge rule create --app pr-42-checkout \
  --kind respond \
  --match-host pr-42-checkout.gregale.app \
  --match-path /shipping/estimate \
  --match-method GET \
  --respond-status 200 \
  --respond-body '{"days":3,"price":4.99}'
```

The rule is preview-only, runs after the preview app's authentication gates, and
returns the configured status and JSON body without waking the backend. Use a
non-2xx status such as `500` to exercise the frontend failure state. Responses are
bounded to 64 KiB; status `204` and `304` cannot carry a body.

## If a preview misbehaves

For lingering, reopened and reused-number previews, see
[PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md#if-a-closed-preview-lingers).

## Project GitHub deployment policy

`/v1/apps/{slug}/github/deployment-policy` sets the root directory, ignored
paths, preview TTL (1 hour to 30 days, 7 days by default), draft and bot pull
requests, and whether previews may call production services (`deny` by
default). See [Choose which pull requests get previews](pr-preview-settings.md).

## CLI bootstrap

### Stage production after a merge

For a single HTTP app already serving production, opt in to zero-traffic
staging on a Pro or Scale account.

```sh
gregale github setup shop-api --repo OWNER/NAME --verify-production /healthz
```

The generated Action builds the exact commit on the bound production branch
with reviewed production settings. It stages at 0% traffic and publishes the
candidate ID, previous serving ID, exact deployment logs, and application HTTP
status on the GitHub check and workflow summary. The check links to the exact
release page, where staging evidence and current production traffic are visible.
The platform requires a 2xx from that candidate to mark it ready. Choose a
concrete app-relative GET path without a query or fragment so the same path
can be checked after promotion. Use `--verify-preview /healthz` alongside this
flag to also check the separate PR preview.

To require a browser check before this production candidate takes traffic,
add a repository-relative Playwright spec and commit the generated workflow.

```sh
gregale github setup shop-api --repo OWNER/NAME --verify-production /healthz \
  --require-browser-check tests/production.spec.ts
```

The action uses the staged candidate's production configuration and
short-lived browser access tied to its deployment ID. A missing or failed
result holds the candidate at 0%. Re-run the GitHub Actions job for a failed
check or stage a new release. The CLI and MCP show the check result, the first
failure, and the run link. Use the existing approval flow once both checks pass.

To also require an existing GitHub Actions job before a staged release takes
production traffic, give the workflow file and the job's exact display name.

```sh
gregale github setup shop-api --repo OWNER/NAME --verify-production /healthz \
  --require-github-check '.github/workflows/ci.yml:production tests'
```

The Gregale GitHub App installation needs read access to Actions. Existing
installations may need their owner to approve this permission. Gregale checks
the latest push or manual run of that workflow on the bound production
branch for the candidate's full commit SHA. The latest attempt must complete
with exactly one successful job of that name. A pending, failed, or unavailable result
holds the release at 0% traffic. Rerun the required job for that commit, then
reopen the same staged release to review promotion. A workflow that only
runs on pull requests will leave this check pending.

The dashboard, release timeline, and MCP show the observed result and link
to the matching run attempt. Gregale checks again when traffic is requested.
The configured HTTP and browser checks and production approvals still apply.

For integration tests that exercise the running candidate, require a
deployment-specific job instead.

```sh
gregale github setup shop-api --repo OWNER/NAME --verify-production /healthz \
  --require-deployment-check '.github/workflows/staged-ci.yml:Production tests'
```

Add the following workflow as `.github/workflows/staged-ci.yml`. Pin the
Gregale Action to the same released commit used by the generated staging
workflow. The GitHub App needs Deployments write and Actions read access.

```yaml
name: Staged production CI
on: deployment_status
run-name: ${{ github.event.deployment_status.description == 'Gregale staged candidate ready for required CI' && format('gregale-deployment-check:{0}', github.event.deployment.id) || 'Deployment status' }}
jobs:
  production-tests:
    name: Production tests
    if: >-
      github.event.deployment_status.state == 'success' &&
      github.event.deployment_status.description == 'Gregale staged candidate ready for required CI' &&
      github.event.deployment.environment == 'production/shop-api'
    permissions:
      id-token: write
    runs-on: ubuntu-latest
    steps:
      - uses: poyrazK/faas/.github/actions/staged-deployment-check@ACTION_COMMIT
        id: candidate
        with:
          app: shop-api
      - name: Test the catalog contract
        env:
          CANDIDATE_ORIGIN: ${{ steps.candidate.outputs.origin }}
          CANDIDATE_COOKIES: ${{ steps.candidate.outputs.cookie-jar }}
        run: curl --fail --silent --show-error --cookie "$CANDIDATE_COOKIES" "$CANDIDATE_ORIGIN/catalog"
```

The job starts when the exact staged candidate passes its HTTP readiness
check at 0% traffic. The Action uses GitHub OIDC to get a short-lived
credential for that candidate and verifies its deployment ID on the
configured GET. Keep the cookie jar on the runner and use the candidate
origin for test requests.

The release timeline in the dashboard and CLI, and
`gregale_get_deployment` in hosted MCP, link to the same GitHub attempt.
Rerun a failed job in that GitHub run to retry the same candidate.
Gregale checks the latest matching job before allowing promotion. A result
from a different deployment of the same commit cannot satisfy the check.

Once the app has a serving production release, open **Deployment checks**
under its GitHub connection in the dashboard or use the CLI. Set up the
reviewed GitHub production staging workflow with `--verify-production` and
configure the CI workflow above with a job for each required check. A single
workflow can contain multiple required jobs.

```sh
gregale release checks get --app shop-api
gregale release checks set --app shop-api --expected-revision 0 \
  --check '.github/workflows/staged-ci.yml:API contract' \
  --check '.github/workflows/staged-ci.yml:Integration tests'
```

Use the revision returned by `get` when editing a policy. The staged production
workflow picks up the app's required jobs automatically. An existing
`--require-deployment-check` selector can remain in the workflow if it is
included in the app policy. Review and stage a new candidate after a policy
change. Use `gregale_get_deployment_check_policy` to read the current policy in
hosted MCP and `gregale_get_deployment` for the exact candidate's check results.
The release timeline shows the first blocking job and its retry link.

### Retry a failed staged deployment check

Open the release and select **Review retry** beside the failed job. The
review shows its deployment, policy revision, and GitHub attempt. Confirm
**Retry this job** to send the request. GitHub also reruns any jobs that
depend on it.

```sh
gregale release checks retry "$DEPLOYMENT_ID" \
  --check '.github/workflows/staged-ci.yml:Integration tests'
gregale release checks retry "$DEPLOYMENT_ID" --retry "$RETRY_ID" --apply
gregale release checks retry "$DEPLOYMENT_ID" --retry "$RETRY_ID"
```

Hosted MCP offers `gregale_plan_deployment_check_retry`,
`gregale_apply_deployment_check_retry`, and `gregale_get_deployment_check_retry`.
Use the release toolset to review and apply a retry.
After a disconnect, reopen the same receipt to observe the new GitHub
attempt. Repeating apply returns the existing receipt. A replaced candidate
or a policy edit invalidates an unapplied review.

Rerunning from Gregale requires Actions write permission on the GitHub App
installation. Use the GitHub run link if the installation has read access.

Before enqueueing a build, Gregale checks the committed required-secret
declaration and managed PostgreSQL bindings for the app's default production
scope. A binding must match the declared database, environment key and access,
and be ready. The GitHub check names missing items and gives a next action.
An unreadable source or configuration reports `unknown` and stops staging.
After correcting configuration, rerun the same commit.

Read the exact preflight result from a terminal or CI without staging.

```sh
gregale --json env check --app shop-api --repo OWNER/NAME --commit "$COMMIT_SHA"
```

The check uses the committed `.gregale/required-secrets.json` and the selected
source root's database declarations. It reports key names and binding metadata,
with runtime delivery and the application response checked at later release
steps. Exit status is 0 for ready, 2 for blocked, and 1 for unknown or a request
error.

Inspect the status with `gregale release get latest --app shop-api`, or use the
deployment ID from the check to read a specific candidate. After a passing
check, review and promote that candidate through the existing production
approval flow. For direct promotion use
`gregale release traffic promote --release CANDIDATE --if-serving PREDECESSOR`.
The predecessor identifies the release that served before promotion. Tag
deployments and branch-to-environment mappings use the standard workflow.

For a public HTTP app, check the app's canonical production URL after the
guarded promotion. Include the app slug and both deployment IDs.

```sh
gregale release traffic promote --app shop-api --release CANDIDATE --if-serving PREDECESSOR --verify-production
```

The gateway uses normal production routing and proves which deployment
generated the response on the staged check path, or `/` if the candidate has no
staged check. Keep the printed attempt ID
to resume from another terminal, or use `gregale release timeline CANDIDATE`
to recover it by deployment ID. If the check fails with an attributed response,
review a rollback from the promotion attempt.

### Follow a preview into production

Run `gregale preview get --pr 42 --app shop-api --production`, or pass the
GitHub pull request URL to `preview get` with `--production`. In hosted MCP,
call `gregale_get_preview` with the same PR selector and `production: true`.

The handoff shows the preview release and its retained response or
single-workload browser check, the GitHub-confirmed merge commit, and the
first staged deployment of that commit on the linked production branch.
Squash merges can have different preview and production commit SHAs.
Later deploys and retries of the same merge keep the original candidate in
the handoff. Open its release page to review a pending check or approval.
After promotion, the release evidence includes the observed production
deployment ID and HTTP status.

For a recorded single-app merge, the pull request URL keeps working after
preview teardown. Pass `--app` from an unlinked checkout. The existing
GitHub preview comment links to the signed-in production review. The review
keeps the original preview and candidate IDs and reads the exact release's
recorded response alongside current production traffic. Merges recorded
before this feature use the live preview handoff for the remainder of the
preview's retention window.

### Promote from a reviewed pull request

```sh
gregale release traffic promote --from-pr https://github.com/OWNER/REPO/pull/42 --app shop-api
```

The CLI shows the original staged candidate, its serving predecessor, and
the check status before asking for confirmation. It saves the plan before
requesting traffic. If an agent connection needs approval, open the review
link, then use `gregale release traffic promote --resume PLAN_ID` from the
same CLI profile and state directory. The resumed request uses the original
guards and attempt ID. For a staged public HTTP release with a configured
production GET path without a query or fragment, Gregale queues the check
when the promotion commits. The check continues if the CLI disconnects.
The CLI reports pending until the production URL returns a response
attributed to the exact release.

Hosted MCP accepts `pull_request_url` with `app` and `reason` in
`gregale_plan_promotion`. Apply with `gregale_promote_deployment` and the
same plan ID after approval. If a newer candidate is staged, the serving
release changes, or the configuration is edited, the original plan is stale
and traffic stays in place.

Use `gregale release timeline DEPLOYMENT_ID` or `gregale_get_deployment`
with the same deployment ID to read the check and current traffic. The
check retries inconclusive routing responses for up to three minutes.
It records a verified response, an attributed failure, an unavailable
result at the end of the retry window, or a superseded result if traffic
moved before verification. An attributed failure can link to the captured
request and a guarded rollback review.

To wait for the production GET, use `gregale release wait DEPLOYMENT_ID --for ProductionVerified`
or call `gregale_wait_deployment` with the same app and deployment ID and
`until: production_verified`. The wait reads the recorded check while Gregale
verifies the release in the background. Success requires an attributed 2xx
and the exact release at 100% traffic in the current snapshot. The result
reports failure, supersession, and unavailable evidence separately.

If the wait times out with a pending check, reuse its deployment ID and
promotion attempt. Pass the attempt as `--attempt` in the CLI or
`promotion_attempt_id` in MCP. A timeout leaves the background check running.

### Diagnose a failed production check

```sh
gregale release diagnose --app shop-api --from-promotion ATTEMPT_ID
```

The failed check prints this command when it captures the request ID. It
reads retained debugger evidence for the original request and deployment,
including after another release takes production traffic. In hosted MCP,
call `gregale_get_incident_bundle` with `app` and `promotion_attempt_id`
using the app's diagnostic consent. The result distinguishes a promotion
with no captured request ID from one whose evidence is unavailable.

Diagnosis follows up to 20 guarded production predecessors and compares
retained responses for the same GET path. A confirmed boundary shows the
nearest passing and first failing deployments with their HTTP statuses and
an exact `gregale release diff` command. A missing receipt, changed path, or
unavailable history leaves an inconclusive range with the evidence gap and
any known passing and failing bounds. The original failing request stays
attached to the diagnosis. Use `--json` for the `production_regression` object.

### Recheck a release with a missing production check

When a promotion is retained and its GET observation is missing or used a
different path, diagnosis can offer a recheck of that exact deployment.

```sh
gregale release diagnose --app shop-api --from-promotion ATTEMPT_ID --recheck DEPLOYMENT_ID --fixture-file test-fixture.json
```

Replay runs the original GET on a private, expiring copy of the retained
single-process HTTP artifact. The copy receives the synthetic fixture JSON
in `GREGALE_API_SANDBOX_SEED`. With no fixture file, the value is `{}`.
Replay supports releases that start without a release command or dependent
workloads. It needs the platform's API sandbox provisioning and response
check services.

The result gives the source and isolated deployment IDs, HTTP status,
check time, and artifact pin. Use `--replay-id RUN_ID` to read a pending
or completed replay. Checked rollback requires an original production
observation. When a retained artifact is missing, the replay reports
`production_replay_artifact_unavailable`.

Hosted MCP returns `replay_check` with the action and exact deployment ID.
Call its returned `lookup` to follow the replay.

### Compare a recheck with the last passing release

When diagnosis identifies a last passing release and a retained release with
a missing check, it offers **Compare with last passing release**.

```sh
gregale release diagnose --app shop-api --from-promotion ATTEMPT_ID --recheck CANDIDATE_ID --compare-with BASELINE_ID --fixture-file test-fixture.json
```

Both sandboxes run the same GET with the same synthetic fixture. The receipt
shows each source and isolated deployment ID, the observed HTTP status or
blocker, and a release diff command. A missing artifact can block one side
while the other side still reports its result. The comparison uses two
developer app slots and the sandboxes expire automatically.

Use `--comparison-id COMPARISON_ID` with the same app and promotion attempt
to read both receipts. To retry an interrupted start, include the original
pair and fixture with the same comparison ID. Checked rollback still uses
the retained production observations.

### Restore the last passing production release

When diagnosis confirms a boundary, follow its rollback review to pin the
last passing deployment and the original failed promotion.

```sh
gregale release rollback --app shop-api --from-promotion ATTEMPT_ID --to-last-passing DEPLOYMENT_ID
```

The review shows the exact release pair, the retained passing GET, and the
rollback preflight. After confirmation and any required approval, Gregale
checks the evidence and serving release again before accepting the rollback.
If records are missing or traffic has moved, review the latest diagnosis.
After cutover, the original GET must return 2xx from the exact restored
release. Run the same command with the same reason to resume.

In hosted MCP, use the incident bundle's `rollback_review` call to
`gregale_plan_rollback`, followed by `gregale_apply_rollback` with its
`plan_id`. The operation receipt tracks routing and verification.

### Reproduce a failed production check locally

For a confirmed production boundary, diagnosis prints a repair command for
the first failing release. It carries that release's promotion attempt,
Git commit, workload directory, and recorded GET. It works after rollback
while the failure receipt and source are retained. The JSON field
`first_failing_repair` contains the same details and `start_repair_command`.
If diagnosis is inconclusive, see the recorded evidence gap.

A completed replay comparison also offers **Start repair** when the baseline
returns 2xx and the candidate returns 5xx on the same GET. Open the candidate
checkout with its comparison ID.

```sh
gregale release repair --app shop-api --from-comparison COMPARISON_ID --path ../shop-repair
gregale release repair --app shop-api --from-comparison COMPARISON_ID --path ../shop-repair --check-fix
```

Gregale retrieves the pinned fixture for both runs and passes it to the local
HTTP app as `GREGALE_API_SANDBOX_SEED`. The first run checks for the
candidate's replayed status. After editing, `--check-fix` records the
Git tree that returned 2xx for the same GET and fixture.

For a historical production failure, use its promotion attempt.

```sh
gregale release repair --app shop-api --from-promotion ATTEMPT_ID --path ../shop-repair
gregale release repair --app shop-api --from-promotion ATTEMPT_ID --path ../shop-repair --check-fix
```

Gregale prepares a separate checkout at the failed release's GitHub commit and
runs the recorded GET against a local server. A successful reproduction returns
the recorded HTTP status, even after a newer release takes production traffic.
Use `--source` to choose a local repository or `--fetch` to retrieve the pinned
commit from GitHub. Supply test values with `--env-file` on each run when needed.

After editing the checkout, use `--check-fix` to require a 2xx response from the
same path. Both repair paths support GitHub-backed HTTP releases with one
workload and report the tested Git tree.

### Propose a repair from the passing release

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

### Request a repair from GitHub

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

### Validate a repair patch in a hosted sandbox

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

### Submit the verified production repair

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

### Review an already-pushed repair in the rebuild watch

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

### Recover and verify a comparison repair draft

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

### Verify the merged repair in production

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
`incidents show`, `verify-fix --check`, or the MCP incident lookup to read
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
Reopen `verify-fix` with the comparison ID to see the accepted rollout,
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

When repeated 5xx responses abort a canary started from a saved preview,
Gregale opens one investigation for that promotion attempt. Rollout history
shows the candidate failure, the last passing predecessor check and release
diff, and the restoration GET when it finishes. When the failing request's
telemetry is retained, the dashboard, CLI, and hosted MCP link to its logs
and trace. The history entry remains readable after the telemetry expires.

Open **Start or resume repair** from the rollout history to continue from that
attempt. The repair starts at the exact failed GitHub commit and uses the
original GET. After checking the fixed tree, review the pushed branch with
`release submit-fix --remote-branch` and use its hosted review ID to open or
recover the draft. Use `release submit-fix --status --from-promotion ATTEMPT_ID`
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

If the promoted comparison repair returns an attributed production failure,
review a rollback by comparison ID.

```sh
gregale release rollback --app shop-api --from-comparison COMPARISON_ID
```

The review pins the failed serving release, its exact predecessor, and the
original GET. A newer serving release makes the review stale. After approval
or a lost response, rerun the command with the comparison ID. Gregale
reopens the accepted rollback and waits for the original GET to return
2xx from the restored predecessor. `release verify-fix --from-comparison`
also shows the saved rollback and its verification status.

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
`release verify-fix` again to recover the attempt and its result, including
which release actually answered. Older repairs without a saved draft can
still use their original `--tracking-url` and `--check` workflow.

In hosted MCP, reopen **Continue repair** in the same rebuild watch and
use **Review repair promotion** when ready. Text clients pass the
`review_repair` tool reference and apply the reviewed plan with
`gregale_promote_deployment`.

### Restore the predecessor recorded by a promotion

```sh
gregale release rollback --app shop-api --from-promotion ATTEMPT_ID
```

Use the promotion attempt ID from the production check. Gregale shows the
recorded predecessor, the release it would replace, and the rollback
preflight before asking for confirmation. After agent approval or an
interruption, run the same command with the same reason to resume. Gregale
follows the checked operation. When the promotion has an attributed failure
on a GET path, Gregale queues the same GET as the rollback commits and checks
that the exact restored release answers on the canonical production URL.
Verification continues after the CLI or MCP disconnects. If a different
release takes traffic before the rollback, the operation is blocked.

```sh
gregale release rollback status shop-api --operation ROLLBACK_ID --wait
```

The operation reports cutover and verification separately. The check retries
inconclusive responses for up to three minutes. If a newer release takes
traffic before an exact response is verified, the check reports `superseded`.

In hosted MCP, pass `promotion_attempt_id`, `app`, and `reason` to
`gregale_plan_rollback`, then call `gregale_apply_rollback` with its `plan_id`.
Repeat with the same plan after approval. For a queued GET, use the returned
`rollback_status` reference to `gregale_get_rollback` with the operation ID.
A new session can read the retained verification by that ID.

### Promote staged releases automatically

An app admin can opt in after configuring zero-traffic staging for the app's
bound GitHub production branch. Once enabled, newly staged releases can take
production traffic when the exact release passes its required checks and
approvals. Gregale checks the production branch head, the serving predecessor,
and release freezes before the guarded traffic switch.

```sh
gregale release automation enable --app shop-api
gregale release automation status --app shop-api
```

To start checked releases at 1% and advance through the balanced canary,
enable automatic promotion with `--rollout balanced`.

```sh
gregale release automation enable --app shop-api --rollout balanced
```

The same deployment moves through 1%, 10%, 50%, and 100% using Gregale's
canary health checks. The release stays at 0% if the canary worker is
unavailable. If the canary aborts, Gregale restores the serving predecessor
and pauses automatic promotion. Use the release timeline to see the current
step, traffic split, and hold or abort reason. The production response check
runs after traffic reaches 100%.

The server verifies the canonical production URL after the switch and
records which deployment answered. Use the release page,
`gregale release timeline DEPLOYMENT_ID`, or MCP
`gregale_get_deployment` to follow that release. An inconclusive observation
is retried for up to ten minutes. The recorded promotion attempt remains
available for a manual verification after that window.

A production rollback pauses automatic promotion. After it settles, use
`gregale release automation resume --app shop-api` to allow freshly staged
releases to promote with the same rollout strategy. Use `disable` to turn off automatic promotion for future releases. Use the existing canary abort action to stop a rollout already receiving traffic.

### Follow production verification in GitHub

For a staged release from the bound production branch, the GitHub App
publishes a separate post-merge check named `gregale / APP / production rREVISION`.
It shows staging and canary traffic as the release progresses. At 100%, it
waits for the canonical URL to return a 2xx attributed to the exact deployment.
A canary abort reports the reason and names the predecessor when Gregale has
restored it to 100%. Each revision has its own check, including a rebuild of
the same commit.

For a comparison repair, the same check shows why the rollout is held,
the original GET and the releases that answered it. After an abort, the
check reports the failed candidate and updates when the restored predecessor
answers on the production URL. At 100%, the check succeeds when the
original GET returns 2xx from the exact promoted release.

Open the check from the release page, `gregale release timeline DEPLOYMENT_ID`,
or MCP `gregale_get_deployment`. The link appears after the GitHub App
publishes the check. Configure this check on post-merge workflows.

### Run a workflow after verified production

Add `--after-production-verified` when generating the staged release workflow.

```sh
gregale github setup shop-api --repo OWNER/NAME --verify-production /healthz --after-production-verified
```

The generated workflow opts each staged release in and adds a read-only HTTP
smoke job. The GitHub App posts a success status for the
`gregale-production-verified` task in `verified-production/APP` after the
exact deployment at 100% traffic returns a verified 2xx. The job checks out
the deployment's commit. The production check records aborts and restored
predecessors separately from the smoke job.

The GitHub deployment payload includes the release ID, commit SHA, canonical
URL, verification attempt and a stable `gregale_event_id`. Use that ID to
deduplicate workflow steps with side effects. Gregale reconciles an accepted
GitHub write when its response is lost. The release page, CLI timeline and
`gregale_get_deployment` show delivery status. A delivered status records
GitHub's acceptance of the event.

Regenerate the workflow before your next release to report smoke results to Gregale. The job uses
GitHub OIDC to register its run and attempt. After the job returns a 2xx,
Gregale requests a fresh gateway attestation from the canonical production
URL before marking the attempt passed.
Open the release in the dashboard or run `gregale release timeline DEPLOYMENT_ID`
to see the smoke status and links to recent GitHub job attempts. For agents, read
`release_evidence.github_production_check.workflow_delivery.smoke` using
`gregale_get_deployment` and the original deployment ID. On a GitHub rerun,
Gregale keeps the previous attempt visible. A response served by a newer
release fails the smoke test for the earlier release.

An event stays **awaiting run** until the job registers. If a runner stops
before it reports a result, the last reported status stays visible. Open
the linked GitHub job to see its current state.

### Generate a deployment workflow

From a checkout, `gregale github setup <slug> --repo OWNER/NAME` binds the
application, writes `.github/workflows/gregale.yml`, selects Actions as the
single production push deploy owner, and sets preview-to-production service
calls to `deny`. The GitHub App continues to own PR previews. Add `--preview`,
`--no-preview`, `--preview-bots`/`--no-preview-bots`,
`--preview-drafts`/`--no-preview-drafts`,
`--preview-ttl-hours`, `--preview-service-policy deny|allow_marked`,
`--root-dir`, or `--ignore` to configure the project policy in the same
command. Use `--rollout safe` to generate a production
workflow with the balanced health-gated rollout (Pro/Scale only); the default
`standard` mode preserves the existing full-traffic behavior. Use `--dry-run`
to inspect the workflow without network or file changes; an existing different
workflow is never overwritten unless `--force` is supplied. Production pushes
and manual dispatches use the workflow. Add `--deploy-branches staging=staging`
to route pushes to the registered `staging` project environment; mappings
already saved through `github bind` are reused when the flag is omitted. Passing
the flag replaces the saved mapping. The workflow listens only to the configured
production branch and mapped branches, and manual dispatch is limited to those
branches. A `default` mapping uses the app's default scope and keeps the
workflow's `production` GitHub Actions environment protections. Existing
projects that do not run setup retain webhook-owned
production deploys. To opt into production service calls from previews, pass
`--preview-service-policy allow_marked` explicitly.

The generated workflow pins the deploy Action to an immutable SHA embedded in
the CLI release. Its same-line `# v0` version comment lets Dependabot keep the
pin current. Pass `--pin-action` to resolve the maintained tag at setup time
and write its current commit into the workflow:

```bash
gregale github setup checkout --repo OWNER/NAME --pin-action
```

`--pin-action` contacts the public Gregale repository to resolve the tag, so
it cannot be combined with `--dry-run`. Pass a full commit with `--pinned-sha`
when you need a network-free preview or want to choose a specific release.

Add `--enable-action-updates` to merge a weekly `github-actions` updater into
`.github/dependabot.yml`. Existing Dependabot ecosystems and their settings
are preserved, and an existing root Actions updater is left as configured.
The default immutable pin and pins refreshed with `--pin-action` both carry a
same-line `# v0` comment. With `--dry-run --enable-action-updates`, setup
previews both generated files.

Generated workflows serialize deployments by app and Gregale target scope.
Pushes to separate mapped environments can proceed independently, while
branches and tags targeting the same scope share a deployment queue.

## GitHub merge queues

The CI workflow that reports your required checks must also run on
`merge_group` events. See
[Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md#github-merge-queues).

## Related

- [Deploy from your repository](deploys.md)
- [Environment variables](env.md)
- [Connect a GitHub repository and deploy on push](github-connect-repository.md)

## Internal service calls from a preview

A preview calls the same pull request's previews of the services it depends
on, and calls to production services are refused by default. Managed
PostgreSQL can provision an isolated database for each PR when you enable
[PR preview databases](preview-databases.md) on the source database. See
[Reach other services from a PR preview](pr-preview-service-calls.md).

## Configuration

Every PR preview runs with `GREGALE_PREVIEW=1`, `GREGALE_PR_NUMBER`,
`GREGALE_GIT_BRANCH` and `GREGALE_GIT_COMMIT`, refreshed on every push, so app
code can tell a preview from production.

### Environment values and secrets

A preview gets no production environment values. It gets the pull request's
Compose values and the production app's `pr-preview` scope:

```sh
gregale env set --app shop-api --env pr-preview STRIPE_KEY=sk_test_…
```

See [Environment variables and secrets in PR previews](pr-preview-environment-variables.md).

### Access and egress gates

Previews keep their production app's access and egress gates and `@app` edge
rules, and cannot have custom domains. See
[Protect and share a PR preview](pr-preview-access.md).

### The GitHub check

The `gregale-preview` check reports the whole workload set for the current PR
head. See [PR preview status on GitHub](pr-preview-github-status.md#the-gregale-preview-check).

### Read the status from automation

`GET /v1/preview/{root-preview-slug}/environment` returns the recorded head
SHA, phase and readiness. See
[Wait for a PR preview in CI](pr-preview-ci.md#read-the-previews-status).

### Wait for the preview in CI

Exchange the job's GitHub OIDC token for a `preview-read` bearer and wait with
`gregale preview wait --commit`. See
[Wait for a PR preview in CI](pr-preview-ci.md).

### Calls to production services

Calls from a preview to production services are refused with
`403 preview_production_dependency_denied` unless the project opts in with
`--preview-service-policy allow_marked`. See
[Reach other services from a PR preview](pr-preview-service-calls.md#calls-to-production-services).

## Builds, lifetime and indexing

Preview builds use at most half of the hourly deploy limit. Previews go away
with their production app or the GitHub App installation, and they answer
with `X-Robots-Tag: noindex, nofollow`. See
[PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md).

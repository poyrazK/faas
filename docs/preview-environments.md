# PR preview environments

Every pull request against a connected GitHub repo gets an
ephemeral app for the bound workload and its declared transitive
`depends_on` workload dependencies (every callable project service under the
`project` service policy), deployed on push and routed at
per-PR subdomains. They are torn down on PR close (or after the TTL —
whichever comes first). No CI configuration required; the integration is
triggered by the GitHub App the customer installed via
`gregale connect`.

## CLI workflow

Review captured route changes and available policy, performance, and lifecycle
test evidence with `gregale preview report PREVIEW_SLUG`. Use `--format markdown`
for a CI summary or `--json` for automation. The [route report guide](route-change-report.md)
describes evidence boundaries and the optional CI gates.

Queue a preview without keeping the terminal attached to the build, then
resume by preview slug when a later step needs the usable URL:

```bash
gregale preview create --app checkout --repo acme/checkout \
  --ref feature/shipping --pr-number 42 --no-wait
gregale preview wait pr-42-checkout --open
```

For a GitHub-managed PR, `preview get` displays every recorded workload at
the current PR head. `preview wait` succeeds only when the whole set is live;
a live root app alone is not enough. A new push moves the command to the new
head rather than leaving it watching obsolete deployments. Use `--progress`
for per-workload transitions or `--json` for a receipt containing aggregate
readiness, member statuses, the preview URL, expiry, timeout resume command,
and the next diagnostic action. Developer and older PR previews without a
recorded workload set retain app-level behavior.

For recorded PR workload sets, `preview get` also includes each member's
production comparison and its URL, logs, metrics, and configuration links.
Artifact changes are compared only when both deployments are known; configuration
differences are reported as categories such as `runtime`, `routing`, or `policies`.
The comparison never includes secret values. The same per-workload summary is
shown on the root preview's dashboard page.

From a checkout linked to the root app, inspect a PR by number.

```sh
gregale preview get --pr 42
gregale --json preview get --pr 42 --app shop-api
```

The diagnosis includes the recorded PR head, the failed workload and stage,
an exact deployment logs link, and the next action. Verification is read from
the stored receipt and starts pending on a new head or replacement deployment.
JSON clients can read the same details under `environment.diagnosis`. PR
number lookup uses recorded GitHub app-mode previews.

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

From the repository, configure an application check for each new PR head.

```sh
gregale github setup shop-api --repo OWNER/REPO --verify-preview /healthz
```

Setup prints the source root when known, how to check declared preview keys,
and the repository's pull request page. Commit and push the generated workflow
and open a ready-for-review PR. Watch **Gregale preview verification** for the
response check. Use the printed `gregale preview get` command with the PR URL
to inspect its current head, selected releases, and diagnostics. JSON output
includes the same handoff under `first_preview`.

The generated workflow waits for the exact PR head and checks the protected
route with GitHub OIDC. The GitHub check and workflow summary record the checked
SHA and HTTP status, with **Open verified deployment** on success and a link
to the logs. The review link opens the exact deployment on the signed-in
dashboard, including after a new push. While the deployment can still serve,
teammates with deploy permission can check an app-relative route and see its
HTTP status and bounded response as text. When the deployment stops serving,
the dashboard still identifies it and shows that response checks are unavailable.

A new push cancels the previous verification job for that PR. The GitHub App
creates the preview and records readiness separately from the response check.

The job runs for same-repository, non-draft PRs other than Dependabot PRs.
Marking a draft ready for review starts verification. The flag requires
app-mode previews and enables them. For a project using branch previews,
pass `--preview-mode app` to switch explicitly. The workflow needs a ready
preview at the requested PR head. When an unchanged root workload is reused,
the check records the requested PR head and tests the root deployment selected
for that head. The review link opens the receipt for the checked head, with the
deployment's build commit shown separately.

The released CLI pins the verifier to its source commit. From a development
build, pass `--preview-action-sha` with the full published source commit
containing the Action. Preview the generated workflow with `--dry-run`.

### Verify from the CLI or your own CI

Wait for the PR's exact head, then check an application endpoint on its root
deployment. GitHub Actions should use the pull request's head SHA
(`github.event.pull_request.head.sha`).

```sh
gregale --non-interactive --json preview wait pr-42-shop-api --commit "$PR_HEAD_SHA"
gregale --non-interactive --json preview verify pr-42-shop-api --head "$PR_HEAD_SHA" --path /items/5
```

The verification receipt reports the SHA, deployment ID, HTTP status, and
the signed-in `review_url` for a passing check. Pass `--deployment UUID`
when rechecking a release to detect a rebuild of the same commit. The JSON
`recheck` object carries the commit, deployment ID, and path.
HTTP 2xx verifies the response. The request can wake the application; the
receipt and GitHub check omit the response body. A head change or a rebuilt
root deployment during verification returns a conflict. The GitHub check
continues to report environment readiness and shows application verification
as a separate result.

Use an account credential with deploy access or exchange a signed GitHub
Actions OIDC assertion with capability `preview-verify` and the parent app
slug, for example `shop-api`. The exchange is available to `pull_request`
workflows after the recorded preview exists. Its bearer can verify only that
PR's preview. Use `preview-read` for the preceding wait.

### Find where a check began failing

From a failed deployment's **Preview response** section, choose **Find
regression**. Gregale starts from that deployment and checks up to 100
previous revisions of the same PR preview for the same recorded HTTP check
and verification contract.

```sh
gregale --json preview regression pr-42-shop-api --failed-deployment "$FAILED_DEPLOYMENT"
```

A confirmed boundary includes the last passing and first failing deployments
with their commit SHAs, HTTP statuses and signed-in evidence links. Missing
deployments, missing receipts and changed checks leave an inconclusive range.
If rebuilds of one commit disagree, the result identifies the two deployments.
The lookup uses stored receipts throughout.

Choose **What changed?** on a confirmed boundary to compare those releases.
The comparison includes the GitHub source link when available, artifact
changes, runtime setting names, configuration keys, and build package changes.
Missing configuration or package history is marked unknown.

```sh
gregale --json preview regression pr-42-shop-api --failed-deployment "$FAILED_DEPLOYMENT" --changes
```

The `release_diff` result carries both deployment IDs and the available changes.

### Check a fix before pushing

On the regression page, **Check fix locally** provides a command for the
first failing release. Run it from a checkout of the same repository with
your edits in place. The recorded GET must return 2xx locally, and the
working tree's verification contract must match the recorded digest.
After deploying the fix, compare the recorded preview checks to verify the
deployed response.

### Verify a fix from recorded checks

For a multi-workload PR preview, use the failed workload's **Start repair**
link from the GitHub check or `preview_repair_workloads` in
`gregale_get_preview`. The build repair commands target that workload's
recorded source root and exact failed deployment. Review
`gregale preview fix submit --publish-comparison` with that link to track the
same workload's fix and publish its verdict after the build verifies. The PR
check still reports the readiness of the whole workload set.

Compare a failed built-in HTTP check against the exact commit containing a fix.
This read uses the deployments' stored receipts and leaves application traffic
unchanged.

```sh
gregale --json preview verify-fix pr-42-shop-api \
  --failed-deployment "$FAILED_DEPLOYMENT" --fix-commit "$FIX_SHA"
```

The first read selects the recorded deployment when the fix SHA is the current
PR head. Save the `recheck` fields from the JSON result. On later reads, pass
`--fix-deployment` with that deployment ID to compare the same pair after
another push or rebuild. The command exits successfully when the same built-in
check passes on the fix. A changed path, check name, or committed verification
contract yields `check_changed`. Missing receipts or paths are shown explicitly.

After pushing a fix, add `--wait-for-fix` to wait for that commit and its
recorded check in the same command.

```sh
gregale --json preview verify-fix pr-42-shop-api \
  --failed-deployment "$FAILED_DEPLOYMENT" --fix-commit "$FIX_SHA" \
  --wait-for-fix --timeout 2m
```

The wait pins the first matching deployment it reads. Timeout exits with
code 3 and Ctrl-C exits with 130. Both return the latest `recheck` selectors
and `resume_command` in JSON. Once the deployment ID is pinned, resuming
uses that release even if the PR advances or the fix commit is rebuilt.

You can also start from a signed-in deployment or failed-request link.

```sh
gregale --json preview verify-fix "$FAILED_RELEASE_URL" \
  --fix-commit "$FIX_SHA" --wait-for-fix
```

Once the fix deployment is pinned, the CLI returns `comparison_url` with
both release IDs. Use this URL as the only target to reopen the comparison
from any directory using the same authorized connection.

```sh
gregale --json preview verify-fix "$COMPARISON_URL" --wait-for-fix
```

From the MCP comparison card, open **Review and publish to PR**. On the
signed-in page, **Publish comparison to PR** queues the comparison on the
existing GitHub preview check for that fix commit. The worker checks the
current GitHub PR head before posting. The link from GitHub continues to
open the two selected deployments after a new push.

The comparison page distinguishes **Queued**, **Published**, **Retry
available**, and **PR moved on**. A published comparison links to the
acknowledged GitHub check. If publication is interrupted, a developer can
retry the same comparison from the signed-in page.

Use `--wait --timeout 60s` with `preview verify-fix` to wait for a queued
publication. The command succeeds after GitHub confirms the update and
prints the latest receipt on timeout. The JSON output includes the
`publication` object alongside the exact before and after releases.

## Run browser checks on private previews

Add `--browser-checks tests/preview.spec.ts` to `gregale github setup` to
run a Playwright spec on each serving single-app protected PR deployment,
including rebuilds of the same commit. Commit the workflow and a root npm
lockfile with `@playwright/test`. The connected GitHub App needs Deployments
permission to emit the event. The action grants a browser session for that
deployment and reports the outcome and first failure in the GitHub check
summary and `gregale_get_preview`. The browser job has its own status, alongside
environment readiness and HTTP verification.
[Playwright setup and example](../.github/actions/preview-browser-check/README.md).

### Require a browser check for the preview environment

On a project-backed root app, generate the workflow with
`gregale github setup web --preview --require-preview-browser-check tests/preview.spec.ts`.
The check starts in advisory mode. The preview stays ready while the browser
workflow is being set up, running, or failing. Commit and push the spec,
workflow, and npm lockfile to the PR. The Gregale GitHub App needs Deployments
write access. Use app-mode protected HTTP previews for the workloads in the test.

Run `gregale preview get pr-42-web` or call `gregale_get_preview` with
`app: web` and `preview: pr-42-web`. The setup status identifies a missing
workflow at the PR head, missing permission, or the first run's progress.
With Actions read access, `preview get`, `preview wait`, and
`gregale_get_preview` show the GitHub attempt and the first failing job step
even when checkout fails before Playwright starts. Open the job link in GitHub
to rerun it for the same deployment. Run `gregale github setup` again to review
and commit a workflow update if it was generated before Gregale added the
deployment ID to the run name.

Once the check passes on the current head and its exact selected releases,
copy the displayed command to make the check required for the entire project.

```sh
gregale preview browser require pr-42-web --browser-check "$PASSING_CHECK_ID"
```

Gregale rechecks the proof before changing the policy. If the head, selected
releases, or latest result changes, use a fresh passing run.

After all selected workloads are serving and their required HTTP checks pass,
the workflow opens a short-lived browser session for each exact deployment.
Playwright uses the root preview as its base URL. The
`GREGALE_PREVIEW_WORKLOAD_URLS` environment variable contains a JSON map from
parent app slugs to deployment-specific origins for requests to other workloads.
The browser first confirms that every origin serves its selected release.

`gregale-preview` and `gregale preview wait` wait for the required browser
result. The GitHub check and `preview wait --json` report the first failing
test and recorded workload deployments. To reopen a run after a later push,
pass its `browser_check.id` to `gregale_get_preview` as `browser_check_id`
along with the root parent `app` and its `preview` slug. A rerun of the same
GitHub Actions job can retry the same set of deployments.

When a required check fails after a workload returns a 5xx to a browser GET,
Gregale captures the first such request with the exact deployment and
platform request ID. Open **Diagnose failed request** in the GitHub check,
or use `browser_check.failed_request.lookup` from `gregale preview wait --json`
or `gregale_get_preview`. Pass its `url` and `request_id` to
`gregale_get_preview_request_evidence`, or run
`gregale preview trace "$REQUEST_ID" --url "$DEPLOYMENT_URL"`. The lookup
keeps pointing to the same release after a fix while request telemetry is
retained. It uses the preview parent and workload's log permissions.
An assertion failure with no recorded 5xx still shows the test and run.

Use `--require-preview-browser-check=` on setup to clear the requirement.

### Rerun a failed browser job

Run `gregale preview browser retry pr-42-web` to review the current
failed or cancelled browser job. The review lists its GitHub attempt, PR head,
and selected releases. Apply the review with
`gregale preview browser retry pr-42-web --retry "$PLAN_ID" --apply`.
Hosted MCP offers the same flow through `gregale_plan_preview_browser_retry`
and `gregale_apply_preview_browser_retry` in the release catalog.

Reruns require Actions write access on the GitHub App installation and a
Gregale-generated browser job with no downstream jobs. Gregale checks the
current GitHub PR head before sending the rerun. Reviews expire after 15
minutes.

If the request is interrupted, reopen its receipt with
`gregale preview browser retry pr-42-web --retry "$PLAN_ID"` or
`gregale_get_preview_browser_retry`. The receipt shows when the next GitHub
attempt is visible. An unknown outcome keeps the original receipt and does
not send another rerun. Preview readiness still uses the browser result for
the exact selected releases.

### Verify a browser fix

Use the failed check ID from `gregale preview wait --json` and the full SHA
of the fix commit.

```sh
gregale --json preview verify-fix pr-42-web \
  --failed-browser-check "$FAILED_CHECK_ID" --fix-commit "$FIX_SHA" \
  --wait-for-fix --timeout 2m
```

The first later browser run recorded for the fix commit is pinned as soon
as it starts. Use `recheck`, `resume_command` on a stopped wait, or the
`comparison_url` to reopen that exact pair after another push. An explicit
`--fix-browser-check` selects a different recorded attempt.

In hosted MCP, pass `app`, `preview`, and `fix_verification` with
`failed_browser_check_id` and `fix_commit_sha` to `gregale_get_preview`.
Use `wait_seconds` up to 30 for a bounded wait, or pass the comparison
link as `fix_verification.review_url` to reopen the same pair. A later
GitHub preview check links to its comparison with the previous failure.

Verification requires the same committed spec path and content, the same
workloads, and observations of every selected release in both runs.
**Check changed** identifies a different spec or workload set. Older runs
without a spec digest can be compared, with an unverified verdict.

### Reproduce a failed browser check locally

Open **Reproduce locally** on the failed GitHub check to copy its command.
Hosted MCP returns the same `browser_reproduction_command` when
`gregale_get_preview` reads the exact `browser_check_id`.

```sh
gregale --json preview checkout pr-42-web --browser-check "$FAILED_CHECK_ID" \
  --path ../catalog-repair --fetch --reproduce --env-file /path/to/test.env
```

The workspace has a separate Git checkout for each recorded workload and
one for the Playwright spec at the recorded PR commit. Gregale starts the
HTTP apps using their local dev commands, binds them to loopback, and
passes the local origins through `GREGALE_PREVIEW_WORKLOAD_URLS`.
Provide local test values in the shell or an env file. The spec checkout
uses its npm lockfile. Install Chromium and any workload runtime
dependencies with the usual local tools.

The first run matches the recorded failing test title. Edit the app in
`repair_directory` and use the emitted `check_fix_command` to rerun the
same spec. Gregale chooses the workload from retained failed-request evidence
when available and otherwise selects the root. Use `--workload` during
checkout to choose another recorded workload. The other workloads stay at
their recorded commits. Both runs are local and leave the PR and deployment
checks untouched.

### Submit a browser-tested fix

A passing `--check-fix` saves the tested Git tree, failed browser check ID,
and spec digest in the repair workspace. Commit the change in
`repair_directory`, then run the emitted `submit_fix_command`. The review
shows the PR branch, expected head, commit, and diff summary.

```sh
gregale --json preview submit-fix pr-42-web \
  --browser-check "$FAILED_CHECK_ID" --path ../catalog-repair --fix-commit HEAD
```

This flow supports a same-repository PR and a repair workload at its
recorded head. The commit must match the locally tested source tree and
keep the pinned workload sources and spec. Run `--check-fix` again after
editing the committed code. Run the reviewed `apply_command` to push.

Open the resulting `tracking_url` in a signed-in browser, pass it to
`gregale preview fix verify --wait-for-fix`, or use it as
`fix_verification.review_url` in `gregale_get_preview`. It follows the
first browser check for the pushed commit. Once available, the exact
comparison link keeps both runs selected after later pushes.

## Share a verified response

Pass the GitHub PR URL as `pull_request_url` to `gregale_get_preview` on the
default MCP connection. MCP Apps clients open a review card for single-app
previews. If multiple authorized apps match the PR, choose one and include its
slug as `app`. Refresh the card to check progress or switch explicitly to a
newer release. Its links identify the commit and
deployment shown on the card. [Gregale MCP preview review](mcp.md#review-a-pr-preview-in-chat).

### Open the private deployment in a browser

Choose **Open verified preview** on the review card or open the exact
deployment in the dashboard. An app administrator can choose **Create browser
link** to share a serving single-app PR preview protected by Gregale's key or
password gate. Open that link once in the browser or in a Playwright browser
context and choose **Open preview**. The browser can then make GET and HEAD
requests on the deployment-specific hostname.

For a smoke test, read the gateway's `X-Faas-Deployment-Id` header from the application's
response and compare it with the review card's deployment ID. A new push
does not move an existing browser session to the newer release. Access ends
when the deployment stops serving, the preview closes, the link expires
(up to 30 minutes), or an administrator chooses **Revoke browser access**.
Replacing a link also ends access through the previous link. App-level and
network access rules still apply.

### Share one verified route

Open the verified deployment in the Gregale dashboard and choose **Share
verified preview**. App administrators can create a link to the verified
GET route for up to 30 minutes. A reviewer can load the route's HTTP status,
bounded text response, commit SHA, and deployment ID in their browser. The
link is tied to that deployment for as long as it can serve. Replace or
revoke the link from the deployment page.

For a scripted check, use the verified path and exact deployment ID.

```sh
gregale --json preview request pr-42-shop-api --head "$PR_HEAD_SHA" --deployment "$DEPLOYMENT_ID" --path /healthz
```

The CLI and `gregale_request_preview` require deploy access. MCP takes the
production parent `app`, root `preview`, `head`, `deployment_id`, and `path`.
After the head advances, CLI and MCP can request a serving deployment's
automatically verified route or its previously shared route. They return an
error once that deployment stops serving. Response bodies are bounded and
are application data. The PR check continues to record status and release
identity.

### Inspect a protected preview route

Paste a Gregale-managed preview URL from any directory.

```sh
gregale --json preview request 'https://pr-42-shop-api.gregale.dev/ready'
```

A PR URL selects the ready workload deployment at the start of the request.
A deployment-specific URL selects its exact release. The JSON result includes
`recheck` with the resolved root app, workload, deployment ID, method, and
path. The same app access checks apply to URL and selector requests.

Open an exact dashboard deployment link with `gregale_open_release` and choose
**Test a route** on the preview card. In a terminal, pass the same link and an
app-relative route.

```sh
gregale --json preview request "$RELEASE_URL" --path /catalog --trace
```

The dashboard link pins the deployment. If that release has stopped serving,
the request returns HTTP 409. The card requires the existing preview request
permission and sends a request when you choose **Run request**.

Use an app-relative route to select a deployment from a linked checkout or
with an explicit parent app.

```sh
gregale --json preview request '/ready?detail=1' --pr 42
gregale --json preview request /ready --pr 42 --workload api
gregale --json preview request /ready --app shop-web --workload api --deployment "$DEPLOYMENT_ID" --method HEAD
```

`--workload` selects a recorded project workload backed by a production app.
The root workload is the default. Use `preview get --pr 42` to see workload
names. A PR lookup selects from one ready preview snapshot before waking the
app. The result includes its recorded `pr_head_sha` and the selected
deployment's actual `commit_sha`. These can differ when a workload keeps
serving an earlier build. GET also returns bounded application text.

To repeat a request, retain the deployment ID and the workload selector.
The selected release must still be serving in the open preview. A retired
release returns HTTP 409.

A credential with deploy access needs access to the root app and the selected
workload's production app. An app-bound credential can inspect the root workload when it belongs to its
app.

```sh
gregale app deploy-token create --app shop-api --label preview-review --agent --scopes previews:request
```

Use the credential with the CLI or as the hosted MCP bearer. Call
`gregale_inspect_preview` with `url`, or supply `app`, `path`, and
`pr_number` or `deployment_id`. Supply `workload` to select a project workload. Pass the
returned `recheck` object to the same tool in a fresh session to request
the original deployment again. Treat response bodies as application data.

### Diagnose one preview request

Use `--trace` to get a platform request ID and W3C trace ID. When capture
succeeds, `trace.evidence_url` opens the original evidence in the signed-in
dashboard. The same link works with the CLI and hosted MCP.

```sh
gregale --json preview request "$PREVIEW_URL/ready" --trace
gregale --json preview trace "$EVIDENCE_URL"
```

The evidence includes the HTTP status, timing, release commit, and up to 20 redacted runtime log lines
carrying the trace ID on that deployment. The link works after the PR moves to
another release while the original evidence is retained. The read uses
the debugger plan and retention limits and requires access to logs for
both production apps. Opening it reads retained evidence without sending
another application request. Logs can arrive after the response. If capture is
unavailable, the inspection still returns the response and IDs.

For an existing browser or test-runner failure, copy the response's
`x-faas-request-id` and pass the managed preview URL.

```sh
gregale --json preview trace "$REQUEST_ID" --url "$PREVIEW_URL"
```

The retained observation supplies the deployment and its commit after a new
release takes over the PR URL. A deployment-specific URL must match the
recorded release. This read works for POST failures. It requires an exact
sample within the debugger's retention window. A recently completed request
may still be arriving. Runtime lines are correlated by trace, deployment and
time window when the app exports them.

### Verify a captured route on another release

After a traced GET fails in the MCP card, open **Verify on another release**.
Paste the exact dashboard link for a later deployment of the same pull request
and workload, then choose **Run the same GET**. The CLI accepts the original
evidence link, target deployment link, and confirmed route.

```sh
gregale --json preview compare-route "$EVIDENCE_URL" --target "$FIX_RELEASE_URL" --path /catalog
gregale --json preview compare-route "$COMPARISON_URL"
```

Gregale checks the confirmed route before running one traced request on the
selected release. The result includes both deployment IDs, commits, HTTP
statuses, and evidence links. `recovered` means the selected release returned
2xx. The signed-in comparison link opens from the dashboard, CLI, or hosted
MCP after the PR advances. Opening it reads retained evidence, so it sends
zero application requests. Verification requires deploy and diagnostic
access. Opening a comparison requires diagnostic access and both observations
within the debugger retention window.

Use captures recorded with route comparison support. Those captures store a
keyed digest to check the route without storing the route or query string in
the comparison link.

From a recovered comparison, choose **Publish comparison to PR** on its
signed-in dashboard page. The existing `gregale-preview` check for the
selected release gets the before-and-after HTTP statuses and a signed-in
comparison link. The check keeps its existing conclusion. While GitHub
publication is pending, the dashboard, CLI, and hosted MCP show **Queued**.
They also report **Published**, **Retry available**, or **PR moved on**.
After an interrupted update, retry from the same dashboard page. A new PR
head stops a pending publication while the original comparison remains
available within the debugger retention window.

## Reproduce a preview locally

An open single-app GitHub preview has a local reproduction plan for its
current head, including when configuration blocks the build. Read it from
`gregale_get_preview` or run `gregale dev --local --from-preview` with the
preview slug and full `--head` SHA. Use a clean checkout at that commit and
supply local test values for any required keys. The local command starts the
recorded workload directory and supports source reloads.
[Run a preview locally](gregale-dev.md#reproduce-a-github-pr-preview).

For a confirmed regression, **Copy local check command** selects the first
failing release by deployment ID. Run it from a clean checkout at the
recorded commit. It compares the original HTTP status with one local GET
using your supplied test inputs.

## URL shape

```
https://pr-{N}-{slug}.<zone>
```

- `{N}` — GitHub PR number, stable across `synchronize` and
  `reopened` events on the same PR.
- `{slug}` — the parent app's slug (the production app the PR
  targets).
- `{zone}` — the platform zone; `gregale.dev` on the
  hosted product.

The wildcard cert at `*.<zone>` covers previews for free —
no per-PR cert provisioning, no DNS work.

## Which app a pull request previews

A pull request previews the production app bound to its repository. When the
repository binds apps on several production branches, the app whose production
branch is the PR's base branch wins; otherwise the project's production app is
used, whatever branch the PR targets. Any production branch works (`main`,
`master`, `trunk`, ...).

## Lifecycle

| Stage | What it means |
|---|---|
| **Open** | A live preview app responding to requests. Wakes on first hit (cold-boot), scales to zero on idle. |
| **Closed** | PR was closed / merged. The preview stays live for **24 hours** so the author (or a reviewer) can revisit the URL one last time. Wakes are still served. |
| **Stale** | 24h grace elapsed. The preview app is queued for teardown on the next janitor tick. Wakes still complete. |
| **Torn down** | App row tombstoned, instances reaped, snapshot freed. The URL returns `404`, the PR's GitHub deployment turns inactive, and the status comment says the preview is gone. |

A reopened PR during the grace period bumps the row back to
**Open**. If the preview is still serving the PR's head, it is reopened in
place without a rebuild; otherwise the reopened head is built.

A torn-down preview cannot be restored with `gregale app restore`; push a
commit to the open pull request to get a new one. Deleting a preview app
(`DELETE /v1/apps/{slug}`) tears down its whole PR environment, like
`gregale preview delete`. Disconnecting the repository from its app tears down
that app's PR previews, as uninstalling the GitHub App does.

Renaming the production app keeps its open previews serving at their
`pr-<N>-<old-name>` URLs; the PR's next push moves each to
`pr-<N>-<new-name>`. A preview app itself cannot be renamed: its name is
derived from its production app.

Before applying a PR webhook, Gregale verifies the current PR state and head
with GitHub. Delayed updates for an older head and delayed close events after
reopening are ignored. If two preview builds overlap, the older build cannot
take traffic after a newer preview deployment has been accepted.

## Quota

Each open pull request with a preview uses **one PR preview environment** of
the separate `PreviewApps` allowance, however many workloads it runs:

- **Free** — 1 PR preview environment in addition to the production app.
- **Hobby** — 2 PR preview environments.
- **Pro** — 5 PR preview environments.
- **Scale** — 20 PR preview environments.

One environment runs at most as many workloads as the plan can deploy
(`DeployedApps`: 1, 5, 25 and 100). Production apps keep their own plan limit.
The root and its dependency previews are reserved together: if the environment
does not fit, no new preview rows are kept, no builds are queued, and the PR's
`gregale-preview` check and status comment say which limit was reached.
Existing rows for the same PR are preserved on retries.

Each build of a preview workload uses one deploy from the PR preview share of
the account's hourly deploy limit. Every push to the pull request rebuilds every
workload in its preview, unless only ignored paths changed. When the share left
this hour cannot build all of them, none is rebuilt: the preview stays on its
previous commit, and the check says how many deploys it needs and when the
window resets.

A closed PR's preview keeps serving through its 24-hour grace but no longer
holds an environment, so the next pull request can be previewed at once.
Reopening a PR takes an environment again. The 7-day default TTL and the
janitor's per-tick sweep keep the steady-state preview count bounded — a
customer who opens 20 PRs today will not have 20 previews live a week from now.
To free an environment immediately, close the PR or run
`gregale preview delete <preview-slug>`; destroying any workload of a PR's
preview tears down the whole environment.

## Fork PRs

PRs from forks are **refused**. On a connected repository with previews
enabled, the webhook posts a `gregale-preview` Check Run with
`conclusion: neutral` and `text: "Preview skipped for fork PR (security policy)"`.
No app row is provisioned. This is deliberate: we cannot
guarantee that untrusted code from a fork will not reach the
build VM without a per-install override. The GitHub App needs
`Deployments:write` for the deployment timeline and `Issues:write`
to maintain the single preview status comment on the PR's issue
thread; it does not need `Pull requests:write`.

## Dashboard

A preview is an app in the dashboard. Open `/dashboard/apps/{preview-slug}`
(the PR comment's **Preview details and teardown** link) to see the whole PR
environment: every workload, its status at the current PR head, and its
changes from production. The app menu's **Tear down preview** action destroys
the environment. The project page's **PR previews** panel lists the previews of
the project's apps.

Copy an exact deployment link from the dashboard and run
`gregale release open URL`, or paste it into a hosted MCP client and ask to
open the release. Both show the linked commit, deployment and build status,
available build logs, and the recorded HTTP check. The same link keeps
that deployment's evidence when a newer PR head moves the preview forward.

## Pull request feedback

On a recorded single-app GitHub PR preview, open the exact deployment in the
dashboard and select **Preview feedback**. Anyone signed in with app read
access can add a note with an app-relative route such as `/docs`. The thread
records the route, commit, and deployment you were reviewing.

Open threads carry forward when the PR advances. After checking a fix,
open the current serving deployment and choose **Resolve on this deployment**.
The thread retains its original release and records the commit and deployment
where you resolved it.

Paste the GitHub PR URL into chat to read the threads with
`gregale_get_preview`, or inspect the preview from a linked checkout:

```sh
gregale preview get https://github.com/OWNER/REPO/pull/42
gregale --json preview get --pr 42 --app shop-api
```

Use `--app` to select a parent from an unlinked checkout. The read response
includes up to 20 recent threads, with unresolved threads first. The count
covers the entire preview. GitHub displays the count and a signed-in link to
the dashboard. CLI and MCP only include feedback for connections with app read
access.

Gregale maintains one bot comment per preview PR. The comment is
updated on `opened`, `synchronize`, `reopened`, and `closed` events, as
deployments progress, and when the preview is torn down. It includes the
preview URL, current lifecycle status, commit SHA, and links to the latest
workload deployment, its logs, and the root preview's dashboard page, where
reviewers inspect the whole workload set and tear the environment down. A
hidden marker makes webhook retries and repeated synchronize events
idempotent; Gregale only ever edits its own bot comment, never a comment
someone else wrote with the marker. The Check Run remains the source of
build-stage status. A commit's check never stays pending: when the PR closes
or merges before its build finishes, the check reports the build's result; a
commit replaced by a newer push, or whose build a teardown cancelled,
completes as neutral.

If Gregale cannot set up a preview for the PR head, the `gregale-preview`
check fails and the comment says why: the project cannot be read at that
commit, a workload depends on a service that is not in the project, a
service the PR adds is named like an existing Gregale app (its preview would
take that app's `pr-<N>-<name>` URL), the environment exceeds the plan, the
hourly deploy limit is reached, the
manifest is invalid, or the account cannot deploy (details are on the
dashboard, not on the PR). `GET /v1/preview/{slug}/environment` and
`gregale preview wait` report the same failure. For a preview configuration
failure, repair the configuration and retry the same commit as described below.

Each preview deployment also appears in GitHub's Deployments timeline
with a stable environment URL and deployment/log links. Every preview of a
production app reports to one GitHub environment, `preview/<app>`, rather
than one per pull request. Status updates reuse the same provider deployment
across retries, so GitHub consumers see one `queued` → `in_progress` →
`success`/`failure` lifecycle rather than a new deployment row for every
phase. When the preview is torn down, its deployment turns `inactive`.

The Deployment record also carries the provenance already stored on the
Gregale deployment row: deployer, pull-request number, tag, and optional
reason. These values are included in the Deployment description and under
`payload.gregale_*`, while the Check Run and preview comment render the
deployer, PR, and reason for reviewers without requiring a second Gregale
API lookup.

### Recover a preview blocked by configuration

For a single-app GitHub preview, Gregale reads `.gregale/required-secrets.json`
and managed PostgreSQL declarations in the Gregale manifest from the exact PR
head before queuing the build. Use the production parent app's `pr-preview`
scope to supply sealed secrets to its previews. A declared database needs a ready,
isolated copy for the pull request with access granted to the preview app.

The `gregale-preview` check and `gregale preview wait` report the affected keys
or bindings and the repair action. The environment API and MCP's
`gregale_get_preview` include the same information under
`diagnosis.configuration_preflight`. Reports contain key names and readiness
only. If PostgreSQL is still provisioning, wait for it to become ready before
requesting another check.

After repairing the preview configuration on the production parent, request
a retry using the full SHA shown in the check. This requires deploy access to
the parent app.

```bash
gregale preview retry pr-42-checkout --head "$PR_HEAD_SHA"
gregale preview wait pr-42-checkout --commit "$PR_HEAD_SHA"
gregale preview verify pr-42-checkout --head "$PR_HEAD_SHA" --path /health
```

The retry queues a fresh configuration check while Gregale retains the original
GitHub delivery. Repeated requests for the same head converge on one accepted
build. If the pull request advances, check the new head instead. In MCP, call
`gregale_retry_preview_configuration` with the production parent `app`, the
root `preview` slug, and the full `head` SHA.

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

- **A closed preview lingers.** A `closed` preview is torn down within about
  a day. If one is still there after that, contact support.
- **Keeping a closed preview longer.** The 24-hour grace after a PR closes is
  fixed. Reopen the PR to bring the preview back to `open` and restart its
  TTL.
- **Reused PR numbers.** GitHub can reuse a PR number after a repository
  transfer. A reopened `pr-{N}-{parent-slug}` with a fresh head SHA gets a
  fresh preview app at the same slug.

## Project GitHub deployment policy

Customers can read and update the project policy through
`/v1/apps/{slug}/github/deployment-policy` with the `github:manage` scope.
The policy supports a repository-relative root directory for root workloads,
ignored change paths (exact paths, one-segment globs, and trailing `/**`
directory patterns), a preview enable switch, and a preview TTL from 1 hour
to 30 days. It also controls whether previews can call production internal
services. All projects default to `preview_service_policy: deny`. Legacy
projects previously backfilled to `allow_marked` are migrated to `deny` and
must explicitly opt in again if production calls are intended. Previews are
enabled by default, with a 7-day TTL, no ignored paths, and the repository root.
Turning previews off tears down the project's open previews; if the
`pr-previews` capability is turned off for the account, each open pull request's
preview is torn down on its next event, and that event's `gregale-preview`
check says previews are off.

`preview_bot_prs` (default off) and `preview_draft_prs` (default on) decide
whether pull requests opened by bots such as Dependabot and Renovate, and draft
pull requests, get previews. The PR's author decides, not whoever pushed to it.
A PR head is held to the plan a project deploy applies: a service whose
declared memory, replicas, image process or lifecycle settings the plan does
not allow gets no preview, and the `gregale-preview` check names the limit.
A skipped pull request gets a neutral `gregale-preview` check that says why;
with draft previews off, a draft gets its preview when it is marked ready for
review. A pull request whose preview is live and whose next head is skipped
(converted back to a draft with draft previews off, or a bot's pull request
after bot previews are turned off) has that preview torn down, so the preview
link never serves an older head than the one the check reports. Closing a
pull request always tears its preview down.

When all changed files match ignored paths, Gregale records the delivery as a
successful no-op and does not enqueue builds. The same holds for a push to a
pull request whose preview is live: the preview keeps serving its last built
commit and the new commit's `gregale-preview` check passes with that
explanation. Compare-API failures, force pushes and truncated diffs still use
the existing safe full-fan-out fallback, because an unavailable GitHub API
must not be mistaken for an ignored change set.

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

GitHub merge queues require the workflow that reports your required CI checks
to run for `merge_group` events as well as `pull_request` events. Add the
following trigger to that CI workflow, keeping any existing `push` or manual
triggers:

```yaml
on:
  pull_request:
    branches: [main]
  merge_group:
    types: [checks_requested]
    branches: [main]
```

The merge group has its own temporary commit SHA and ref. Let
`actions/checkout` use the event's default SHA so the tests validate the
combined queued changes. A job that explicitly checks out
`github.event.pull_request.head.sha` will not test that merge group. Configure
the same required status checks for the target branch in the repository's
merge queue settings. See [GitHub's `merge_group` event reference](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#merge_group).

The workflow generated by `gregale github setup` handles branch pushes,
release tags, and manual dispatches. Keep merge queue readiness in CI: a merge
group is a candidate commit, so its checks must complete before GitHub adds it
to the target branch and triggers the normal deployment event.

## Related

- [Deploy from your repository](deploys.md)
- [Environment variables](env.md)

## Internal service calls from a preview

A project PR preview first resolves a service name inside its own account,
project, and PR. If that workload preview exists, the call stays isolated; a
preview in another PR, project, or account is never eligible.

On each PR head update, Gregale scans the source and provisions the bound
workload's transitive `depends_on` app closure, in dependency order. When the
bound workload's service policy is `project`, every other callable workload of
the project joins it, since the preview may call any of them without declaring
it; workers, jobs and scheduled workloads join only as declared dependencies.
Enqueue order does not itself guarantee that a dependency is live before its
caller starts. Under other policies unrelated project workloads are not copied. Retries reuse the same
preview rows; closing the PR closes the sibling rows together. Managed services
are external to this app fan-out. A newly declared dependency with no
production app gets a preview-only sibling from the PR source, with no
environment or credentials copied from the bound workload. If a production
app for that workload appears later, subsequent pushes reuse that sibling. An
existing non-deleted but inactive production dependency is still rejected.
The root and existing production dependencies also start with a clean app
environment: Gregale does not copy production environment values into PR
previews. It injects the PR's declared internal service bindings after source
scan. A new PR push clears environment values left on older preview rows.
`gregale preview create` follows the same rule: the preview gets the
production app's service binding URLs and none of its environment values.
Managed PostgreSQL can provision an isolated database for each PR when you
enable [PR preview databases](preview-databases.md) on the source database.
Use the empty mode to run the PR's migrations against a clean database. For
external datastores, configure test credentials in the production app's
`pr-preview` scope. Direct preview bucket creation and manual PostgreSQL
bindings return `409 pr_preview_resource_unsupported`.

Apps bound to a repository without a project are previewed together, one
preview set per pull request. A preview in such a set calls the other apps of
the set by their production names and reaches their previews of the same pull
request. It never reaches a production app: a call to an app the set does not
preview answers `403 preview_production_dependency_denied`, and a preview of
another pull request is refused. To let previews call a production
dependency, put the apps in a project and use its `preview_service_policy`.

A frontend's public build URLs (`VITE_…_URL`, `NEXT_PUBLIC_…_URL` and the other
frontend prefixes) follow the pull request too. When a URL names the Gregale
host of an app the pull request previews, its preview is built with that app's
preview host instead, so the preview's browser calls reach the PR's own
backend. URLs on other hosts, including custom domains, are built as they are.

A preview service that reads a Compose datastore's address, such as
`DATABASE_URL: postgres://app:secret@db:5432/app`, needs a value for previews:
without one the preview is not built, and its `gregale-preview` check names
the variable and the `gregale env set --app … --env pr-preview` command that
gives previews a test datastore.

## Configuration

Every PR preview runs with `GREGALE_PREVIEW=1`, `GREGALE_PR_NUMBER`,
`GREGALE_GIT_BRANCH` and `GREGALE_GIT_COMMIT`, refreshed on every push, so app
code can tell a preview from production.

### Environment values and secrets

A preview gets the rest of its configuration from two places:

- **The pull request's Compose values.** When the Compose file opts in with
  `x-gregale-env-import: true`, each preview imports the plain values its
  service declares at the PR head, with the same rules as a project deploy.
  Secret-looking values are skipped. An address of another project service
  becomes its Gregale address, which reaches the same PR's sibling. Every push
  imports them again from the new head.
- **The production app's `pr-preview` scope.** Values and secrets you set on the
  production app in the `pr-preview` scope are given to each of its previews
  when the preview is built or reopened:

  ```sh
  gregale env set --app shop-api --env pr-preview STRIPE_KEY=sk_test_…
  ```

  They override the PR's Compose values. Anyone who can open a pull request
  runs code with these values, so they can read them: keep test credentials
  here, never production ones. Changing a value reaches each preview
  at its next build. Removing one from `pr-preview` also removes it from
  each open preview that still holds the copy it was given, and a value you
  changed on a preview itself stays. Managed PostgreSQL supplies credentials
  for the isolated database when [PR preview databases](preview-databases.md)
  are enabled. `pr-preview` cannot be the name of a project environment.

  A project on [branch previews](environment-branches.md#pull-request-previews)
  uses the same scope: each pull request's branch gets these values and
  secrets over production's plain values, and none of production's secrets.

### Access and egress gates

Previews keep their production app's access and egress gates: password,
API key (`require_authn` and bearer public auth),
IP allowlist, signed-request, consumer-auth and platform-tenant requirements,
the egress allowlist, the security posture policy for deploys, the app's
visibility, and its declared-route contract: when
production answers only the routes its imported OpenAPI document declares, so
do its previews, held to the production app's document. A gate changed on the
production app applies to its live previews at once. Previews also serve the
protocols production serves: its WebSocket and streaming settings follow on
every head, and a preview starts with production's CPU. Previews also apply the production
app's `@app` edge rules (`jwt`, `ip`, `geo`, `waf`, `challenge` and the other
kinds, except `route` and `async`) as well as their own; see
[edge rules](./edge-rules.md#matching). A service the PR adds takes the bound
app's access and egress gates, which follow the bound app's changes, its
project's organization, and the visibility production would give it, so a
service without ports stays internal. It takes no declared-route contract: the
bound app's routes are another service's. Preview apps cannot have custom
domains; attach the domain to the production app.
Under consumer auth, a preview accepts the production app's consumer keys, so
clients call it with the keys they already hold. The preview app never sees
those keys, nor a password or API key a gate verified: the gateway removes
`Authorization` before the request reaches it.

### The GitHub check

The `gregale-preview` GitHub check reports the **whole selected workload set**
for the current PR head. It stays in progress until every member has a live
preview deployment for that exact commit; a failed member fails the check and
the PR comment names the workload. Deployment notifications for older commits
or a closed PR cannot overwrite the current result. This is a readiness
report, not a startup-order guarantee: a caller can start before a dependency,
so applications should tolerate a brief unavailable dependency during boot.
If two PRs share the same commit, the fixed-name GitHub check stays in progress
until both PR environments are ready; each PR comment shows its own status.

### Read the status from automation

Automation can read the same per-PR result with
`GET /v1/preview/{root-preview-slug}/environment` using a deployment-read
credential. The response includes the recorded head SHA, aggregate phase and
readiness, plus each expected workload's latest preview deployment for that
SHA. A missing or failed sibling cannot produce `ready: true`; a closed PR
reports `phase: closed` and `ready: false`. The endpoint returns 404 for
developer previews and legacy PR previews with no recorded set. The CLI's
`preview get` and `preview wait` use the recorded set when available and
fall back to app-level status for those older previews.

### Wait for the preview in CI

A pull request's CI can read its preview without a stored key.
With `permissions: id-token: write`, exchange the job's GitHub OIDC token for a
preview-read bearer of the production app, then poll the environment until it
is live at the pull request's head. Compare `commit_sha` with that head: a
push starts CI before the preview records the new commit, and until then the
phase is the previous head's.

```bash
HEAD_SHA=${{ github.event.pull_request.head.sha }}
BEARER=$(curl -sf -X POST https://api.gregale.dev/v1/auth/oidc/exchange \
  -H 'Content-Type: application/json' \
  -d "{\"provider\":\"github\",\"token\":\"$OIDC_TOKEN\",\"aud\":\"gregale\",\"app\":\"shop-api\",\"capability\":\"preview-read\"}" \
  | jq -r .bearer)
for _ in $(seq 90); do
  status=$(curl -sf -H "Authorization: Bearer $BEARER" \
    "https://api.gregale.dev/v1/preview/pr-$PR_NUMBER-shop-api/environment")
  [ "$(jq -r .phase <<<"$status")" = closed ] && { echo "$status"; exit 1; }
  if [ "$(jq -r .commit_sha <<<"$status")" = "$HEAD_SHA" ]; then
    case "$(jq -r .phase <<<"$status")" in
      live) exit 0 ;;
      failed) echo "$status"; exit 1 ;;
    esac
  fi
  sleep 10
done
exit 1
```

`gregale preview wait` reads the same routes, so the bearer (as `GREGALE_TOKEN`) or
an app-bound deploy token is enough. Pass `--commit "$HEAD_SHA"` so it waits for
that head rather than returning the previous one's result:

```bash
GREGALE_TOKEN=$BEARER gregale preview wait "pr-$PR_NUMBER-shop-api" --commit "$HEAD_SHA" --timeout 15m
```

The bearer reads only the status of that app's previews, from any branch or
pull request run. A per-app deploy token can read its app's previews too, but
do not store one where pull request workflows can read it: it deploys.

### Calls to production services

When a dependency preview is absent, the gateway considers the **production**
service and its side effects are real if policy permits it.
Gregale denies that boundary by default. The proxy returns
`403 application/problem+json` with code
`preview_production_dependency_denied` before endpoint discovery or wake-up,
so the rejected call cannot consume production capacity or reach customer
code. The migration resets existing `allow_marked` policies to `deny`; a
customer who intentionally uses preview-safe production dependencies can
opt in again:

```bash
gregale github setup checkout --preview-service-policy allow_marked
```

Use `--preview-service-policy allow_marked` only when the production dependency
is intentionally preview-safe.

Gregale marks every call made by a preview, including isolated sibling calls,
with `X-Faas-Caller-Env: preview` and
`X-Faas-Caller-Preview-Of: <production app slug>`. Both are platform-owned and
cannot be set by a workload. See [networking](networking.md) for how to use
them to skip side effects or refuse the call, and for the separate
preview-to-preview and preview-to-production counters.

## Builds, lifetime and indexing

- **Builds.** A pull request's preview builds use at most half of the account's hourly deploy limit, so production deploys keep the other half. Builders take every other queued build before a preview build.
- **Lifetime.** Deleting a production app tears down its PR previews on the preview janitor's next pass, within five minutes. So does uninstalling the GitHub App or removing the repository from it, for every service of the repository's PR environments. The project is then disconnected from the installation; reconnecting one of its apps to the same repository reconnects the project.
- **Credentials.** A preview runs the pull request's code, so the credential a password or API-key gate verifies does not reach it: the gateway removes the `Authorization` header before the request reaches a preview. Production apps still receive it.
- **Indexing.** Previews answer every request with `X-Robots-Tag: noindex, nofollow` and serve a `robots.txt` that disallows everything.

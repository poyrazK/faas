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
- [Have an agent test your previews](preview-tester.md)
- [Comment on preview pages](preview-comments.md)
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

## Take a merged pull request to production

After a pull request merges, Gregale can stage its production release at
zero traffic, hold it until checks and approvals pass, and confirm the
production response after promotion:

- [Stage production releases from GitHub](github-staged-production.md):
  required browser, CI and deployment checks, and the generated workflow.
- [Promote and roll back staged production releases](github-production-promotion.md):
  promote from a pull request, promote automatically, or restore the
  predecessor.
- [Diagnose a failed production check](github-production-checks.md): find the
  last passing release and reproduce the failure.
- [Repair a failed production release](github-production-repair.md): test a
  fix against the original request and promote it.

## GitHub merge queues

The CI workflow that reports your required checks must also run on
`merge_group` events. See
[Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md#github-merge-queues).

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

## Related

- [Deploy from your repository](deploys.md)
- [Environment variables](env.md)
- [Connect a GitHub repository and deploy on push](github-connect-repository.md)
- [Stage production releases from GitHub](github-staged-production.md)

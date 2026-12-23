# Stage production releases from GitHub

For an HTTP app already serving production, Gregale can build each merge to
the production branch and stage it at 0% traffic. The release takes traffic
only after its HTTP check, any required browser and GitHub Actions checks,
and your production approvals pass. Zero-traffic staging needs a Pro or
Scale account.

## Stage each merge at zero traffic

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

## Require a browser check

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

## Require a GitHub Actions job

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

## Test the running candidate in CI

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

## Set the required checks for an app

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

## Retry a failed deployment check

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

## Check secrets and databases before staging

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

## Promote a passing candidate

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

## Follow a preview into production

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

## Follow production verification in GitHub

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

## Run a workflow after verified production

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

## Generate the deployment workflow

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

## Related

- [Promote and roll back staged production releases](github-production-promotion.md)
- [Diagnose a failed production check](github-production-checks.md)
- [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md)
- [PR preview environments](preview-environments.md)

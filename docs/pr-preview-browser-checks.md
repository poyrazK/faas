# Run Playwright browser checks on PR previews

A browser check runs your Playwright spec against each pull-request preview
deployment, including private ones, and reports the result on the pull
request. You can keep it advisory or require it before a preview counts as
ready.

## Add a browser check

Add `--browser-checks tests/preview.spec.ts` to `gregale github setup` to run a
Playwright spec on each serving single-app protected PR deployment, including
rebuilds of the same commit.

1. Commit the generated workflow and a root npm lockfile with
   `@playwright/test`.
2. Give the connected GitHub App Deployments permission, so it can emit the
   event that starts the job.

The action grants a browser session for that deployment and reports the
outcome and first failure in the GitHub check summary and
`gregale_get_preview`. The browser job has its own status, alongside
environment readiness and HTTP verification. See the
[Playwright setup and example](../.github/actions/preview-browser-check/README.md).

## Require a browser check for the preview environment

On a project-backed root app, generate the workflow with:

```sh
gregale github setup web --preview --require-preview-browser-check tests/preview.spec.ts
```

The check starts in advisory mode. The preview stays ready while the browser
workflow is being set up, running, or failing. Commit and push the spec,
workflow, and npm lockfile to the PR. The Gregale GitHub App needs Deployments
write access. Use app-mode protected HTTP previews for the workloads in the
test.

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
copy the displayed command to make the check required for the entire project:

```sh
gregale preview browser require pr-42-web --browser-check "$PASSING_CHECK_ID"
```

Gregale rechecks the proof before changing the policy. If the head, selected
releases, or latest result changes, use a fresh passing run. Use
`--require-preview-browser-check=` on setup to clear the requirement.

## What the browser job sees

After all selected workloads are serving and their required HTTP checks pass,
the workflow opens a short-lived browser session for each exact deployment.
Playwright uses the root preview as its base URL. The
`GREGALE_PREVIEW_WORKLOAD_URLS` environment variable contains a JSON map from
parent app slugs to deployment-specific origins for requests to other
workloads. The browser first confirms that every origin serves its selected
release.

## Read a result

`gregale-preview` and `gregale preview wait` wait for the required browser
result. The GitHub check and `preview wait --json` report the first failing
test and recorded workload deployments. To reopen a run after a later push,
pass its `browser_check.id` to `gregale_get_preview` as `browser_check_id`
along with the root parent `app` and its `preview` slug.

When a required check fails after a workload returns a 5xx to a browser GET,
Gregale captures the first such request with the exact deployment and
platform request ID. Open **Diagnose failed request** in the GitHub check,
or use `browser_check.failed_request.lookup` from `gregale preview wait --json`
or `gregale_get_preview`. Pass its `url` and `request_id` to
`gregale_get_preview_request_evidence`, or run:

```sh
gregale preview trace "$REQUEST_ID" --url "$DEPLOYMENT_URL"
```

The lookup keeps pointing to the same release after a fix while request
telemetry is retained. It uses the preview parent and workload's log
permissions. An assertion failure with no recorded 5xx still shows the test
and run.

## Rerun a failed browser job

A rerun of the same GitHub Actions job retries the same set of deployments.
From Gregale, review the current failed or cancelled browser job first:

```sh
gregale preview browser retry pr-42-web
gregale preview browser retry pr-42-web --retry "$PLAN_ID" --apply
```

The review lists its GitHub attempt, PR head, and selected releases. Hosted
MCP offers the same flow through `gregale_plan_preview_browser_retry` and
`gregale_apply_preview_browser_retry` in the release catalog.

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

## Related

- [Fix a failed preview browser check](pr-preview-browser-fix.md)
- [Verify a PR preview's response](pr-preview-verify.md)
- [PR preview environments](preview-environments.md#run-browser-checks-on-private-previews)

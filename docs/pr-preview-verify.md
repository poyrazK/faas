# Verify a PR preview's response

A preview that is live is not necessarily working. Verification sends one GET
to an application route on the pull request's exact head and records the HTTP
status against that commit and deployment, so a reviewer knows the code they
are approving answered.

## Verify every new PR head with GitHub Actions

From the repository, configure an application check for each new PR head:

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
route with GitHub OIDC. The GitHub check and workflow summary record the
checked SHA and HTTP status, with **Open verified deployment** on success and
a link to the logs. The review link opens the exact deployment on the
signed-in dashboard, including after a new push. While the deployment can
still serve, teammates with deploy permission can check an app-relative route
and see its HTTP status and bounded response as text. When the deployment
stops serving, the dashboard still identifies it and shows that response
checks are unavailable.

A new push cancels the previous verification job for that PR. The GitHub App
creates the preview and records readiness separately from the response check.

- The job runs for same-repository, non-draft PRs other than Dependabot PRs.
  Marking a draft ready for review starts verification.
- The flag requires app-mode previews and enables them. For a project using
  branch previews, pass `--preview-mode app` to switch explicitly.
- The workflow needs a ready preview at the requested PR head. When an
  unchanged root workload is reused, the check records the requested PR head
  and tests the root deployment selected for that head. The review link opens
  the receipt for the checked head, with the deployment's build commit shown
  separately.

The released CLI pins the verifier to its source commit. From a development
build, pass `--preview-action-sha` with the full published source commit
containing the Action. Preview the generated workflow with `--dry-run`.

## Verify from the CLI or your own CI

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

- HTTP 2xx verifies the response.
- The request can wake the application; the receipt and GitHub check omit the
  response body.
- A head change or a rebuilt root deployment during verification returns a
  conflict.
- The GitHub check continues to report environment readiness and shows
  application verification as a separate result.

## Credentials

Use an account credential with deploy access, or exchange a signed GitHub
Actions OIDC assertion with capability `preview-verify` and the parent app
slug, for example `shop-api`. The exchange is available to `pull_request`
workflows after the recorded preview exists. Its bearer can verify only that
PR's preview. Use `preview-read` for the preceding wait; see
[Wait for a PR preview in CI](pr-preview-ci.md).

## When verification fails

To find the first revision of the pull request where the check failed and to
confirm a fix, see
[Find where a preview check began failing](pr-preview-regressions.md). To read
the failed request and its logs, see
[Debug a PR preview request](pr-preview-debug.md).

## Related

- [Run Playwright browser checks on PR previews](pr-preview-browser-checks.md)
- [Protect and share a PR preview](pr-preview-access.md)
- [PR preview environments](preview-environments.md#verify-a-protected-pr-preview)

# Follow a GitHub push to its release

After a `git push`, `gregale release follow` waits for the deployment that push
starts and follows it through the build to a verified release, or tells you
why nothing deployed. It works for pushes the GitHub App deploys and for
pushes a GitHub Actions workflow deploys.

## Follow the push you just made

Run it from a linked checkout. The command reads local `HEAD` and uses the
app's configured production branch. Pass a full SHA and the app slug to follow
from another directory, and `--branch` to look up a push on a different
branch:

```sh
gregale release follow
gregale release follow --verify
gregale release follow --app api --commit FULL_SHA --branch main
gregale --json release follow --app api --commit FULL_SHA --no-wait
```

The watch can start before the webhook arrives. Once Gregale finds a
deployment, it follows that deployment and build through completion. A
verified result includes the exact deployment ID, checked path, and HTTP
status recorded by the platform. Add `--verify` to send a GET to the canonical
public production URL and confirm that the selected deployment returned the
response. This check can wake the app. The watch also shows the deployment
assigned production traffic when a different push fails.

- `--deployment ID` resumes with that release, or selects one when the same
  branch and SHA were pushed more than once.
- The command waits up to 10 minutes by default. Use `--timeout` to change the
  deadline or `--no-wait` to get one snapshot. With `--verify`, the snapshot
  exits successfully only when it contains proof from the selected release.

The watch reports webhook skips and delivery failures, so a push that deployed
nothing says why. Gregale prunes completed webhook receipts after seven days.

## Pushes deployed by GitHub Actions

For an Actions-owned production branch, the watch also follows a direct push
through the default `.github/workflows/gregale.yml` created by
`gregale github setup`. It shows the GitHub run, attempt, conclusion, and
link. Once that attempt submits a release using Gregale's app-bound GitHub
OIDC credential, the watch follows the exact deployment and its HTTP evidence.
This lookup uses the connected GitHub App's Actions read permission.

```sh
gregale release follow --app api --commit FULL_SHA --run-id RUN_ID --run-attempt ATTEMPT
```

Start a fresh watch after rerunning the workflow, or specify the new attempt.
Reuse both run selectors to reopen the previous attempt. The watch covers the
app's production scope.

## CI-gated deploys

For a CI-gated deploy configured with `gregale github setup --wait-for CI`,
the watch reports the required CI attempt and links to GitHub. A passing
attempt follows the downstream deploy and then the exact release. Reuse
`--run-id` and `--run-attempt` with the **upstream CI attempt** to resume it.

For a failed attempt, the watch shows up to eight failed jobs, the first
failed step per job when available, and links to those jobs on GitHub. If
Gregale cannot read job details, the attempt link is still available. Use an
Action version with CI tracking and regenerate the workflow with
`github setup` to enable this on an older setup.

Regenerate the workflow to see the downstream run before it submits a
deployment. The watch shows its status and any reported failed jobs and
steps. Pin the downstream attempt separately to reopen a failure after a
retry:

```sh
gregale release follow --app api --commit FULL_SHA --run-id CI_RUN --run-attempt CI_ATTEMPT --deploy-run-id DEPLOY_RUN --deploy-run-attempt DEPLOY_ATTEMPT
```

## From an AI assistant

Hosted MCP provides the same snapshot through
`gregale_get_github_push_release`. Repeat a nonterminal read with the returned
`branch` and `deployment_id` when present. For an Actions run, also send its
`id` as `run_id` and its `attempt` as `run_attempt`. Use `ci_run` when
present, which selects the upstream CI attempt.

With deploy access and the Release toolset, choose **Verify production
response** on the release card or call `gregale_verify_github_push_release`
with the same selectors and exact deployment ID.

## Pull requests

To follow a pull request's push to its preview instead, use
`gregale release follow --preview`; see
[Create and follow a pull-request preview](pr-preview-create.md#follow-a-push-until-its-preview-is-ready).

## Related

- [Troubleshoot GitHub deploys](github-troubleshooting.md)
- [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md)
- [Deploys](deploys.md#follow-a-github-push)

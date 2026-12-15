# Choose which pull requests get previews

PR previews are on by default for every app bound to a GitHub repository. The
project's GitHub deployment policy decides which pull requests get one, how
long a preview lives, which file changes rebuild it, and whether a preview may
call production services.

## Turn previews on or off

Turn an app's previews off from the CLI or the API:

```sh
gregale github setup my-api --no-preview
```

```sh
curl -X PATCH https://api.gregale.dev/v1/apps/my-api/github/deployment-policy \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"preview_enabled": false}'
```

Turning previews off tears down the project's open previews. If the
`pr-previews` capability is turned off for the account, each open pull
request's preview is torn down on its next event, and that event's
`gregale-preview` check says previews are off.

## The project policy

Read and update the policy at `/v1/apps/{slug}/github/deployment-policy`
with the `github:manage` scope. Preview lifetime, bot and draft pull requests,
a root directory, ignored paths and branch mappings are project settings: they
need an app that belongs to a project.

| Setting | Default | What it does |
|---|---|---|
| `preview_enabled` | `true` | Gives pull requests previews. |
| `preview_ttl_hours` | `168` (7 days) | How long a preview lives, from 1 hour to 720 hours (30 days). |
| `root_dir` | repository root | Repository-relative directory of the root workload. |
| `ignored_paths` | none | Up to 64 exact paths, one-segment globs and trailing `/**` directory patterns that never trigger a build. |
| `preview_draft_prs` | `true` | Gives draft pull requests previews. |
| `preview_bot_prs` | `false` | Gives pull requests opened by bots such as Dependabot and Renovate previews. |
| `preview_service_policy` | `deny` | Whether previews can call production internal services. |

Legacy projects previously backfilled to `allow_marked` were migrated to
`deny` and must opt in again if production calls are intended. See
[Reach other services from a PR preview](pr-preview-service-calls.md#calls-to-production-services).

## Draft and bot pull requests

The PR's author decides, not whoever pushed to it. A skipped pull request gets
a neutral `gregale-preview` check that says why; with draft previews off, a
draft gets its preview when it is marked ready for review.

A pull request whose preview is live and whose next head is skipped (converted
back to a draft with draft previews off, or a bot's pull request after bot
previews are turned off) has that preview torn down, so the preview link never
serves an older head than the one the check reports. Closing a pull request
always tears its preview down.

## Which changes rebuild a preview

A new commit on the pull request rebuilds only the preview services whose
files changed since the previous commit, by the same rule as production
pushes: a file outside every service's directory rebuilds them all, and
ignored paths are left out. The other services keep serving the build they
already have, and take only the deploys the rebuilt services need. A service
whose preview is not live, and every service when the previous commit's
preview failed or the pull request was just opened or reopened, rebuilds.

When all changed files match ignored paths, Gregale records the delivery as a
successful no-op and does not enqueue builds. The same holds for a push to a
pull request whose preview is live: the preview keeps serving its last built
commit and the new commit's `gregale-preview` check passes with that
explanation. Compare-API failures, force pushes and truncated diffs still
rebuild everything, because an unavailable GitHub API must not be mistaken for
an ignored change set.

## Plan limits on a pull request

A PR head is held to the plan a project deploy applies: a service whose
declared memory, replicas, image process or lifecycle settings the plan does
not allow gets no preview, and the `gregale-preview` check names the limit.
See [PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md#how-many-previews-a-plan-runs)
for how many previews each plan runs.

## Pull requests from forks

PRs from forks are **refused**. On a connected repository with previews
enabled, the webhook posts a `gregale-preview` Check Run with
`conclusion: neutral` and `text: "Preview skipped for fork PR (security policy)"`.
No app row is provisioned. This is deliberate: Gregale cannot guarantee that
untrusted code from a fork will not reach the build VM without a per-install
override.

## GitHub App permissions

The GitHub App needs `Deployments:write` for the deployment timeline and
`Issues:write` to maintain the single preview status comment on the PR's issue
thread; it does not need `Pull requests:write`.

## Related

- [Connect a GitHub repository and deploy on push](github-connect-repository.md)
- [PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md)
- [PR preview environments](preview-environments.md#project-github-deployment-policy)

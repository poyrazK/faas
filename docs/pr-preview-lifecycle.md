# PR preview lifecycle, limits and teardown

A pull-request preview lives as long as its pull request, plus a short grace
period. This guide covers each stage, how many previews each plan runs at
once, how preview builds share the deploy limit, and how to tear a preview
down early.

## Stages

| Stage | What it means |
|---|---|
| **Open** | A live preview app responding to requests. Wakes on first hit (cold-boot), scales to zero on idle. |
| **Closed** | PR was closed / merged. The preview stays live for **24 hours** so the author (or a reviewer) can revisit the URL one last time. Wakes are still served. |
| **Stale** | 24h grace elapsed. The preview app is queued for teardown on the next janitor tick. Wakes still complete. |
| **Torn down** | App row tombstoned, instances reaped, snapshot freed. The URL returns `404`, the PR's GitHub deployment turns inactive, and the status comment says the preview is gone. |

A reopened PR during the grace period bumps the row back to
**Open**. If the preview is still serving the PR's head, it is reopened in
place without a rebuild; otherwise the reopened head is built. The 24-hour
grace after a PR closes is fixed: to keep a closed preview longer, reopen the
PR, which also restarts its TTL.

Previews also expire after the project's preview TTL, 7 days by default and
configurable from 1 hour to 30 days. See
[Choose which pull requests get previews](pr-preview-settings.md).

Before applying a PR webhook, Gregale verifies the current PR state and head
with GitHub. Delayed updates for an older head and delayed close events after
reopening are ignored. If two preview builds overlap, the older build cannot
take traffic after a newer preview deployment has been accepted.

## How many previews a plan runs

Each open pull request with a preview uses **one PR preview environment** of
the separate `PreviewApps` allowance, however many workloads it runs:

| Plan | PR preview environments | Workloads in one environment |
|---|---|---|
| Free | 1, in addition to the production app | 1 |
| Hobby | 2 | 5 |
| Pro | 5 | 25 |
| Scale | 20 | 100 |

The workload limit is the plan's `DeployedApps` limit. Production apps keep
their own plan limit. The root and its dependency previews are reserved
together: if the environment does not fit, no new preview rows are kept, no
builds are queued, and the PR's `gregale-preview` check and status comment say
which limit was reached. Existing rows for the same PR are preserved on
retries.

A closed PR's preview keeps serving through its 24-hour grace but no longer
holds an environment, so the next pull request can be previewed at once.
Reopening a PR takes an environment again. The default TTL and the janitor's
per-tick sweep keep the steady-state preview count bounded: a customer who
opens 20 PRs today will not have 20 previews live a week from now.

## Builds and the hourly deploy limit

A pull request's preview builds use at most half of the account's hourly
deploy limit, so production deploys keep the other half. Builders take every
other queued build before a preview build.

Each build of a preview workload uses one deploy from that share. A push to
the pull request rebuilds the preview services whose files changed, unless
only ignored paths changed. When the share left this hour cannot build all of
them, none is rebuilt: the preview stays on its previous commit, and the check
says how many deploys it needs and when the window resets.

## Tear a preview down early

To free an environment immediately, close the PR or run:

```sh
gregale preview delete <preview-slug>
```

Destroying any workload of a PR's preview tears down the whole environment.
Deleting a preview app (`DELETE /v1/apps/{slug}`) does the same. In the
dashboard, a preview is an app: open `/dashboard/apps/{preview-slug}` (the PR
comment's **Preview details and teardown** link) to see every workload, its
status at the current PR head, and its changes from production. The app menu's
**Tear down preview** action destroys the environment. The project page's
**PR previews** panel lists the previews of the project's apps.

A torn-down preview cannot be restored with `gregale app restore`; push a
commit to the open pull request to get a new one.

Previews also go away when their source does:

- Deleting a production app tears down its PR previews on the preview
  janitor's next pass, within five minutes.
- Disconnecting the repository from its app tears down that app's PR previews.
- Uninstalling the GitHub App or removing the repository from it tears down
  every service of the repository's PR environments. The project is then
  disconnected from the installation; reconnecting one of its apps to the same
  repository reconnects the project.
- Turning previews off in the project policy tears down the project's open
  previews.

## Renames and reused numbers

Renaming the production app keeps its open previews serving at their
`pr-<N>-<old-name>` URLs; the PR's next push moves each to
`pr-<N>-<new-name>`. A preview app itself cannot be renamed: its name is
derived from its production app.

GitHub can reuse a PR number after a repository transfer. A reopened
`pr-{N}-{parent-slug}` with a fresh head SHA gets a fresh preview app at the
same slug.

## Search engines

Previews answer every request with `X-Robots-Tag: noindex, nofollow` and serve
a `robots.txt` that disallows everything, so preview URLs stay out of search
results.

## If a closed preview lingers

A `closed` preview is torn down within about a day. If one is still there
after that, contact support.

## Related

- [Create and follow a pull-request preview](pr-preview-create.md)
- [Choose which pull requests get previews](pr-preview-settings.md)
- [PR preview environments](preview-environments.md#quota)

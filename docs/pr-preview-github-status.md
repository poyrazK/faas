# PR preview status on GitHub

Gregale reports each pull-request preview on GitHub in three places: the
`gregale-preview` check on the commit, one status comment on the pull request,
and GitHub's Deployments timeline. Reviewers can also leave notes on a
preview in the Gregale dashboard.

## The `gregale-preview` check

The check reports the **whole selected workload set** for the current PR head.
It stays in progress until every member has a live preview deployment for that
exact commit; a failed member fails the check and the PR comment names the
workload. Deployment notifications for older commits or a closed PR cannot
overwrite the current result.

This is a readiness report, not a startup-order guarantee: a caller can start
before a dependency, so applications should tolerate a brief unavailable
dependency during boot. If two PRs share the same commit, the fixed-name check
stays in progress until both PR environments are ready; each PR comment shows
its own status.

A commit's check never stays pending: when the PR closes or merges before its
build finishes, the check reports the build's result; a commit replaced by a
newer push, or whose build a teardown cancelled, completes as neutral.

## Why a preview could not be set up

If Gregale cannot set up a preview for the PR head, the check fails and the
comment says why:

- the project cannot be read at that commit;
- a workload depends on a service that is not in the project;
- a service the PR adds is named like an existing Gregale app (its preview
  would take that app's `pr-<N>-<name>` URL);
- the environment exceeds the plan, or the hourly deploy limit is reached;
- the manifest is invalid;
- the account cannot deploy (details are on the dashboard, not on the PR).

`GET /v1/preview/{slug}/environment` and `gregale preview wait` report the
same failure. For missing preview configuration, see
[Environment variables and secrets in PR previews](pr-preview-environment-variables.md#when-a-preview-is-blocked-by-missing-configuration).

## The status comment

Gregale maintains one bot comment per preview PR. The comment is updated on
`opened`, `synchronize`, `reopened`, and `closed` events, as deployments
progress, and when the preview is torn down. It includes the preview URL,
current lifecycle status, commit SHA, and links to the latest workload
deployment, its logs, and the root preview's dashboard page, where reviewers
inspect the whole workload set and tear the environment down.

A hidden marker makes webhook retries and repeated synchronize events
idempotent; Gregale only ever edits its own bot comment, never a comment
someone else wrote with the marker. The check remains the source of
build-stage status.

## The Deployments timeline

Each preview deployment also appears in GitHub's Deployments timeline with a
stable environment URL and deployment and log links. Every preview of a
production app reports to one GitHub environment, `preview/<app>`, rather than
one per pull request. Status updates reuse the same provider deployment across
retries, so GitHub consumers see one `queued` → `in_progress` →
`success`/`failure` lifecycle rather than a new deployment row for every
phase. When the preview is torn down, its deployment turns `inactive`.

The Deployment record also carries the deployer, pull-request number, tag, and
optional reason recorded on the Gregale deployment. These values are included
in the Deployment description and under `payload.gregale_*`, while the check
and preview comment show the deployer, PR, and reason without a second
Gregale API lookup.

## Review notes on a preview

On a recorded single-app GitHub PR preview, open the exact deployment in the
dashboard and select **Preview feedback**. Anyone signed in with app read
access can add a note with an app-relative route such as `/docs`. The thread
records the route, commit, and deployment you were reviewing.

Open threads carry forward when the PR advances. After checking a fix, open
the current serving deployment and choose **Resolve on this deployment**. The
thread keeps its original release and records the commit and deployment where
you resolved it.

Read the threads from a linked checkout, or paste the GitHub PR URL into chat
to read them with `gregale_get_preview`:

```sh
gregale preview get https://github.com/OWNER/REPO/pull/42
gregale --json preview get --pr 42 --app shop-api
```

Use `--app` to select a parent from an unlinked checkout. The read response
includes up to 20 recent threads, with unresolved threads first. The count
covers the entire preview. GitHub displays the count and a signed-in link to
the dashboard. CLI and MCP only include feedback for connections with app read
access.

## Open an exact deployment

Copy an exact deployment link from the dashboard and run
`gregale release open URL`, or paste it into a hosted MCP client and ask to
open the release. Both show the linked commit, deployment and build status,
available build logs, and the recorded HTTP check. The same link keeps that
deployment's evidence when a newer PR head moves the preview forward.

## Related

- [Wait for a PR preview in CI](pr-preview-ci.md)
- [Choose which pull requests get previews](pr-preview-settings.md)
- [PR preview environments](preview-environments.md#pull-request-feedback)

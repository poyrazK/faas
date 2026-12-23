# Create and follow a pull-request preview

Once a repository is [connected to an app](github-connect-repository.md), every
pull request into a bound branch gets its own preview at
`https://pr-<number>-<app>.gregale.app`. Gregale builds it on push, without any
CI configuration. This guide shows which app a pull request previews, how to
create and wait for a preview from the CLI, and how to follow a push until its
preview is ready.

## Start with a GitHub repository URL

Once the repository is authorized through Gregale's GitHub App, review a
private FastAPI preview from its default branch. An open pull request is
optional.

```sh
gregale preview first run https://github.com/acme/api
gregale preview first run --resume OPERATION_ID --yes
gregale preview first run --resume OPERATION_ID
```

The review shows the exact commit, detected FastAPI root, start command,
check path, missing preview keys, and available personal workspace slots.
Use `--source-root` if several workloads match and `--check-path` to override the inferred GET path. The repository configuration
uses an ordinary app slot and the private release uses a leased developer
slot. A quota block surfaces before anything is provisioned. If the
default branch changes before apply, review its new commit.

In hosted MCP, pass `repository_url` to `gregale_plan_first_git_preview`.
Reuse the operation ID with `gregale_continue_first_git_preview` to apply
and verify. If submission was interrupted before the build queued, apply the
same operation again to finish queuing the accepted deployment. When a missing
test secret blocks the preview, use the owner entry flow described below.

After verification, the deployment retains the exact check. Reopen it from
a fresh MCP connection with `gregale_open_release`, the repo URL as `repo`,
and the full `commit_sha`, even after the branch advances. The saved result
includes the HTTP status and exact deployment ID. A later check with
`fresh_probe` does not replace it, so the CLI and the tool's `evidence`
lines show both: `Verified at <time>: GET /ready returned HTTP 200 ...`
for the saved proof and `Last checked at <time>: ... HTTP 500 ...` for the
newest probe. To enable future PR
previews, approve `--enable-repository-previews` separately while the
approved commit is still the default branch head.

## Stage the first production build

After verifying a repository preview, reuse the operation ID to review the
production app and its missing default-scope keys. Review the intended
production branch and commit before submitting.

```sh
gregale preview first run --resume OPERATION_ID --stage-production
gregale preview first run --resume OPERATION_ID --stage-production --yes
gregale preview first run --resume OPERATION_ID --stage-production
```

In hosted MCP, use `gregale_continue_first_git_preview` with the same
`operation_id` and `stage_production: true`. Include `apply: true` only to
submit the reviewed staging action. If the build needs a production value,
the apply receipt links to a signed-in owner form scoped to the production
app's default environment. Apply again after the owner saves the value.

The same commit is built with the production app's configuration and held at
zero traffic. Production secret values come from the default scope. The
production check pins the new deployment and saves its HTTP status,
deployment ID, and check time. A fresh connection can recover the accepted
deployment and verify its response with the operation ID even if the branch
has moved or the original operation has expired. If staging was interrupted
before the build queued, apply the same production stage before the operation
expires. After expiry, review a fresh attempt.

## Activate the first production release

After the stage is verified, review the public hostname, exact deployment ID,
and commit. Approval makes the app public and sends all production traffic to
that deployment. First activation requires an empty production serving set and
an HTTP app that already allows anonymous requests to the checked path.

```sh
gregale preview first run --resume OPERATION_ID --activate-production
gregale preview first run --resume OPERATION_ID --activate-production --activation-review TOKEN --yes
gregale preview first run --resume OPERATION_ID --activate-production
```

In hosted MCP, call `gregale_continue_first_git_preview` with the original
`operation_id` and `activate_production: true`. After the owner approves the
public release, include `apply: true` and put `activation.review_token` into
`activation_review`.

A fresh client can resume with the original operation ID and read the public
response proof. If Gregale cannot verify the exact release, it restores private
visibility and zero traffic while that release still owns the production route.
After a build fails or an activation is withdrawn, create and verify a fresh
repository preview to review and stage a new attempt on the same app. A fresh
review can also replace an interrupted stage once its operation expires, if
the earlier build never queued.

## Track the production branch

After verifying activation, review the default branch and its current commit
with the same operation ID. Approval connects future eligible pushes on that
branch to the app. The review shows the branch tip even when it is ahead of
the serving commit.

```sh
gregale preview first run --resume OPERATION_ID --track-production
gregale preview first run --resume OPERATION_ID --track-production --tracking-review TOKEN --yes
gregale preview first run --resume OPERATION_ID --track-production --follow-commit FULL_SHA
```

In hosted MCP, choose GitHub management when authorizing a deploy connection.
Call `gregale_track_first_git_production` with the original `operation_id`.
After approval, supply `apply: true` and the returned `review_token`.
To follow a later push, call with `commit_sha` and reuse the returned
`deployment_id` to pin the release on subsequent reads. The result shows the
native push deployment status and, when the release is serving, an attributed
response from the canonical production URL.

After tracking is enabled, use `gregale release follow --verify` from the
linked checkout. In hosted MCP, enable the Release toolset, open the push with
`gregale_get_github_push_release`, and select **Verify production response**. The card and the CLI show the
deployment assigned production traffic even when the selected push fails.

## Start with a GitHub PR URL

Use the first-preview flow for one FastAPI workload in your personal workspace.
Authorize the repository through Gregale's GitHub App before planning. The
pull request must be open and its source branch must belong to that repository.
The preview runs with internal access on a dedicated app. It uses the
workspace's regular app and preview quotas. The preview expires after seven
days. After verifying it, the owner can enable automatic private previews for this pull request.

```bash
gregale preview first run --check-path /ready https://github.com/acme/api/pull/42
gregale preview first run --resume OPERATION_ID --yes
gregale preview first run --resume OPERATION_ID
```

For a nested FastAPI app, pass `--source-root DIR` during planning. Review the
pinned commit, source root, start command, and verification path before
applying. If a required key declared in `.gregale/required-secrets.json` is
missing, the review returns its name along with the operation ID. The first
approved apply creates the dedicated private app and returns a one-time entry
link while the key is missing. Open that link as the
signed-in owner to set a test value in `pr-preview`. Apply the same operation
again to start the build. The entry page uses the review's expiry. A changed
PR head needs a fresh review.

Hosted MCP clients use `gregale_plan_first_git_preview` with
`pull_request`, optional `source_root`, and optional `check_path`.
After approval, call `gregale_continue_first_git_preview` with
`operation_id` and `apply: true`. If it returns a `secret_entry`, share its
`entry_url` with the owner. The connection needs secret request access to
get the link. Keep the operation ID when you disconnect. In a fresh
connection, call the same tool with just `operation_id` to check readiness.
Apply again once configuration is ready, then resume to verify the accepted
release. The CLI accepts the same operation ID. The accepted deployment can
be recovered for 24 hours after the review window. A passing check returns
the deployment ID, original Git commit, HTTP status, and an exact deployment
review link. The check can wake
the app through the private runtime.

## Enable previews on subsequent pushes

After the first response check succeeds at the current PR head, approve
automatic private previews for that PR:

```bash
gregale preview first run --resume OPERATION_ID --enable-previews
```

In hosted MCP, call `gregale_continue_first_git_preview` with `operation_id`
and `enable_previews: true` after getting the owner's approval. Gregale keeps
the first release's verification on its exact deployment link. The next
same-repository push to this PR reuses the private app and its `pr-preview`
configuration. Accounts with native preview verification enabled also run the
approved GET on each new release. The CLI and MCP can check the exact
deployment after it is ready. Use the PR URL with `gregale preview get` or
`gregale_get_preview` to find each new build and its check. Production deploys
require their own GitHub binding.

## Enable previews for the repository

After the first private FastAPI release verifies, the owner can approve new
private previews for same-repository pull requests into the reviewed base
branch. Check the source root, branch and workspace preview quota before
approving. The eligible pull requests can use the app's preview configuration
and test credentials.

```sh
gregale preview first run --resume OPERATION_ID --enable-repository-previews
```

In hosted MCP, call `gregale_continue_first_git_preview` with the operation ID
and `enable_repository_previews: true`. Each eligible PR has its own private
app. Pushes to an existing PR update that app. You can approve repository
previews before or after production activation. If the production app is
already connected, this approval requires production-only tracking for the
same installation and repository. Other GitHub bindings manage their own
PR previews. Preview limits and expiration still apply, and removing the
GitHub App's repository access stops future builds.

Open the current preview using its PR URL. To reopen evidence for one commit
from a fresh MCP connection, use `gregale_open_release` with the GitHub
repository URL as `repo` and the complete `commit_sha`. If several previews
built that commit, choose the intended deployment from the returned matches.

## Promote a verified repository preview

Run `gregale promote`, pass the GitHub repository URL, or paste the exact
private preview or review URL. If several verified attempts match, choose
one by its commit and deployment. A pull request preview is ineligible.
Use a default branch preview in a personal workspace with traffic controls.

1. Check the repository, branch, commit and app. Gregale checks production
   configuration separately. Enter any missing values in the private owner
   form, then return to the review.
2. Approve **Stage at 0% traffic**. Gregale builds the reviewed source with
   production configuration and checks that new deployment directly.
3. Choose **Review public activation**. Check the public URL, production
   deployment and commit. Only the separate activation approval makes the
   app public and routes 100% of production traffic to it.
4. Check the attributed public response. If the check fails while this
   release still controls routing, Gregale restores private visibility and
   zero traffic. The CLI offers a separate review for future GitHub pushes.

Use `gregale resume` for an accepted stage or activation in your recent
reviews. To find it on the dashboard, choose **Resume a preview**, select the
original deployment and choose **Resume production**. Discovery never
replays activation. `gregale --json promote` inspects the next review without
submitting or probing a deployment. Use the CLI or dashboard to approve.

## Start or resume a private FastAPI preview

Use `gregale_plan_first_git_preview` in hosted MCP to review a connected
GitHub repository or open pull request. Pass `repository_url` for the
default branch or `pull_request` for one PR. Show the owner the pinned
commit, source directory, GET path, missing keys and quota before applying.
Only after approval, use `gregale_continue_first_git_preview` with the
reviewed `operation_id` and `apply: true`.

After reconnecting, use `gregale_list_first_git_previews` with the optional
`source` URL. Match the commit and deployment. Ask the owner to select one
when multiple attempts match. Continue with just `operation_id` to verify the
private response. An HTTP success counts only for the selected deployment.
A newer GitHub head does not change the release you verified.

```sh
gregale start https://github.com/acme/api --source-root api --check-path /ready
gregale resume
gregale resume https://github.com/acme/api
```

The CLI asks before deploying. In JSON mode `start` returns the review.
Use `gregale preview first run --resume OPERATION_ID --yes` after approval.
With a URL, when `gregale --json resume URL` returns several `items` it exits
nonzero and does no work on any of them. Choose an ID and run
`gregale preview first run --resume OPERATION_ID` to check that deployment.

### Pick up unfinished deploy work

`gregale resume` without a URL lists every deploy you left in progress, newest
first, with the command that continues each:

- first Git previews not yet applied, verified, staged or activated;
- releases still building, staged at 0% traffic, split or rolling out;
- first deploys reviewed with `gregale start` on this machine and not yet
  submitted.
- releases waiting for approval, with the approval page when you may decide
  and who can when you may not;
- the newest promotion into each project environment while it runs, is
  verified, or recently failed;
- agent requests waiting for a person to approve;
- releases scheduled for later, or whose schedule was blocked.

Approvals are given on their page, signed in; `resume` prints the page and
never approves.

In a terminal, pick one and the CLI runs its next step, which still asks
before it changes anything. Promotions are printed, never run. Scripts and
agents use `gregale --json resume`; the list comes from `GET /v1/unfinished`,
and `gregale_context` with `compact=true` returns it to MCP agents as
`unfinished`, each item with the tool and arguments that continue it.
Reading the list never wakes an app or starts a build.

The personal workspace shows up to 20 recent reviews. Unsubmitted reviews
expire after 15 minutes. Accepted operations remain resumable for another
24 hours unless the preview closes earlier. Keep the operation ID if you
need to find it after newer reviews push it off the list. A repository URL
selects default branch reviews only. Use the exact PR URL for a pull request.

## Which app a pull request previews

A pull request previews the production app bound to its repository. When the
repository binds apps on several production branches, the app whose production
branch is the PR's base branch wins; otherwise the project's production app is
used, whatever branch the PR targets. Any production branch works (`main`,
`master`, `trunk`, ...).

The preview includes the bound workload and its declared transitive
`depends_on` workloads. Under the `project` service policy, every callable
project service joins it. See
[Reach other services from a PR preview](pr-preview-service-calls.md).

The preview URL is `https://pr-{N}-{slug}.gregale.app`, where `{N}` is the
pull request number and `{slug}` is the production app's slug. The number stays
the same across pushes and reopens, and the platform's wildcard certificate
covers it, so there is no DNS or certificate work.

## Create a preview from the CLI

Queue a preview without keeping the terminal attached to the build, then
resume by preview slug when a later step needs the usable URL:

```bash
gregale preview create --app checkout --repo acme/checkout \
  --ref feature/shipping --pr-number 42 --no-wait
gregale preview wait pr-42-checkout --open
```

## Wait for the whole preview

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

## Look up a preview by pull request number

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

## Review route changes

`gregale preview report PREVIEW_SLUG` shows captured route changes and the
available policy, performance and lifecycle test evidence. Use
`--format markdown` for a CI summary or `--json` for automation. The
[route report guide](route-change-report.md) describes evidence boundaries and
the optional CI gates.

## Follow a push until its preview is ready

From a GitHub checkout, run `gregale release follow --preview` after pushing a
PR commit. The command reads the checkout's origin and full HEAD SHA and displays
the current branch. The watch waits for a preview of that exact commit to
finish readiness, including any required browser check for its environment. If the
current head reuses an unchanged workload, the watch identifies that head and the
build commit separately. A saved watch for that head keeps its deployment and
build log cursor after another push, even if no HTTP check was recorded.

```sh
gregale release follow --preview
gregale --json release follow --preview --repo owner/repo --commit FULL_SHA --no-wait
```

The first matching deployment is pinned as soon as it can be selected
unambiguously. If several apps, PRs, or builds match, use the displayed choice
with its `--app` and `--deployment`. A timeout or interruption prints a resume
command. JSON output carries the same selectors in `resume`. A new push can
advance the PR while the watch continues to read the selected deployment's build
logs or recorded HTTP check.

Add `--logs` to print build output as it becomes available. A resumed watch
uses its saved deployment ID, build ID, and last printed sequence:

```sh
gregale release follow --preview --logs
gregale release follow --preview --logs --repo owner/repo --commit FULL_SHA \
  --deployment DEPLOYMENT_ID --build-id BUILD_ID --after-seq LAST_SEQ
```

With `--json --logs`, each JSON line includes the build output and its `resume`
checkpoint. The final watch result carries the latest cursor. If the command
ends with logs unavailable, it exits with status 1 and reports
`watch_status: "logs_unavailable"` in JSON. Use the saved cursor to resume the
same build if its logs become available.

When the recorded response check failed, the watch prints a `gregale preview
trace` command if you can read its retained request evidence. JSON includes the
same exact app, deployment, and request ID in `preview.failure_request`. The
command reads the original response status and correlated runtime logs without
sending another request to the preview. See
[Debug a PR preview request](pr-preview-debug.md).

## Related

- [PR preview lifecycle, limits and teardown](pr-preview-lifecycle.md)
- [Choose which pull requests get previews](pr-preview-settings.md)
- [PR preview environments](preview-environments.md)

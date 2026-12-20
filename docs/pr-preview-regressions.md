# Find where a preview check began failing

When a pull request's preview check fails, Gregale can find the first
revision of that pull request where it started failing, show what changed, and
confirm that a later commit fixes it. Every step reads stored receipts, so
none of it sends extra traffic to your app.

## Find the first failing revision

From a failed deployment's **Preview response** section, choose **Find
regression**. Gregale starts from that deployment and checks up to 100
previous revisions of the same PR preview for the same recorded HTTP check.

```sh
gregale --json preview regression pr-42-shop-api --failed-deployment "$FAILED_DEPLOYMENT"
```

A confirmed boundary includes the last passing and first failing deployments
with their commit SHAs, HTTP statuses and signed-in evidence links. Missing
deployments, missing receipts and changed checks leave an inconclusive range.
If rebuilds of one commit disagree, the result identifies the two deployments.

## See what changed

Choose **What changed?** on a confirmed boundary to compare those releases.
The comparison includes the GitHub source link when available, artifact
changes, runtime setting names, configuration keys, and build package changes.
Missing configuration or package history is marked unknown.

```sh
gregale --json preview regression pr-42-shop-api --failed-deployment "$FAILED_DEPLOYMENT" --changes
```

The `release_diff` result carries both deployment IDs and the available changes.

## Check a fix before pushing

On the regression page, **Check fix locally** provides a command for the
first failing release. Run it from a checkout of the same repository with
your edits in place. The recorded GET must return 2xx locally, and the
working tree's verification contract must match the recorded digest.

## Confirm a pushed fix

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
check passes on the fix. A changed path or check name yields `check_changed`.
Missing receipts or paths are shown explicitly.

After pushing a fix, add `--wait-for-fix` to wait for that commit and its
recorded check in the same command:

```sh
gregale --json preview verify-fix pr-42-shop-api \
  --failed-deployment "$FAILED_DEPLOYMENT" --fix-commit "$FIX_SHA" \
  --wait-for-fix --timeout 2m
```

The wait pins the first matching deployment it reads. Timeout exits with
code 3 and Ctrl-C exits with 130. Both return the latest `recheck` selectors
and `resume_command` in JSON. Once the deployment ID is pinned, resuming
uses that release even if the PR advances or the fix commit is rebuilt.

You can also start from a signed-in deployment or failed-request link:

```sh
gregale --json preview verify-fix "$FAILED_RELEASE_URL" \
  --fix-commit "$FIX_SHA" --wait-for-fix
```

Once the fix deployment is pinned, the CLI returns `comparison_url` with
both release IDs. Use this URL as the only target to reopen the comparison
from any directory using the same authorized connection:

```sh
gregale --json preview verify-fix "$COMPARISON_URL" --wait-for-fix
```

## Multi-workload previews

For a multi-workload PR preview, use the failed workload's **Start repair**
link from the GitHub check or `preview_repair_workloads` in
`gregale_get_preview`. The repair commands target that workload's recorded
source root and exact failed deployment. Review
`gregale preview fix submit --publish-comparison` with that link to track the
same workload's fix and publish its verdict after the build verifies. The PR
check still reports the readiness of the whole workload set.

## Publish the comparison to the pull request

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

## Related

- [Verify a PR preview's response](pr-preview-verify.md)
- [Debug a PR preview request](pr-preview-debug.md)
- [PR preview environments](preview-environments.md#find-where-a-check-began-failing)

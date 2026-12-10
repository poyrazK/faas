# Fix a failed preview browser check

When a Playwright browser check fails on a pull-request preview, you can rerun
the same spec locally against the same workload commits, push a fix that you
tested, and confirm the fix with a later browser run. Local runs leave the
pull request and its checks untouched.

## Reproduce the failure locally

Open **Reproduce locally** on the failed GitHub check to copy its command.
Hosted MCP returns the same `browser_reproduction_command` when
`gregale_get_preview` reads the exact `browser_check_id`.

```sh
gregale --json preview checkout pr-42-web --browser-check "$FAILED_CHECK_ID" \
  --path ../catalog-repair --fetch --reproduce --env-file /path/to/test.env
```

The workspace has a separate Git checkout for each recorded workload and
one for the Playwright spec at the recorded PR commit. Gregale starts the
HTTP apps using their local dev commands, binds them to loopback, and
passes the local origins through `GREGALE_PREVIEW_WORKLOAD_URLS`.

- Provide local test values in the shell or an env file.
- The spec checkout uses its npm lockfile.
- Install Chromium and any workload runtime dependencies with the usual local
  tools.

## Check your fix locally

The first run matches the recorded failing test title. Edit the app in
`repair_directory` and use the emitted `check_fix_command` to rerun the
same spec. Gregale chooses the workload from retained failed-request evidence
when available and otherwise selects the root. Use `--workload` during
checkout to choose another recorded workload. The other workloads stay at
their recorded commits.

## Submit the tested fix

A passing `--check-fix` saves the tested Git tree, failed browser check ID,
and spec digest in the repair workspace. Commit the change in
`repair_directory`, then run the emitted `submit_fix_command`. The review
shows the PR branch, expected head, commit, and diff summary.

```sh
gregale --json preview submit-fix pr-42-web \
  --browser-check "$FAILED_CHECK_ID" --path ../catalog-repair --fix-commit HEAD
```

This flow supports a same-repository PR and a repair workload at its
recorded head. The commit must match the locally tested source tree and
keep the pinned workload sources and spec. Run `--check-fix` again after
editing the committed code. Run the reviewed `apply_command` to push.

Open the resulting `tracking_url` in a signed-in browser, pass it to
`gregale preview fix verify --wait-for-fix`, or use it as
`fix_verification.review_url` in `gregale_get_preview`. It follows the
first browser check for the pushed commit. Once available, the exact
comparison link keeps both runs selected after later pushes.

## Confirm the fix on the preview

Use the failed check ID from `gregale preview wait --json` and the full SHA
of the fix commit:

```sh
gregale --json preview verify-fix pr-42-web \
  --failed-browser-check "$FAILED_CHECK_ID" --fix-commit "$FIX_SHA" \
  --wait-for-fix --timeout 2m
```

The first later browser run recorded for the fix commit is pinned as soon
as it starts. Use `recheck`, `resume_command` on a stopped wait, or the
`comparison_url` to reopen that exact pair after another push. An explicit
`--fix-browser-check` selects a different recorded attempt.

In hosted MCP, pass `app`, `preview`, and `fix_verification` with
`failed_browser_check_id` and `fix_commit_sha` to `gregale_get_preview`.
Use `wait_seconds` up to 30 for a bounded wait, or pass the comparison
link as `fix_verification.review_url` to reopen the same pair. A later
GitHub preview check links to its comparison with the previous failure.

Verification requires the same committed spec path and content, the same
workloads, and observations of every selected release in both runs.
**Check changed** identifies a different spec or workload set. Older runs
without a spec digest can be compared, with an unverified verdict.

## Related

- [Run Playwright browser checks on PR previews](pr-preview-browser-checks.md)
- [Find where a preview check began failing](pr-preview-regressions.md)
- [PR preview environments](preview-environments.md#reproduce-a-failed-browser-check-locally)

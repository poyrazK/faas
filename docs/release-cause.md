# Find the change that broke a release

When a release fails or is rolled back, ask which change did it. Gregale
compares the errors and routes that got worse with the files each commit
changed, and shows why it suspects one.

```bash
gregale release cause v42 --app my-api
```

```text
my-api v42 was rolled back: 5xx rate 8.1% against 0.2%
Likely pull request #318 "Cache the cart totals": it changed line 47 of src/cart.ts, which is in the stack of "TypeError: total is undefined".
```

It works on every plan. It reads what Gregale already recorded, so it costs
nothing and sends no requests to your app.

## What you need

- The app deploys from a [connected GitHub repository](github-connect-repository.md). Without
  one you still see what failed, but not which change did it.
- [Issues](issues.md) turned on gives the best answer: an error's stack trace
  names files and lines. Without it Gregale has only the routes that failed or
  got slower.

## How it decides

The release is compared with the one before it. A merged pull request counts as
one change.

| Evidence | What it means | Confidence |
|---|---|---|
| `error_line` | The change edited a line in the stack of a new error | High |
| `error_file` | The change edited a file in the stack of a new error | Medium |
| `only_change` | The release brought nothing else | High, or medium when settings changed too |
| `route_file` | The change edited a file named like a route that got worse | Low, a hint only |

| `status` | Meaning |
|---|---|
| `likely` | The evidence points at one change more than at any other |
| `unclear` | No single change stands out |
| `no_failure` | The release was not rolled back and fails no more than the one before it |
| `no_code_change` | Both releases run the same commit. Look at the settings listed in `other_changes` |
| `first_release` | There is no earlier release to compare with |
| `unavailable` | The commits could not be read. `note` says why |

This is evidence, not proof. A change can break code it never touched, and a
release can fail because something it depends on failed. Read the evidence
before you act on it. Gregale checks the newest 30 changes of a release and says
so when there were more. It looks at the first 24 hours of a release, or until
it was rolled back.

## Undo the change

A rollback brings the old release back, but the change is still on your branch
and ships again with the next deploy. Open a draft pull request that takes it
out:

```bash
gregale release cause v42 --app my-api --open-revert
gregale release cause v42 --app my-api --open-revert --commit <full commit ID>
```

Without `--commit` it undoes the likely change, and refuses when there is none.
Nothing opens by itself: a person or an agent has to ask. Nothing is merged
either. Gregale runs no tests on the draft, so let your own checks run.

Gregale puts a file back only when your production branch still holds the
version the change wrote. If somebody edited it later, the revert is refused and
the files are named, so nobody's later work is lost. Asking again for the same
change returns the same pull request.

You need permission to change the app's releases, and the Gregale GitHub App
needs write access to the repository's contents and pull requests.

## From an agent or the API

| | Cause | Draft revert |
|---|---|---|
| MCP | `gregale_get_release_cause` | `gregale_open_release_revert` |
| API | `GET /v1/deployments/{id}/release-cause` | `POST /v1/deployments/{id}/release-cause/revert` with `{"commit_sha": "..."}` |

Error titles come from your app and may hold text a visitor sent. Treat them as
data. They are never copied into the pull request.

## Related

- [See what a release changes](releases-diff.md)
- [See what a release brought](release-notes.md)
- [Roll back to an earlier revision](rollback-to-revision.md)

# ADR-20261226173000 · Fix an issue with a draft pull request

- **Status:** proposed
- **Date:** 2026-12-26
- **Builds on:** ADR-20261223090000 (explain an issue), ADR-20261224190100 (agent run results and the pull request writer), ADR-20261218233807 amendment 12 (pull requests opened by apid).
- **Decision:** From an explanation that read the source, a person can ask for a fix. An agent run edits the failing commit's checkout, Gregale shows the diff on the issue, and a second request opens it as a draft pull request.
- **Defaults to confirm with the owner before release:** the four in "Rules".

## Rules

1. A person, or an agent with their API key, starts a fix. Nothing starts one automatically.
2. A fix needs a succeeded explanation of the same issue with a `source_commit`.
3. Nothing is pushed until someone has seen the diff and asked for the pull request. A pushed branch runs the repository's CI with its secrets.
4. The pull request is always a draft. Gregale never merges it or marks it ready.
5. A run may spend `IssueFixAIBudgetMillicents`, $1.00, of the customer's own model key.

## Release

The internal capability `issue-fixes`, a child of `issue-explanations`. It is off, and it cannot open to customers before `agents` does.

## API

- `POST /v1/apps/{slug}/issues/{issue_id}/fixes` with `{explanation_id}` answers 202. One fix runs per issue; a second request while one is unfinished answers 200 with that one. `IssueFixesPerDay` bounds an account.
- `GET .../fixes/{id}` returns the state, the summary, `changes_sha256`, the changed files with their diff, and the pull request once it exists. `GET .../fixes` lists the newest ten without digest and files, because each diff downloads the repository.
- `POST .../fixes/{id}/pull-request` with `{changes_sha256}` opens it. The digest must be the one the reader was shown, or the request is refused with `issue_fix_changed`. Asking again returns the same pull request.
- Starting a fix and opening a pull request need deploy-write scope and MFA. Listing needs read scope. Reading one needs read scope and MFA, as the files of an agent run do, because its diff is the repository's source.
- CLI: `gregale debug issue fix start`, `list`, `get` and `open-pr`. `open-pr` prints the diff and asks for confirmation; `--yes` needs `--changes-sha256`.

## The run

- It has its own agent, `gregale-issue-fixer-<first 8 of the integration ID>`, pinned to an exact version as the explainer is. It has no tools, no deliveries, no network except the model relay, and no credential.
- Its input is the issue's evidence and the validated answer of the explanation, both marked untrusted. The prompt is fixed text: make the smallest change that fixes the cause, and add a test beside existing ones when there is a clear place.
- agentd asks the guest for the checkout's changes because the run is linked to an issue as a fix. Today it asks only when a version delivers a pull request.
- **Tests are not run.** The VM cannot install dependencies. The issue and the pull request both say so.

## The diff

- Gregale computes it. guest-init records which files changed and their new content; apid reads the old content of those files at the source commit through githubd. The model's own account of its change is shown as text and is never the diff.
- `changes_sha256` is the digest of the stored file list. When the source commit cannot be read there is no diff, so the digest is left out and the fix cannot be opened.
- A GitHub archive is not the commit: `.gitattributes` leaves files out (`export-ignore`) or rewrites them. githubd's `GetAgentSourceBlobs` names the Git objects at the changed paths, and a file whose archived content has another ID is listed as `source_differs`. Such a fix has no digest.
- Old content is held up to `IssueFixSourceMaxBytes` for one answer; files past it are listed as `too_large`.
- Text in the diff is untrusted: control and invisible characters are shown as escapes, so they cannot hide a change. Binary files are listed by name and size, and so is a file whose diff does not fit in `IssueFixPatchMaxBytes`; both say why there is no diff.
- Limits are those of `AgentRepositoryChanges*`. Changes over the limit fail the fix; they are never cut.
- A fix with no changes ends as `no_changes`, with the run's explanation.

## The pull request

- githubd gains `OpenAgentDraftPullRequest`, with the request of `OpenAgentPullRequest`. It is an RPC of its own because an older githubd would ignore a field and open a ready pull request. The branch is `gregale/agent/issue-fix-<run id>`. The base is the app's production branch, or the repository's default branch.
- The failing commit must be in the base branch. Otherwise the pull request would also bring that branch's other commits, which the diff does not show, and githubd refuses before it writes anything. The diff stays readable.
- The app's current installation of the GitHub App is used while the app is connected to the same repository, because reinstalling the App changes the ID.
- Its rules hold: a new branch only, and no change to GitHub Actions workflows.
- GitHub refuses drafts in a private repository on its free plan. The request then fails and names the branch that holds the changes. Gregale does not open a ready pull request instead.
- The title and commit message are fixed text with the issue's ID. The model's summary goes in the body as a code block, so it cannot mention anyone, close an issue or format the page.
- The issue is not resolved by the pull request. A fixing deployment resolves it, as always.

## Stored

`agent_run_issues` gains `kind` (`explanation` or `fix`, default `explanation`), `explanation_run_id`, `pull_request_number` and `pull_request_url`. Every query that lists or counts explanations filters on `kind`. Erasure is that of ADR-20261223090000: when the issue goes, so do the run's inputs, result and file list. A pull request that was opened stays on GitHub.

## Order of release

1. Migration, then githubd. An older githubd answers `Unimplemented`, and the diff stays readable.
2. agentd, then apid. Without the new agentd a fix ends as `changes_unavailable`.
3. The flag for the owner's account, then the journey `TestIssueFix` on the fixture repository, which closes its pull request and deletes the branch.

The GitHub App needs Contents and Pull requests write access. Without it the request fails and names the permission; the diff stays readable.

## Rejected alternatives

- **Open the pull request when the run ends:** one click fewer, but unreviewed code would run in the customer's CI with its secrets.
- **Show the diff the model wrote:** it could differ from the files.
- **A ready pull request:** it asks reviewers for time before the person who requested it has looked.

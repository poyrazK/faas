# Coding agent for pull request reviews

This Gregale workflow runs a Node project's tests on a specific GitHub commit, asks a model to review a bounded diff and returns a draft. Publishing is off by default. The workflow accepts only a pull request number for a repository you configure.

## Try it offline

Use Node 24 or later in the generated project.

```sh
npm ci --ignore-scripts
npm test
npm run demo
```

The demo runs the Gregale workflow runner and Anthropic adapter with simulated network responses. It loses the first sandbox submission reply, retries with the same job key and produces a review for a shopping cart bug. After installation you can run it offline without credentials.

With an SDK that exports `sandboxTool`, the model can choose one extra check after the required tests pass. The demo picks `typecheck`. The workflow timeline shows the command, the verified job receipt and the agent's budget. SDK 0.1.5 uses the bundled sandbox job helper and a single model turn without optional checks.

## What the agent can do

The reviewer can request `lint` or `typecheck` on the same pinned commit. Each command installs dependencies and runs a fixed npm script. Edit the command list in `handler.js` to match the scripts your project provides. The model gets a job receipt with the exit status. It cannot choose the repository, change the network policy or supply shell arguments.

The agent has five minutes, two model turns and one optional job. The mandatory tests run before this budget starts. The publication decision has its own one-hour window. An unfinished response returns `incomplete_draft` with a stop reason and cannot be published.

## Run against a repository

You need sandbox access, a Gregale deployment supporting workflow-linked jobs, a connected GitHub repository and a model provider. The starter uses the native Node workflow method when available and includes the same implementation for SDK 0.1.5. The older SDK still needs the updated backend. Use an open pull request from the same repository. Forks are rejected. The job expects Node, npm, a lockfile and an `npm test` script. Adapt the fixed command in `handler.js` for other projects.

Deploy the functions project from this directory. The name below creates the app `reviewer-review` with the workflow `review`.

```sh
gregale deploy --name reviewer --dry-run
gregale deploy --name reviewer
```

Configure the app before starting a run. Supply these values through your normal secret manager or `gregale env set`. Keep secret files outside this project.

| Setting | Value |
| --- | --- |
| `REVIEW_REPOSITORY` | Exact GitHub `owner/name` including case |
| `REVIEW_GITHUB_TOKEN` | Token limited to this repository with pull request read access for drafts |
| `REVIEW_SANDBOX_KEY` | Gregale account key scoped to `sandboxes:write`. Repository checkout requires an account-wide grant |
| `REVIEW_MODEL` | Anthropic model ID allowed by your provider |
| `ANTHROPIC_API_KEY` | Provider key or configure the [Gregale AI gateway](https://gregale.dev/docs/ai-gateway) |

Start a run and use its ID to inspect the result.

```sh
gregale workflow run review --app reviewer-review --input '{"pull":7}'
gregale workflow status "$RUN_ID"
gregale workflow steps "$RUN_ID" --json
```

The workflow's journal contains code excerpts, model responses and the draft. Only use repositories whose code may be shared with the configured provider and workflow readers. The model receives no credentials. Each sandbox gets registry network access and runs untrusted project scripts without the workflow's API keys. The diff covers up to ten files and 2,000 patch characters per file. The draft flags partial coverage.

## Optional publication

Give the GitHub token pull request write permission and set `REVIEW_PUBLISH=1` before starting a **new** run. Limit workflow event permissions to trusted reviewers. Anyone allowed to read the draft and signal the run can authorize this comment.

While the run waits, inspect the `draft` step. Read the body, repository, PR, head, base and sandbox job ID. Copy its digest into the approval payload only after checking that exact draft.

```sh
gregale workflow steps "$RUN_ID" --json | jq 'select(.step_name == "draft") | .output'
gregale workflow events "$RUN_ID" review-decision --payload '{"approved":true,"digest":"REPLACE_WITH_DRAFT_DIGEST"}'
```

To decline, send `{"approved":false}` instead. A mismatch or an hour without approval prevents publication. Approval permits one [GitHub review comment](https://docs.github.com/en/rest/pulls/reviews#create-a-review-for-a-pull-request) pinned to the tested commit. This workflow never approves or merges a PR. The final revision check and GitHub write are separate calls. A concurrent update can make a comment outdated.

## Recovery and customization

- `checks_incomplete` includes a job ID. Read its logs with `gregale sandbox job logs JOB_ID`. The command timeout is 180 seconds. The workflow parks for a completion event for up to five minutes. It checks the job on wake or timeout and requests cancellation if the deadline passes while work is still active. If the parent stops, the sandbox worker initiates cleanup at its next claim, even if the workflow app never runs again. A cancellation request can take time to finish.
- `stale` means the PR changed. Start a fresh review. Incomplete model results stay unpublished.
- `requires_reconciliation` means delivery is uncertain or review history exceeded one page. Check GitHub for the draft marker before taking further action. The publisher checks for an existing comment on replay. GitHub writes have no exactly-once guarantee.
- Reuse `wf.sandboxJob('tests', checks)` in other workflows. Supply a connected repository and a full SHA or use a workspace snapshot. The helper returns a compact receipt. No webhook setup is required.

# Keep agents in your repository

Declare hosted agents in `gregale.yaml`, with each prompt in its own file. A
new version of an agent is reviewed in a pull request, goes live with your
app's production release, and goes back when you roll the release back.

Agents as code must be enabled for your account.

## Start from an example

```sh
gregale init --template pr-reviewer --path ./agents
```

This writes a pull request reviewer with two test cases and an agent that reads
a feed every week. Its `README.md` lists the few commands to deploy it.

## Declare an agent

```yaml
agents:
  - name: pr-triage
    harness: { preset: codex }        # or claude-code, opencode
    prompt: agents/pr-triage.md
    timeout: 20m
    models: { openai: main-openai }   # an AI integration of your account, by name
    budget_usd: "0.50"
    deliver: [{ type: github_comment, field: comment }]
    triggers:
      - github: pull_request
        repository: acme/shop
        actions: [opened, synchronize]
```

The prompt can use the run's input: `{{inputs.KEY}}` or `{{event.KEY}}`. The
file holds no secrets. Your model key stays in the AI integration.

Check the section and its prompt files, then deploy:

```sh
gregale agent validate
gregale deploy
```

An app owns the agents it declares, so the API refuses to change them. Runs use
the version of the app's live release. During a canary they stay on the old
version until the new release has all traffic.

If the repository has only agents, and no app to serve, add
`agents_only: true`. Nothing is built, and the app has no URL.

## Choose what an agent can reach

```yaml
    tools: { web_search: allow, gregale_browse: allow }
    web_search:
      provider: tavily
      integration: search-tavily      # holds the search key; its name starts so
    connections:
      - name: billing                 # your own MCP server
        integration: billing-mcp
        path: /mcp
        tools:
          - { name: lookup, read_only: true }
          - { name: refund }          # not read-only: each call waits for approval
      - name: tasks                   # a provider your customers sign in to
        provider: linear
        tools: [{ name: save_issue }]
    caller_tools:                     # your own code answers these
      - name: find_order
        description: Finds an order by its number.
        read_only: true
        timeout: 60s
        input_schema: { type: object, required: [id], properties: { id: { type: integer } } }
    private:                          # your internal apps and network, called directly
      apps:
        - { app: orders, trusted: true }
        - { app: reviews, read_only: true }
      connectors:
        - { connector: office, services: [orders-db], read_only: true }
    tool_rules:                       # decide by a call's arguments
      - { tool: billing__refund, when: [{ argument: amount, op: at_most, value: 50 }], mode: allow }
    tool_limits:                      # and bound what one run may do
      - { tool: billing__refund, calls: 5, sum: { argument: amount, max: 200 }, over: approve }
    sensitive: [billing__lookup]
    taint_mode: deny                  # refuse, not ask, after untrusted input
    record_content: true              # keep prompts and answers in the timeline
    keep_workspace: true              # keep the files, so a run can continue
    loop_limit: 20                    # stop a run stuck on the same tool calls
    checkpoints: true                 # and go back to any step; preset agents only
    memory: { model: gpt-5-mini }     # remember facts between runs; needs record_content
    scoring:                          # a model grades some of the finished runs
      model: gpt-5-mini
      sample: 10                      # percent of succeeded runs
      monthly_budget_usd: "5.00"
      criteria:
        - { name: accuracy, rubric: "Does the label match what the issue asks for?" }
```

A `caller_tools` entry needs no server: Gregale sends each call to your webhook and
waits for your answer ([how to answer](agent-run-tools.md#let-your-own-code-answer-a-tool)).

An app in `private` must also accept agents: `gregale app orders --agent-callers
production` ([what the agent may then do](agent-run-tools.md#call-your-internal-apps)).

[How rules and limits work](agent-run-tools.md#decide-by-a-calls-arguments).
`gregale agent rule check` tries them on past runs.

The agent sees only the connection tools you list. An integration is named, not
given by ID, and the deploy stops if the account has none or two of that name.
One for web search must be called `search-<provider>`, or start with
`search-<provider>-`.

## Try an agent before you deploy

```sh
gregale agent dev pr-triage --input '{"title":"Fix the cart"}'
```

This starts a temporary run on Gregale with your local prompt, settings and
files, and shows what the agent does. Files that Git ignores stay on your
machine. The run costs what any run costs. It makes no deliveries unless you
add `--deliver`.

To run on your own machine instead, use Docker and your own model key:

```sh
export OPENAI_API_KEY=...
gregale agent dev pr-triage --local
```

The agent works on a copy of your files. Gregale's tools, budgets and
deliveries are not available in a local run, and the container has network
access, which a run on Gregale does not.

Codex runs its commands in its own sandbox. Some Linux distributions, such as
Ubuntu 24.04, do not let a container start it, and the command then stops
before the run. Leave out `--local` there. An image of your own gets the
permissions this sandbox needs only if `run` starts `codex`; a script file that
starts it does not count. Do not install `bubblewrap` in that image: Codex then
uses it instead of its own, and it does not start in a container.

## Start runs with triggers

| Trigger | Starts a run |
|---|---|
| `schedule: "0 6 * * 1"` | on a cron schedule, in `timezone` (UTC by default) |
| `github: pull_request` | for the `actions` of a `repository`; not for forks, unless `forks: true` |
| `github: comment` | when someone writes `@gregale <agent> <request>` on a pull request of a `repository` |
| `github: issues` | for the `actions` of a `repository`'s issues: `opened`, `reopened`, `labeled` |
| `github: push` | for pushes to the `branches` of a `repository` |
| `webhook: crm-events` | for events of one of the app's inbound endpoints |
| `event: gregale.issues` | for events of one source of your account's event bus |

Only production releases have triggers. A pull request preview gets the new
version of the agent, but no trigger starts it.

### Give a run your code

```yaml
    triggers:
      - schedule: "0 3 * * *"
        checkout: acme/shop@main
```

The run gets the branch's newest commit, unpacked at `/input/repo`. The commit
is fixed when the run starts, so all runs of a [fan-out](#try-a-task-several-times)
work on the same code. With `deliver: [{ type: github_pull_request }]` the agent
opens its pull request against that branch.

`checkout` works with `schedule`, `webhook` and `event`. A `github` trigger
checks out the pull request itself. If the branch does not exist, the run fails
with `checkout_failed`.

### Choose which pull requests start a run

```yaml
      - github: pull_request
        repository: acme/shop
        actions: [opened, synchronize]
        branches: [main, "release/*"]     # the branch it will be merged into
        labels: [needs-review, security]
        authors: ["dependabot[bot]"]
        skip_drafts: true
```

Every list needs one value that matches. A pull request that does not match
starts nothing and costs nothing. `github: comment` takes the same fields.

- `*` works at the end of a branch name only.
- Labels and authors must be spelled as on GitHub.
- Adding a label starts nothing by itself. The labels count when one of the
  `actions` happens.

### Work on issues and pushes

```yaml
    deliver: [{ type: github_pull_request }, { type: github_comment, field: comment }]
    triggers:
      - github: issues
        repository: acme/shop
        actions: [labeled]
        labels: [agent]
```

This trigger starts the agent when someone adds the label `agent` to an
issue. The run gets the issue's title and text as inputs and the newest commit of
the default branch as `/input/repo`. Its comment goes to the issue.

- Anyone can open an issue on a public repository, and each run costs you money.
  So only issues opened by people with a role in the repository start a run.
  `outsiders: true` lets everyone's start one. A person with access who adds a
  label to an outsider's issue starts a run too. A label from an issue template or
  from an app does not.
- Use `opened` or `labeled`, not both. GitHub sends both for an issue that is
  opened with a label.
- With `labeled`, `labels` is matched against the label that was added.

```yaml
    triggers:
      - { github: push, repository: acme/shop, branches: [main] }
```

A push trigger must name its branches. The run gets the pushed commit, with
`repository`, `branch` and `head_sha` as inputs. A push has nothing to comment
on, so its agent cannot have a `github_comment` delivery. The same is true for
`event`. An issue has no code to review, so an agent on issues cannot have a
`github_review` or `github_check` delivery.

### Start on an event

```yaml
      - event: gregale.issues
        events: [issue.created, issue.regressed]
        checkout: acme/shop@main
      - event: shop.orders                # published by your own code
        events: [order.*]
        filter: { data: { total: { $gt: 1000 } } }
```

The run's inputs are `event_id`, `event_source`, `event_type` and `data`. Treat
`data` as text a stranger may have written.

| Source | For example |
|---|---|
| `gregale.issues` | a new error in your app |
| `gregale.deployments`, `gregale.builds` | a failed deploy or build |
| `gregale.alerts`, `gregale.budgets` | an alert that opened, a budget that is nearly used |
| `gregale.storage` | a file added to a bucket |
| `gregale.jobs`, `gregale.postgres`, `gregale.domains`, `gregale.secrets` | a finished job, a certificate that failed |
| `gregale.customers`, `gregale.product`, `gregale.analytics`, `gregale.email` | a customer who joins a cohort, a bounced email |

`filter` has the same rules as an [event subscription](events.md). Name one
source per trigger; `*` is refused there.

An agent or team that also delivers to a bucket needs a `$prefix` filter on `data.key`
that its own files do not match. Otherwise it would start itself again.

### Ask an agent in a comment

```yaml
    keep_workspace: true
    triggers:
      - { github: comment, repository: acme/shop }
```

Start a comment on an open pull request with the agent's name:

```text
@gregale pr-triage fix the second point too
```

- Only people who can push to the repository can ask. Other comments are
  ignored without an answer, and so is one that names no agent.
- The request is the run's prompt. It is also in `/input/event.json`, as
  `comment`.
- With `keep_workspace`, the agent goes on from its last finished run on that
  pull request: its files and, for a preset agent, its conversation. After a new
  commit, or a new version of the agent, it starts afresh.
- Add a `deliver` entry to get the answer on the pull request. A run that fails
  writes nothing there; read it with `gregale agent runs`.
- Editing a comment, or replying to a review comment on a line, starts nothing.
- Pull requests from forks need `forks: true`. An agent named `repair` cannot
  take comments.

An endpoint that starts an agent no longer delivers its events to the app.

## Try a task several times

```yaml
    fanout:
      variants: [codex, claude-code]  # or count: 3
      test: npm test                  # must exit 0
      budget_usd: "2"                 # for all runs together
```

Each run of the agent then tries the task once per variant and delivers only
the best result. See [Run a task several times](agent-run-tools.md#run-a-task-several-times).

### When a scheduled agent stops working

Gregale emails the account's verified address when a scheduled agent first
fails or misses a time, and again when it works. You do not have to set anything
up. The failures in between send nothing, and an agent sends at most one "it
stopped" email every 6 hours.

Only runs that a schedule started decide this. A run you cancel is not a
failure, but its time counts as missed when no later run succeeds. The email
names the schedule, the reason and the last success. It never contains a run's
input or output. Times while the account was suspended do not count as missed.

For an organization's app the email goes to the member who created the app, and
to the organization's owners and admins once that member has left it.

To be told about runs that something else started, or on Slack or PagerDuty,
create an [alert rule](alerts.md#hosted-agent-failures-loops-spend-scores-and-missed-schedules).

## Test a new version before it goes live

```yaml
    tests:
      - name: flags-missing-tests
        inputs: agents/tests/no-tests.json
        expect:
          - { pointer: /verdict, equals: needs_work }
```

A case passes when the run succeeds and its `result.json` matches every
check: `equals`, `contains` or `exists`. When a case fails, the release fails
and the live version stays. Use `advisory: true` to report a failure without
blocking the release.

A test run makes no deliveries. It can use tools that change something only if
the case lists them in `allow_tools`, a connection's tool as
`<connection>__<tool>`. Each case is a real run that you pay for,
and it runs once per version.

```sh
gregale agent test pr-triage          # run the cases now, without deploying
gregale agent tests <deployment-id>   # the cases a deployment ran, and their cost
```

A case can start from a commit: `checkout: acme/shop@<full commit SHA>`. Add
`pull_request: 12` to make it about a pull request of that repository: the run
gets the title, description and diff, as it does for a real one. The diff is the
one at that commit, also after new commits, a force push or a merge. Title and
description are read from GitHub when the case runs.

### Save a run as a test case

```sh
gregale agent capture pr-triage --run <run-id> --case missing-tests \
  --expect /verdict=needs_work
```

This writes the run's inputs to `agents/tests/pr-triage-missing-tests.json` and
adds the case to `gregale.yaml`, with the run's checkout and pull request. The
inputs are real data, so read the file before you commit it. A run that had its
own prompt or an agent context, or continued another run, cannot be saved. Nor
can a run about a pull request or issue without a checkout of its repository, or
a dev run without a checkout.

### Try other models and agents on your test cases

```sh
gregale agent export pr-triage --output ./tasks
harbor run -p ./tasks -a claude-code -m anthropic/claude-haiku-5-5
```

The first command writes each test case as a task for
[Harbor](https://www.harborframework.com), an open source tool that runs agents
on tasks and scores them. A task has the case's prompt, inputs and checkout. The
reward is 1 when `result.json` matches the result schema and every check of the
case, and 0 otherwise. The command needs no login, and the runs use your own
model key.

- A task with a checkout holds that code, so share it only with people who may
  read the repository. For a private repository, the command uses your own Git
  credentials.
- A task about a pull request holds its title, description and diff. The command
  reads them from GitHub with `GH_TOKEN`, `GITHUB_TOKEN` or your `gh` login. A
  public repository needs none of these.
- Gregale's tools and connections are not available in a task, and its container
  has network access. The command warns you when the agent uses such tools, or
  when the repository itself shows what a case expects.
- An agent with an image of its own cannot be exported.

Harbor builds the tasks with Docker on your machine. To build and run them on
Gregale, add `--env harbor_gregale:GregaleEnvironment --ek build=true`; see
[Harbor in the sandbox guide](sandbox-migration.md).

## Compare a new version with past runs

```sh
gregale agent replay pr-triage             # the last 3 finished runs
gregale agent replay pr-triage --last 10   # up to 20
gregale agent replay pr-triage --run <run-id>
```

Each past run starts again with your local version, from the same prompt, inputs,
checkout, and pull request or issue. The command shows how the state, time, model spend and
`result.json` changed. It fails if a run that had succeeded no longer does. A
changed result is not a failure, because a model does not answer the same way
twice; use a test case for what must hold.

Each replay is a real run that you pay for. It makes no deliveries, and can use
tools that change something only if you add `--allow-tool <tool>`. Web pages,
databases and connections answer with what they hold now, not at the time of
the past run. Dev runs and runs that continued another cannot be replayed.

## Roll out a new version gradually

```yaml
    rollout:
      share: 20                 # percent of runs the new version takes
      runs: 10                  # finished runs before it takes all, 5 to 100
      max_spend_increase: 50    # optional: percent more model spend per run
      max_score_drop: 10        # optional: points of 100 the grades may fall
```

Without `rollout`, a new version takes all runs when the app's release has all
traffic. With it, the version takes its share first, starting with the next
run, and the version before it takes the rest.

The agent goes back to the old version when at least two runs of the new one
failed, and a larger part of them than of the old version's last 50. With
`max_spend_increase`, it also goes back when a run of the new version costs
that much more on average, once both versions have 5 finished runs. You get an
email. The app's release stays live.

`max_score_drop` needs [`scoring`](agent-run-tools.md#let-a-model-grade-runs). While
the version rolls out, the model grades every run of both versions with the new
version's criteria, whatever `sample` says. The agent goes back when the average
of any criterion falls by more than that: with 10, from 0.80 to below 0.70. Both
versions need 5 graded runs since the rollout started. If the old version gets
too few of them, for example with a large `share`, or grading stops at its
budget or daily limit, scores do not decide. The model reads the steps between
only when both versions have `record_content`, so that it compares like with like.

```sh
gregale agent rollout get pr-triage        # compare both versions
gregale agent rollout promote pr-triage    # all runs to the new version now
gregale agent rollout rollback pr-triage   # all runs to the old version
```

- A version that went back stays back until you change the agent, or promote it.
- Rolling back the app gives the old version all runs at once.
- Triggers and their inputs are those of the new release from the start.
- A run that names a version gets that version, and does not count for the
  comparison. Nor does a run that continues another, or one of another
  environment. Of a conversation, only the first turn counts.
- If one version cannot take a run, for example because its timeout is over your
  plan's limit, the other version gets it.
- A run that failed for a reason outside the agent, such as a lost VM, does not
  count.
- An agent's first version, and a version that took all runs before, take all
  runs at once.

## Sell the agent

An `offer` block sells the agent to your [platform tenants](platform-tenants.md)
at a price you set. See [Sell an agent to your
customers](sell-agents.md#keep-the-offer-in-your-repository).

## Check the result

```yaml
    result_schema:
      type: object
      required: [verdict]
      properties:
        verdict: { enum: [ok, needs_work] }
```

The agent gets this JSON Schema as `/input/result_schema.json`. If its
`result.json` does not match, a preset agent is told why and gets one chance to
fix it, in the time and budget the run has left. A result that still does not
match fails the run with `result_schema_mismatch`.

## Check that the work was done

A run normally succeeds when the agent finishes. With `outcome_checks`, it
succeeds only when what it should have done is there. Outcome checks must be
enabled for your account.

```yaml
    outcome_checks:
      - name: invoices-written
        sql:
          database: main                # a managed Postgres database bound to the app
          query: SELECT 1 FROM invoices WHERE created_at >= $1 LIMIT 1
          params: ["{{run.started_at}}"]
          expect: { rows: 1 }           # or value: "42", or null: true
        within: 2m                      # how long the row may take; 1m by default
      - name: report-uploaded
        object: { bucket: reports, key: "daily/{{inputs.date}}.csv", min_bytes: 1 }
      - name: report-published
        http:
          path: "/api/reports/{{inputs.date}}"
          expect: { status: 200, json: { /state: published } }
```

| Check | Holds when |
|---|---|
| `sql` | A read-only query of a database bound to the app returns what `expect` says. |
| `object` | One of the app's production buckets holds the object, with at least `min_bytes`, written after the run started. `any_age: true` accepts an older one. |
| `http` | The app's live production deployment answers a GET, or a HEAD with `method: HEAD`, as `expect` says. Without `status`, any 2xx is right. `headers`, `body_contains` and `json` work as in [`gregale.verify.yaml`](verification-contracts.md). |

When the agent has finished, the run is `verifying`: Gregale tries each check
until it holds or `within` ends. Only then does it send the `deliver` entries.

- If a check does not hold, the run fails with `outcome_check_failed` and nothing
  is delivered. The agent is not started again. In a [gradual
  rollout](#roll-out-a-new-version-gradually) it counts as a failed run.
- If Gregale cannot reach the database, the bucket or the app, it tries for 15
  more minutes. The run then fails with `outcome_check_unavailable`.
- With `advisory: true` a check is reported but changes nothing. Start with that
  to try a new check.
- Checks can use values of the run: `{{run.id}}`, `{{run.started_at}}`,
  `{{inputs.KEY}}` and `{{result.KEY}}`. Put them in the `params` of a query, never
  in the query itself, in the `key` of an object or in the `path` of a request. In
  a key or path a value cannot contain `/`.
- Use `run.started_at` or `run.id` in `sql` and `http` checks, or what yesterday's
  run wrote passes them. The agent can read its ID from `GREGALE_RUN_ID`.
  `gregale agent validate` warns about checks that use neither.
- A query may take 5 seconds, and a request 35 seconds, with the time the app
  needs to wake. The request has no headers or secrets of yours and follows no
  redirect. It counts as a request.
- A request passes the app's cache, logins and IP or country rules. JWT, redirect,
  throttle and firewall rules, maintenance mode and undeclared routes still apply,
  and Gregale answers `/favicon.ico` and `/robots.txt` itself. A check that gets
  such an answer does not hold and says so, with the code `answered_by_rule`. Give
  it a path that these rules leave open.
- A check cannot look at a file that the run's own `bucket` delivery writes,
  because that happens after the checks. The delivery has its own receipt.

With `fanout`, only the winning candidate is checked, and `run.id` and
`run.started_at` are its own. If a check does not hold, no other candidate takes
its place. Use `run.id` in the query, not only `run.started_at`: candidates can
run at the same time, so a losing one's row could pass the check or break
`rows: 1`.

`agent dev`, tests, conversations, requests in pull request comments and versions
that are not live in production skip the checks. The run then shows `skipped`.

An app with `agents_only` has no database and no URL, so it can use only `object`
checks. An app with `visibility: internal` has no URL for an `http` check.

## Send the result to GitHub

| `deliver` type | `result.json` | What you get |
|---|---|---|
| `github_comment` | `comment`: text | One comment, updated by later runs |
| `github_review` | `review`: `{body, comments: [{path, line, body}]}` | A review with comments on the changed lines |
| `github_check` | `check`: `{conclusion, title, summary}` | A check: `success`, `failure` or `neutral` |
| `github_pull_request` | `pull_request`: `{title, body}` | A pull request with the files the agent changed |

Use `field` to read another key. Preset agents are told what to write.

- A review never approves or blocks. Use the check for that, and make it
  required in your branch protection. A run that fails writes no check, so a
  required one stays missing.
- A pull request goes to the branch of the pull request the run is about, or to
  the default branch. If the agent changed nothing, none is opened. Files that
  `.gitignore` names are left out.
- An agent cannot change `.github/workflows`, add to a pull request from a fork,
  or add to one that an agent opened. One run can change up to 300 files, 60 of
  them not text, and
  2 MiB.
- The Gregale GitHub App needs write access to pull requests, and to contents
  for `github_pull_request`. If it is missing, the delivery fails and says so.

**A pull request from an agent starts your CI on its branch, with your
repository's secrets, before anyone has read the change.** If people you do not
trust can start the agent, for example through an issue or a webhook, require
approval for CI or use `github_review` instead.

## What an agent can do in a repository

A run with a repository starts in it. The harness reads the project's own
instructions (`AGENTS.md`, or `CLAUDE.md` for Claude Code), and it can edit
files and run commands such as your tests. A run has no network access, so
tests that install packages or call a service fail.

In the prompt, name result files by their full path, such as
`/work/output/result.json`. Edits to the repository stay in the run's machine
and are deleted with it, unless the agent keeps its workspace or delivers a
`github_pull_request`.

A run about a pull request also gets:

- `/input/pull_request.json`: the title, description, base and head commits, and
  whether the diff is `complete`, `truncated` (over 1 MiB) or `too_large`.
  `checkout_matches` is false when the run's repository is at another commit
  than the diff.
- `/input/pull_request.diff`: what the pull request changes.

The files are missing when GitHub does not answer in time, so a prompt should
not depend on them.

A pull request can change those instructions and tests. Gregale treats what
the run then does as untrusted: see `sensitive` tools in
[agent run tools](agent-run-tools.md).

## Time and spend limits

Every run can read its ID and its limits from the environment:

| Variable | Value |
|---|---|
| `GREGALE_RUN_ID` | The run's ID |
| `GREGALE_RUN_TIMEOUT_SEC` | How long the run may take |
| `GREGALE_RUN_DEADLINE` | When it is stopped, in Unix seconds |
| `GREGALE_RUN_BUDGET_USD` | What its model calls may cost, when it can call a model |

With a preset harness and its own command, the prompt also ends with these
limits. If your prompt asks for a result early and updates to it, a run that is
stopped has something to show.

A run whose last model call did not fit its budget ends with
`budget_exhausted` and says what it spent. Start it again with a larger
`ai_budget_millicents`, which counts for that run only. If the agent keeps its
workspace, add `continue_from` and it
[goes on from where it stopped](agent-run-tools.md#continue-a-run).

Set `loop_limit` to also stop a run that is
[stuck on the same tool calls](agent-run-tools.md#runs-that-loop) before it
spends its budget.

## Run your own image

```yaml
    harness:
      build: ./agents/triage          # a folder with a Dockerfile
      run: [node, agent.mjs, "{prompt}"]
      models: { openai: OPENAI_BASE_URL }
```

Gregale builds the folder when its content changes. A release waits for the
image and fails with `agent_image_failed` if it cannot be built. The agent
runs as user 1000, reads `/input/prompt.txt` and `/input/event.json`, and
writes its answer to `/work/output/result.json`.

`models` names the variable your program reads the provider's address from.

### Use a preset with your own tools

Set `preset` and `build` together to run Codex, Claude Code or OpenCode in your
image. Use it when the agent needs a compiler, a package manager or another
version of a language:

```yaml
    harness:
      preset: claude-code
      build: ./agents/env
```

```dockerfile
FROM golang:1.26
RUN apt-get update && apt-get install -y --no-install-recommends git make
```

Do not install the harness: Gregale adds it, and keeps it up to date. Your
image's programs come first on `PATH`. The image must be x86-64 Linux with
`/bin/sh`, and Claude Code also needs `bash` or `zsh`. An Alpine image must be a
recent one: Claude Code and OpenCode do not start in Alpine 3.12. A run in an image without
them fails with `agent_image_unsupported` and says what is missing. Commands
that the agent runs do not see an `LD_PRELOAD` you set in the image with Claude
Code or OpenCode, nor an `LD_LIBRARY_PATH` with OpenCode.

This is off until it is released for your account: a deploy then answers
`agent_environments_unavailable`. `gregale agent dev --local` does not support
it yet; leave out `--local`.

An image is removed after 24 hours without use when no recent release needs
it. If you see `image_unavailable`, or a build failed, deploy again. Retrying
the old deployment does not build the image.

## Move an existing agent into the repository

```sh
gregale agent pull pr-triage              # writes gregale.yaml and the prompt file
gregale agent adopt pr-triage --app shop  # lets the app manage it
gregale deploy
```

Runs keep the current version until that deployment is live.

## What it costs

Every run is billed the same way, whether a trigger, `agent dev`,
`agent replay` or a test case started it:

- **Running time**, by the memory the run uses. It draws on your plan's included
  GB-hours first. See [the rate](plans.md#sandbox-running-time).
- **Model calls**, billed by your model provider. `budget_usd` limits them for
  each run.

A release runs the test cases of each agent it changes, once per version.

## Limits

| | Hobby | Pro | Scale |
|---|---|---|---|
| Agents in one `gregale.yaml` | 5 | 20 | 50 |
| Images kept per account | 10 | 50 | 200 |
| Files kept for `agent dev` | 1 GiB | 5 GiB | 10 GiB |
| Outcome checks of one agent | 3 | 10 | 20 |

Each agent can have 5 triggers and 10 test cases. A change to any part of the
agent's section, including a trigger or a test case, makes a new version.

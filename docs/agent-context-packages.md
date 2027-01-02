# Agent context packages

Keep the instructions and knowledge your agents read in one versioned
package. Gregale adds the short rules to every model call, lets the agent
look up the rest, and shows what each run read, what it cost and how it
ended. A new version can be compared, tried on part of the traffic and
rolled back without a deploy.

This guide takes an agent that runs its own loop from nothing to its first
run in the inspector. You need the `gregale` CLI, signed in, and an app with
an [AI gateway](ai-gateway.md) integration.

## 1. Make a package from what you have

In your repository:

```sh
gregale agent package init --name shop
```

It reads `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, Cursor, Claude and Copilot
rules, and skills folders, and writes a package to `agent-context/`. Your
own files are not changed and nothing is sent. It prints what it left out
and why. Add documents with `--docs docs`; it leaves out installed packages
such as `node_modules`.

A file that `CLAUDE.md` or another root file imports with `@path` comes along,
whatever its type. Packages hold no hidden files, so `.github/style.md` is kept
as `github/style.md`. Rules that name the files they are for go to `rules/`.
Instructions of a subdirectory apply to that part of the tree, so they go to
`knowledge/`. When two skills share a name, the first one found is
taken. Running `init` again with `--force` writes over the package and names
the files that were already there and that it did not write.

| Directory | What goes there | How the agent gets it |
|---|---|---|
| `instructions/` | Rules that always apply | In every model call |
| `rules/` | Rules for some tasks | In the calls they match |
| `knowledge/` | Facts, one topic per file | Read on demand |
| `examples/` | Worked examples | Read on demand |
| `skills/` | Agent Skills folders | Read on demand |

Keep `instructions/` short: you pay for it in every call.

### Rules for some tasks

A file in `rules/` says in its header when it applies:

```md
---
description: How we write SQL migrations
paths: ["migrations/**", "*.sql"]
words: [migration, schema change]
---
Never drop a column in the release that stops using it.
```

Gregale adds the rule to a call when one of these is true:

- the user's text or a tool call of the model names a file that matches
  `paths`. Cursor's `globs` and Copilot's `applyTo` work too. For a directory,
  write it with a slash: `docs/`, not `docs`. Start a path with `!` for files
  the rule is not for: `["src/**", "!src/gen/**"]`.
- the user's text has one of the `words`, whole and in any case.
- the package has [search by meaning](#6-search-by-meaning), and the rule is one
  of the texts closest to the first user message. Give the rule a
  `description` for that.

Every call gets one line for each rule, so the agent knows what exists and can
read a rule that was not added. What a tool returned does not count, because a
directory listing would add every rule. When a rule joins a conversation, the
provider reads the messages without its cache once.

With OpenAI's stored responses (`previous_response_id` or `conversation`), a
call holds only what is new. Send `X-Gregale-Context-Run` with those
calls: they then also get the rules their run got before. Without it, only the
new input decides.

`gregale agent context runs show` lists each added rule as an `inject` event. A
file in `rules/` without such a header is only read on demand, and `push` tells
you.

## 2. Push it

```sh
gregale agent package push agent-context
gregale agent package render shop     # the index an agent reads first
```

The first version goes live. Later versions are drafts until you run
`gregale agent package promote shop 2`, or push with `--live`. Files that
look like they hold a secret are refused.

## 3. Use it in your agent

Name the package and give each task its own run name. The model calls go
through the app's [AI integration](ai-gateway.md): set `AI_INTEGRATION_ID` to
its ID, not its name; `gregale add ai` prints it. Node:

```sh
npm install @gregale/sdk-node openai
```

```ts
import OpenAI from 'openai';
import { agentContext, aiGatewayURL } from '@gregale/sdk-node/preview';

const ctx = agentContext('shop@live', { run: `ticket-${ticket.id}` });
const client = new OpenAI({
  baseURL: `${aiGatewayURL({ integration: process.env.AI_INTEGRATION_ID })}/v1`,
  apiKey: 'unused',
  defaultHeaders: ctx.headers(),
});

const tools = ctx.tools();
const answer = await client.chat.completions.create({
  model: 'gpt-5-nano',
  messages,
  tools: tools.map((t) => ({
    type: 'function', function: { name: t.name, description: t.description, parameters: t.inputSchema },
  })),
});
for (const call of answer.choices[0].message.tool_calls ?? []) {
  const tool = tools.find((t) => t.name === call.function.name);
  if (tool) messages.push({ role: 'tool', tool_call_id: call.id, content: await tool.run(JSON.parse(call.function.arguments)) });
}

await ctx.outcome('success');
```

Python:

```python
import os

from openai import OpenAI
from gregale.preview import agent_context, ai_gateway_url

ctx = agent_context("shop@live", run=f"ticket-{ticket.id}")
client = OpenAI(
    base_url=ai_gateway_url(integration=os.environ["AI_INTEGRATION_ID"]) + "/v1",
    api_key="unused",
    default_headers=ctx.headers(),
)
tools = ctx.tools()
# ... your loop, offering each tool's name, description and input_schema, and calling its run ...
ctx.outcome("success")
```

- `headers()` makes the gateway add `instructions/` to the call and record
  the call under the run.
- `tools()` gives the agent four tools: read the index, read a file, search,
  and say what is missing. They call the Gregale API, so set
  `GREGALE_API_KEY` in the app. `headers()` does not need it.
- `outcome()` records `success`, `failure` or `abandoned`. Canaries need it
  to judge a version. Record it when the first model call fails too: the run
  is listed then, though no canary counts it.

To give an app the package without changing its code, bind it instead:

```sh
gregale agent context bind shop@live --app web --integration openai
```

## 4. See the run

```sh
gregale agent context runs list
gregale agent context runs show ticket-142
gregale agent context runs show ticket-142 --turn 2
```

You see each model call with its tokens, cached share and cost, which files
the agent read, which it never read or got injected, and what filled the
context window. Prompt text is not
stored.

When agents ask for something the package lacks, the question shows here.
Your answer becomes a draft version:

```sh
gregale agent context needs list
```

## 5. Keep it in your repository

Commit `agent-context/`, then let the package follow your branch:

```sh
gregale agent package git connect shop --repo acme/shop --path agent-context
```

- A push to the branch that changes the package stores a new version. It is
  a draft unless you connect with `--live`. A push that leaves the package
  as the last sync read it changes nothing, so a rollback stays in place.
- A pull request that changes the package gets one comment with the changed
  files and the token difference. The comment is updated on each push. Pull
  requests from forks get none, and no pull request ever stores a version.
  If the package was already broken before the pull request, there is no
  comment about it.
- `--branch` follows a branch other than `main`. `gregale agent package git
  status shop` shows the last sync, `sync` runs one now and `disconnect`
  stops following. The versions stay.
- If you remove the Gregale GitHub App or take the repository away from it,
  the status shows the sync as failed. Install the App again and connect it to
  your account, and the package follows the branch as before.

### Check pull requests

A comment says what changed. A check says whether agents still do the work.
Write a few tasks in a suite file:

```yaml
checkpoint: shop-agent        # a sandbox checkpoint with your agent installed
run: [./agent.sh]             # reads $GREGALE_TASK_PROMPT and $GREGALE_CONTEXT_DIR
trials: 3
max_success_rate_drop: 10     # points the success rate may drop
tasks:
  - name: dialog
    prompt: Add a delete button with a confirmation.
    check: [npm, test]
```

```sh
gregale agent package checks set shop --file suite.yaml --max-cost 5
```

Every push to a pull request that changes the package now runs the suite on
the package before and after the change. The result is a GitHub check with
both success rates, tokens and cost.

- `gregale agent package checks get shop` lists the checks. Add a
  check's ID to see its trials. `checks disable` turns them off.
- A new push that changes the package again cancels the check that runs. One
  that leaves the package as it was goes on with the running check, or gets
  the same result, without a new run.
- `--max-cost` is the model cost in USD that all checks of one pull request
  may use together (default 2). At the limit the check stops with a neutral
  result. Only model calls through the Gregale AI gateway are counted, so
  send the run key as in step 3. Sandbox time is billed as usual.
- An account can start 20 checks a day.
- A check that reaches no verdict is neutral and does not block merging. Pull
  requests that do not change the package get no check, so do not make it a
  required check on GitHub.
- The suite is the one you set, not a file of the pull request. Pull requests
  from forks get no check.
- On a public repository the check is public. It holds numbers only, no task
  names or output.

You can also skip step 1. Without `--path`, or for a directory with no
`context.yaml`, Gregale imports the repository's agent instructions as
`init` does. Then `AGENTS.md` stays the only copy.

This needs the Gregale GitHub App on the repository.

## 6. Search by meaning

An agent's search finds the words it asks for. "Money back" does not find a
page that only says "refund". Turn on search by meaning and it does:

```sh
gregale agent package semantic enable shop --integration <integration-id> --model text-embedding-3-small
gregale agent package semantic status shop
```

- It uses your own OpenAI or Gemini [AI integration](ai-gateway.md). The
  package's files and your agents' searches are sent to that provider. If the
  package has `rules/`, so is the start of each run's first message, without
  emails, card numbers and secrets. The
  calls count in the integration's spending and limits.
- Nothing changes in your agent. Its searches return keyword matches and
  matches by meaning together, best first. At most 10 come from meaning alone.
- Files are indexed once and again only when their text changes. Until a file
  is indexed, keywords still find it. If the provider does not answer a
  search within 2.5 seconds, keywords answer alone; the result's `mode` says
  which it was.
- Up to 4 MB of a version is indexed. Keywords search the rest.
- `gregale agent package semantic disable shop` goes back to keywords only.

## Agents Gregale runs

A [hosted agent](agent-run-tools.md) gets a package with one command and no
change to its prompt:

```sh
gregale agent context bind shop@live --agent pr-triage
```

Its runs show in the inspector as `agent-run:<run ID>`. Their outcome is
recorded when the run ends: a run that succeeded is a `success`, a cancelled
one is `abandoned`, and any other end is a `failure`. An outcome you record
yourself wins.

## See which files help

```sh
gregale agent package usage shop
gregale agent package usage shop --version 3 --days 7
```

For each file of the version you see how many runs had it, how many got it
injected or read it, the tokens it added to calls, and how often runs
succeeded with it and without it. Below that are the topics your agents asked
about and nobody answered. After 20 runs the report also points out:

- files that no run used. Remove them, or give them a title that says when
  they matter. For a file in `rules/`, check its `paths` and `words`;
- files that most runs read themselves. Pin them to save the extra step;
- large files that are sent with every call. Shorten them, or move the
  details to a file that is not pinned.

A rule for some tasks counts only in the runs it was added to.

Success rates count only runs that reported an outcome. A lower rate with a
file does not prove that the file is bad: agents may open it only for hard
tasks. Files read from a `/context` drive are not counted, so they can show as
unused.

## Improve it

```sh
gregale agent package diff shop --from 1 --to 2
gregale agent package canary set shop --version 2 --percent 10
gregale agent package rollback shop
```

A canary gives the new version to part of the runs. Gregale ends it when the
new version's runs succeed less often or cost more than the live version's.

When a run did something it should not, propose a correction. It becomes a
draft version, never a live one:

```sh
gregale agent package proposals create shop --run task-42 --correction 'Never use alert(); use Dialog.'
gregale agent package proposals submit shop <proposal id>
```

### Test every change on past failures

Save a few tests for a package. They run with the live version and with the
changed one, so you see whether a change fixes what went wrong and what it
breaks. A hosted agent already has tests: the
[test cases](agents-as-code.md) in its `gregale.yaml`.

```sh
gregale agent package tests set shop --agent pr-triage --auto --max-cost 2
```

With `--auto` the tests run on every suggested fix, every proposal and every
pull request that changes the package. Without it they run when you ask:
`gregale agent package tests run shop --proposal <proposal id>`.

To turn a run that failed into a test:

```sh
gregale agent package tests failures shop
```

It lists the failed runs with the command that saves each one. For a hosted
agent that is `gregale agent capture`, which adds a test case to
`gregale.yaml`. For your own agent, save a
[suite file](#check-pull-requests) once with `tests set shop --file suite.yaml`,
then add a task per failure. You write the prompt and the check:

```sh
gregale agent package tests add shop --run task-42 --task dialog \
  --prompt 'Add a delete button with a confirmation.' --check 'npm test'
```

- The result is shown with the proposal and before you promote it. It never
  blocks you.
- A test run of a hosted agent delivers nothing. It uses no tool that acts,
  unless the test case allows the tool. It passes only when the result is what
  the test case expects. Advisory test cases are left out.
- `--max-cost` is the model cost in USD one automatic run may use (default 2).
  A run that reaches it stops without a verdict. Only model calls through the
  Gregale AI gateway are counted. Sandbox and agent time is billed as usual.
- At most 20 automatic runs start in 24 hours. Pull request checks have a
  limit of their own.
- A package with its own pull request check keeps that check.
- `tests set shop --auto=false` turns automatic runs off and stops those that
  run. `tests rm shop` removes the tests.

### Let a model suggest corrections

```sh
gregale agent package suggest shop --integration <integration-id> --model <model>
```

The model reads the package's files, the notes of failed runs of the live
version and the questions nobody answered. It suggests up to three
corrections. You see what it reads and the highest cost first, and it starts
only when you say yes. The calls run on your own
[AI integration](ai-gateway.md) and count in its spending and limits.

Each suggestion is a proposal like one you write yourself, and it is tested on
past calls when it changes a file that is sent with calls. Nothing goes live
until you promote it.

- Give failed runs a reason, or the model has nothing to learn from:
  `gregale agent context outcome set ticket-142 failure --note 'used alert()'`.
- The test needs captured calls. Turn on content capture for the integration
  your agents call.
- After you accept one suggestion, the others are based on an old version. Draft
  one again with `gregale agent package proposals redraft shop <proposal id>`.

### Send a proposal to your repository

If the package follows a branch, `submit` puts the change into your
repository's own files and opens a pull request to that branch. Review and
merge it as any other; the merge stores the version. Asking again returns
the same pull request. Answers to your agents' open questions
(`gregale agent context needs respond`) are proposals too.

- The Gregale GitHub App needs write access to Contents and Pull requests.
- If a file changed on the branch since the proposal was drafted, nothing is
  opened. If an earlier proposal changed it, merge that one's pull request
  first. Otherwise promote the version synced from the branch. Then draft a
  new proposal.
- Without a `context.yaml`, a new instruction is added to the end of your main
  agent file (`AGENTS.md`, or `CLAUDE.md` if there is none). A new file
  outside `instructions/` is refused, because the import would not find it.
  Copies of one file, such as an equal `AGENTS.md` and `CLAUDE.md`, change
  together.
- To stop, close the pull request and discard the proposal.

## Limits

A package holds text files only. `instructions/` and other pinned files can
be at most 128 KB together when they are added to calls. A version has at most
100 rules of 32 KB each and 256 KB together, and a call gets at most 64 KB of
them. Package counts,
sizes and how long runs are kept depend on your plan.

If the package cannot be added to a call that names it with `headers()`, the
call is refused with the reason. A bound app or agent never fails for that:
its call goes out without the package.

# Agents in your repository

Two hosted agents, declared in `gregale.yaml`, with their prompts in `agents/`:

- `pr-reviewer` reviews a change and answers `ok` or `needs_work`. Two test
  cases check it before a new version goes live.
- `weekly-news` reads a web page every Monday and reports what is new.

Agents as code must be enabled for your account, and hosted agents need the
Hobby plan or above.

## Set up and deploy

Check the files, reserve the app, and give the account a model key. The
integration's name must match `models` in `gregale.yaml`:

```sh
gregale agent validate
gregale deploy --create-only --name <slug>
OPENAI_API_KEY=sk-... gregale add ai --app <slug> --provider openai --name openai --no-env
gregale deploy --name <slug>
```

The deploy runs the test cases first. Each one is a real run that you pay for.
To see them:

```sh
gregale agent tests <deployment-id>
```

## Change an agent

Edit `agents/pr-reviewer.md`, then try it without deploying:

```sh
gregale agent dev pr-reviewer --input @agents/tests/bug.json   # one run, live
gregale agent test pr-reviewer                                 # the test cases
gregale agent replay pr-reviewer                               # past runs again
```

`gregale deploy` releases the new version. If a test case fails, the version
that is live stays.

When a run goes wrong, keep it as a test case:

```sh
gregale agent capture pr-reviewer --run <run-id> --case <name> --expect /verdict=ok
```

## Review pull requests

Install the Gregale GitHub App on your repository. Then remove the `#` signs in
front of `deliver` and `triggers` in `gregale.yaml`, put your repository's name
there, and deploy. The agent comments on each pull request, and updates its
comment after new commits.

## Before you rely on it

- `budget_usd` limits what one run's model calls may cost, not how many runs
  start.
- To give a new version only some of the runs first, add
  `rollout: { share: 20, runs: 10 }` to an agent.
- For Claude, use `harness: { preset: claude-code }` and
  `models: { anthropic: <integration name> }`.

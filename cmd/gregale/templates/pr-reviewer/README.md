# Agents in your repository

Two hosted agents, declared in `gregale.yaml`, with their prompts in `agents/`:

- `pr-reviewer` reviews a change and answers `ok` or `needs_work`. Two test
  cases check it before a new version goes live.
- `weekly-news` reads an RSS or Atom feed every Monday and reports what is new.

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

When a review is wrong, keep the change as a test case with the right verdict:

```sh
gregale agent capture pr-reviewer --run <run-id> --case <name> --expect /verdict=ok
```

To write a case for a change the agent has not reviewed, save its diff as the
`diff` field of a JSON file, like `agents/tests/bug.json`, and add a case with
the right verdict to `tests` in `gregale.yaml`:

```sh
gh pr diff <number> | jq -Rs '{diff: .}' > agents/tests/<name>.json
```

To run past pull requests again with your new prompt, use `gregale agent replay`.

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

# Test your agent before visitors see a change

Save the questions your visitors ask. Before you change your agent, let it
answer them with the new settings, and give visitors the change only if every
answer is right.

```bash
gregale agent checks create "Do you ship abroad?" --expect "Yes, to all of Europe"
gregale agent checks run --instructions-file agent.md --publish
```

Run these in the agent's directory, or name the agent with `--app`. You need
Hobby or a higher plan.

## Add questions

```bash
gregale agent checks create "What does shipping cost?" --expect "Free above 50 dollars, otherwise 5"
gregale agent checks list
gregale agent checks delete 2
```

`--expect` says in your words what a good answer has. The agent may word it
differently. Without `--expect`, the agent must answer the question and not say
that it does not know.

If your agent [saves questions](add-agent-to-site.md), add the ones it could
not answer:

```bash
gregale agent checks create --missed
```

An agent has at most 20 tests.

## Run them

```bash
gregale agent checks run
gregale agent checks run --model claude-haiku-5-5
```

A run takes the same flags as
[`gregale agent settings set`](web-agent-settings.md). Visitors keep the
settings they have. With `--publish`, they get the new ones once every test
passes. If somebody changes the settings during the run, nothing is published.

```text
pass  What does shipping cost?
FAIL  Do you ship abroad?
      expects: Yes, to all of Europe
      answer: We ship to many countries.
      why: It does not say that all of Europe is covered.

1 of 2 passed. The settings were not published; visitors get what they got before.
```

The command exits 1 when a test does not pass, so you can use it in CI. See the
last run again with `gregale agent checks get`.

## Good to know

- Your agent's own model answers and judges. It can judge wrongly, so read the
  answers of a new test once yourself.
- A question costs two or more model calls. They count toward the agent's daily
  spending cap.
- Tools marked `signedIn` or `approve` are not used. Your other tools in
  `tools.js` do run, so give a tool that changes something `approve: true`.
- You can start 20 runs an hour.
- `ERROR` means that the model did not answer, for example because the daily cap
  is reached. That is not a wrong answer.

If a run says that the agent was deployed before agents could be tested, update
it once:

```bash
gregale agent update
gregale deploy --rollout immediate
```

If Gregale deployed the agent itself, from your website's address, run
`gregale agent update --app NAME` instead. It has no files on your machine.

## Use the API

| Call | What it does |
|---|---|
| `GET /v1/apps/{app}/web-agent/tests` | The questions |
| `PUT /v1/apps/{app}/web-agent/tests` | Replaces them: `{"items": [{"question": "...", "expect": "..."}]}` |
| `POST /v1/apps/{app}/web-agent/test-runs` | Starts a run: `{"settings": {...}, "publish": true}` |
| `GET /v1/apps/{app}/web-agent/test-runs/{run}` | One run with every answer |
| `GET /v1/apps/{app}/web-agent/test-runs` | The last 30 runs |

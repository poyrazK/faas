# Have an agent test your previews

> **Preview.** Hobby, Pro and Scale. This feature can still change.

An agent opens the preview of a pull request in a real browser, uses your app
like a customer and reports what broke. It tells you which tasks worked, lists
each problem with the steps to see it again and a screenshot, and adds the
routes that answered 5xx while it was there. The report goes on the pull
request as one comment, which a later test replaces.

The agent uses your own AI integration, and its browser time counts as sandbox
usage. So each test costs what its model calls and up to 30 minutes of a
browser cost.

## Turn it on

You need an [AI integration](outbound-integrations.md) and an app whose pull requests
have previews.

```sh
gregale preview tester --app shop --integration INTEGRATION_ID --model MODEL \
  --task "Put a product in the cart and check out" \
  --task "Search for a product that does not exist"
```

Write each task as something a customer does. Without tasks, the agent
explores the two or three most important things and what the pull request
changed.

| Option | What it does |
|---|---|
| `--automatic pull-request` | Tests each pull request once, when its preview is ready. |
| `--automatic push` | Tests again after every push. |
| `--automatic off` | Tests only when you ask. This is the default. |
| `--max-steps 60` | The most steps the agent may take. |
| `--login NAME=GROUP/KEY` | A login from a [secret group](secret-groups.md) that the agent may type into the preview. Add `:totp` for the seed of a one-time code. |
| `--off` | Turns the tester off. |

Each call replaces the settings, so name all the options you want to keep.

## Test a pull request

```sh
gregale preview test --app shop --pr 42
```

The command waits for the result, and exits with 1 when the agent found
problems or could not finish. A request that answered 5xx during the test
counts as a problem, also when the agent did not notice it. Use `--no-wait` to go on at once, and `--task` to
give other tasks for this test only.

```sh
gregale preview test list --app shop --pr 42
gregale preview test get TEST_ID --app shop --save pictures
gregale preview test cancel TEST_ID --app shop
```

A pull request has one test at a time. A test always uses the newest release of
the preview. Reports are kept for 90 days, and the newest report of each pull
request stays. Screenshots are kept for 24 hours after the test, so save the
ones you need.

## Before you use it

- **Previews need their own data.** The agent fills in forms, creates accounts
  and submits data. If your previews use the production database, it writes
  there. Give previews [their own database](environment-branches.md) first.
- **Use test logins.** The agent never sees the value of a login, but the code
  in the pull request receives it. Do not use a real person's account.
- **The preview must be open.** The agent cannot pass a preview that asks for
  a Gregale sign-in or an access code.
- **Everyone who can read the repository can read the comment.** It quotes what
  the agent saw in the preview.
- **Check a problem before you fix it.** An AI model wrote the report. It can
  miss problems and it can be wrong.

The pull request's title, description and file names are given to the model, so
it knows what changed. They are marked as information and not as instructions,
but a pull request can still try to mislead the agent. Gregale gives the agent
no access to your account: it has a browser and the logins you named, which
work only on the preview.

## Use it from an agent

With the [Gregale MCP server](mcp.md), a coding agent can start a test with
`gregale_start_preview_test` and read the result with
`gregale_get_preview_test`.

## When a test does not finish

| You see | What it means |
|---|---|
| `preview_tester_off` | The app has no settings yet. Run `gregale preview tester`. |
| `preview_not_serving` | The pull request has no preview of this app that is ready. |
| `preview_test_active` | A test of this pull request still runs. Wait for it or cancel it. |
| "waiting to start" | Your account already runs as many browser runs as its plan allows. The test starts when one ends, or fails after 6 hours. |
| "the agent needed a person" | The preview asked for something only a person can do, such as a CAPTCHA. |

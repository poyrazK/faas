# Give a website a goal

A browser run hands Gregale a web page and a goal in words. Gregale opens a
browser, lets a model work the page until it has an answer, and closes the
browser. You do not write the agent loop or manage the browser session.

You need an Anthropic or OpenAI [AI gateway](ai-gateway.md) integration. The
provider bills the model calls to your key. The browser session counts as any
other [sandbox session](sandbox-beta.md) does.

## Start a run

```sh
gregale sandbox browser run https://shop.example.com \
  --goal "Find the cheapest blue mug and tell me its price" \
  --integration <integration-id> --model claude-sonnet-5-5
```

The command waits and prints the answer. `--no-wait` prints the queued run and
returns.

From the API, a run is queued at once:

```sh
curl -X POST https://api.gregale.dev/v1/browser-runs \
  -H "Authorization: Bearer $GREGALE_API_KEY" \
  -H "Idempotency-Key: mug-price-1" \
  -H "Content-Type: application/json" \
  -d '{"start_url": "https://shop.example.com", "goal": "Find the cheapest blue mug",
       "integration_id": "<integration-id>", "model": "claude-sonnet-5-5"}'
```

A retry with the same key and body returns the same run.

In TypeScript, with `@gregale/agents-sandbox`:

```ts
const run = await client.browserRuns.run({
  startUrl: 'https://shop.example.com',
  goal: 'Find the cheapest blue mug',
  integrationId, model: 'claude-sonnet-5-5',
  schema: { type: 'object', properties: { price: { type: 'number' } }, required: ['price'] },
});
console.log(run.data);
```

An agent on the Gregale MCP server uses `gregale_start_sandbox_browser_run`.

## Choose how the run works

| Option | What it does |
|---|---|
| `view` | `text` (default) gives the model the page's text and controls. `screenshots` gives it the picture, for a model with computer use. Use it for pages that are mostly images or canvas. |
| `schema` | Asks for JSON that matches a JSON Schema instead of text. |
| `max_steps` | Caps the model turns, 1 to 100 (default 40). |
| `confirm` | `ask` (default) has a person confirm a step that is hard to undo, such as placing an order. `never` lets the goal decide. |
| `browser_profile` | Starts signed in from a saved browser profile. |
| `credentials` | Logins the run may type but never sees. |
| `record` | Records the session. |
| `signed_requests` | Signs the browser's requests as Gregale's (paid plans). See [Sign the browser's requests](#sign-the-browsers-requests). |

A payment always goes to a person, whatever `confirm` says.

## Sign in without showing the password

Name a login from one of your [secret groups](secret-groups.md) and the
sites it belongs to:

```sh
gregale sandbox browser run https://shop.example.com/orders \
  --goal "Tell me when order 7341 arrives" \
  --type-credential shop-password=shop/PASSWORD@shop.example.com \
  --integration <integration-id> --model claude-sonnet-5-5
```

The model knows the name only. Gregale types the value into the field, and only
on a page of the sites you named. Add `:totp` when the value is the seed of a
one-time code. Put the user name in the goal.

For a sign-in you gave no login for, a code, a CAPTCHA or a payment, the run
waits as `waiting_for_person` and says how to open the browser. It goes on once
the person hands it back, and fails after 30 minutes without help.

## Follow a run

```sh
gregale sandbox browser runs get <sandbox-id> <run-id>
gregale sandbox browser runs cancel <sandbox-id> <run-id>
```

A run ends `succeeded`, `failed` or `cancelled`, and its session closes with
it. You can still read the run afterwards.

`succeeded` means the run ended with an answer. Whether it did what you asked
is `goal_reached`: `true`, `false` with the reason in `goal_problem`, or absent
when the model did not say. It is the model's own judgement, so check results
that matter. The CLI exits 1 when a run fails or did not reach its goal.

## Repeat a run without the model

A run that succeeded can be saved as a recipe. A recipe plays the saved steps
again, which is faster and calls the model only for the answer.

```sh
gregale sandbox browser recipes create mug-price <sandbox-id> <run-id> --input colour=blue
gregale sandbox browser run --recipe mug-price --input colour=red
```

Name each value that changes from run to run with `--input`, exactly as the
saved run typed or opened it. A run of the recipe then gives its own value for
each name.

- Only a run in the `text` view saves, and not one that missed its goal.
- The recipe has its own page, goal, schema and `confirm`, so leave them out.
- When a step no longer fits the page, the model takes over from there. The
  run's `recipe` says at which step and why.
- `--skip-answer` ends after the last step, with no model call. Nothing then
  checks the result.
- A recipe that signs in needs a `--type-credential` of the same name.

`recipes list`, `get` and `rm` manage them. `recipes create --replace` saves over
one.

## Run a list

A batch starts one run for each object of `--inputs`. The values fill a
recipe's inputs or, without a recipe, `{{name}}` in the goal and the page:

```sh
gregale sandbox browser batches create "https://shop.example.com/p/{{sku:path}}" \
  --goal "Read the price of {{sku}}" --inputs '[{"sku":"41"},{"sku":"77"}]' \
  --integration <integration-id> --model claude-sonnet-5-5
gregale sandbox browser batches get <batch-id>
```

In the page's address, write `{{name:path}}` in the path and `{{name:query}}`
after the `?`. They encode the value, so `AT&T` or `blue mug` stays one value.
A plain `{{name}}` goes in as it is, for a value that is a whole address.

`--inputs` also takes `@FILE`. Runs over your plan's active-run limit wait for
a place, up to a day. `batches cancel` ends the waiting and the active ones. A
finished batch is kept for 30 days.

## Run at set times

```sh
gregale sandbox browser schedules set morning-price --recipe mug-price --input colour=blue \
  --cron "0 9 * * 1-5" --timezone Europe/Istanbul
gregale sandbox browser batches list --schedule morning-price
```

A schedule runs at most 12 times an hour. It skips a time while its last run is
still active. `schedules list` shows the next run and why the last due one did
not start. `schedules set` with `--paused` stops it without deleting it.

Batches and schedules are stored, so their logins come from a secret group, not
from `--type-credential-value`. They need an API key or your own sign-in, and
stop when that key is revoked.

From the API, these are `/v1/browser-recipes`, `/v1/browser-run-batches` and
`/v1/browser-run-schedules`. In TypeScript, use `client.browserRuns.recipes`,
`.batches` and `.schedules`.

## Sign the browser's requests

Some sites turn automated browsers away but let known agents in. With
`--signed-requests` the browser signs its HTTPS requests to the page's own site
with Gregale's key (Web Bot Auth), so a site that checks can tell who is asking.
It proves the browser is Gregale's. It does not make a site accept it, and it
does not solve a CAPTCHA. When a signature cannot be made in time, the request
goes out unsigned.

## Limits

| Limit | Hobby | Pro | Scale |
|---|---:|---:|---:|
| Active runs per account, browsers and desktops together | 2 | 5 | 20 |
| Recipes | 10 | 50 | 200 |
| Schedules | 2 | 20 | 100 |
| Runs of batches waiting for a place | 50 | 500 | 2,000 |

A run waiting for a person counts as active. One run over the limit answers 429
`agent_limit`; wait for a run to end, or cancel one.

A page can try to steer the model. Give a run only the logins its goal needs,
and only for the sites they belong to.

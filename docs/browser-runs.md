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

## Limits

| Limit | Hobby | Pro | Scale |
|---|---:|---:|---:|
| Active runs per account, browsers and desktops together | 2 | 5 | 20 |

A run waiting for a person counts as active. One run over the limit answers 429
`agent_limit`; wait for a run to end, or cancel one.

A page can try to steer the model. Give a run only the logins its goal needs,
and only for the sites they belong to.

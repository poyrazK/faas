# Sell an agent to your customers

Offer a hosted agent at a price you set. Your customers start runs on a page
Gregale hosts or through an API, and each run's charge goes on their statement.
You send the invoice; Gregale takes no share and collects no payment.

You need an agent, and a [platform tenant](platform-tenants.md) for each
customer. Agent offers must be enabled for your account.

## 1. Offer the agent

Choose one way to price it:

| | Fixed price | Usage |
|---|---|---|
| The customer pays | The same for each run that succeeds | The run's model cost plus your markup, and its memory at your price |
| A run that fails | Free | Charged or free: you choose |
| Set it with | `--price` | `--compute-price`, `--ai-markup-basis-points`, `--failed-runs` |

```sh
# $2.50 for each run that succeeds
gregale agent offer set contract-review --title "Contract review" --price 2.50

# Or: model cost plus 20%, and $0.10 per GB-hour
gregale agent offer set contract-review --title "Contract review" \
  --compute-price 0.10 --ai-markup-basis-points 2000 --failed-runs free
```

A run that fails because of Gregale is always free. No run charges more than
the maximum the offer shows. If a fixed price is lower than what one run may
spend on models, the command warns you: raise the price or lower the agent's
`ai_budget_millicents`.

To change an offer, run `set` again with only what changes. Runs already
started keep their price.

## 2. Let customers start runs

Write a JSON Schema of what a customer sends. The page makes a form from it.
Customers never see your prompt, and can send nothing else.

```json
{
  "type": "object",
  "required": ["contract"],
  "additionalProperties": false,
  "properties": {
    "contract": { "type": "string", "title": "Contract text", "maxLength": 40000 }
  }
}
```

```sh
gregale agent offer set contract-review --input-schema inputs.schema.json --customer-start
```

Then add the agent to a tenant plan. Customers can start only the agents their
plan lists.

```sh
gregale agent offer plan set contract-review --plan team --included-runs 5 --max-runs-per-day 20
gregale api tenant plan set --id "$TENANT_ID" --plan team
```

The plan must be in USD. Included runs are free and start again each UTC month.

## 3. Open the customer's page

On your backend, after the customer signs in to your site, make a link and
redirect their browser to it:

```sh
gregale agent offer link create --tenant "$TENANT_ID" --allow run,approve --seller-name "Example"
```

The link works once, for 10 minutes, and opens a session of up to 8 hours.
Whoever opens it acts as that customer, so do not log it or send it to anyone
else. To end a customer's links and sessions, run `gregale agent offer link
revoke`.

The [`agent-seller-node` starter](../cmd/gregale/templates/agent-seller-node/README.md)
is a small site that does this.

To build your own page instead, give the customer a
[tenant token](platform-tenants.md) with the scopes it needs:

| Scope | Allows |
|---|---|
| `platform_tenant:agents:read` | See agents, runs, results and charges |
| `platform_tenant:agents:run` | Start runs, and cancel the ones it started |
| `platform_tenant:agents:approve` | Decide the tool calls you left to the customer |
| `platform_tenant:agents:keys` | Store its own model key |

```sh
curl -fsS -X POST https://api.gregale.dev/v1/platform-tenant-self/agents/contract-review/runs \
  -H "Authorization: Bearer $TENANT_TOKEN" -H 'Content-Type: application/json' \
  -d '{"inputs": {"contract": "..."}, "dedupe_key": "contract-42"}'
```

Your backend can also start a run for a customer: send `"tenant"` with
`POST /v1/agents/{agent}/runs`. It is charged the same way. The limits below
do not apply to it.

## 4. Limit what customers spend

Runs a customer starts may cost at most $50 a month in total. Change that for
every customer or for one, or pause new runs at once:

```sh
gregale agent offer limits set --monthly-spend 200
gregale agent offer limits set --tenant "$TENANT_ID" --monthly-spend 20
gregale agent offer limits set --starts paused
```

An unfinished run counts at its maximum. Customers can use at most half of
your account's concurrent runs, so they cannot block yours.

## 5. Bill the runs

```sh
gregale agent offer charge list --tenant "$TENANT_ID"
gregale api tenant statement draft --id "$TENANT_ID" --month 2026-12
```

A run is charged within minutes of finishing. The statement has one line for
each agent and price. To take a run off the bill, waive it:

```sh
gregale agent offer charge waive <run-id> --tenant "$TENANT_ID" --reason "Wrong contract"
```

If a finalized statement already bills the run, the customer gets the amount
as prepaid credit.

## 6. Check your margin

`gregale api tenant overview --id "$TENANT_ID"` shows, for each agent, what the
runs earned and what they cost you: model calls, including those of failed
runs, and memory at $0.05 per GB-hour. The memory cost is an estimate. It
counts memory your plan's included GB-hours cover.

## Use the customer's own model key

With `--model-key customer`, each customer stores its own OpenAI or Anthropic
API key and pays the provider itself. You charge only a fixed price, or memory.

```sh
gregale agent offer set contract-review --model-key customer
gregale agent offer link create --tenant "$TENANT_ID" --allow run,keys
```

Nobody can read a stored key, and your own key is never used instead. A
customer without a key cannot start a run.

## Good to know

- Agents on the `claude-code` preset cannot be sold yet.
- You are responsible for your model provider's terms, also for an image of
  your own.
- A customer's run counts as untrusted input, so tools marked `sensitive` wait
  for approval: see [agent run tools](agent-run-tools.md).
- A run for a customer cannot create AI batches.
- Suspending a customer stops its runs and ends its page sessions.

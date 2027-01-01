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

### Charge only for results that pass your checks

> Outcome checks are off until Gregale turns them on for your account.

If the agent has required [outcome checks](agents-as-code.md#check-that-the-work-was-done), a run
counts as succeeded only when they pass. So a fixed price is charged only for a
checked result. You choose what a run costs when a check fails:

| When a check fails | Fixed price | Usage pricing |
| --- | --- | --- |
| The run is free | The default | `--failed-checks free` |
| The customer pays what the run used | `--failed-checks charge`, with a usage price | `--failed-checks charge` |

Without `--failed-checks`, usage pricing treats a failed check like any other
failed run.

```sh
gregale agent offer set contract-review --price 2.50 --failed-checks charge \
  --compute-price 0.10 --ai-markup-basis-points 2000
```

Such a run never costs more than the fixed price. The customer sees the rule
before starting, and on each run whether the result passed. It does not see your
checks. If Gregale could not run a check, the run is free.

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

### Give free runs

```sh
gregale agent offer set contract-review --trial-runs 3
```

Each customer's first three runs cost nothing. They do not use the runs its
plan includes, and a run that fails does not use one up. To let people try the
agent before they pay, add it to your free plan too.

### Take files

```sh
gregale agent offer set contract-review --files required
```

The customer sends up to 10 files, 25 MB together, with a run. The agent finds
them in `/input/repo/files`, and Gregale adds their names to the prompt. Use
`--files optional` when a run can do without them. Files are deleted 24 hours
after their last use. A scheduled run cannot have files.

### Let customers chat

```sh
gregale agent offer set contract-review --chat
```

A customer can then hold a conversation with the agent on its page. **Each
message is one run**, with the same price, limits and approvals. To charge a
fixed price once for the whole conversation instead, say how many messages it
covers:

```sh
gregale agent offer set contract-review --chat --chat-pricing conversation --chat-messages-max 20
```

The customer pays with its first answer, and the later messages are free. After
20 messages it starts another conversation. A message that replaces the last one, to
change it or to ask again, counts like any other. A free or included run covers a
whole conversation too. You pay for the models and compute of every message, so
price for all of them. A conversation that is open keeps its price when you
change the offer.

Files go with
the first message and stay for the whole conversation. A conversation ends 30
days after its last message. Hosted conversations must be enabled for your
account.

### Work on the customer's own accounts

If the agent uses [connections](agent-run-tools.md), name the accounts and the
access it needs. Customers then sign in at GitHub, Slack or another provider on
their page, and cannot start the agent before they do:

```sh
gregale agent offer set contract-review --connect slack:chat:write
gregale agent offer link create --tenant "$TENANT_ID" --allow run,connect
```

Register your OAuth client for each provider first. A customer connects each
provider once, for all your agents.

### Keep the offer in your repository

If your agent is in [`gregale.yaml`](agents-as-code.md), put its offer there
too. A deploy checks it. Once the release is live, the offer changes with the
agent, and a rollback brings the old offer back:

```yaml
agents:
  - name: contract-review
    # harness, prompt, ...
    offer:
      title: Contract review
      price_usd: 2.50
      customer_start: true
      trial_runs: 3
      files: required
      chat: true
      chat_pricing: conversation # or message, the default
      chat_messages_max: 20
      chat_person: true # let a person take over a chat
      input_schema:
        type: object
        additionalProperties: false
        properties:
          focus: { type: string, title: What to look for }
```

For usage pricing, replace `price_usd`:

```yaml
      usage:
        compute_usd_per_gb_hour: 0.10
        ai_markup_percent: 20
        charge_failed_runs: false
```

`gregale agent offer set` cannot change such an offer. A release without the
block withdraws the offer. To charge for failed checks, add
`charge_failed_checks: true` to `usage`, or next to `price_usd`:

```yaml
      price_usd: 2.50
      failed_checks:
        compute_usd_per_gb_hour: 0.10
        ai_markup_percent: 20
```

Plans, limits and the page stay outside the file.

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

The next section has a page that needs no site or backend of your own.

### Let strangers sign up

Open one public page for all your agents. People see what each agent does and
costs, sign in with a link we email them, and use their free runs at once:

```sh
gregale agent offer page set --public-name example --signup-plan starter
```

The command prints the page's address. The page lists every agent of the
sign-up plan that customers can start; add `#agent=contract-review` to the
address to open one. The plan must be in USD and have no monthly fee or minimum.

**Free runs come first, then a card.** A new customer starts with the agent's
free runs (`trial_runs`). Before any other run that can be charged, and before
runs its plan includes, it saves a card on the page:

- With your live [Stripe account connected](api-monetization.md#send-statements-to-stripe-paddle-or-lago), the card
  is saved in your Stripe, and the customer's statements can be billed to it.
- Without Stripe, approve each customer yourself:

```sh
gregale agent offer signup list --standing trial
gregale agent offer signup approve <tenant-id>
gregale agent offer signup hold <tenant-id>     # back to free runs only
```

A saved card puts the Stripe customer in the tenant's `external_ref`. If you
gave the tenant a reference of your own, the page offers no card: approve that
customer instead. If you connect another Stripe account, customers must save
their card again.

You pay for the models of free runs, so the page takes at most 50 new
customers a day. Change it with `--signups-per-day`. One mailbox is one
customer: after `ada@example.com` signed up, `ada+test@example.com` cannot. The
sign-up plan cannot get a monthly fee while the page uses it. To stop
sign-ups, use `--public-name none`; customers you have can still sign in.

People can also sign in with your [Gregale Auth](application-auth.md) app:

```sh
gregale agent offer page set --auth-app shop-auth
gregale auth config shop-auth --redirect-urls "<the page's address>"
```

`--redirect-urls` replaces the list, so include the URLs you already have. The
page accepts only email addresses your Auth app confirmed, and nobody who
signs in through an organization's SSO. The app must have `--autoconfirm off`.
If it was ever on, anyone may have registered with someone else's address:
delete those users first.

### Put the agents on your own site

One script tag adds a button to your site that opens your agents: chat, forms,
files and results. Saving a card, bills, disputes and schedules open the full
page in a new tab.

```sh
gregale agent offer widget set --site https://www.example.com
```

`--site` takes the origin of your site; repeat it for up to 10. The command
prints the script tag to paste into your pages:

```html
<script src="https://api.gregale.dev/v1/customer-agents/widget.js" data-widget="wgt_..." defer></script>
```

Add `data-agent="contract-review"` to show one agent, and `data-label` or
`data-color` to change the button. If your site sends a content security
policy, allow the script's origin in `script-src` and `frame-src`.

Your visitors sign in in two ways:

- **Your site says who they are.** On your backend, make a one-time link for
  the signed-in customer, as in [step 3](#3-open-the-customers-page), and hand
  it to the widget. The widget asks again on each page load:

  ```html
  <script>
    (window.gregaleAgents ||= []).push((agents) => {
      agents.user(() => fetch("/agents-link").then((r) => r.text()));
    });
  </script>
  ```

  `/agents-link` is a route of your own that answers with the link as text.
  Check your own session there: whoever gets the link acts as that customer.
  When the customer signs out of your site, call `agents.user(null)`.
- **By email.** With a [public page](#let-strangers-sign-up), anyone else can
  ask for a sign-in link in the widget. It opens the page of your site they
  were on, and signs them up like the public page does.

To let visitors try an agent before they give an email address, allow each of
them 1 to 3 messages:

```sh
gregale agent offer widget set --visitor-messages 2 --visitor-messages-per-day 50
```

You pay for the models of these messages. The daily limit is for all visitors
together: 100 unless you change it, at most 1,000. To keep room for customers
who signed in, visitors must also sign in once visitors and customers together
have started a quarter of your plan's daily runs.

Visitors can only chat, and only with agents of the sign-up plan that need no
files, inputs, connections or customer's own model key, and that do not remember
their customers. A visitor's conversation is deleted a day after its last
message.

All visitors are one tenant in your tenant list, "Website visitors". Suspend it to
stop them at once.

To take the widget off every site, run `gregale agent offer widget delete`. The
script tag works again when you set sites.

### Let a person take over a chat

When the agent is stuck, somebody of yours can answer instead. Turn it on for
the agent, and name the people who answer:

```sh
gregale agent offer set contract-review --chat --chat-person
gregale agent offer inbox set --person ana@example.com=Ana --person ben@example.com=Ben
```

A customer then sees **Ask for a person** in the chat, and the agent can ask for
one itself. Everybody in the inbox gets an email with a link to the chat. They
need no Gregale account: the link signs them in to your inbox page,
`https://api.gregale.dev/v1/agent-inbox`, which shows your customers' chats and
nothing else. Customers read the name you gave, not the email address.

- **Until somebody joins**, the agent goes on answering at the normal price. A
  request ends after 24 hours.
- **After you join**, the agent is quiet. What you and the customer write costs
  the customer nothing and does not count toward its messages.
- **Hand the chat back** when you are done. The agent reads what was said before
  its next answer. It also takes the chat back when a customer's message has
  waited 30 minutes for you.

You can join any chat of such an agent, also one that nobody asked about. One
person has a chat at a time.

To answer from your own tools, use the `agent_chat.person_requested`
[webhook](webhooks.md) and these commands, or the API routes behind them:

```sh
gregale agent offer chat list
gregale agent offer chat show <chat-id>
gregale agent offer chat join <chat-id> --name Ana
gregale agent offer chat answer <chat-id> --message "It ships today."
gregale agent offer chat leave <chat-id>
```

`inbox set` replaces the list, and someone you leave out is signed out at once.
Customers who gave an email address get one when you first answer. Website
visitors read the answer only in the chat.

### Ratings

> Ratings are off until Gregale turns them on for your account.

After a run finishes, the page asks your customer whether the result was good,
with room for a comment. Read the answers, or find the runs that disappointed:

```sh
gregale agent offer rating list contract-review
gregale agent run list --score-below 0.5
```

`gregale agent stats` shows the average of each version as `customer_rating`. You
cannot change or delete a customer's rating.

To show strangers how many customers were happy with each agent, turn it on for
your public page:

```sh
gregale agent offer page set --show-ratings
```

An agent's number appears once 5 customers rated it in the last year. Only
customers who were charged for that agent count, each with its newest rating.
Comments are never public.

On a page of your own, send the rating with the customer's token:
`PUT /v1/platform-tenant-self/agent-runs/{id}/rating` with
`{"positive": true, "comment": "..."}`.

### Make the page yours

```sh
gregale agent offer page set --seller-name "Example" --accent-color "#1a73e8" \
  --logo logo.png --home-url https://example.com/agents
```

Customers go to the home URL when their session ends, so put your sign-in
there. To serve the page on your own domain, add a hostname only for it as a
[custom domain](domains.md) of one of your apps, verify it, then:

```sh
gregale agent offer page set --domain agents.example.com
```

The whole hostname then belongs to the page, and your app no longer answers on
it. New links use it at once; it works within a minute.

### Schedules and emails

A customer who can start runs can also schedule them, at most once an hour, and
ask for an email when a run finishes. The email says how the run ended and
links to the page; it never has the result. Gregale sends it in your name after
the customer confirms the address.

```sh
gregale agent offer schedule list --tenant "$TENANT_ID"
gregale agent offer schedule delete <schedule-id> --tenant "$TENANT_ID"
```

Scheduled runs count toward the customer's limits. A schedule pauses after
three starts in a row that were refused, or five failed runs in a row.

### Send events to other systems

[Account webhooks](webhooks.md) tell you when a customer's run finishes
(`agent_run.finished`), when a schedule pauses by itself
(`agent_schedule.paused`), when a customer reaches a daily or monthly
limit (`agent_customer_limit.reached`, once per period), when it disputes a
charge (`agent_charge.disputed`), and when a chat needs a person
(`agent_chat.person_requested`).

A customer can set one webhook of its own on the page. It gets the first three
events about itself, with the result of a run but nothing about your costs, and
your answer to a dispute. You
see it with the tenant's other webhooks and can delete it there. It does not
count toward your webhook limit.

### Build your own page

To build your own page instead, give the customer a
[tenant token](platform-tenants.md) with the scopes it needs:

| Scope | Allows |
|---|---|
| `platform_tenant:agents:read` | See agents, runs, results and charges |
| `platform_tenant:agents:run` | Start and schedule runs, send files and messages, set its webhook, and cancel the runs it started |
| `platform_tenant:agents:approve` | Decide the tool calls you left to the customer |
| `platform_tenant:agents:keys` | Store its own model key |

```sh
curl -fsS -X POST https://api.gregale.dev/v1/platform-tenant-self/agents/contract-review/runs \
  -H "Authorization: Bearer $TENANT_TOKEN" -H 'Content-Type: application/json' \
  -d '{"inputs": {"contract": "..."}, "dedupe_key": "contract-42"}'
```

To send files, upload them first and name the upload in `files_id`:

```sh
curl -fsS -X POST https://api.gregale.dev/v1/platform-tenant-self/agents/contract-review/files \
  -H "Authorization: Bearer $TENANT_TOKEN" -F file=@contract.pdf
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

### Answer disputes

A customer can dispute what a run cost, once, within 30 days, and says why. The
charge stays on the bill until you answer:

```sh
gregale agent offer dispute list
gregale agent offer dispute accept <run-id> --tenant "$TENANT_ID"
gregale agent offer dispute reject <run-id> --tenant "$TENANT_ID" --reply "The report covers all 12 pages"
```

Accepting waives the charge. The customer reads your reply on the run's page.
On a page of your own, open a dispute with the customer's token:
`POST /v1/platform-tenant-self/agent-runs/{id}/dispute` with `{"reason": "..."}`.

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

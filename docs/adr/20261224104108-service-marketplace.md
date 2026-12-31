# ADR-20261224104108 · Service marketplace: publishers sell routes, agents and MCP tools to other accounts

- **Status:** accepted (owner, 2026-12-24); internal only
- **Date:** 2026-12-24
- **Builds on:** ADR-20261218143724 §3 (agents in other accounts, paid
  skills), ADR-20261126175800 (MCP listing), ADR-20261123192254 (MCP per-tool
  billing), ADR-1505 (usage is durable before a billed response completes),
  ADR-215 (async routes)
- **Leaves open:** ADR-20261018212918 rejected collecting money for sellers.
  This ADR moves no real money, so that decision stands (§6)

## Context

A customer who needs one capability, such as summarizing documents at scale,
has to build and run it. Another customer may already run it on Gregale and
want to sell it.

Most of the selling side exists:

- **API monetization** identifies an app's consumers, prices requests, routes
  and app-reported units, and produces statements.
- **MCP listings** give one sold MCP server a public page.
- **Agents in other accounts** have a listing, an allowance with a monthly
  limit, and one charge per completed paid handoff.

Three things stop this from being a marketplace:

- **No shared catalog.** Each seller has a separate page, or none.
- **No shared account.** A buyer signs up with every seller and holds a key
  for each. Only agents can be called with the buyer's own Gregale account.
- **No shared bill.** Each seller invoices through its own payment provider.

Consumer billing also charges for any response the app itself returns,
including its own 4xx and 5xx (`pkg/gateway/consumer_usage_filter.go`). A
marketplace buyer should not pay for a failed call.

## Owner decisions (2026-12-24)

1. **What can be sold:** HTTP routes, hosted agents and MCP tools, all in the
   first internal version.
2. **Pricing:** a fixed price per successful call, or a price per unit the app
   reports. The publisher picks one per listing.
3. **Access:** Gregale's own accounts only.
4. **Legal and payment questions are out of scope.** The marketplace stays
   internal for months.

Everything below is this ADR's proposal.

## Decision

### 1. A listing sells one thing

A **listing** belongs to one app and has one kind:

| Kind | Sells | Success means |
|---|---|---|
| `route` | One method and path template, such as `POST /summarize` | The app answered 2xx and the response finished |
| `mcp` | Chosen tools of one MCP server | `tools/call` returned a result without `isError` |
| `agent` | One skill on the app's agent card | The handoff completed and passed the skill's output contract |

It holds:

- a publisher name and a service name, which form its address
  (`acme/doc-summary`);
- a title, summary, category and example input and output;
- the input schema: from the app's OpenAPI document, the MCP tool list or the
  agent card;
- one pricing model (§3);
- a data statement: what is stored, for how long, and which outside services
  receive it. This is required to publish.

Every change writes an immutable **revision**. A call records the revision it
was admitted under. A price rise reaches existing buyers 14 days after it is
published; a price cut applies at once. A new price that is a rise for any
current buyer waits for all of them.

An `agent` listing keeps its app and skill for good, because its buyers'
allowances name them; another skill is another listing. An app that serves one
route of another app (a route split) has no address of its own and cannot be
listed.

### 2. A buyer enables a service, then calls it with its own key

An owner or admin of the buying organization enables a listing and sets a
**monthly limit**. This creates a **subscription**. There is no default limit:
the buyer must choose one. The account that enables the service pays for it.
When that account leaves the organization, the service stops there until a
remaining owner or admin disables it and enables it again.

**Routes and MCP** are called through one host:

```
POST https://market.<apps domain>/acme/doc-summary
Authorization: Bearer <Gregale API key>
```

1. `gatewayd-internal` authenticates the Gregale key. It needs the new scope
   `market:call`. The scope grants nothing else, so a key placed in an app
   cannot manage the account.
2. It finds the live listing and the organization's subscription. If either is
   missing, the answer is the same `404 market_service_not_found`.
3. It reserves the call's highest possible price (§4).
4. It **removes the `Authorization` header**, then forwards to the publisher's
   route through the normal path: wake, limits and edge rules all apply. The
   publisher never sees the buyer's key.
5. It settles the reservation from the outcome.

Until a service is listed, the market host answers like any unknown name, so
nothing shows that the marketplace exists.

The market host lives in the gateway because apid is not on the request path.
The edge Worker sends reserved names to the control-plane node, so market
traffic enters there and not at the compute edge. That is enough for internal
use; give `market` the app edge before opening it to others.
`market` joins the reserved app names. Check that no production app holds the
name before slice 2 ships.

**What the publisher sees.** The app gets `X-Faas-Market-Subscription`, an ID
that is different for each service, so two publishers cannot match up a buyer.
It also gets `X-Faas-Market-Call`, one ID per call, which the buyer gets back
too. The gateway strips both from any request that did not come through the
market host. The buyer's account, organization and email are not sent.

Of the buyer's own headers only a fixed list passes: content type, encoding,
length and language, the `Accept` headers and `Idempotency-Key`. The key is
replaced by a digest that is different for each subscription, so two buyers
that send the same key never get each other's answers. In place of
the buyer's address the app sees a private IPv6 address that is stable for one
subscription, so per-address limits count each buyer on its own. An app that
allows only listed addresses or countries therefore refuses market calls.
Responses are never cached, for buyers or from the app's cache rules, and their
cookies are removed.

**Caller checks.** The market host has verified the buyer, so the app's own
`require_authn`, public-auth and consumer-key checks do not apply to a paid
call. Edge rules, such as a JWT rule, still do.

**Direct calls.** By default the listed route refuses requests that arrive on
the app's own hosts (`403 market_only_route`), so nobody can skip the price.
`allow_direct` opens it. A route rule or a route split of the listed app that
serves the route from another app changes neither. Gateways reload these routes every 10 seconds. A
suspended listing keeps its route closed.

**MCP.** The buyer points its MCP client at the service's address. The listing
names the tools it sells. Free: `initialize`, `ping`, notifications,
`tools/list` (shows only the sold tools), and answers to the server's
questions. Paid: `tools/call` on a sold tool. It is settled before the message
with the result goes out, so a result that never arrives is free, and a buyer
that hangs up after it is not. Refused, because each could hand out a paid
result later or unseen: GET streams (event IDs are removed too), tools run as
tasks, batches, resources and prompts. The app's own MCP policy is satisfied by
the market host's check. The app's endpoint stays open to its direct
customers. A streamed answer reports its units in the response header; a
trailer comes after the result and is too late. A result whose ID does not match
the call's is held back and free.

**Agents** keep their built path. The publisher first lists the agent for
other accounts, as today, and then sells one of its skills. Enabling the
service creates the organization's allowance, without a second approval, and
the buyer's agents call the agent with `gregale_handoff`. There is no second
way to call an agent, so the market host does not serve one.

- The handoff is the paid call and lends it its ID. Its price is reserved in
  the transaction that creates it, and its final state settles it: completed
  is charged, and declined, cancelled or expired is free.
- Another account's agent that has not enabled a sold skill is refused, and so
  is an outside A2A caller, which has no marketplace account to charge.
  Agents in the publisher's own organization keep using it for free.
- The price counts against the sender's mission budget.
- Disabling the service ends the allowance it created. Open handoffs are then
  cancelled and cost nothing.
- Unpublishing or suspending the service closes the skill to organizations that
  still have it enabled. It does not become free for them.
- Only a price per call for now. A price per unit needs a usage field on
  `gregale_complete_handoff`.

### 3. Pricing

Prices are USD, in integer millicents (100,000 is $1.00).

- **Per call.** One fixed price for each successful call. An `mcp` listing can
  set a price per tool.
- **Per unit.** A price for each unit the app reports, such as a page. Routes
  and MCP tools report it in the existing `Gregale-Usage` header or trailer.
  Agents have no such report yet, so an `agent` listing takes a price per call.

A per-unit listing must declare **`max_units_per_call`**. The gateway reserves
that amount before the call, and never charges above it. The buyer sees the
highest price of one call before enabling the service.

| Outcome | Charge |
|---|---|
| Success | The fixed price, or reported units × price |
| Success, but no units reported | Nothing; counted as `unmetered` on the publisher's page |
| The app returned an error | Nothing |
| Platform failure or gateway refusal | Nothing |
| The buyer disconnects after the app answered 2xx | Per call: the fixed price. Per unit: the units reported so far, or one unit if none |

The disconnect rule exists because a buyer could otherwise read a whole
streamed answer, hang up before the trailer and pay nothing.

The publisher pays for the compute and AI a failed call used. Its page shows
the failure rate and that cost.

### 4. The limit holds while calls run in parallel

Checking the limit after a call would let 1,000 parallel calls pass a limit
meant for one. Each call therefore reserves first:

- The buyer's prepaid balance is one row per account, with the same kind of
  reservation. A call needs room in both.
- One counter row per subscription and UTC month holds `reserved` and
  `charged`. Admission adds the highest price to `reserved` only if
  `reserved + charged + price ≤ limit`, in one statement. Over the limit, the
  answer is `402 market_limit_reached`.
- Settling moves the real amount to `charged` and releases the rest, in the
  same transaction as the ledger entries.
- The settlement is durable before the last response bytes are sent, as
  ADR-1505 does for consumer usage. If it cannot be stored, the response is
  aborted and nothing is charged.
- A reservation left by a dead gateway is released after two hours. Released
  calls are free, and so is a call that runs longer.

This adds two short transactions to each paid call. One buyer's calls serialize
on its counter and balance rows. Measured 2026-12-24 with
`TestOneBuyerLoad` on a busy laptop with a local Postgres 16 (synchronous
commit on), for one buyer:

| Parallel calls | Calls per second | Added p50 | Added p95 |
|---|---|---|---|
| 1 | 422 | 0.9 ms | 4.2 ms |
| 16 | 958 | 9.6 ms | 55 ms |
| 64 | 1,153 | 49 ms | 91 ms |

That is enough for internal use. Production adds a network round trip per
statement and has not been measured. If one buyer needs more, a gateway can
lease a block of budget instead of one call.

### 5. The ledger

`market_ledger_entries` is append-only: a trigger refuses edits and deletes.
Each movement of money is one row, and a database `CHECK` makes its amounts sum
to zero:

| Column | Amount for a $0.02 call at a 15% fee |
|---|---|
| Buyer balance | −2,000 |
| Publisher earnings | +1,700 |
| Gregale fee | +300 |
| Issued test credit | 0 |

- The fee is the hot setting `market_fee_basis_points`, copied into each
  revision. **15% is a placeholder, not a decision.** The fee is rounded down,
  so rounding favors the publisher.
- One call has at most one charge: the call ID is unique.
- A refund writes one reversing row. Nothing is edited or deleted, and the rows
  outlive the app, the listing and the subscription.
- A daily check compares calls, counters and ledger rows, and alerts on any
  difference.

**No double billing.** A market call writes zero units to the publisher's own
consumer usage. A market handoff writes a ledger charge instead of an
`agent_task_charges` row. The market revision's price replaces the card's
`price_cents` for that handoff.

### 6. Test money only

There is no checkout, payout or invoice.

- An operator grants test credit: `gregalectl accounts market-credit`.
- Every ledger row has `livemode`, and a database `CHECK` keeps it `false`.
  Test balances can therefore never become real money by a configuration
  change. Real money needs a migration and its own ADR.
- That ADR must choose the payment provider. Known so far: the policies of
  both Polar and Paddle exclude marketplaces, so today's billing provider
  cannot be reused.

Publishers still pay Gregale for their normal compute and AI use.

### 7. Catalog

- `GET /v1/market/services?q=&category=&kind=` and
  `GET /v1/market/services/{publisher}/{service}`.
- Each entry shows the price, the highest price of one call, success rate, p50
  and p95 latency over 30 days, and the data statement. Measurements appear
  after 100 calls.
- CLI: `gregale market search|get|enable|disable|call|calls|usage` for buyers,
  and `gregale market publisher|publish|unpublish|listings|calls --sales|earnings|refund`
  for publishers.
- Publishing a route makes one real call with the example input, through the
  app's own invocations. A failed example is not published, so an app with no
  live release is refused too. Publishing tools reads them from the app
  (amendment 3). Agent skills are checked by name only.
- The measurements are read from the calls on each search. A busy service will
  need a daily rollup.
- An operator can suspend a listing. `gregalectl accounts
  market-suspend` does it. New calls stop at once; running calls finish and
  settle.

### 8. Long work

A `route` listing whose route has an async edge rule (ADR-215) answers `202`.
The usual status URL needs the publisher's own account, so the buyer gets a
market one instead: `GET https://market.<apps domain>/calls/{call-id}`. Only
the buying organization can read it. The reservation stays open until the job
ends, and the job's final state decides the charge.

The gateway settles a finished job when the buyer reads the status, and a
sweep in apid settles the rest every minute. The reservation lasts until the
job's deadline plus one hour. The status shows the job's result only once it is
paid for, and only while Gregale keeps the job. A job whose answer is larger
than Gregale keeps (1 MB) fails and is free.

The gateway ties the job to its call before it stores the job, so even a job
that ends at once reports its units. That record, and not the job's headers,
makes a job a marketplace call. If the gateway dies in between, the buyer gets
an error, and a retry with the same idempotency key gets the job.

Async routes take JSON bodies only. A large document is passed as a signed URL
to the buyer's own storage. File upload is not in this version.

### 9. Release

- One platform flag, `service_marketplace`, account-level and off. Publisher
  and buyer must both be in it.
- Capability `service-marketplace`, maturity `internal`. While off, the routes
  do not exist, and the CLI commands and OpenAPI entries stay hidden.
- Turning the flag off refuses new calls. Open reservations still settle.
- New code goes in `pkg/market` (pricing and ledger rules),
  `pkg/apid/market` (owner and catalog API) and `pkg/gateway` (the market
  host). Limits go in `pkg/api/limits.go`.

## Slices

| # | Slice | Proves |
|---|---|---|
| 1 | Tables, revisions, ledger rules, test credit, flag | Rows sum to zero; a repeated settlement changes nothing |
| 2 | Market host, `market:call`, subscriptions, direct calls refused, routes with a per-call price | An account calls another account's route with its own key |
| 3 | Per-unit pricing, streaming, disconnects, load test | The limit holds under parallel calls |
| 4 | Async calls and the market status URL | A long document settles after its job ends |
| 5 | MCP tools and agents | All three kinds write the same ledger |
| 6 | Catalog, CLI, publisher earnings, refunds, daily check | A stranger to the code can find and use a service |
| 7 | A document summary service of our own, plus a journey from a second account | The whole flow on production |

Slices 2 to 4 are the core. Slice 5 reads MCP results in the gateway, which it
does not do today.

## Alternatives rejected

- **Only join up the existing listings.** Buyers would still need one sign-up,
  key and invoice per seller, which is the problem to solve.
- **Give each buyer a consumer key for the publisher's app.** It needs little
  new code, but a buyer would hold one key per service, and the publisher
  could read that key.
- **Charge from consumer statements at month end.** The limit could not be
  enforced during the month, and failed calls would be billed.
- **Proxy calls through apid.** It would put the control plane on the request
  path.
- **Run the publisher's code in the buyer's account.** It would expose the
  publisher's code and keys to the buyer.

## Consequences

- A publisher sells without building sign-up, keys or billing.
- A buyer needs one key, sees one balance, and has a limit for each service.
- Buyer data reaches another customer's app. The data statement is a promise
  by the publisher; Gregale does not verify it. That is acceptable between our
  own accounts, and must be settled before anyone else joins.
- A publisher can over-report units up to `max_units_per_call`. Buyers see
  units per call; nothing checks them.
- The publisher's request logs include market calls, with the buyer's stand-in
  address (§2).

## Open before anyone outside Gregale joins

1. Real payments, tax, refunds and payouts (§6).
2. Publisher identity checks, service review and abuse reports.
3. The fee.
4. Whether publishers may resell AI model output on their own provider keys;
   some providers restrict resale.

## Amendment 1 (2026-12-27): hosted agents find and call services

A hosted agent gets three tools: `gregale_market_search`,
`gregale_market_call` and `gregale_market_result`. A person still enables each
service and sets its monthly limit. The agent can only spend within it.

- **No key.** apid knows the agent's organization from its thread, so the agent
  holds no `market:call` key. Any hosted agent of the organization may call a
  service the organization enabled, as with handoffs to paid agents.
- **A paid call is a background job (§8).** apid reserves the highest price and
  queues the call on the publisher's app with the market headers. The gateway
  delivers it and settles it from the answer. apid still proxies nothing, and
  the limit, ledger and refunds are the ones other calls have. The job runs
  once, within 15 minutes.
- **A retried tool call pays once.** The call ID comes from the thread and the
  tool call's own ID. A retry waits for the job that is already stored, even if
  the listing changed since. If none was stored and none can be, the
  reservation is released.
- **Long calls and answers.** The tool waits 20 seconds. After that the agent
  reads the call with `gregale_market_result`, which also returns a long answer
  in parts. An input is at most a tool call's size, so a large document goes as
  a link.
- **Routes only.** Agent listings are called with `gregale_handoff`. MCP
  listings came later (amendment 3).
- **Edge rules do not apply.** As with other background jobs, the publisher's
  JWT rules, traffic splits and rate limits at the edge are not run.
- **Mission budgets.** A call from a mission's thread needs room for its highest
  price in the mission's budget. That price counts from the moment the call is
  admitted, so calls made in parallel cannot pass the budget together. Later
  the call counts as what it reserved or charged, even if the agent never read
  the answer.
- **Release.** The tools are listed once any service was ever listed, and refuse
  accounts outside the `service_marketplace` flag.

## Amendment 2 (2026-12-29): what a service earns after its costs

§3 promised publishers their failure rate and what failed calls cost.
`GET /v1/market/profit?month=YYYY-MM` and `gregale market profit` show each
service's sales, refunds, fee, costs and profit, and the cost of one sold unit
next to its price.

- **Money comes from the ledger**, so the services add up to the earnings
  report. A refund counts in the month it was made.
- **Gregale cost is a share.** The app is priced as in Customer 360
  (ADR-20261209093623 amendment 1), plan fee included. A service gets the part
  that its calls' running time has in all of the app's work. The app's other
  callers keep their part. A call's time runs from its reservation to its
  settlement, so a background call's wait in the queue counts too.
- **AI cost is exact with a tag.** An app that sends
  `X-Gregale-AI-Tags: market-service=<service>` with its model calls has them
  counted for that service. Otherwise the app's untagged AI spend is split by
  running time. The answer says which (`ai_basis`). Both example services send
  the tag. Tags are kept 31 days, so an older month is always split. A service
  that adds the tag during a month shows only the tagged spend for that month.
- **Model calls outside the AI gateway are not seen**, so a service with its
  own provider key shows too much profit.
- **Unknown costs are left out, never zero.** That is the case when the app is
  gone, when a cost cannot be read, and for a month that began more than 90
  days ago, whose AI spend is no longer kept.
- **An idle app's cost is on no service.** Without calls there is nothing to
  split by. The account's cost report still shows it.
- **Failed calls** get the part of the costs that their running time has in the
  service's. Calls the platform lost count in the costs, except expired ones,
  whose running time is not known.

## Amendment 3 (2026-12-30): hosted agents call MCP tools

`gregale_market_call` takes the name of a sold `tool` for an MCP service.
Amendment 1 holds for it too: no key, one background job, the same limit,
ledger, refunds and mission budget. The call reserves that tool's own price.

- **One request, no session.** The job is one `tools/call` request. A server
  that needs an MCP session first cannot be sold; Gregale's MCP hosting already
  asks for servers without one.
- **Publishing reads the tools.** It asks the app for `tools/list`, with the
  current protocol version and then the older one, and stores the version that
  worked and the sold tools' descriptions and input schemas (48 KiB together)
  in the revision. A sold tool that the server does not have stops the
  publication. An MCP listing therefore needs a live release to publish, which
  it did not before. A server that changes its tools or protocol has to be
  published again.
- **The agent sees one schema at a time.** `gregale_market_search` with a
  service lists its tools, and with a service and a tool returns that tool's
  schema and price. Schemas and tool names that do not fit one tool result
  come in parts. Catalog searches leave the definitions out.
- **The gateway reads the answer.** It takes the result out of the JSON or
  event-stream response before the job ends. A result with `isError`, a request
  for more input, a JSON-RPC error and a response without the call's ID fail
  the job, so they are free. The gateway keeps the answer of every failed paid
  job, of a route too, so the buyer reads why it failed.
- **A tool call is paid for only if the gateway reports its result.** A gateway
  of an older release completes the job without that report, so during a
  rollout such a call is free rather than charged for an error.
- **A redirect is not an answer.** A paid job, of a route too, that the app
  answers with 3xx fails and is free.
- **Older listings** have no definitions and take no agent calls until their
  publisher publishes them again. The market host serves them as before.

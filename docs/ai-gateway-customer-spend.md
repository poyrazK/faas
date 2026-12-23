# Track and cap AI spend per customer

If your app resells AI to its own customers, the [AI gateway](ai-gateway.md)
can count every call against the customer it serves, cap each customer's daily
tokens and cost, and bill the spend on with your markup.

If you resell to your own customers, name the customer a call serves with
`X-Gregale-AI-Customer: ref:<external-ref>` (or the tenant's UUID) and see AI
spend per customer. The Node, Python and Go SDKs fill the header in for you
when your app handles a signed-in customer's request: use `createGregaleFetch`
or `withAIGatewayHeaders` (Node), `GregaleReleaseTransport` (Python) or
`NewGregaleReleaseTransport` (Go) for the AI client's HTTP calls. A header you
set yourself wins.

```sh
gregale ai customers <id>
gregale ai customers <id> --customer ref:acme --date 2026-12-01
```

Cap what each customer can spend per UTC day, and give a paying customer more
than a trial one:

```sh
gregale ai policy <id> --customer-daily-tokens 500000 --customer-daily-cost 5
gregale ai customer-limits <id> --set ref:acme:tokens=2000000 --set ref:acme:cost=20
gregale ai customer-limits <id> --remove ref:acme
```

Or cap a whole tier at once: a [tenant plan](api-monetization.md#tenant-plans)
can set each of its customers' daily AI tokens and cost in every integration.
Editing the plan changes the limit for every customer on it at the next call:

```sh
gregale api tenant plan update --plan pro --ai-daily-tokens 2000000 --ai-daily-cost-millicents 2000000
```

For each kind, a customer's own limit on an integration wins. Otherwise its
plan's limit applies, and otherwise the integration's. At most 1,000
customers per integration have their own. A call for a customer that
reached a limit is refused before the provider with `429
outbound_ai_customer_limit`, whose body carries `limit`, `observed` (the
customer's settled use today) and `docs_url`; `Retry-After` points at the next
UTC midnight. When the limit came from the customer's tenant plan and a bigger
[self-serve plan](platform-tenants.md#let-downstream-customers-change-their-own-plan)
exists, the body also carries `upgrade_url`, a link where the customer picks
one. A call too large for what is left answers
`outbound_ai_reservation_exceeds_budget` instead: set a smaller `max_tokens`.
While the customer's calls in flight hold the rest of a limit, a call answers
`429 outbound_ai_customer_limit_held` with a short `Retry-After`: the limit is
not reached yet, and it frees as those calls settle. Batches count against the
customer they were created for until they settle, and their usage is the
customer's. Calls without the header are not limited per customer.

Each limit also publishes [platform events](events.md) on source `gregale.ai`:
`ai.customer_limit_threshold` when a customer's day first reaches 80% of a
limit, and `ai.customer_limit_reached` on its first refused call of the day.
Subscribe a workflow to email the customer or move them to a bigger plan.

The customer overview (`gregale api tenant overview`) shows the month's AI
spend per integration and app, and adds it to the customer's estimated cost
and margin (see [Platform tenants](platform-tenants.md)).

Bill the spend on: a USD tenant rate card with `ai_markup_basis_points`
(`--ai-markup-basis-points 2000` for cost plus 20%) adds an AI line per
integration and app to that customer's statements, in tokens, at your
provider cost with the markup. The customer's own usage endpoint shows their
tokens, never your cost. See
[Bill AI gateway use to the customer](platform-tenants.md#bill-ai-gateway-use-to-the-customer).

## Related

- [AI gateway](ai-gateway.md): set up an integration and its caps.
- [Tags, traces and quality](ai-gateway-usage-quality.md): cost by your own
  dimensions, such as feature or tier.
- [Platform tenants](platform-tenants.md): the customers calls are counted for.

# Product Control

Sell your app's features to your own customers: price each feature, put your
customers on plans, let them start the work and see what it costs, and bill
them each month through your own Stripe, Paddle or Lago. Gregale meters and
prices the work; it never collects money from your customers or calculates
tax, which your billing provider does.

Product Control is internal. It is available only to accounts the
`product_control` platform flag is on for; for any other account its commands
and pages answer 404. The operator runbook,
[Gregale Product Control](ops/product-control.md), has every detail behind this
guide.

## How it fits together

| You have | Product Control makes it |
| --- | --- |
| An [Operation](operations.md) in your app, such as `export` | A **feature** your customers can start |
| Prices and monthly limits | **Plans** in a versioned **catalog** |
| A [platform tenant](platform-tenants.md) per customer | A **customer** assigned to one plan |
| A successful run | One priced **receipt**: failed, cancelled and unverified runs cost nothing |
| A closed month of receipts | A **statement**, which you invoice, and **credit notes** |

Your feature needs Operations first: declare the Operation in your app's
manifest and deploy it as [Operations](operations.md) describes. Product Control
follows the named Operation to whichever deployment serves all of the
environment's traffic, so a normal code deploy needs no catalog change.

## 1. Publish a catalog

```sh
gregale product init --operation export --env default --file product.json
gregale product validate --file product.json
gregale product apply --app exports --file product.json
gregale product inspect --app exports
```

`init` writes a starter catalog: one `export` feature on a `starter` plan with
100 starts a month at €0.25 (25,000 millicents) per successful run. Edit it
before you apply it. Prices are integer millicents: 100,000 millicents is one
unit of the catalog's currency, which can't change once the app has history.

A plan grant can also include free starts before its price applies, and a plan
can charge a monthly fee and offer a free trial:

```json
"pro": {
  "label": "Pro",
  "monthly_fee_millicents": 2900000,
  "features": {"export": {"included_starts": 100, "unit_price_millicents": 20000, "monthly_starts": 1000}}
}
```

A feature can also charge for the work each run did, such as rows exported.
Name the unit and the field of your Operation's result that reports it, and
give each plan a price per unit, the units it includes and a monthly ceiling:

```json
"features": {"export": {"label": "Export", "operation": {"name": "export", "scope": "default"}, "usage": {"unit": "row", "result_field": "rows"}}},
"plans": {"pro": {"label": "Pro", "features": {"export": {"monthly_starts": 1000, "unit_price_millicents": 1000, "usage_price_millicents": 10, "included_units": 10000, "monthly_units": 1000000}}}}
```

Your customer then starts each run with `--max-units`, the most they will pay
for, and is billed what the run's result reports, never more than that. A
result that doesn't report the field bills no units, and the run's receipt says
so. Each start reserves its maximum against `monthly_units` until it settles.

Every `apply` publishes a new catalog revision. Customers stay on the revision
they were assigned until you assign them again, so a price change never reaches
an existing customer by surprise.

## 2. Assign customers

```sh
gregale product customers assign --app exports --tenant TENANT_UUID --plan starter
gregale product customers list --app exports
```

Add `--revision HASH` to pin an earlier catalog revision and `--suspended` to
pause new work while keeping the plan. To let your customers sign in to a
hosted portal, connect an [Application Auth](application-auth.md) app with
`init --auth-app` and assign each customer with `--auth-org`.

## 3. Your customers start the work

A customer confirms the price, then starts the feature with a key that stays
the same for retries of the same work:

```sh
gregale product quote --app exports --feature export --json
gregale product start --app exports --feature export --input request.json \
  --key export-2026-10-15 --quote QUOTE_HASH
gregale product usage --app exports --self
```

These run with the customer's platform-tenant token, or from the portal. The
quote binds the price: if it changed since the customer read it, the start
answers 409 `product_quote_changed` with the new price. A retry with the same
key and input returns the same run and is never charged twice; the same key
with different input is refused. Starts beyond a plan's `monthly_starts` are
refused.

You see the same usage, and how any single run was priced:

```sh
gregale product usage --app exports --tenant TENANT_UUID
gregale product explain OPERATION_UUID --app exports
```

## Customer API keys

A customer's own systems can call your product without a browser session.
Workspace owners and admins (any role with `keys:manage` in your access
policy) create keys in the portal or with
`POST /v1/product-control/customer/APP/keys`:

```json
{"name": "nightly-export", "permissions": ["work:run"], "features": ["export"],
 "expires_in_days": 90, "monthly_starts": 200}
```

- **Permissions** are any of `work:read`, `work:run` and `billing:read`, never
  more than the creator's role holds. Each call is also cut to what that role
  holds under your current access policy, so narrowing a role narrows its
  keys.
- **Features**, when listed, are the only ones the key may start; others
  answer 403 `product_key_feature_denied`.
- **Expiry** defaults to 90 days and may be at most 365. Rotating a key
  (`POST …/keys/KEY_ID/rotate`) makes a replacement and leaves the old one
  working until it expires or is revoked, so you can switch callers over.
- **`monthly_starts`** and, for usage-priced features, **`monthly_units`** cap
  the key's own month on top of the plan's allowance.

The secret (`gpk_…`) is shown once. Callers send it as
`Authorization: Bearer gpk_…` to the product, guidance, billing, start,
submission lookup, work history and run routes. A key never manages the team,
plans, billing details or other keys. An unknown, expired or revoked key, or one
for another product, answers 401 `product_key_invalid`. A workspace holds at
most 20 live keys.

Runs record the key that started them; run details show it. You can see and
revoke any customer's keys:

```sh
gregale product customers keys --app exports --tenant TENANT_UUID
gregale product customers revoke-key --app exports --tenant TENANT_UUID --id KEY_UUID
```

Each listed key carries `usage` for the current UTC month: `starts`,
`succeeded`, `units` and `amount_millicents`, counted as the month's review
counts them. `usage.period` names the month covered; the totals start again
from zero each UTC month, and a closed month is on its statement. Every start
counts in `starts`. Only a verified success that was not waived adds to
`succeeded`, `units` and the amount, so a run that is still in progress,
failed, was cancelled or was waived shows in `starts` alone. Your customers
see the same totals when they list their own keys, but `amount_millicents` is
left out for a member whose role lacks `billing:view`. Runs a signed-in
member starts belong to no key.

### Let your customers' AI agents use the product (MCP)

Add `"mcp": {}` to the catalog (it needs `auth_app`) and publish it. The product then serves an MCP
server on the product app's own address, in front of your app:

```text
https://<app>.gregale.dev/mcp
https://<your verified custom domain>/mcp
```

If your app already serves `/mcp`, name another path that ends in `/mcp`:
`"mcp": {"path": "/agents/mcp"}`. Only that one path is taken; every other
request reaches your app as before. Previews and deployment URLs do not serve
it. A change to the catalog takes up to 30 seconds to reach the address. The
same server also answers at
`https://api.gregale.dev/v1/product-control/customer/<app>/mcp`.

A customer connects an MCP client to it in one of two ways (below): with a
customer API key as the bearer token, or by signing in.
[Connect an AI agent to a product](product-control-customer-mcp.md) is the
page to hand your customers: client setup, the tools and what each refusal
means. The agent sees:

- `start_<feature>` for each feature of the workspace's plan the key may
  start. Its `input` is the Operation's input, and its description shows the
  price of the next run and the starts left this month.
- `get_product`, `get_run`, `list_runs` and `cancel_run`.

Every start needs `max_price_millicents`, the most the run may charge. The
run starts only if its highest possible charge is at or below that; otherwise
nothing starts and the answer names the charge. A usage-priced feature also
needs `max_units`. Passing the same `idempotency_key` again returns the same
run and charges nothing twice.

The key's permissions, feature list and monthly caps apply as they do on the
customer API: a key without `work:run` sees no start tools.

**Sign-in without a key.** A workspace member can also add the address to an
MCP client and sign in with their portal account; the client opens your Auth
app's sign-in and consent pages. The agent then acts as that member: their
role decides the tools as it does in the portal, and the runs they start
belong to no key. Set it up once on the catalog's Auth app:

```bash
gregale auth config <auth app> --oauth-server on --oauth-registration on \
  --oauth-org-resources https://<app>.gregale.dev/mcp
```

An Auth app deployed before this release is redeployed once first, with the
current CLI: `gregale auth create <auth app> --database <db> --site-url <url> --resume`.

`--oauth-org-resources` lists every address customers connect to, exactly as
they type it, separated by commas (at most 10): the app's address, each
custom domain's, and the API address if you hand that out. It replaces the
list; `none` clears it. An agent signed in for one of these addresses can
read which workspaces its member belongs to, and nothing else on the Auth
app. An address that is not listed answers
`product_customer_mcp_sign_in_unavailable`; keys keep working either way.

A member of one workspace needs nothing more. A member of several gets
`product_customer_mcp_workspace_required` with the address of each, and
connects to the one they want: `https://<app>.gregale.dev/mcp?workspace=<id>`.

The operator's `product_control_customer_mcp_enabled` setting releases this;
while it is off, a catalog with an `mcp` block is refused with
`product_customer_mcp_unavailable` (ADR-20261223083954).

## 4. Close the month

Usage is provisional until the UTC month ends. Then review it and finalize
exactly what you reviewed:

```sh
gregale product statements review --app exports --tenant TENANT_UUID --period 2026-09 --json
gregale product statements finalize --app exports --tenant TENANT_UUID --period 2026-09 \
  --review-hash REVIEW_HASH
```

A month can't be finalized while it is open (409 `product_billing_period_open`)
or while a run's outcome is unknown. Resolve an unknown outcome through
Operations, or waive that run's charge with `statements waive`. Customers can
read their own statements with `statements review --self` and
`statements list --self`.

To credit a customer, issue a credit note against a successful run of a
finalized month. Credit notes are their own documents and never change the
statement:

```sh
gregale product statements credit --app exports --tenant TENANT_UUID --period 2026-09 \
  --id CREDIT_UUID --operation OPERATION_UUID --amount-millicents 5000 \
  --reason 'Service credit for the delayed export'
```

To credit the month's plan fee instead, pass `--fee` and no `--operation`: any
amount up to the fee the statement charged.

```sh
gregale product statements credit --app exports --tenant TENANT_UUID --period 2026-09 \
  --id CREDIT_UUID --fee --amount-millicents 1450000 --reason 'Half the September fee: outage'
```

The reason is shown to your customer. Choose the credit's UUID once and reuse
it on every retry.

## 5. Invoice through your billing provider

Each statement and credit note is invoiced once, in one of two ways.

**Export it.** Connect your Stripe, Paddle or Lago account once, then export a
finalized statement; Gregale creates the invoice in your provider:

```sh
gregale product statements export --app exports --tenant TENANT_UUID --period 2026-09 \
  --document STATEMENT_UUID --provider stripe
gregale product statements export-status --app exports --tenant TENANT_UUID --period 2026-09 \
  --document STATEMENT_UUID --json
```

For a statement exported to Stripe, issue its credit notes in Stripe too:

```sh
gregale product statements export-credit --app exports --tenant TENANT_UUID --period 2026-09 \
  --document CREDIT_NOTE_UUID
```

The Stripe credit note credits the run's line (or, for a fee credit, the plan
fee's line) on that invoice, so its tax is
handled the same way. Gregale never refunds: what the customer still owes is
reduced, and anything they already paid goes to their Stripe customer balance
for their next invoice. The invoice must be sent or finalized in Stripe first.

**Or hand it off by hand.** Invoice it yourself, then record the reference so
it is never invoiced twice:

```sh
gregale product statements handoff --app exports --tenant TENANT_UUID --period 2026-09 \
  --document DOCUMENT_UUID --invoice-id INV-2026-0042
```

Use the handoff for Paddle and Lago credit notes, which those providers can't
take as negative documents. To invoice every customer for a month in one step,
see billing runs in the [runbook](ops/product-control.md#bill-every-customer-in-a-billing-run).

## Webhooks for your own systems

Your product's app webhooks can send Product Control events to your own
systems, so they can provision a new customer, chase a failed payment or
reconcile each run's charge. Name the events you want; a webhook with no
`--event` doesn't receive them:

```sh
gregale webhook create --app my-product \
  --target-url https://hooks.example.com/gregale \
  --event product.customer.created --event product.run.finished \
  --event product.cap_reached
```

| Event | Sent when |
|---|---|
| `product.customer.created` | a customer is assigned to the product |
| `product.customer.plan_changed` | a customer's plan or catalog revision changes |
| `product.customer.trial_converted`, `product.customer.trial_fell_back` | a trial ends on the paid plan, or falls back |
| `product.customer.payment_method_saved`, `product.customer.payment_method_removed` | a customer saves or removes a card |
| `product.customer.suspended`, `product.customer.unsuspended` | you suspend a customer or lift it |
| `product.customer.overdue_blocked`, `product.customer.overdue_unblocked` | an unpaid statement blocks new work, or the block lifts |
| `product.run.finished` | a run succeeds, fails or is cancelled; carries its feature, plan, outcome, `charge_millicents` (before waivers and credits), units for a usage feature, and the API key that started it |
| `product.key.created`, `product.key.rotated`, `product.key.revoked` | a customer API key is created, replaced or revoked; carries its prefix and permissions, never the secret |
| `product.statement.issued`, `product.credit.issued` | a month's statement or a credit note is recorded |
| `product.cap_reached` | the first start in a month refused by a plan cap or a key cap |

Each delivery's `data` holds IDs and small facts: the `tenant_id`, plan,
feature, amounts with their currency, outcomes and times. It never holds your
customers' names, emails or addresses, a key's name or a credit's reason;
read those from the owner API. Signing, retries and deduplication work as for
every [webhook](webhooks.md). The same events reach your account's event bus
as source `gregale.product`, so a workflow can react to them too.

## Retries are safe

Every write above can be retried with the same arguments after a timeout:

- a start with the same key returns the same run;
- finalizing the same review returns the same statement;
- a credit with the same UUID returns the same credit note;
- an export resumes the same invoice or credit note in your provider instead of
  creating a second one.

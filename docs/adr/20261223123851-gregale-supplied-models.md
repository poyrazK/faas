# ADR 20261223123851 · AI models supplied by Gregale

- **Status:** proposed (owner decisions 2026-12-23)
- **Date:** 2026-12-23
- **Amends:** ADR-991 (which left a Gregale-provided model key to a later
  pricing decision), ADR-20261223163000 (agents on any site, decision 4)

## Context

Every AI gateway integration needs the customer's own provider key. A new
customer cannot call a model before opening an account with a provider.
ADR-991 deferred a Gregale key because it needed a pricing and billing
decision. The owner made it on 2026-12-23:

1. Each paid plan includes a monthly allowance; prepaid credit pays for use
   above it. At zero, calls are refused. There is no invoice in arrears.
2. Paid plans only (Hobby, Pro, Scale).
3. No markup: customers pay the supplier's price.
4. The supplier is chosen later, so nothing may depend on one host.
5. No free trial here; it stays with ADR-20261223163000.

## Decision

### 1. One API, any host

A Gregale model speaks the OpenAI-compatible API, on exactly
`POST /v1/chat/completions` and `POST /v1/embeddings`, plus
`GET /v1/models`, which the gateway answers itself. An operator records
**suppliers** (an HTTPS origin and a sealed bearer key) and **models** (a
public name, the supplier, the supplier's name for it, prices, context and
output limits). The gateway rewrites the model name on the way out, so a model
can move to another host without a customer change.

### 2. An integration with another credential source

A customer connects once. That creates one AI integration per account with
`credential_source = 'gregale'`. Caps, guardrails, content policy, usage,
request log, traces and routes work on it unchanged. Its stored origin is a
placeholder: the supplier's address and key exist only in operator tables, and
only outboundd opens the key. It is registered in the outbound seal domain, so a key
rotation reseals it with the customer credentials.

### 3. The shared key is a tenant boundary

All customers' calls use one supplier account, so the gateway forwards only
what cannot reach stored or shared data:

- exact method and path, no query string;
- an allowlist of request fields; any other field is refused by name. This
  excludes `store`, `service_tier`, web search and other paid tools;
- text content and function tools only. Messages, content parts, tools, tool
  calls, `tool_choice`, `response_format` and `stream_options` are checked the
  same way at every level: exact field names, no repeats, and written again
  from what was checked, so a supplier cannot read them differently;
- `Content-Type` and `Accept` request headers only;
- a short allowlist of response headers. Supplier errors other than 400 and
  422 are replaced, since they can name Gregale's supplier account. This
  happens before an answer is cached.

The key is read for each call, and only if the supplier still has the origin
the call is going to. A supplier moved in between answers 503 for that call.

Agent runs, stateless Runs and workflows require a customer key and stay
refused. Model comparisons and agent trials refuse them too: their estimate
reads the customer's price list. The integration stays in the OpenAI format and
cannot serve as an `openai_moderation` moderator; the `classifier` kind works.
Gregale-supplied models are never offered to Claude Code runs
(ADR-20261027090010).

### 4. Money

`ai_model_wallets` holds each account's prepaid credit and this UTC month's
used allowance, in millicents. Admission adds one more budget to the hard caps
of ADR-991: allowance left plus credit. Live reservations count against it, so
concurrent calls cannot spend the same money. Settlement charges the call in
the transaction that records its usage, allowance first. A price is always the
model row's, whatever model name the supplier reports.

Unused allowance does not carry over. Credit does not expire. On Free, credit
is kept but calls are refused.

A refund or chargeback can make credit negative. Unused allowance then repays
the debt: the next call or balance check moves it, and it counts as used that
month. A debt is therefore repaid once, not taken off every month's allowance.

A call the balance cannot pay for answers `402
gregale_model_credit_exhausted`. When only calls in flight hold the money, it
answers `429 gregale_model_credit_held` with a short `Retry-After`. A call that
names no output limit gets the model's, or less when its input leaves less room
in the context window, and reserves the same amount.

An AI route falls back to its next target when Gregale's model is out of
credit, turned off or not on sale: the next target may use the customer's key.

Allowances are operator settings, changed without a release, and start at 0.

### 5. Limits on Gregale's loss

- Each supplier has a daily cost limit across all accounts. It counts settled
  calls, so calls in flight can pass it; it is a brake, not a hard cap.
- A supplier cannot be enabled without a recorded reference to its written
  resale approval. Anthropic's and OpenAI's terms restrict resale.
- An integration's cooldown and circuit breaker are not used for these calls.
  One integration serves models of several suppliers, and one failing supplier
  must not stop the others. Rate limits, retries and the daily limit still
  bound the load on a supplier.
- Everything is behind the `gregale_models` platform flag, off by default.

### 6. Buying credit

Credit packs are one-time Polar products. The checkout writes the pack size
into the order's metadata, which decides the credit even after the pack leaves
the configuration; an order without it goes by its product. The amount paid does
not count, since it includes tax. The provider's order ID makes the grant
idempotent. Refunds take back a proportional amount. A refund can
arrive before its purchase, so a refund of an unknown order is kept for 90 days
in `ai_model_early_refunds` and applied when the purchase arrives. Operators
can also grant credit by hand; a repeated grant adds nothing and says so. Every
change is a row in `ai_model_credit_entries`.

A pack is not a subscription. Its invoice is marked, and referrals count it
neither as the first payment that earns a commission nor as an earlier payment
that rules one out.

### 7. Warnings (amendment 1, 2026-12-25)

Before this, an app's calls simply began to answer 402, and an operator
learned of a failing supplier from customers.

**The customer.** meterd compares each paid account's balance with what it had
when money last came in: a pack, a grant or a new month's allowance. It emails
the account once at 20% left and once at 1%. The second is not at zero, since a
call whose longest answer no longer fits is refused first. Credit spent before
a check still counts, because the check adds up the ledger. A refund starts over
without an email. meterd keeps its own table, `ai_model_balance_notices`, so a
check never waits for a settlement or delays one. The email goes to the
account's verified address; there is no setting for it.

**The operator.** `outbound_ai_supplier_calls_total{supplier,outcome}` counts
calls per supplier and separates a customer's bad request from a refusal of
Gregale's own account, a rate limit and an outage. meterd exports each
supplier's cost today against its daily limit, and paid packs that matched no
account in the last 24 hours. Five Prometheus alerts use them. A refusal of
Gregale's account and a reached daily limit page: both stop every customer of
that supplier.

## Consequences

- With no markup, Gregale pays the payment provider's fees on each pack.
- Gregale prepays suppliers; the worst case is a chargeback after use.
- Prices are typed by operators. A supplier price rise costs Gregale until the
  model row is updated.
- Images, audio, the Responses API, batches and realtime are not supported.

## Rejected alternatives

- **Invoice in arrears.** Gregale would carry unpaid model bills.
- **The `operator_env` credential source.** It binds one key to one
  integration ID in outboundd's configuration, so each customer would need a
  configuration change.
- **Passing unknown request fields through.** New supplier features could then
  cost money or reach shared data before anyone reviewed them.
- **A real-time hard cap per supplier.** It would lock one row for every call
  of every customer.

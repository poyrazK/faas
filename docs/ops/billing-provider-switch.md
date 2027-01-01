# Billing provider operations

Polar is Gregale’s public-release merchant of record and the default provider.
Paddle and Stripe remain explicit compatibility options. `apid` and `meterd`
use the same selector and fail closed when the selected provider is not
configured.

## Selector

| `FAAS_BILLING_PROVIDER` | Behavior |
|---|---|
| empty / unset | Polar (public-release default) |
| `polar` | Polar MoR; requires access token, webhook secret, three products, and meter |
| `paddle` | Paddle compatibility provider; requires `FAAS_PADDLE_*` |
| `stripe` | Stripe legacy provider; requires the legacy `STRIPE_*` path |
| anything else | Daemon boot fails with an unknown-provider error |

The selector is the canonical name for both daemons. Environment values
override the matching `[billing.*]` TOML block.

## Polar configuration

Required on `apid` and `meterd`:

| Variable | Purpose |
|---|---|
| `FAAS_POLAR_ACCESS_TOKEN` | Polar organization access token |
| `FAAS_POLAR_HOBBY_PRODUCT_ID` | Monthly Hobby product UUID |
| `FAAS_POLAR_PRO_PRODUCT_ID` | Monthly Pro product UUID |
| `FAAS_POLAR_SCALE_PRODUCT_ID` | Monthly Scale product UUID |
| `FAAS_POLAR_METER_ID` | Usage meter UUID |

Required on `apid`:

| Variable | Purpose |
|---|---|
| `FAAS_POLAR_WEBHOOK_SECRET` | Standard Webhooks signing secret |

Optional variables are `FAAS_POLAR_SANDBOX`, `FAAS_POLAR_USAGE_EVENT_NAME`
(default `faas_ram_usage`), `FAAS_POLAR_SUCCESS_URL`,
`FAAS_POLAR_RETURN_URL`, `FAAS_POLAR_BASE_URL`, and
`FAAS_POLAR_WEBHOOK_TOLERANCE_SECONDS` (default 300 seconds).

Egress billing is independently gated and defaults to `off`. To stage it,
configure the same values on `apid` and `meterd`:

| Variable | Purpose |
|---|---|
| `FAAS_POLAR_EGRESS_BILLING_MODE` | `off`, `shadow`, or `live` |
| `FAAS_POLAR_EGRESS_BILLING_FROM` | RFC3339 activation hour; earlier usage is never charged |
| `FAAS_POLAR_EGRESS_METER_ID` | Separate meter that sums `egress_gib` |
| `FAAS_POLAR_EGRESS_USAGE_EVENT_NAME` | Event filter; default `faas_egress_usage` |
| `FAAS_POLAR_EGRESS_MILLICENTS_PER_GIB` | Approved whole-cent price per GiB |
| `FAAS_POLAR_HOBBY_INCLUDED_EGRESS_GIB` | Hobby monthly allowance |
| `FAAS_POLAR_PRO_INCLUDED_EGRESS_GIB` | Pro monthly allowance |
| `FAAS_POLAR_SCALE_INCLUDED_EGRESS_GIB` | Scale monthly allowance |

The three allowances default to each plan's `MonthlyEgressGiB` in
`pkg/api/limits.go` (Hobby 100, Pro 500, Scale 2,000). While a plan's egress is
not billed live, meterd stops a subject at that allowance until the month
ends (`quota_exceeded_egress`, ADR-20261103131742); Free always stops at its
10 GiB.

Use `shadow` first. It calculates net calendar-month overage from canonical
`usage_minutes.net_tx_bytes`, writes durable shadow receipts, and logs the
would-be quantities without sending Polar events. The explicit billing-from
hour prevents direct `off` → `live` activation from replaying older usage;
shadowed usage is also never charged retroactively. `live`
requires the separate egress metered price to be attached to every paid product
and to match the configured price exactly. Switching back to `off` stops egress
processing without affecting compute billing.

Object-storage billing has its own default-off rollout gate. Configure these
values on both daemons so they validate the same Polar catalog. `apid` owns the
daily charge steps, the UTC-month close and event delivery. meterd reserves the
live object-storage charge under the overage cap:

| Variable | Purpose |
|---|---|
| `FAAS_POLAR_OBJECT_STORAGE_BILLING_MODE` | `off`, `shadow`, or `live` |
| `FAAS_POLAR_OBJECT_STORAGE_BILLING_FROM` | RFC3339 UTC-month boundary; earlier periods are never charged |
| `FAAS_POLAR_MANAGED_POSTGRES_BILLING_MODE` | `off`, `shadow`, or `live`: managed PostgreSQL compute overage (ADR-20261031110037) |
| `FAAS_POLAR_MANAGED_POSTGRES_BILLING_FROM` | RFC3339 UTC-month boundary; earlier months are never charged |
| `FAAS_POLAR_MANAGED_POSTGRES_HISTORY_BILLING_FROM` | RFC3339 UTC month from which restore history and snapshots past the included history are charged (ADR-20261123062111); empty charges none. Use a month that starts after the release with the `snapshot_byte_seconds` meter reached production |
| `FAAS_POLAR_MANAGED_POSTGRES_METER_ID` | separate Polar meter summing `charge_millicents` for `faas_managed_postgres_usage` |
| `FAAS_POLAR_AI_CREDIT_PACKS` | AI credit packs as `<cents>=<one-time product id>`, comma-separated; empty sells none ([setup](gregale-models.md)) |
| `FAAS_POLAR_OBJECT_STORAGE_METER_ID` | Separate meter that sums `charge_millicents` |
| `FAAS_POLAR_OBJECT_STORAGE_USAGE_EVENT_NAME` | Event filter; default `faas_object_storage_usage` |

The object-storage rate card remains in the object-storage registry and must
use USD, the billing currency (ADR-1430).

- **Daily steps.** At most once a day, Gregale prices each paid account's
  month-to-date storage and sends the part not yet billed as an integer
  `charge_millicents` quantity.
- **Month close.** Once the month has ended, Gregale freezes the exact storage,
  request, and egress components and sends the rest of the month the same way.
- **Polar price.** The Polar metered price must be USD `0.001` cents per unit.
  Each product can therefore show one Object storage usage line, while Gregale
  keeps the detailed components in event metadata and its immutable ledger.
- **Invoicing.** Events are timestamped when sent, so storage is invoiced in
  the subscription cycle it accrues in. A subscription that ends mid-month is
  billed up to its last daily step
  ([ADR 20261027093220](../adr/20261027093220-object-storage-billed-daily.md)).
- **Rollout.** Use `shadow` first. Shadow and pre-activation decisions are
  durable and cannot be replayed after a switch to `live`. Switch to `live`
  only once every `apid` runs a release with daily steps: an older `apid`
  closing a month would bill the whole month again.

Paused sandbox storage past the plan's included GiB (ADR-20261122132055 §8
amendment 2) has its own default-off gate. Two settings work together:

- `FAAS_SANDBOX_STORAGE_BILLING=record` makes `apid` close each ended UTC
  month of paused sandbox storage into billing records. Without it nothing is
  recorded and the variables below have nothing to send.
- The Polar settings decide what happens to those records:

| Variable | Purpose |
|---|---|
| `FAAS_POLAR_SANDBOX_STORAGE_BILLING_MODE` | `off` (default), `shadow` (recorded, never sent) or `live` |
| `FAAS_POLAR_SANDBOX_STORAGE_BILLING_FROM` | RFC3339 UTC-month boundary, for example `2027-02-01T00:00:00Z`; earlier months are never sent |
| `FAAS_POLAR_SANDBOX_STORAGE_METER_ID` | Separate meter that sums `charge_millicents`; must differ from every other meter |
| `FAAS_POLAR_SANDBOX_STORAGE_USAGE_EVENT_NAME` | Event filter; default `faas_sandbox_storage_usage` |

Put all of them in `/etc/faas/sealed.env` (and the Polar ones in
`/etc/faas/secrets/meterd/billing.env`, so both daemons validate the same
catalog). Those files survive a release; a value set any other way does not.
Do the rollout in this order. A daemon that does not know the meter id refuses
to start when a product carries a price on it, so the price comes last:

1. Wait until every `apid` and `meterd` runs a release that reads these
   variables (this change or later).
2. Create a Polar meter that sums `charge_millicents` for the event name.
3. Put `FAAS_POLAR_SANDBOX_STORAGE_METER_ID` (mode still `off`) in both
   `/etc/faas/sealed.env` and `/etc/faas/secrets/meterd/billing.env`, and
   restart both daemons.
4. Add a metered USD price of `0.001` cents per unit on the meter to each paid
   plan product.
5. Set the mode to `shadow` and the start month in both files, set
   `FAAS_SANDBOX_STORAGE_BILLING=record` in `/etc/faas/sealed.env`, and
   restart both daemons.

In `shadow` and `live` the daemons refuse to start without a UTC-month
boundary, a separate meter, and that price on every product; they also check
the meter's event filter and summed property. Use `shadow` for at least one
month close before `live`.

To roll back, set the mode to `off` first. Remove the meter id from either file
only after the price is archived.

Create one active monthly recurring product per paid plan in the selected
Polar environment. Each product must contain the fixed monthly price and the
enabled metered USD prices backed by their configured meters. The compute meter must sum the
`gb_ram_hours` property for the configured event name. Gregale removes the
included calendar-month allowance locally before sending overage events, so
do not add a Polar meter-credit benefit to these products.

In the organization's settings (Settings, Subscriptions), turn off multiple
subscriptions per customer. Gregale follows one subscription per account;
with the setting on, a customer who completes two checkouts pays twice. Set
proration to invoice immediately (`proration_behavior: invoice`): with
"prorate", a plan upgrade in the customer portal applies at once and its
charge waits for the next renewal, which a cancellation may never reach.

In Settings, Customer portal, turn off plan changes
(`customer_portal_settings.subscription.update_plan`). A portal switch to a
higher plan and back again cost little and skipped the downgrade check;
subscribers upgrade through `gregale plan` and the dashboard instead, which
change the subscription with `proration_behavior: invoice` (charged at once,
applied only if the charge succeeds) and downgrade at the period end
(ADR-20261103131742).

`apid` validates the catalog at boot. `meterd` validates it before starting
the usage loop. An organization that allows multiple subscriptions, does
not invoice prorations immediately or lets the portal change plans
(ADR-20261103131742), a token that does not see exactly one
organization, a missing product, archived resource, wrong recurring period,
wrong fixed price, wrong meter, or meter-credit benefit prevents startup
(ADR-20261029180000, ADR-20261031090658). Polar being
unreachable does not: on a timeout, connection failure, HTTP 429 or 5xx the
daemon starts, logs `billing: Polar unreachable at boot`, and retries the
check in the background until it passes; a configuration problem it then
finds is logged as `billing: Polar catalog does not satisfy the billing
contract` on every retry (ADR-20261031100000).

`PATCH /v1/account/billing` sends the business name to the Polar customer's
name, which Polar prints on invoices. Polar needs a structured billing
address with a country and validates tax IDs against it, so the free-form
address and tax ID stay in Gregale; customers enter them at checkout or in
the customer portal (ADR-20261031090658).

## Runtime behavior

- Polar checkout creates/reuses a customer using Gregale’s external account ID.
  Polar keeps one customer per email: a checkout whose email belongs to a
  deleted account's or organization's customer deletes that leftover and
  creates its own; an email a live subject pays with answers 409
  `billing_email_in_use`. `PUT /v1/orgs/{slug}/billing/email` moves an
  organization's customer to its own address (ADR-20261103131742).
- Customer portal sessions are created on demand for payment-method and
  subscription management.
- Plan upgrades use hosted checkout when no subscription exists. Three
  surfaces hand the customer to that checkout and share one apid routine
  (`beginHostedCheckout`): `PATCH /v1/account/plan` answers 402 with
  `checkout_url`; `gregale plan <plan>` prints and opens that URL in text
  mode (exit 0 — the plan flips on the webhook) and emits the RFC 7807
  problem under `--json`; the dashboard billing page links Free accounts
  to `/dashboard/upgrade?plan=…`, a one-form confirmation page whose POST
  redirects to the provider checkout. The local plan changes only when the
  provider webhook confirms payment.
- Paid-to-paid downgrades are scheduled with the provider for the next period;
  the local entitlement remains active until a subscription webhook confirms
  the change. Free is represented by cancellation at period end.
- When the provider then ends the subscription (`subscription.revoked`, or
  `subscription.canceled` with a non-active status; Paddle
  `subscription.canceled`; Stripe `customer.subscription.deleted`), apid
  clears the subscription binding and sets the plan to Free (spec §4.7). An
  active account stays active and receives one "subscription ended" email; a
  `past_due` or `suspended` account keeps its dunning stamp so the
  non-payment ladder continues. A revoke for a subscription that is no
  longer the account's current one is ignored. The customer can upgrade
  again through hosted checkout immediately.
- `meterd` pushes completed UTC-hour net overage events and replays every
  retained window without a provider-qualified delivery receipt after restart
  or provider outage. Usage is not marked complete until the provider call and
  local receipt both succeed.
- Overage caps fail closed. A window that would cross the monthly cap is held
  for a later replay rather than partially billed under an hourly dedupe key.
- Polar invoice PDF generation is retried asynchronously after the webhook is
  acknowledged; invoice persistence and entitlement updates remain retryable
  on database failure.
- Polar does not expose a direct saved-card retry operation. `gregale billing
  retry` returns an unsupported result with the portal fallback; the customer
  must update the payment method in the portal.
- Operator refunds use `POST /v1/admin/accounts/{id}/refunds`. The route
  requires the local invoice UUID, a positive USD-cent amount, a reason, and
  an explicit `Idempotency-Key`; it binds the Polar order to the target
  account before calling Polar and requires the admin scope plus the operator
  email allowlist. **Polar does not honour the `Idempotency-Key` request
  header.** The provider therefore stamps the key into the refund's
  `metadata.faas_idempotency_key`, lists the order's refunds before writing
  (a refund already carrying the key is returned without a new write), sends
  exactly one `POST /v1/refunds` with no transport retry, and on an
  ambiguous failure (connection drop, 408, 429, 5xx) lists the refunds again
  to recover the refund Polar may have committed. Retry an ambiguous
  operator refund with the **same** `Idempotency-Key`; a new key is a new
  refund.

## Operator checks

After rendering deployment configuration:

```sh
sudo deploy/scripts/verify-secrets.sh
```

Confirm both boot logs contain their provider name:

```text
billing provider loaded provider=polar
meterd billing provider loaded provider=polar
```

The admin catalog endpoint retains its historical path,
`/v1/admin/billing-paddle-catalog`, but is provider-neutral at runtime. It
returns Polar product IDs after the successful catalog preflight, so
`gregale billing status` and `gregalectl billing price-catalog sync` work with Polar as
well as Paddle. A provider without this operator surface returns 501.

Monitor these metrics and logs:

- `meterd_billing_drift_mb_seconds` and `meterd_billing_drift_ratio` show the
  last successful provider-vs-local comparison.
- `meterd_billing_drift_reconcile_failures_total{provider,reason}` shows when
  those gauges may be stale.
- `meterd_financial_ledger_reconcile_accounts{month,result}` and
  `meterd_financial_ledger_drift_mb_seconds{month}` compare the financial
  ledger with the pusher's compute receipts for the current and previous UTC
  month (ADR-20261019193600). `drift` accounts are logged as `meter: ledger
  drift` with both quantities; `pending`, `capped` and `incomplete` are
  expected while delivery catches up, a cap applies, or ledger evidence is
  missing.
- `polar_webhook.verify_failed` and `polar_webhook.unknown_customer` identify
  signature or customer-binding failures. A delivery for a customer no account
  is bound to is acknowledged (logged as `polar_webhook.unknown_customer`);
  only a failed lookup (`polar_webhook.customer_lookup_failed`) is retried.
- `apid_billing_reconcile_corrections_total{correction}` counts accounts that
  subscription reconciliation moved to their Polar subscription's state
  (ADR-20261029094512). Any increase means a webhook delivery was missed:
  check the Polar endpoint's delivery log, and whether Polar disabled the
  endpoint. Each correction also writes a `billing.subscription_reconciled`
  audit event. `apid_billing_reconcile_passes_total{result="failed"}` means
  the pass itself could not run.
- `meter` logs with `replay=true` show durable usage recovery after an outage.

## Switching providers

Provider switching is a deployment operation, not an account-data migration.
Set the selector explicitly, provide the complete credentials/catalog for the
new provider, and restart both daemons together. Do not reuse a Polar customer
or subscription ID in Paddle or Stripe; provider identifiers are not portable.
Gregale stores one customer/subscription binding per account and provider;
checkout, portal, retry, cancellation, metering, webhook lookup, and
reconciliation ignore another provider's compatibility-cache handles.

For a Paddle compatibility deployment:

```text
FAAS_BILLING_PROVIDER=paddle
FAAS_PADDLE_API_KEY=...
FAAS_PADDLE_WEBHOOK_SECRET=...
FAAS_PADDLE_SANDBOX=1       # sandbox only
```

For the legacy Stripe path:

```text
FAAS_BILLING_PROVIDER=stripe
STRIPE_API_KEY=...
STRIPE_WEBHOOK_SECRET=...
```

Restart with `systemctl restart faas-apid faas-meterd`, then verify the
provider name in both boot logs and use the provider-specific webhook URL.
Unset the selector only when Polar is fully configured, because empty now
means Polar.

## Secret rotation

Rotate the active provider credentials in the deployment secret store, render
the service configuration, and restart both billing daemons together. Verify
`gregale billing status`, the provider name in both boot logs, and one signed
webhook or sandbox checkout before revoking the old credential. See
[`secrets-rotation.md`](secrets-rotation.md) for the cadence and host-secret
handling rules.

## Webhook and failure handling

Register `https://<host>/v1/webhooks/polar` and subscribe to exactly these
events:

`subscription.created`, `subscription.updated`, `subscription.active`,
`subscription.canceled`, `subscription.uncanceled`, `subscription.revoked`,
`subscription.past_due`, `subscription.cycled`, `order.created`,
`order.updated`, `order.paid`, `order.refunded`, `refund.created`,
`refund.updated`.

`order.created` and `order.updated` project an unpaid renewal as an `open`
invoice, so a past-due customer sees what they owe; a late one never reopens a
`paid` invoice (ADR-20261028101500). Compute and egress usage events are
stamped when meterd sends them, so they land in the cycle that is open when
they arrive. Polar processes an event a few minutes after it arrives: one
processed after a renewal is billed on the next order, and one processed after
the subscription ended is not billed (ADR-20261029094512). Polar Standard Webhooks headers are verified before parsing;
database persistence and replay-claim failures return non-2xx so the provider
can retry. A valid duplicate delivery is acknowledged without repeating the
state transition.

Polar disables an endpoint after 10 consecutive failed deliveries and does not
re-enable it. apid counts every answer in
`apid_ops_total{op="polar_webhook",code}`, and `FaasPolarWebhookFailing` fires
after three failed answers in 30 minutes (runbook
[PolarBillingWebhooks](../runbooks/PolarBillingWebhooks.md)). Re-enable the
endpoint in the Polar dashboard once apid is healthy.
Deliveries Polar dropped in the meantime are not replayed, but every 30
minutes one apid replica compares each Polar-billed account with its
customer's subscriptions and applies the missed transition when two passes in
a row agree: a paid-up subscription ends dunning, a past-due one starts it
(with its email), an ended one downgrades to Free, and a changed product
re-binds the plan (ADR-20261029094512). `subscription.cycled` is a period
change, not a payment: a payment success delivered while Polar still reports
the subscription `past_due` keeps the plan but does not end dunning.

The hourly pusher is intentionally at-least-once. If Polar is unavailable,
the failed window remains durable and is retried on the next pass. Investigate
the provider failure counter and logs before clearing any local usage data.

## References

- [Polar checkout sessions](https://polar.sh/docs/api-reference/checkouts/create-session)
- [Polar customer portal sessions](https://polar.sh/docs/api-reference/customer-portal/sessions/create)
- [Polar event ingestion](https://polar.sh/docs/api-reference/events/ingest)
- [Polar meter quantities](https://polar.sh/docs/api-reference/meters/get-quantities)
- [Polar usage meters](https://polar.sh/docs/features/usage-based-billing/meters)
- [Polar subscription management](https://polar.sh/docs/features/subscriptions/manage)
- [Polar Standard Webhooks](https://polar.sh/docs/integrate/webhooks/delivery)

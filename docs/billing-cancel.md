# Cancel or keep your subscription

Cancelling keeps your paid plan until the end of the billing period, then
moves the account to Free. Until then you can change your mind.

## Cancel

```sh
gregale billing cancel
```

`--yes` skips the confirmation, and is required with `--json` or without a
terminal. A downgrade to Free, or a request to delete the account, cancels
the same way.

The subscription keeps its plan until the period ends. See what is scheduled:

```sh
gregale billing status
```

`GET /v1/billing/status` returns the same fields: `subscription_ends_at`,
`scheduled_plan` and `scheduled_plan_at`. The dashboard billing page shows
them too.

## Keep your subscription

Ask for the plan you already have, and the scheduled cancellation or
downgrade is undone. The subscription renews as before.

```sh
gregale billing plan pro      # on a Pro account
```

The API form is `PATCH /v1/account/plan` with `{"plan": "pro"}`, and the
dashboard has **Keep subscription**. Organizations use
`PATCH /v1/orgs/{slug}/plan` the same way.

## Changing plan while it is ending

A subscription that is set to end cannot change plans. An upgrade or
downgrade answers `409 billing_subscription_ending` until you keep it.

## After the period ends

The account is on Free, and Free's limits apply: apps that do not fit are
parked until they do. Nothing is deleted. A new paid plan starts with a new
checkout.

Credit you have left is not refunded to your card; see
[How credit is applied to your bill](billing-credits.md).

## Related

- [Upgrade or downgrade your plan](billing-change-plan.md)
- [Billing](billing.md#cancel-and-resume)

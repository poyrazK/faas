# See which app, project or team member drives your bill

Gregale keeps the cost of every app's compute and egress, so you can see
what each app, project and member of your team spends. Reports use the
current UTC month unless you pass `--month`.

## Cost per app

```sh
gregale billing costs --month 2026-10      # every app, job, project and environment
gregale app costs my-api                    # one app
gregale app costs my-api --month 2026-10 --json
```

On paid plans, the app's dashboard page shows its costs for a month you
pick, with a six-month trend and CSV downloads, and the **App costs** page
ranks your apps by cost. A closed month compares with the full month
before; the current month compares with the same part of the previous one.

An app's costs include its share of the account's included allowance. Jobs
billed on their own, account-wide charges and unattributed usage are not in
any one app's total.

## Cost by project or team member

For an organization that owns its resources, `--by` groups the month's usage:

```sh
gregale billing costs --org acme --by project    # every member can run this
gregale billing costs --org acme --by creator    # owner, admin and billing roles
gregale billing costs --org acme --by deployer   # owner, admin and billing roles
```

| `--by` | Groups usage under |
|---|---|
| `project` | each app's project, or "No project" |
| `creator` | the member who created the app |
| `deployer` | the member who deployed the release that ran |

With `deployer`, a deploy no member made (GitHub, an API key) is grouped by
how it was deployed, and usage with no deployment, such as caches and
sandboxes, is "No deployment". The groups add up to the known usage; plan
fees and seats are not included.

The dashboard shows the same report at `/dashboard/orgs/{slug}/usage`, and
the API takes the same `by` parameter on `GET /v1/orgs/{slug}/billing/costs`.

## What the reports cover

Cost reports cover compute and app egress, priced at the rate in force when
the usage ran. Subscription fees, tax and credits are on the invoice. A
report says when its data is incomplete or stale, and a missing sample never
counts as zero usage.

```sh
gregale billing forecast      # this month at the current rate, after a full day of usage
```

## Related

- [Cost controls](cost-controls.md#see-where-the-money-goes)
- [Download invoices and update your payment card](billing-invoices.md)
- [Billing](billing.md#usage-by-project-and-by-member)

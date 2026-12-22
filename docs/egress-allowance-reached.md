# Fix apps parked at the egress allowance

If your apps are parked with the reason `quota_exceeded_egress`, the account
has sent its plan's monthly app egress. By default every plan stops there.
Your managed PostgreSQL databases and buckets keep running.

## What counts as app egress

The responses your apps send to their callers, including streamed and
WebSocket responses and responses served from the edge cache, plus the
connections your apps open to the internet themselves.

| Plan | App egress a month |
|---|---|
| Free | 10 GiB |
| Hobby | 100 GiB |
| Pro | 500 GiB |
| Scale | 2,000 GiB |

Gregale emails the account once a day from 80% of the allowance, and again
when the apps are parked. New deploys wait while the apps are parked.

## Get the apps running again

The apps stay parked until one of these:

- the month ends;
- the account moves to a larger plan; see
  [Upgrade or downgrade your plan](billing-change-plan.md);
- on a paid plan, you turn on egress overage.

```sh
gregale billing egress-overage on
```

Egress past the allowance is then billed at $0.03 per GiB and counts toward
your [spend cap](spend-cap-reached.md). Free cannot turn it on
(`402 plan_egress_overage_not_allowed`). Changing it needs the `admin` scope,
like the spend cap.

## What gets billed

- Only egress sent while overage is on is billed. Egress above the allowance
  before you turned it on is never billed, and the hour in which you turn it
  on is not billed either.
- Turning it off stops at the allowance again, and keeps the hours it was on
  billable.
- An organization that owns its resources decides for itself:
  `gregale billing egress-overage on --org SLUG`, or
  `PUT /v1/orgs/{slug}/egress-overage` as its owner.

## Related

- [Fix apps stopped at the spend cap](spend-cap-reached.md)
- [Cost controls](cost-controls.md#choose-what-happens-at-the-egress-allowance)
- [Billing](billing.md#egress-overage)

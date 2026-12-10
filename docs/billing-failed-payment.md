# What happens when a payment fails

A failed payment never deletes anything. Your apps keep serving, new deploys
wait, and after seven days an unpaid account moves to the Free plan.

## Right after the payment fails

The account goes past due, and you get an email.

- Apps, databases and storage keep running.
- New deploys are blocked. They answer `402 billing_past_due` until the
  payment goes through.

## Pay the balance

Pay from the billing portal:

```sh
gregale billing portal open
```

It is also at **Billing** in the dashboard (`/dashboard/billing`). Update the
card there if it was declined. `gregale billing retry` retries the payment
where the billing provider supports it; with Polar, use the portal.

Once the payment goes through, deploys work again.

## Seven days later

If the payment is still unpaid seven days later, the account moves to the
Free plan and you get an email saying so.

- The account stays active. Nothing is suspended or deleted because of the
  failed payment.
- Free's limits apply from then on, including its monthly allowance: apps
  that do not fit Free are parked until they do.
- The unpaid balance stays on the account. Paying it, or starting a new paid
  subscription, clears it and returns you to a paid plan.

## What still works while you sort it out

Cost reports, invoices and budget settings stay available, so you can see
what the balance is for:

```sh
gregale billing invoices
gregale billing usage
```

## Related

- [Download invoices and update your payment card](billing-invoices.md)
- [Upgrade or downgrade your plan](billing-change-plan.md)
- [Billing](billing.md#failed-payments)

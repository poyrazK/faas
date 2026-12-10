# Upgrade or downgrade your plan

Change plan from the CLI, the API (`PATCH /v1/account/plan`) or **Change
plan** on the dashboard billing page. The plans are `free`, `hobby`, `pro`
and `scale`; [Plans and pricing](plans.md) lists what each includes.

```sh
gregale billing plan pro
gregale billing status        # current plan and anything scheduled
```

Prices are before tax. The billing provider adds any sales tax or VAT that
applies where you live. The billing portal shows invoices and payment
methods, but does not switch plans.

## Your first paid plan

Moving from Free to a paid plan opens the billing provider's hosted checkout.
The new plan applies once the checkout completes.

## Upgrade

On an existing subscription, an upgrade happens in place. The provider
charges the prorated difference for the rest of the billing period, plus tax,
to the card on the subscription, and the new plan applies once that charge
succeeds.

| What happens | What to do |
|---|---|
| The charge is declined | Nothing changes. Update the card in the billing portal (`gregale billing portal open`) and try again. |
| `402 payment_authentication_required` | Your bank wants to confirm the charge (3-D Secure), and nothing was charged. Add the card again in the billing portal, where the bank can confirm it, then retry the upgrade. |
| `409 billing_subscription_ending` | The subscription is set to cancel. [Keep it](billing-cancel.md#keep-your-subscription) first. |

## Downgrade

A downgrade applies at the end of the billing period. It is refused until
your apps, databases and stored objects fit the lower plan: delete apps or
lower their RAM first. Downgrading to Free cancels the subscription at the
end of the period.

```sh
gregale billing plan hobby --yes
```

`--yes` confirms the downgrade without a prompt, for scripts.

## If a plan ends without a downgrade

When a plan ends another way, for example when a subscription lapses or is
changed at the provider, the lower plan's limits still apply. Apps that do
not fit are parked and do not wake: apps past the plan's deployed-app count
(your oldest apps are kept) and apps whose RAM is above the plan's. You get
an email naming them. Each wakes again within a minute once it fits.

## Allowances after a change

Included compute and object storage are shared across the month: half a
month on Hobby then half on Pro includes the average of the two. Overage is
billed hour by hour against the plan in force at the time, so a later change
never re-prices it. Hours on Free are never billed.

## Organizations

An organization that owns its resources has its own subscription. Its owner
changes plan with `PATCH /v1/orgs/{slug}/plan`.

## Related

- [Cancel or keep your subscription](billing-cancel.md)
- [Plans and pricing](plans.md)
- [Billing](billing.md#changing-plan)

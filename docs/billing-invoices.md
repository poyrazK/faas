# Download invoices and update your payment card

Invoices, tax, payment methods and payment recovery live in the billing
provider's portal, which is the source of truth for them. The CLI opens it and
lists what Gregale has stored.

## Open the billing portal

```sh
gregale billing portal open
gregale billing portal open --print     # print the URL instead of opening a browser
```

The portal link is a signed-in session that can cancel the subscription and
replace the card, so opening it needs an admin credential and MFA. In the
dashboard it also needs a recent step-up. The billing email signs in to the
portal with a one-time code.

## Check or replace the card

```sh
gregale billing payment-method get
```

It shows the card on file and opens the portal, where you replace it.
`--print` shows the card summary and portal URL without opening a browser.

## List invoices

```sh
gregale billing invoices
```

`GET /v1/invoices` returns the same list.

## See this month's usage before the invoice

```sh
gregale billing usage
gregale billing forecast      # this month at the current rate
```

Usage reports cover compute and app egress. Subscription fees, tax and
credits appear on the invoice.

## Related

- [Export invoices in FOCUS format for FinOps tools](billing-focus-export.md)
- [Change the email that gets your invoices](billing-email.md)
- [What happens when a payment fails](billing-failed-payment.md)
- [Billing](billing.md)

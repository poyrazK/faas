# Change the email that gets your invoices

Invoices go to the billing email, and that address signs in to the billing
portal with a one-time code. The billing provider keeps one customer per
email address.

## Whose address is used

- A personal account bills to its sign-in email.
- An organization's first checkout bills to the email of the owner who
  starts it. Until then, the organization's quota and billing mail goes to
  its owner.

## Give an organization its own billing address

```sh
curl -X PUT https://api.gregale.dev/v1/orgs/acme/billing/email \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"billing_email":"billing@acme.example"}'
```

Only the owner can change it, with MFA and a recent step-up. If the
organization already has a subscription, its billing customer moves to the
new address first.

## Errors

| Code | Means | Fix |
|---|---|---|
| `409 billing_email_in_use` | The address already pays for another Gregale account or organization | Use another address. An upgrade from an organization whose billing email is in use this way is refused the same way. |
| `409 billing_contact_member` | You tried to remove a member, or delete an account, whose email is the organization's billing email | Move the billing email to another address first. |

## When you change your sign-in email

Your own billing customer moves to the new address, and so does the billing
email of each organization that billed to your previous address. If the
billing provider refuses a move, for example because the new address already
pays for another account, that billing email stays as it was and the new
address gets an email naming what to update.

## Related

- [Download invoices and update your payment card](billing-invoices.md)
- [Account and organization management](account.md)
- [Billing](billing.md#billing-email)

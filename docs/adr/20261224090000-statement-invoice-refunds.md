# ADR-20261224090000: Show refunds of exported Stripe invoices

- **Status:** Proposed 2026-12-24
- **Context:** ADR-1504 follows an exported invoice until it is paid, voided
  or deleted, and then stops reading it. Sellers refund in Stripe. Stripe
  keeps a refunded invoice `paid`, so Gregale kept showing sellers and their
  customers a paid invoice with no sign that money went back.
- **Decision:**
  - Store `amount_refunded_minor` beside the payment fields. The status stays
    `paid`, as in Stripe, so overdue holds, billing runs and revenue counts
    are unchanged and stay gross of refunds.
  - Read it from the invoice's charge (`amount_refunded`): daily for 30 days
    after payment, weekly until day 180, and whenever the owner refreshes a
    paid invoice. A fully refunded invoice is not read again.
  - Keep the check apart from the payment sync, with its own
    `next_refund_check_at`. It never emails the owner: a disconnected Stripe
    or a restricted key without read access to charges only leaves the refund
    unknown (absent, not zero).
- **Consequences:**
  - A refund can take a day to show, or a week after the first month.
  - Existing restricted keys keep working, but need read access to charges
    before refunds show.
  - Each recently paid invoice costs two Stripe reads per check.
  - Paddle and Lago refunds are not read.
- **Rejected alternatives:**
  - A `refunded` payment status: partial refunds do not fit it, and every
    reader of `paid` would need to change.
  - Webhooks from the seller's Stripe account: each seller would have to
    set one up.
  - Expanding the charge in the invoice read: a key without access to charges
    would then fail the payment check too.

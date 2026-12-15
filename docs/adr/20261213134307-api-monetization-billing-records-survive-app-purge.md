# ADR-20261213134307: API monetization billing records survive app purge

- **Status:** accepted
- **Date:** 2026-12-13
- **Related:** ADR-20261020090607 (Product Control billing records survive app purge), ADR-1162 (usage survives app purge), ADR-022 (7-day app tombstone), ADR-566 (financial history is erased with the account)
- **Decision:** These API monetization billing records of an app are kept when the app is purged:
  - usage statements;
  - invoice handoffs;
  - credit grants and the credits applied to statements;
  - credit-pack purchases.

  They are erased only with the owning account.
  - `api_consumer_usage_statements`, `api_consumer_usage_statement_handoffs` and `api_consumer_credit_purchases` lose their `app_id` and `consumer_id` foreign keys. `api_consumer_credit_grants` loses its `consumer_id` foreign key; it never had one to `apps`.
  - Every one of them keeps `account_id … ON DELETE CASCADE`, so the account's final deletion still erases them (ADR-566).
  - Credit applications keep cascading from their grant and statement, so they stay with both.
  - Configuration and customer data still go with the app: consumers, identities, keys, plans, rate cards, spend caps, Stripe links, credit-pack settings and overdue holds.
- **Why:** ADR-20261020090607 fixed this for Product Control and left API monetization as a separate decision. The problem is the same:
  - `DeleteAppPermanently` removes the app row 7 days after an app delete (ADR-022). The API consumers cascade from it, and so does every statement, handoff, grant and purchase, either directly or through the consumer.
  - That erased finalized statements and the external invoice IDs recorded against them, while the account that issued the invoices still existed.
  - It also erased paid credit-pack purchases, the record of money the owner's customer paid through Stripe.
  - The account's `usage_statement_invoice_exports` rows were kept, so an exported invoice pointed at a statement that no longer existed.
- **Consequences:**
  - **Records outlive their app's routes.** A purged app's slug no longer resolves, so the consumer billing routes cannot read its records. They stay in the database for the account and for support, keyed by the old app and consumer IDs. A later app that reuses the slug has new IDs and never sees them.
  - **No orphan billing.** Every background job that acts on these rows first looks up a live consumer or app:
    - Billing runs only enumerate live `api_consumers`, and an item whose consumer is gone fails with "the consumer no longer exists".
    - Overdue holds join the app's billing policy, which goes with the app.
    - Route reads are scoped to a live app.
  - **A checkout paid after the purge is still recorded.** The purchase sync verifies a pending credit-pack checkout with the account's Stripe connection. If the customer paid, the purchase is marked credited and its grant is written. That is a receipt for money taken, not a usable balance: the consumer no longer exists. An unpaid checkout expires as before.
  - **Account deletion is unchanged.** Every retained row still cascades from `accounts`.
- **Rejected alternatives:**
  - **Refusing to purge an app that has billing records, or `ON DELETE RESTRICT`.** Rejected for the same reasons as in ADR-20261020090607: the purge would fail every minute, and an owner could never remove an app they stopped selling.
  - **Keeping the consumers too.** Consumers carry credentials and identities that must go with the app. Only the money records need to stay.

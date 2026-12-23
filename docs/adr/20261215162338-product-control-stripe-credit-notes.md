# ADR-20261215162338: Product Control credit notes are issued in the owner's Stripe

- **Status:** accepted (owner decisions 2026-12-15)
- **Date:** 2026-12-15
- **Related:** ADR-1704 (Product Control billing lifecycle: credit notes, handoffs), ADR-20261018212918 (statements export to the owner's Stripe, Paddle or Lago), ADR-1502 (statement invoices in the customer's own Stripe), ADR-1313 (Stripe automatic tax on exports), ADR-20261020090607 (billing records survive app purge)
- **Decision:** an owner can issue a Product Control credit note as a Stripe credit note on the Stripe invoice its statement was exported to. Until now credit notes were never exported: the owner issued the credit in Stripe by hand and recorded it with `statements handoff`.
  - **Routes.** `POST /v1/apps/{slug}/product/billing/documents/{document}/credit-note?period=YYYY-MM` with `{"tenant_id"}` issues it; the matching `GET` with `tenant_id` reads it. CLI: `gregale product statements export-credit` and `export-credit-status`.
  - **Stripe only.** The credit note's statement must have a completed Stripe export. A statement exported to Paddle or Lago, handed off by hand, or not exported answers 409; those credits keep the manual handoff. Paddle and Lago are a later decision.
  - **Credits the original invoice line.** The run the credit note targets belongs to one invoice line (feature, plan and admitted price). The Stripe credit note credits that line (`invoice_line_item`), not a custom line, because Stripe refuses custom credit lines on invoices with automatic tax and a line credit keeps the line's tax treatment. Its amount is the credit in the currency's minor unit, rounded half up like every export line, and excludes tax; Stripe adds the line's tax.
  - **Runs only.** Credit notes still credit runs, never plan fees (owner decision). Crediting a fee stays a manual refund at the provider.
  - **Settlement.** The invoice must be finalized (`open` or `paid`); a draft answers 409 until it is sent or finalized, and a void or uncollectible invoice answers 409. Up to the invoice's amount remaining, the credit lowers what the customer owes. Any part already paid goes to the customer's Stripe balance (`credit_amount`), which Stripe applies to their next invoice (owner decision). Gregale never asks Stripe to refund a payment and never records an out-of-band refund.
  - **Exactly once.** An export row is written before any Stripe call, keyed by the credit note document. Before creating, Gregale looks for a Stripe credit note on the invoice with metadata `gregale_document_id` equal to the document and resumes it, so a lost response never creates a second credit note even though the settlement split is recomputed on retry. The credit note ID becomes the document's handoff, so a credit note is either handed off by hand or issued in Stripe, never both: a manual handoff blocks the export, and once the export starts a manual handoff answers 409 `product_billing_exported`.
  - **Mode and identity checks.** The Stripe connection must be in the mode that made the invoice, and the invoice must still be the statement's (customer, currency, `gregale_statement_id` metadata), as for sending and issuing exported invoices.
  - **Visibility.** Each credit note in the owner's document list carries `credit_note` (provider, credit note ID, dashboard link, status, amount, the part credited to the customer's balance). Customers see their credit notes as before; this adds nothing to the portal.
- **Why:** an owner who exports statements to Stripe had to recreate every credit by hand in Stripe and then type its ID back into Gregale. The two drifted easily, and a forgotten credit left the customer billed for a run the owner had credited.
- **Consequences:**
  - **New table** `product_control_credit_note_exports`, one row per exported credit note. It keeps `account_id … ON DELETE CASCADE` and no app foreign key, so like other billing records it survives an app purge and goes with the account (ADR-20261020090607).
  - **Rounding.** A credit below half the currency's smallest unit cannot be issued (422); record it by hand. A credit never exceeds its run's charge, and so never its line.
  - **Changes at Stripe win.** If the invoice line was removed or the invoice was voided in Stripe, the export answers 409 and records nothing.
  - **Release compatibility.** New routes, table and optional JSON field only. An N-1 apid ignores the table; its manual handoff of a credit note that a newer apid exported is still refused by the existing handoff row.
- **Rejected alternatives:**
  - **A custom credit line.** Refused by Stripe under automatic tax, and it would lose the line's tax treatment.
  - **Refund to the card, or let the owner choose per credit.** The owner chose the customer balance: Gregale does not move money.
  - **Export credit notes automatically when created.** Issuing a credit note in Stripe can email the customer and changes what they owe; it stays an explicit owner action like statement exports.

## Amendment 1 (2026-12-16): plan-fee credits

- **Decision:** a credit note can credit a finalized month's plan fee, not only a run (owner decisions 2026-12-16).
  - **Target.** `POST …/product/billing/credits` takes `"target": "fee"` and no `operation_id`; `target` defaults to `run`, today's behaviour. CLI: `gregale product statements credit --fee`. The document carries `credit_target` (`run` or `fee`).
  - **Any amount up to the fee.** A fee credit is any positive amount; the fee credits of one statement add up to at most the plan fees it charged (`snapshot.fees`), including concurrent requests, serialized by the existing per-customer, per-month billing transaction. A month without a fee cannot take one (409).
  - **Stripe export.** `statements export-credit` issues a fee credit like a run credit, crediting the statement's plan-fee line on its Stripe invoice; the already-paid part goes to the customer balance, never a refund.
  - **Manual handoff, Paddle and Lago** are unchanged.
- **Consequences:**
  - **Schema.** `product_control_billing_documents.credit_target text NOT NULL DEFAULT 'run'`; the document CHECK is replaced by `product_billing_document_kind_v2`, which lets a fee credit name no run (added NOT VALID, then validated and the original dropped in a second migration).
  - **Release compatibility.** An N-1 apid writes run credits, which take the default; it reads fee credits as credit notes without an operation, which every credit query already tolerates. The owner console's reviewed credit action still credits runs only.
- **Rejected alternatives:** crediting only the whole fee (owner chose any amount); fee credits recorded but never exportable (owner chose export like runs).

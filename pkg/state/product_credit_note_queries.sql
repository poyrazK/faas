-- ADR-20261215162338: Product Control credit notes issued in the owner's Stripe.

-- name: ProductCreditNoteExportStart :one
-- Inserts only for a document of the same account; the conflict branch
-- returns the existing row, which the store checks belongs to it too.
INSERT INTO product_control_credit_note_exports
    (document_id, account_id, app_id, tenant_id, period, statement_id, provider, provider_invoice_id, livemode, currency)
SELECT sqlc.arg(document_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(tenant_id)::uuid, sqlc.arg(period)::text,
    sqlc.arg(statement_id)::uuid, sqlc.arg(provider)::text, sqlc.arg(provider_invoice_id)::text, sqlc.arg(livemode)::boolean, sqlc.arg(currency)::text
WHERE EXISTS (SELECT 1 FROM product_control_billing_documents d WHERE d.id = sqlc.arg(document_id)::uuid AND d.account_id = sqlc.arg(account_id)::uuid)
ON CONFLICT (document_id) DO UPDATE SET document_id = EXCLUDED.document_id
RETURNING *;

-- name: ProductCreditNoteExportAbandon :execrows
-- Removes an attempt Stripe refused, so no credit note exists for it.
DELETE FROM product_control_credit_note_exports
WHERE account_id = sqlc.arg(account_id) AND document_id = sqlc.arg(document_id) AND status = 'pending';

-- name: ProductCreditNoteExportGet :one
SELECT * FROM product_control_credit_note_exports WHERE account_id = $1 AND document_id = $2;

-- name: ProductCreditNoteExportComplete :one
UPDATE product_control_credit_note_exports
SET status = 'completed', provider_credit_note_id = sqlc.arg(credit_note_id), invoice_line_id = sqlc.arg(invoice_line_id),
    amount_minor = sqlc.arg(amount_minor), total_minor = sqlc.arg(total_minor),
    customer_balance_minor = sqlc.arg(customer_balance_minor), completed_at = now()
WHERE account_id = sqlc.arg(account_id) AND document_id = sqlc.arg(document_id) AND status = 'pending'
RETURNING *;

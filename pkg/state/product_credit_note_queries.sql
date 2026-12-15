-- ADR-20261215162338: Product Control credit notes issued in the owner's Stripe.

-- name: ProductCreditNoteExportStart :one
INSERT INTO product_control_credit_note_exports
    (document_id, account_id, app_id, tenant_id, period, statement_id, provider, provider_invoice_id, livemode, currency)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (document_id) DO UPDATE SET document_id = EXCLUDED.document_id
RETURNING *;

-- name: ProductCreditNoteExportGet :one
SELECT * FROM product_control_credit_note_exports WHERE account_id = $1 AND document_id = $2;

-- name: ProductCreditNoteExportComplete :one
UPDATE product_control_credit_note_exports
SET status = 'completed', provider_credit_note_id = sqlc.arg(credit_note_id), invoice_line_id = sqlc.arg(invoice_line_id),
    amount_minor = sqlc.arg(amount_minor), total_minor = sqlc.arg(total_minor),
    customer_balance_minor = sqlc.arg(customer_balance_minor), completed_at = now()
WHERE account_id = sqlc.arg(account_id) AND document_id = sqlc.arg(document_id) AND status = 'pending'
RETURNING *;

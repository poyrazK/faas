-- Keyless email bindings (ADR-20261209094951 §6, amendment 1). apid is the
-- only writer.

-- name: InsertCustomerEmailBinding :execrows
INSERT INTO customer_email_bindings (app_id, environment)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(environment))
ON CONFLICT (app_id, environment) DO NOTHING;

-- name: DeleteCustomerEmailBinding :execrows
DELETE FROM customer_email_bindings
 WHERE app_id = sqlc.arg(app_id)::uuid
   AND environment = sqlc.arg(environment);

-- name: ListCustomerEmailBindings :many
SELECT app_id::text AS app_id, environment, created_at
  FROM customer_email_bindings
 WHERE app_id = sqlc.arg(app_id)::uuid
 ORDER BY environment;

-- name: CustomerEmailBindingExists :one
SELECT EXISTS (
    SELECT 1 FROM customer_email_bindings
     WHERE app_id = sqlc.arg(app_id)::uuid
       AND environment = sqlc.arg(environment)
) AS bound;

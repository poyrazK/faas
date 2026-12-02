-- name: PutKey :execrows
-- Zero rows: the app is not live in the account.
INSERT INTO data_api_mcp_keys (app_id,sealed_key,subject,read_only,updated_at)
 SELECT a.id,sqlc.arg(sealed_key)::bytea,sqlc.arg(subject)::text,sqlc.arg(read_only)::boolean,now()
 FROM apps a
 WHERE a.id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 ON CONFLICT (app_id) DO UPDATE SET sealed_key=EXCLUDED.sealed_key,subject=EXCLUDED.subject,read_only=EXCLUDED.read_only,updated_at=now();

-- name: GetKey :one
SELECT k.sealed_key,k.subject,k.read_only,k.updated_at
 FROM data_api_mcp_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL;

-- name: DeleteKey :exec
DELETE FROM data_api_mcp_keys k USING apps a
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.id=k.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid;

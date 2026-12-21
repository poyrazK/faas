-- adr: 20261217120200
-- name: LockHostedJobApp :one
SELECT a.id FROM apps a
 WHERE a.id=sqlc.arg(app_id)::uuid AND a.account_id=sqlc.arg(account_id)::uuid
   AND coalesce(a.org_id::text,'')=sqlc.arg(org_id)::text AND a.status='active' AND a.preview_of_slug IS NULL
   AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=a.id)
 FOR SHARE OF a;

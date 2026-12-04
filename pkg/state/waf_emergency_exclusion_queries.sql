-- ADR-20261202210153: apps' exclusions of Gregale WAF emergency rules.

-- name: LockAppWAFEmergencyExclusions :exec
-- Serializes writers of one app's exclusions so the per-app limit holds.
SELECT pg_advisory_xact_lock(hashtextextended('waf-emergency-exclusions:' || sqlc.arg(app_id)::uuid::text, 0));

-- name: AppExistsForWAFEmergencyExclusion :one
SELECT EXISTS (SELECT 1 FROM apps WHERE id = sqlc.arg(app_id)::uuid)::bool;

-- name: CountAppWAFEmergencyExclusions :one
SELECT count(*)::bigint FROM app_waf_emergency_exclusions WHERE app_id = sqlc.arg(app_id)::uuid;

-- name: InsertAppWAFEmergencyExclusion :execrows
INSERT INTO app_waf_emergency_exclusions (app_id, rule_id, created_by)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(rule_id)::text, sqlc.narg(created_by)::uuid)
ON CONFLICT (app_id, rule_id) DO NOTHING;

-- name: AppWAFEmergencyExclusionExists :one
SELECT EXISTS (
    SELECT 1 FROM app_waf_emergency_exclusions
    WHERE app_id = sqlc.arg(app_id)::uuid AND rule_id = sqlc.arg(rule_id)::text
)::bool;

-- name: ListAppWAFEmergencyExclusions :many
SELECT app_id, rule_id, created_by, created_at
FROM app_waf_emergency_exclusions
WHERE app_id = sqlc.arg(app_id)::uuid
ORDER BY rule_id;

-- name: DeleteAppWAFEmergencyExclusion :execrows
DELETE FROM app_waf_emergency_exclusions
WHERE app_id = sqlc.arg(app_id)::uuid AND rule_id = sqlc.arg(rule_id)::text;

-- name: FlagTenantPlanForCustomer :many
-- The name of the customer's tenant plan in effect: the plan of its latest
-- assignment that has taken effect (ADR-20261217171317 §1). No row: none.
SELECT p.name
FROM platform_tenant_plan_assignments a
JOIN platform_tenant_plans p ON p.id = a.plan_id AND p.account_id = a.account_id
WHERE a.tenant_id = sqlc.arg(customer_id)::uuid AND a.effective_from <= now()
ORDER BY a.effective_from DESC, a.created_at DESC
LIMIT 1;

-- name: FeatureFlagLatestConfigsForAccount :many
-- Each project environment's latest published flag configuration for the
-- account, most recently published first (ADR-20261217171317 §1, §3).
SELECT l.project_id, l.environment_id, p.slug AS project_slug, e.slug AS environment_slug,
       l.version, l.config, l.created_at
FROM (
    SELECT DISTINCT ON (v.environment_id) v.project_id, v.environment_id, v.version, v.config, v.created_at
    FROM feature_flag_versions v
    WHERE v.account_id = sqlc.arg(account_id)::uuid
    ORDER BY v.environment_id, v.version DESC
) l
JOIN projects p ON p.id = l.project_id
JOIN project_environments e ON e.id = l.environment_id
ORDER BY l.created_at DESC, l.environment_id
LIMIT sqlc.arg(row_limit);

-- name: FlagExperimentPlanSegmentArms :many
-- Exposed and converted counted units by variant and whether the unit's
-- customer is now on the named plan (ADR-20261217171317 §4); plan "-"
-- means customers without a plan in effect.
SELECT u.variant,
       (COALESCE((SELECT p.name FROM platform_tenant_plan_assignments a
                  JOIN platform_tenant_plans p ON p.id = a.plan_id AND p.account_id = a.account_id
                  WHERE a.tenant_id = COALESCE(u.unit_customer_id, u.customer_id)
                    AND a.account_id = sqlc.arg(account_id)::uuid
                    AND a.effective_from <= now()
                  ORDER BY a.effective_from DESC, a.created_at DESC
                  LIMIT 1), '-') = sqlc.arg(plan_name)::text) AS member,
       count(*)::bigint AS exposed, count(u.converted_at)::bigint AS converted
FROM flag_experiment_units u
WHERE u.experiment_id = sqlc.arg(experiment_id)::uuid AND NOT u.crossed
  AND (sqlc.arg(horizon_seconds)::double precision = 0
       OR u.first_exposed_at + make_interval(secs => sqlc.arg(horizon_seconds)::double precision) <= sqlc.arg(until)::timestamptz)
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: FlagCohortsForCustomer :many
-- The keys of an environment's analytics cohorts that contain the customer,
-- for `flag inspect` (ADR-20261217171317 amendment 1).
SELECT c.key
FROM analytics_cohorts c
JOIN analytics_cohort_members m ON m.cohort_id = c.id AND m.customer_id = sqlc.arg(customer_id)::uuid
WHERE c.environment_id = sqlc.arg(environment_id)::uuid
ORDER BY c.key;

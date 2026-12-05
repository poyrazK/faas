package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
)

// ProjectReleaseGatewayEditQuery restricts reads to the already authorized
// app IDs and to the captured membership of the selected environment.
type ProjectReleaseGatewayEditQuery struct {
	AccountID, ProjectID, EnvironmentID string
	AppIDs                              []string
	Baseline, Target                    api.ProjectReleaseActivation
	Through                             time.Time
	BeforeAt                            time.Time
	BeforeID                            int64
}

type ProjectReleaseGatewayEditHistory struct {
	Edits    []EdgeRuleChange
	Coverage api.ProjectReleaseImpactEvidence
}

type ProjectReleaseGatewayEditReader interface {
	ListProjectReleaseGatewayEdits(context.Context, ProjectReleaseGatewayEditQuery) (ProjectReleaseGatewayEditHistory, error)
}

// Check every captured graph in the window. Only the coverage verdict leaves
// the store, so a missing app permission cannot disclose a historical member.
const projectReleaseGatewayEditCoverageSQL = `
WITH graphs AS (
	SELECT ev.after_members
	FROM project_release_activation_events ev
	JOIN project_environments e ON e.id = ev.environment_id
	WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3
	  AND (ev.recorded_at, ev.activation_id) >= ($4::timestamptz, $5::uuid)
	  AND (ev.recorded_at, ev.activation_id) <= ($6::timestamptz, $7::uuid)
	  AND ev.recorded_at <= $8::timestamptz
), members AS (
	SELECT DISTINCT (member->>'app_id')::uuid AS app_id
	FROM graphs
	CROSS JOIN LATERAL jsonb_array_elements(
		CASE WHEN jsonb_typeof(after_members) = 'array' THEN after_members ELSE '[]'::jsonb END
	) member
)
SELECT EXISTS (SELECT 1 FROM graphs),
       EXISTS (SELECT 1 FROM graphs WHERE jsonb_typeof(after_members) <> 'array'),
       count(*), count(a.id)
FROM members
LEFT JOIN apps a ON a.id = members.app_id AND a.id = ANY($9::uuid[])
  AND a.account_id = $1 AND a.project_id = $2 AND a.status <> 'deleted' AND a.deleted_at IS NULL`

// Find the graph in effect at each edit. The lateral subquery first chooses
// the latest activation, then the join tests membership and whether it was
// still active. Rule hosts and actions never enter the projection.
const projectReleaseGatewayEditsSQL = `
SELECT c.id, c.app_id::text, c.rule_id::text, c.operation, c.created_at,
       coalesce(c.policy_batch_id, 0), coalesce(c.policy_before_version, 0), coalesce(c.policy_after_version, 0)
FROM edge_rule_change_log c
JOIN apps a ON a.id = c.app_id AND a.account_id = $1 AND a.project_id = $2
JOIN project_environments e ON e.id = $3 AND e.account_id = a.account_id AND e.project_id = a.project_id
JOIN LATERAL (
	SELECT ev.after_members, ev.release_id, ev.recorded_at
	FROM project_release_activation_events ev
	WHERE ev.environment_id = e.id
	  AND (ev.recorded_at, ev.activation_id) >= ($4::timestamptz, $5::uuid)
	  AND (ev.recorded_at, ev.activation_id) <= ($6::timestamptz, $7::uuid)
	  AND ev.recorded_at <= c.created_at
	ORDER BY ev.recorded_at DESC, ev.activation_id DESC LIMIT 1
) graph ON graph.after_members @> jsonb_build_array(jsonb_build_object('app_id', c.app_id))
  AND NOT EXISTS (
      SELECT 1 FROM project_release_end_events ended
      WHERE ended.environment_id = e.id AND ended.release_id = graph.release_id
        AND ended.ended_at >= graph.recorded_at AND ended.ended_at <= c.created_at
  )
WHERE c.created_at > $4 AND c.created_at <= $12::timestamptz
  AND ($8::timestamptz IS NULL OR (c.created_at, c.id) < ($8::timestamptz, $9::bigint))
  AND c.app_id = ANY($10::uuid[])
  AND a.status <> 'deleted' AND a.deleted_at IS NULL
  AND (c.account_ids IS NULL OR c.account_ids @> ARRAY[a.account_id])
ORDER BY c.created_at DESC, c.id DESC
LIMIT $11`

func (s *PgStore) ListProjectReleaseGatewayEdits(ctx context.Context, q ProjectReleaseGatewayEditQuery) (ProjectReleaseGatewayEditHistory, error) {
	history := ProjectReleaseGatewayEditHistory{Coverage: api.ProjectReleaseImpactUnavailable}
	ids := make([]pgtype.UUID, 0, len(q.AppIDs))
	for _, id := range q.AppIDs {
		ids = append(ids, mustPgUUID(id))
	}
	if q.Through.IsZero() {
		q.Through = q.Target.RecordedAt
	}
	scope := []any{
		mustPgUUID(q.AccountID), mustPgUUID(q.ProjectID), mustPgUUID(q.EnvironmentID),
		q.Baseline.RecordedAt, mustPgUUID(q.Baseline.ID), q.Target.RecordedAt, mustPgUUID(q.Target.ID),
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return history, mapErr(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var recorded, missingMembership bool
	var members, visible int64
	err = tx.QueryRow(ctx, projectReleaseGatewayEditCoverageSQL, append(scope, q.Through, ids)...).
		Scan(&recorded, &missingMembership, &members, &visible)
	if err != nil {
		return history, mapErr(err)
	}
	switch {
	case recorded && visible == members && !missingMembership:
		history.Coverage = api.ProjectReleaseImpactComplete
	case visible > 0:
		history.Coverage = api.ProjectReleaseImpactPartial
	}
	if visible == 0 {
		return history, nil
	}

	rows, err := tx.Query(ctx, projectReleaseGatewayEditsSQL, append(scope,
		pgtype.Timestamptz{Time: q.BeforeAt, Valid: !q.BeforeAt.IsZero()}, q.BeforeID, ids, api.ProjectActivationInterveningPageSize+1, q.Through)...)
	if err != nil {
		return history, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var change EdgeRuleChange
		if err := rows.Scan(&change.ID, &change.AppID, &change.RuleID, &change.Operation, &change.CreatedAt,
			&change.PolicyBatchID, &change.PolicyBeforeVersion, &change.PolicyAfterVersion); err != nil {
			return history, err
		}
		history.Edits = append(history.Edits, change)
	}
	return history, rows.Err()
}

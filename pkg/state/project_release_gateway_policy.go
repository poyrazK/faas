package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// ProjectReleaseGatewayPolicyVersionPair identifies the saved rule sets at
// the two comparison times. Zero denotes a missing snapshot.
type ProjectReleaseGatewayPolicyVersionPair struct {
	AppID            string
	Baseline, Target int
}

type ProjectReleaseGatewayPolicyVersionReader interface {
	ProjectReleaseGatewayPolicyVersions(ctx context.Context, appIDs []string, from, through time.Time) ([]ProjectReleaseGatewayPolicyVersionPair, error)
}

const projectReleaseGatewayPolicyVersionsSQL = `
SELECT a.id::text, coalesce(baseline.version, 0), coalesce(target.version, 0)
FROM unnest($1::uuid[]) AS a(id)
LEFT JOIN LATERAL (
	SELECT version FROM edge_rule_set_versions
	WHERE app_id = a.id AND created_at <= $2
	ORDER BY version DESC LIMIT 1
) baseline ON true
LEFT JOIN LATERAL (
	SELECT version FROM edge_rule_set_versions
	WHERE app_id = a.id AND created_at <= $3
	ORDER BY version DESC LIMIT 1
) target ON true`

func (s *PgStore) ProjectReleaseGatewayPolicyVersions(ctx context.Context, appIDs []string, from, through time.Time) ([]ProjectReleaseGatewayPolicyVersionPair, error) {
	ids := make([]pgtype.UUID, 0, len(appIDs))
	for _, id := range appIDs {
		ids = append(ids, mustPgUUID(id))
	}
	rows, err := s.pool.Query(ctx, projectReleaseGatewayPolicyVersionsSQL, ids, from, through)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	pairs := make([]ProjectReleaseGatewayPolicyVersionPair, 0, len(appIDs))
	for rows.Next() {
		var pair ProjectReleaseGatewayPolicyVersionPair
		if err := rows.Scan(&pair.AppID, &pair.Baseline, &pair.Target); err != nil {
			return nil, err
		}
		pairs = append(pairs, pair)
	}
	return pairs, rows.Err()
}

func (m *MemStore) ProjectReleaseGatewayPolicyVersions(_ context.Context, appIDs []string, from, through time.Time) ([]ProjectReleaseGatewayPolicyVersionPair, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pairs := make([]ProjectReleaseGatewayPolicyVersionPair, 0, len(appIDs))
	for _, id := range appIDs {
		pair := ProjectReleaseGatewayPolicyVersionPair{AppID: id}
		versions := m.edgeRuleSetVersions[id]
		for i := len(versions) - 1; i >= 0; i-- {
			version := versions[i]
			if pair.Target == 0 && !version.CreatedAt.After(through) {
				pair.Target = version.Version
			}
			if !version.CreatedAt.After(from) {
				pair.Baseline = version.Version
				break
			}
		}
		pairs = append(pairs, pair)
	}
	return pairs, nil
}

package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ComputeGatewayInventoryMaxAge bounds the public proxy's cached inventory
// and the grace period before cache verification can trust a new roster.
const ComputeGatewayInventoryMaxAge = 10 * time.Minute

type CacheInspectionRoster struct {
	Generation int64
	Stable     bool
	Nodes      []ComputeNode
}

// ObserveCacheInspectionRoster starts the grace period for a committed roster
// change. The statement snapshot must see that generation before dating it.
func (s *PgStore) ObserveCacheInspectionRoster(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		WITH observed AS MATERIALIZED (
			SELECT generation FROM cache_inspection_roster_guard WHERE observed_at IS NULL
		)
		UPDATE cache_inspection_roster_guard AS guard SET observed_at = clock_timestamp()
		FROM observed WHERE guard.generation = observed.generation AND guard.observed_at IS NULL
	`)
	return err
}

// ReadCacheInspectionRoster reads the roster and its generation in one
// snapshot. A newly observed roster can still differ from a serving edge's
// inventory until that edge's last usable snapshot has expired.
func (s *PgStore) ReadCacheInspectionRoster(ctx context.Context) (CacheInspectionRoster, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT guard.generation,
		       COALESCE(guard.observed_at < statement_timestamp() - $1 * interval '1 second', false),
		       node.id::text, node.gateway_target_url
		FROM cache_inspection_roster_guard guard
		LEFT JOIN compute_nodes node ON node.active AND NULLIF(BTRIM(node.gateway_target_url), '') IS NOT NULL
		ORDER BY node.name
		LIMIT $2
	`, ComputeGatewayInventoryMaxAge.Seconds(), api.TrafficRuntimeObservationMaxNodes+1)
	if err != nil {
		return CacheInspectionRoster{}, err
	}
	defer rows.Close()
	var out CacheInspectionRoster
	for rows.Next() {
		var id, url *string
		if err := rows.Scan(&out.Generation, &out.Stable, &id, &url); err != nil {
			return CacheInspectionRoster{}, err
		}
		if id != nil {
			out.Nodes = append(out.Nodes, ComputeNode{ID: *id, GatewayTargetURL: url, Active: true})
		}
	}
	return out, rows.Err()
}

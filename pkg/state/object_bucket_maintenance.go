package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ObjectBucketMaintenanceStore reads a live bucket for background recovery.
// GetObjectBucket hides an environment clone's target bucket until the clone
// is ready, but its versioning and inventory jobs run before that
// (ADR-20261103160000). Never answer a customer request from it.
type ObjectBucketMaintenanceStore interface {
	GetObjectBucketForMaintenance(ctx context.Context, accountID, appID, id string) (ObjectBucket, error)
}

var (
	_ ObjectBucketMaintenanceStore = (*PgStore)(nil)
	_ ObjectBucketMaintenanceStore = (*MemStore)(nil)
)

func (s *PgStore) GetObjectBucketForMaintenance(ctx context.Context, accountID, appID, id string) (ObjectBucket, error) {
	b, err := sqlc.New().ObjectBucketGetForMaintenance(ctx, s.pool, sqlc.ObjectBucketGetForMaintenanceParams{AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), ID: mustPgUUID(id)})
	if err != nil {
		return ObjectBucket{}, mapErr(err)
	}
	return objectBucketFromSQL(b), nil
}

func (m *MemStore) GetObjectBucketForMaintenance(_ context.Context, accountID, appID, id string) (ObjectBucket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objectBuckets[id]
	if !ok || b.AccountID != accountID || b.AppID != appID || b.State == "deleted" {
		return ObjectBucket{}, ErrNotFound
	}
	return b, nil
}

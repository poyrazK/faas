package state

import (
	"context"
	"errors"
)

var ErrManagedPostgresAdmissionFenced = errors.New("state: managed postgres cutover admission fenced")

// ManagedPostgresAdmissionReader is the scheduler's durable admission check.
// The PostgreSQL trigger is the authoritative guard against concurrent changes.
type ManagedPostgresAdmissionReader interface {
	ManagedPostgresAdmissionFenced(context.Context, string) (bool, error)
}

var (
	_ ManagedPostgresAdmissionReader = (*PgStore)(nil)
	_ ManagedPostgresAdmissionReader = (*MemStore)(nil)
)

func (s *PgStore) ManagedPostgresAdmissionFenced(ctx context.Context, appID string) (bool, error) {
	var fenced bool
	err := s.pool.QueryRow(ctx, `-- name: ManagedPostgresAdmissionFenced :one
SELECT (a.managed_postgres_admission_cutover_id IS NOT NULL OR EXISTS
 (SELECT 1 FROM single_writer_release_runtime r WHERE r.app_id=a.id AND r.phase<>'published'))
FROM apps a WHERE a.id=$1::uuid`, appID).Scan(&fenced)
	return fenced, mapErr(err)
}

func (m *MemStore) ManagedPostgresAdmissionFenced(ctx context.Context, appID string) (bool, error) {
	_, err := m.AppByID(ctx, appID)
	return false, err
}

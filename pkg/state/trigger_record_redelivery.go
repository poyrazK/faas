// adr: 20261231180000

package state

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// TriggerRecordStorageRedeliverer has a trigger's unfinished records among
// items delivered from storage (ListDueExternalTriggerReplays), because their
// broker no longer has them.
type TriggerRecordStorageRedeliverer interface {
	RedeliverTriggerRecordsFromStorage(ctx context.Context, triggerID string, items []string) error
	// RescueOverdueTriggerRecords does the same for the records the broker
	// should have handed over again before overdueBefore, and counts them.
	RescueOverdueTriggerRecords(ctx context.Context, triggerID string, overdueBefore time.Time) (int64, error)
}

// RedeliverTriggerRecordsFromStorage implements TriggerRecordStorageRedeliverer.
func (s *PgStore) RedeliverTriggerRecordsFromStorage(ctx context.Context, triggerID string, items []string) error {
	if err := s.triggerQueries().RedeliverTriggerRecordsFromStorage(ctx, s.pool, sqlc.RedeliverTriggerRecordsFromStorageParams{
		TriggerID: mustPgUUID(triggerID), ItemIdentifiers: items,
	}); err != nil {
		return fmt.Errorf("redeliver trigger records from storage: %w", err)
	}
	return nil
}

// RedeliverTriggerRecordsFromStorage implements TriggerRecordStorageRedeliverer.
func (m *MemStore) RedeliverTriggerRecordsFromStorage(_ context.Context, triggerID string, items []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.records {
		if r.TriggerID.String() != triggerID || !slices.Contains(items, r.ItemIdentifier) {
			continue
		}
		switch r.State {
		case "pending", "retry", "claimed":
			r.OperatorReplay = true
			m.records[id] = r
		}
	}
	return nil
}

// RescueOverdueTriggerRecords implements TriggerRecordStorageRedeliverer.
func (s *PgStore) RescueOverdueTriggerRecords(ctx context.Context, triggerID string, overdueBefore time.Time) (int64, error) {
	n, err := s.triggerQueries().RescueOverdueTriggerRecords(ctx, s.pool, sqlc.RescueOverdueTriggerRecordsParams{
		TriggerID: mustPgUUID(triggerID), OverdueBefore: pgtype.Timestamptz{Time: overdueBefore, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("rescue overdue trigger records: %w", err)
	}
	return n, nil
}

// RescueOverdueTriggerRecords implements TriggerRecordStorageRedeliverer.
func (m *MemStore) RescueOverdueTriggerRecords(_ context.Context, triggerID string, overdueBefore time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, r := range m.records {
		overdue := (r.State == "pending" || r.State == "retry") && r.NextFireAt.Time.Before(overdueBefore)
		lapsed := r.State == "claimed" && r.ClaimExpiresAt.Valid && r.ClaimExpiresAt.Time.Before(overdueBefore)
		if r.TriggerID.String() == triggerID && !r.OperatorReplay && !r.WorkPolicyName.Valid && (overdue || lapsed) {
			r.OperatorReplay = true
			m.records[id] = r
			n++
		}
	}
	return n, nil
}

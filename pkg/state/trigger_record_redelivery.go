// adr: 20261231180000

package state

import (
	"context"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// TriggerRecordStorageRedeliverer has a trigger's unfinished records among
// items delivered from storage (ListDueExternalTriggerReplays), because their
// broker no longer has them.
type TriggerRecordStorageRedeliverer interface {
	RedeliverTriggerRecordsFromStorage(ctx context.Context, triggerID string, items []string) error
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

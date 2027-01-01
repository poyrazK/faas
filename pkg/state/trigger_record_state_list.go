// adr: 20261231100000

package state

import (
	"context"
	"fmt"
	"sort"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// TriggerRecordStateLister lists a trigger's newest records in one state. It
// is optional, like TriggerRecordStateCounter.
type TriggerRecordStateLister interface {
	ListTriggerRecordsInState(ctx context.Context, triggerID, recordState string, limit int32) ([]sqlc.TriggerRecord, error)
}

// ListTriggerRecordsInState lists the trigger's newest records in recordState.
func (s *PgStore) ListTriggerRecordsInState(ctx context.Context, triggerID, recordState string, limit int32) ([]sqlc.TriggerRecord, error) {
	rows, err := s.triggerQueries().ListTriggerRecordsInState(ctx, s.pool, sqlc.ListTriggerRecordsInStateParams{
		TriggerID: mustPgUUID(triggerID), State: recordState, Limit: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list trigger records in state %s: %w", recordState, err)
	}
	out := make([]sqlc.TriggerRecord, len(rows))
	for i, r := range rows {
		out[i] = listTriggerRecordRowToTriggerRecord(sqlc.ListTriggerRecordsForTriggerRow(r))
	}
	return out, nil
}

// ListTriggerRecordsInState lists the trigger's newest records in recordState.
func (m *MemStore) ListTriggerRecordsInState(_ context.Context, triggerID, recordState string, limit int32) ([]sqlc.TriggerRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []sqlc.TriggerRecord{}
	for _, r := range m.records {
		if r.TriggerID.String() == triggerID && r.State == recordState {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ReceivedAt.Time.After(out[j].ReceivedAt.Time) })
	if len(out) > int(limit) {
		out = out[:limit]
	}
	return out, nil
}

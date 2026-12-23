package state

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SavedFunnelAlertStore reads the comparisons recorded with scheduled alert transitions.
type SavedFunnelAlertStore interface {
	ListSavedFunnelAlerts(ctx context.Context, reportID, before string, limit int) ([]api.FunnelAlertHistoryEntry, error)
	GetSavedFunnelAlert(ctx context.Context, reportID, id string) (api.FunnelAlertSnapshot, error)
}

var _ SavedFunnelAlertStore = (*PgStore)(nil)
var _ SavedFunnelAlertStore = (*MemStore)(nil)

func (s *PgStore) ListSavedFunnelAlerts(ctx context.Context, reportID, before string, limit int) ([]api.FunnelAlertHistoryEntry, error) {
	rows, err := sqlc.New().ListSavedFunnelAlerts(ctx, s.pool, sqlc.ListSavedFunnelAlertsParams{
		SavedInsightID: uuidToPgtype(reportID), BeforeID: uuidToPgtype(before), PageSize: int32(limit),
	})
	if err != nil {
		return nil, savedInsightErr("list funnel alert history", err)
	}
	entries := make([]api.FunnelAlertHistoryEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, api.FunnelAlertHistoryEntry{
			ID: pgUUIDString(row.ID), OccurredAt: row.OccurredAt.Time.UTC(),
			Transition: row.Transition, Drop: row.DropFraction,
		})
	}
	return entries, nil
}

func (s *PgStore) GetSavedFunnelAlert(ctx context.Context, reportID, id string) (api.FunnelAlertSnapshot, error) {
	raw, err := sqlc.New().GetSavedFunnelAlert(ctx, s.pool, sqlc.GetSavedFunnelAlertParams{
		SavedInsightID: uuidToPgtype(reportID), ID: uuidToPgtype(id),
	})
	if err != nil {
		return api.FunnelAlertSnapshot{}, savedInsightErr("get funnel alert", err)
	}
	return decodeSavedFunnelAlert(raw)
}

type savedFunnelAlertRecord struct {
	entry    api.FunnelAlertHistoryEntry
	snapshot []byte
}

// recordSavedFunnelAlert runs under the same lock as settling the alert.
func (m *MemStore) recordSavedFunnelAlert(reportID string, alert api.FunnelAlertSnapshot) error {
	rows := m.savedFunnelAlerts[reportID]
	if slices.ContainsFunc(rows, func(row savedFunnelAlertRecord) bool { return row.entry.ID == alert.ID }) {
		return ErrConflict
	}
	raw, err := json.Marshal(alert)
	if err != nil {
		return fmt.Errorf("encode saved funnel alert: %w", err)
	}
	rows = append(rows, savedFunnelAlertRecord{entry: alert.FunnelAlertHistoryEntry, snapshot: raw})
	slices.SortFunc(rows, func(a, b savedFunnelAlertRecord) int {
		if c := b.entry.OccurredAt.Compare(a.entry.OccurredAt); c != 0 {
			return c
		}
		return compareStrings(b.entry.ID, a.entry.ID)
	})
	if m.savedFunnelAlerts == nil {
		m.savedFunnelAlerts = make(map[string][]savedFunnelAlertRecord)
	}
	m.savedFunnelAlerts[reportID] = rows
	return nil
}

func (m *MemStore) ListSavedFunnelAlerts(_ context.Context, reportID, before string, limit int) ([]api.FunnelAlertHistoryEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.savedFunnelAlerts[reportID]
	if before != "" {
		i := slices.IndexFunc(rows, func(row savedFunnelAlertRecord) bool { return row.entry.ID == before })
		if i < 0 {
			return []api.FunnelAlertHistoryEntry{}, nil
		}
		rows = rows[i+1:]
	}
	rows = rows[:min(limit, len(rows))]
	entries := make([]api.FunnelAlertHistoryEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, row.entry)
	}
	return entries, nil
}

func (m *MemStore) GetSavedFunnelAlert(_ context.Context, reportID, id string) (api.FunnelAlertSnapshot, error) {
	m.mu.Lock()
	rows := m.savedFunnelAlerts[reportID]
	i := slices.IndexFunc(rows, func(row savedFunnelAlertRecord) bool { return row.entry.ID == id })
	var raw []byte
	if i >= 0 {
		raw = rows[i].snapshot
	}
	m.mu.Unlock()
	if raw == nil {
		return api.FunnelAlertSnapshot{}, ErrNotFound
	}
	return decodeSavedFunnelAlert(raw)
}

func decodeSavedFunnelAlert(raw []byte) (api.FunnelAlertSnapshot, error) {
	var alert api.FunnelAlertSnapshot
	if err := json.Unmarshal(raw, &alert); err != nil {
		return api.FunnelAlertSnapshot{}, fmt.Errorf("decode saved funnel alert: %w", err)
	}
	return alert, nil
}

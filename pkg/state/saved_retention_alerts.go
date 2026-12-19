package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type SavedRetentionAlertStore interface {
	GetSavedRetentionAlert(ctx context.Context, reportID, id string) (api.RetentionAlertSnapshot, error)
	ListSavedRetentionMissedAccounts(ctx context.Context, reportID, id string, segment int, after string, limit int) ([]string, int64, error)
}

type SavedRetentionMissedAccount struct {
	Segment    int
	CustomerID string
}

type savedRetentionAlertRow struct {
	snapshot []byte
	missed   []SavedRetentionMissedAccount
}

func (s *PgStore) GetSavedRetentionAlert(ctx context.Context, reportID, id string) (api.RetentionAlertSnapshot, error) {
	raw, err := sqlc.New().GetSavedRetentionAlert(ctx, s.pool, sqlc.GetSavedRetentionAlertParams{
		SavedInsightID: uuidToPgtype(reportID), ID: uuidToPgtype(id),
	})
	if err != nil {
		return api.RetentionAlertSnapshot{}, savedInsightErr("get retention alert", err)
	}
	return decodeSavedRetentionAlert(raw)
}

func insertSavedRetentionMissedAccounts(ctx context.Context, db sqlc.DBTX, reportID, alertID pgtype.UUID, missed []SavedRetentionMissedAccount) error {
	if len(missed) == 0 {
		return nil
	}
	args := sqlc.InsertSavedRetentionMissedAccountsParams{
		SavedInsightID: reportID, AlertID: alertID,
		CustomerIds: make([]pgtype.UUID, 0, len(missed)), SegmentIndexes: make([]int32, 0, len(missed)),
	}
	for _, row := range missed {
		args.CustomerIds = append(args.CustomerIds, uuidToPgtype(row.CustomerID))
		args.SegmentIndexes = append(args.SegmentIndexes, int32(row.Segment))
	}
	return sqlc.New().InsertSavedRetentionMissedAccounts(ctx, db, args)
}

func (s *PgStore) ListSavedRetentionMissedAccounts(ctx context.Context, reportID, id string, segment int, after string, limit int) ([]string, int64, error) {
	rows, err := sqlc.New().ListSavedRetentionMissedAccounts(ctx, s.pool, sqlc.ListSavedRetentionMissedAccountsParams{
		SavedInsightID: uuidToPgtype(reportID), AlertID: uuidToPgtype(id), SegmentIndex: int32(segment),
		AfterID: uuidToPgtype(after), PageLimit: int32(limit),
	})
	if err != nil {
		return nil, 0, savedInsightErr("list retention alert accounts", err)
	}
	ids := make([]string, 0, len(rows))
	var total int64
	for _, row := range rows {
		total = row.Total
		if row.CustomerID.Valid {
			ids = append(ids, pgUUIDString(row.CustomerID))
		}
	}
	return ids, total, nil
}

// recordSavedRetentionAlert runs under the same lock as alert settlement.
func (m *MemStore) recordSavedRetentionAlert(reportID string, alert api.RetentionAlertSnapshot, missed []SavedRetentionMissedAccount) error {
	raw, err := json.Marshal(alert)
	if err != nil {
		return fmt.Errorf("encode saved retention alert: %w", err)
	}
	if m.savedRetentionAlerts == nil {
		m.savedRetentionAlerts = make(map[string]map[string]savedRetentionAlertRow)
	}
	rows := m.savedRetentionAlerts[reportID]
	if rows == nil {
		rows = make(map[string]savedRetentionAlertRow)
		m.savedRetentionAlerts[reportID] = rows
	}
	if _, exists := rows[alert.ID]; !exists {
		accounts := slices.Clone(missed)
		slices.SortFunc(accounts, func(a, b SavedRetentionMissedAccount) int {
			if a.Segment != b.Segment {
				return cmp.Compare(a.Segment, b.Segment)
			}
			return cmp.Compare(a.CustomerID, b.CustomerID)
		})
		rows[alert.ID] = savedRetentionAlertRow{snapshot: raw, missed: accounts}
	}
	return nil
}

func (m *MemStore) GetSavedRetentionAlert(_ context.Context, reportID, id string) (api.RetentionAlertSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.savedRetentionAlerts[reportID][id]
	if !ok {
		return api.RetentionAlertSnapshot{}, ErrNotFound
	}
	return decodeSavedRetentionAlert(row.snapshot)
}

func (m *MemStore) ListSavedRetentionMissedAccounts(_ context.Context, reportID, id string, segment int, after string, limit int) ([]string, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	alert, ok := m.savedRetentionAlerts[reportID][id]
	if !ok {
		return nil, 0, ErrNotFound
	}
	accountID := m.savedInsights[reportID].AccountID
	ids := make([]string, 0, limit)
	var total int64
	for _, row := range alert.missed {
		if row.Segment != segment {
			continue
		}
		account, ok := m.platformTenants[row.CustomerID]
		if !ok || account.AccountID != accountID {
			continue
		}
		total++
		if row.CustomerID > after && len(ids) < limit {
			ids = append(ids, row.CustomerID)
		}
	}
	return ids, total, nil
}

func decodeSavedRetentionAlert(raw []byte) (api.RetentionAlertSnapshot, error) {
	var alert api.RetentionAlertSnapshot
	if err := json.Unmarshal(raw, &alert); err != nil {
		return api.RetentionAlertSnapshot{}, fmt.Errorf("decode saved retention alert: %w", err)
	}
	return alert, nil
}

package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DatabaseSwitchVerificationReceipts struct {
	LatestAttempt *api.PostgresRestoreSwitchVerification
	LastPass      *api.PostgresRestoreSwitchVerification
}

type DatabaseSwitchVerificationStore interface {
	RecordDatabaseSwitchVerification(context.Context, string, api.PostgresRestoreSwitchVerification) error
	DatabaseSwitchVerificationReceipts(context.Context, string, string) (DatabaseSwitchVerificationReceipts, error)
}

var (
	_ DatabaseSwitchVerificationStore = (*MemStore)(nil)
	_ DatabaseSwitchVerificationStore = (*PgStore)(nil)
)

func validDatabaseSwitchVerification(account string, receipt api.PostgresRestoreSwitchVerification) bool {
	return api.ValidDeploymentResponseCheckID(account) && api.ValidDeploymentResponseCheckID(receipt.SwitchID) &&
		api.ValidDeploymentResponseCheckID(receipt.AppID) && receipt.Scope != "" &&
		api.ValidDeploymentResponseCheckID(receipt.AttemptID) && len(receipt.AttemptID) == 36 &&
		receipt.AttemptedAt != nil && !receipt.AttemptedAt.IsZero()
}

func (m *MemStore) RecordDatabaseSwitchVerification(_ context.Context, account string, receipt api.PostgresRestoreSwitchVerification) error {
	if !validDatabaseSwitchVerification(account, receipt) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sw, ok := m.databaseSwitches[receipt.SwitchID]
	if !ok || sw.AccountID != account || sw.AppID != receipt.AppID || sw.Scope != receipt.Scope {
		return ErrNotFound
	}
	at := receipt.AttemptedAt.UTC().Truncate(time.Microsecond)
	receipt.AttemptedAt = &at
	slots := m.databaseSwitchVerifications[receipt.SwitchID]
	slots.LatestAttempt = newestDatabaseSwitchVerification(slots.LatestAttempt, &receipt)
	if receipt.Verification.Status == api.RestoreSwitchVerificationPassed {
		slots.LastPass = newestDatabaseSwitchVerification(slots.LastPass, &receipt)
	}
	if m.databaseSwitchVerifications == nil {
		m.databaseSwitchVerifications = make(map[string]DatabaseSwitchVerificationReceipts)
	}
	m.databaseSwitchVerifications[receipt.SwitchID] = slots
	return nil
}

func (m *MemStore) DatabaseSwitchVerificationReceipts(_ context.Context, account, id string) (DatabaseSwitchVerificationReceipts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sw, ok := m.databaseSwitches[id]; !ok || sw.AccountID != account {
		return DatabaseSwitchVerificationReceipts{}, ErrNotFound
	}
	slots := m.databaseSwitchVerifications[id]
	return DatabaseSwitchVerificationReceipts{
		LatestAttempt: cloneDatabaseSwitchVerification(slots.LatestAttempt),
		LastPass:      cloneDatabaseSwitchVerification(slots.LastPass),
	}, nil
}

func newestDatabaseSwitchVerification(current, receipt *api.PostgresRestoreSwitchVerification) *api.PostgresRestoreSwitchVerification {
	if current == nil || receipt.AttemptedAt.After(*current.AttemptedAt) ||
		receipt.AttemptedAt.Equal(*current.AttemptedAt) && receipt.AttemptID > current.AttemptID {
		return cloneDatabaseSwitchVerification(receipt)
	}
	return current
}

func cloneDatabaseSwitchVerification(in *api.PostgresRestoreSwitchVerification) *api.PostgresRestoreSwitchVerification {
	if in == nil {
		return nil
	}
	out := *in
	out.AttemptedAt = cloneTimePtr(in.AttemptedAt)
	out.Verification.CheckedAt = cloneTimePtr(in.Verification.CheckedAt)
	return &out
}

func (s *PgStore) RecordDatabaseSwitchVerification(ctx context.Context, account string, receipt api.PostgresRestoreSwitchVerification) error {
	if !validDatabaseSwitchVerification(account, receipt) {
		return ErrInvalidArgument
	}
	at := receipt.AttemptedAt.UTC().Truncate(time.Microsecond)
	receipt.AttemptedAt = &at
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	saved, err := sqlc.New().SaveReleaseDatabaseSwitchVerification(ctx, s.pool, sqlc.SaveReleaseDatabaseSwitchVerificationParams{
		AccountID: mustPgUUID(account), SwitchID: mustPgUUID(receipt.SwitchID), AppID: mustPgUUID(receipt.AppID), Scope: receipt.Scope,
		AttemptID: mustPgUUID(receipt.AttemptID), AttemptedAt: pgTimestamptzUTC(at), Receipt: raw,
		Passed: receipt.Verification.Status == api.RestoreSwitchVerificationPassed,
	})
	if err != nil {
		return mapErr(err)
	}
	if !saved {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) DatabaseSwitchVerificationReceipts(ctx context.Context, account, id string) (DatabaseSwitchVerificationReceipts, error) {
	var out DatabaseSwitchVerificationReceipts
	rows, err := sqlc.New().ListReleaseDatabaseSwitchVerifications(ctx, s.pool, sqlc.ListReleaseDatabaseSwitchVerificationsParams{
		AccountID: mustPgUUID(account), SwitchID: mustPgUUID(id),
	})
	if err != nil {
		return out, mapErr(err)
	}
	if len(rows) == 0 {
		return out, ErrNotFound
	}
	for _, row := range rows {
		var target **api.PostgresRestoreSwitchVerification
		switch row.Slot {
		case "latest_attempt":
			target = &out.LatestAttempt
		case "last_pass":
			target = &out.LastPass
		default:
			continue
		}
		if err := json.Unmarshal(row.Receipt, target); err != nil {
			return DatabaseSwitchVerificationReceipts{}, err
		}
	}
	return out, nil
}

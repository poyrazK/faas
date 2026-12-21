package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DatabaseSwitchVerificationReceipts struct {
	LatestAttempt *api.PostgresRestoreSwitchVerification
	LastPass      *api.PostgresRestoreSwitchVerification
}

// RestoreSwitchVerificationStore keeps restore switch verification receipts.
type RestoreSwitchVerificationStore interface {
	RecordDatabaseSwitchVerification(context.Context, string, api.PostgresRestoreSwitchVerification) error
	DatabaseSwitchVerificationReceipts(context.Context, string, string) (DatabaseSwitchVerificationReceipts, error)
}

var (
	_ RestoreSwitchVerificationStore = (*MemStore)(nil)
	_ RestoreSwitchVerificationStore = (*PgStore)(nil)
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
	saved, err := sqlc.New().SaveRestoreSwitchVerificationReceipt(ctx, s.pool, sqlc.SaveRestoreSwitchVerificationReceiptParams{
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

// A manual check leases observation work only. The binding operation stays
// terminal for cancellation, release history, quota and older workers.
func (sw DatabaseSwitch) RecheckingHealth() bool {
	return sw.Phase == DatabaseSwitchCompleted && sw.HealthStatus == "failed" && sw.Verification != nil && sw.Verification.Current != nil && sw.Verification.Current.Status == "checking"
}

// CheckingHealth covers both automatic verification and an explicit recheck.
func (sw DatabaseSwitch) CheckingHealth() bool {
	return sw.Phase == DatabaseSwitchResuming && sw.HealthStatus == "checking" || sw.RecheckingHealth()
}

func (sw DatabaseSwitch) WorkPending() bool {
	return !DatabaseSwitchTerminal(sw.Phase) || sw.RecheckingHealth()
}

type DatabaseSwitchVerificationStore interface {
	QueueDatabaseSwitchVerification(context.Context, DatabaseSwitch, time.Time) (DatabaseSwitch, error)
}

func marshalVerification(v *api.DatabaseSwitchVerification) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func copyRun(run api.DatabaseSwitchVerificationRun) api.DatabaseSwitchVerificationRun {
	run.Probes = slices.Clone(run.Probes)
	run.StableSince, run.FinishedAt = utcTimePtr(run.StableSince), utcTimePtr(run.FinishedAt)
	if run.LastFailure != nil {
		failure := *run.LastFailure
		run.LastFailure = &failure
	}
	return run
}

func copyVerification(v *api.DatabaseSwitchVerification) *api.DatabaseSwitchVerification {
	if v == nil {
		return nil
	}
	out := *v
	if v.Current != nil {
		current := copyRun(*v.Current)
		out.Current = &current
	}
	out.History = slices.Clone(v.History)
	for i, run := range out.History {
		out.History[i] = copyRun(run)
	}
	return &out
}

func sameVerificationRun(a, b DatabaseSwitch) bool {
	return a.Verification != nil && a.Verification.Current != nil && b.Verification != nil && b.Verification.Current != nil && a.Verification.Current.ID == b.Verification.Current.ID
}

func nextVerification(sw DatabaseSwitch, now time.Time) (*api.DatabaseSwitchVerification, error) {
	if sw.Phase != DatabaseSwitchCompleted || sw.HealthStatus != "failed" || sw.KeepsRelease() || sw.ActivatedAt == nil || sw.FinishedAt == nil || sw.MigrationOperationID != "" || sw.LeaseToken != "" {
		return nil, ErrConflict
	}
	v := copyVerification(sw.Verification)
	if v == nil || v.Current == nil {
		// Older switches have a terminal result without per-path evidence.
		v = &api.DatabaseSwitchVerification{Policy: api.DefaultDatabaseSwitchHealthPolicy(), Current: &api.DatabaseSwitchVerificationRun{
			ID: sw.ID, Status: "failed", StartedAt: *sw.ActivatedAt, FinishedAt: utcTimePtr(sw.FinishedAt), Code: sw.FailureCode,
		}}
	}
	if v.Current.Status != "failed" || v.Policy.Validate() != nil {
		return nil, ErrConflict
	}
	// Retain the automatic result and the four most recent previous retries.
	v.History = append(v.History, *v.Current)
	if len(v.History) > 5 {
		v.History = append(v.History[:1], v.History[len(v.History)-4:]...)
	}
	v.Current = &api.DatabaseSwitchVerificationRun{ID: uuid.NewString(), Status: "checking", StartedAt: now.UTC()}
	return v, nil
}

func (m *MemStore) QueueDatabaseSwitchVerification(ctx context.Context, expected DatabaseSwitch, now time.Time) (DatabaseSwitch, error) {
	if err := ctx.Err(); err != nil {
		return DatabaseSwitch{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sw, ok := m.databaseSwitches[expected.ID]
	if !ok || sw.AppID != expected.AppID || sw.AccountID != expected.AccountID {
		return DatabaseSwitch{}, ErrNotFound
	}
	if (sw.Verification != nil || expected.Verification != nil) && !sameVerificationRun(sw, expected) {
		return DatabaseSwitch{}, ErrConflict
	}
	v, err := nextVerification(sw, now)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	sw.Verification, sw.UpdatedAt, sw.RetryAt = v, now.UTC(), now.UTC()
	m.databaseSwitches[sw.ID] = sw
	return copyDatabaseSwitch(sw), nil
}

func (s *PgStore) QueueDatabaseSwitchVerification(ctx context.Context, sw DatabaseSwitch, now time.Time) (DatabaseSwitch, error) {
	v, err := nextVerification(sw, now)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	expected, err := marshalVerification(sw.Verification)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	next, err := marshalVerification(v)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	row, err := sqlc.New().QueueReleaseDatabaseSwitchVerification(ctx, s.pool, sqlc.QueueReleaseDatabaseSwitchVerificationParams{
		ID: mustPgUUID(sw.ID), AccountID: mustPgUUID(sw.AccountID), AppID: mustPgUUID(sw.AppID), Now: pgTimestamptzUTC(now), Expected: expected, Verification: next,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return DatabaseSwitch{}, ErrConflict
	}
	if err != nil {
		return DatabaseSwitch{}, mapErr(err)
	}
	return databaseSwitchFromRow(row)
}

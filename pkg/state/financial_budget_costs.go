package state

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FinancialDatabaseUsage is one managed database's usage in a month and the
// workloads it was bound to (ADR-20270101150000).
type FinancialDatabaseUsage struct {
	DatabaseID          string
	Name                string
	ComputeUnitSeconds  int64
	StorageByteSeconds  int64
	HistoryByteSeconds  int64
	SnapshotByteSeconds int64
	EgressBytes         int64
	Users               []financial.Attribution
}

// FinancialModelSpend is AI gateway spend by one app, or by no app. Supplied
// spend is on models Gregale bills; the rest is billed by the provider.
type FinancialModelSpend struct {
	Supplied    bool
	Attribution financial.Attribution
	Millicents  int64
}

// FinancialBudgetCostStore reads the usage behind the combined budget meters.
type FinancialBudgetCostStore interface {
	// FinancialDatabaseUsage also returns how far provider reports reach for
	// every ready database; it is zero when there is none to wait for.
	FinancialDatabaseUsage(ctx context.Context, subject string, start, end time.Time) ([]FinancialDatabaseUsage, time.Time, error)
	FinancialModelSpend(ctx context.Context, subject string, start, end time.Time) ([]FinancialModelSpend, error)
}

var _ FinancialBudgetCostStore = (*PgStore)(nil)

func (s *PgStore) FinancialDatabaseUsage(ctx context.Context, subject string, start, end time.Time) ([]FinancialDatabaseUsage, time.Time, error) {
	id, err := parsePgUUID(subject)
	if err != nil || !start.Before(end) {
		return nil, time.Time{}, ErrInvalidArgument
	}
	q, limit := sqlc.New(), int32(api.FinancialAllocationMax+1)
	// Read how far the reports reach before the usage, so a report landing
	// between the reads never makes the usage look newer than it is.
	reached, err := q.FinancialDatabaseUsageThrough(ctx, s.pool, id)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("state: read database usage coverage: %w", mapErr(err))
	}
	rows, err := q.FinancialDatabaseUsage(ctx, s.pool, sqlc.FinancialDatabaseUsageParams{SubjectID: id, PeriodStart: financialTimestamp(start), PeriodEnd: financialTimestamp(end), RowLimit: limit})
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("state: read database usage: %w", mapErr(err))
	}
	users, err := q.FinancialDatabaseUsers(ctx, s.pool, sqlc.FinancialDatabaseUsersParams{SubjectID: id, PeriodStart: financialTimestamp(start), PeriodEnd: financialTimestamp(end), RowLimit: limit})
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("state: read database users: %w", mapErr(err))
	}
	if len(rows) > api.FinancialAllocationMax || len(users) > api.FinancialAllocationMax {
		return nil, time.Time{}, ErrFinancialAllocationLimit
	}
	bound := map[pgtype.UUID][]financial.Attribution{}
	for _, u := range users {
		bound[u.DatabaseID] = append(bound[u.DatabaseID], financial.Attribution{
			AppID: pgUUIDString(u.AppID), ProjectID: pgUUIDStringOrEmpty(u.ProjectID), EnvironmentID: pgUUIDStringOrEmpty(u.EnvironmentID)})
	}
	out := make([]FinancialDatabaseUsage, 0, len(rows))
	for _, r := range rows {
		out = append(out, FinancialDatabaseUsage{DatabaseID: pgUUIDString(r.DatabaseID), Name: r.Name, ComputeUnitSeconds: r.ComputeUnitSeconds,
			StorageByteSeconds: r.StorageByteSeconds, HistoryByteSeconds: r.HistoryByteSeconds, SnapshotByteSeconds: r.SnapshotByteSeconds,
			EgressBytes: r.EgressBytes, Users: bound[r.DatabaseID]})
	}
	if reached.InfinityModifier != pgtype.Finite {
		return out, time.Time{}, nil
	}
	return out, reached.Time.UTC(), nil
}

func (s *PgStore) FinancialModelSpend(ctx context.Context, subject string, start, end time.Time) ([]FinancialModelSpend, error) {
	id, err := parsePgUUID(subject)
	if err != nil || !start.Before(end) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().FinancialModelSpend(ctx, s.pool, sqlc.FinancialModelSpendParams{SubjectID: id,
		FirstDay: pgtype.Date{Time: start.UTC(), Valid: true}, LastDay: pgtype.Date{Time: end.UTC(), Valid: true}, RowLimit: api.FinancialAllocationMax + 1})
	if err != nil {
		return nil, fmt.Errorf("state: read model spend: %w", mapErr(err))
	}
	if len(rows) > api.FinancialAllocationMax {
		return nil, ErrFinancialAllocationLimit
	}
	out := make([]FinancialModelSpend, 0, len(rows))
	for _, r := range rows {
		out = append(out, FinancialModelSpend{Supplied: r.Supplied, Millicents: r.CostMillicents,
			Attribution: financial.Attribution{AppID: pgUUIDStringOrEmpty(r.AppID), ProjectID: pgUUIDStringOrEmpty(r.ProjectID)}})
	}
	return out, nil
}

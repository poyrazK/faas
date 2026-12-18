package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FlagExperimentSpendArm is one variant's exposed customer units and the AI
// gateway use and issue events folded into them (ADR-20261215190241).
type FlagExperimentSpendArm struct {
	Variant             string
	Exposed             int64
	CustomersWithAI     int64
	AIRequests          int64
	AITokens            int64
	AICostMillicents    int64
	CustomersWithIssues int64
	IssueEvents         int64
	IssueDays           int64
}

// FlagExperimentSpendStore folds a customer-unit experiment's AI use and
// issue events into its units and reads them per variant
// (ADR-20261215190241). Subject-unit experiments have neither.
type FlagExperimentSpendStore interface {
	// FoldFlagExperimentSpend adds AI minutes from the experiment's
	// spend_through (its start when unset) up to until, exclusive, and
	// issue events of that window moved api.FlagExperimentIssueFoldLag
	// earlier, and advances spend_through to until.
	FoldFlagExperimentSpend(ctx context.Context, x FlagExperiment, until time.Time) error
	FlagExperimentSpendArms(ctx context.Context, experimentID string) ([]FlagExperimentSpendArm, error)
	// FillFlagExperimentAICostPreValues gives up to limit units without a
	// CUPED covariate their customer's AI cost in the pre days before the
	// start, from the project's apps, 0 without any (ADR-20261215190241 §4).
	FillFlagExperimentAICostPreValues(ctx context.Context, x FlagExperiment, preDays, limit int) (int64, error)
}

// flagExperimentAICostPrePeriod is the CUPED pre-period of an ai_cost
// experiment: the preDays before its start.
func flagExperimentAICostPrePeriod(x FlagExperiment, preDays int) (time.Time, time.Time, bool) {
	if x.StartedAt == nil {
		return time.Time{}, time.Time{}, false
	}
	until := x.StartedAt.UTC()
	return until.AddDate(0, 0, -preDays), until, true
}

// FillFlagExperimentAICostPreValues implements FlagExperimentSpendStore.
func (s *PgStore) FillFlagExperimentAICostPreValues(ctx context.Context, x FlagExperiment, preDays, limit int) (int64, error) {
	from, until, ok := flagExperimentAICostPrePeriod(x, preDays)
	if !ok {
		return 0, nil
	}
	n, err := sqlc.New().FillFlagExperimentAICostPreValues(ctx, s.pool, sqlc.FillFlagExperimentAICostPreValuesParams{
		ExperimentID: uuidToPgtype(x.ID), MaxRows: int32(limit), AccountID: uuidToPgtype(x.AccountID),
		PreFrom: pgTimestamptzUTC(from), PreUntil: pgTimestamptzUTC(until), ProjectID: uuidToPgtype(x.ProjectID)})
	if err != nil {
		return 0, flagExperimentErr("ai cost pre values", err)
	}
	return n, nil
}

// flagExperimentAICostArms reads an ai_cost experiment's winsorized arms.
func (s *PgStore) flagExperimentAICostArms(ctx context.Context, x FlagExperiment, minUnits int64) ([]flags.Arm, error) {
	rows, err := sqlc.New().FlagExperimentAICostArms(ctx, s.pool, sqlc.FlagExperimentAICostArmsParams{ExperimentID: uuidToPgtype(x.ID), MinUnits: minUnits})
	if err != nil {
		return nil, flagExperimentErr("arms", err)
	}
	arms := make([]flags.Arm, 0, len(rows))
	for _, r := range rows {
		arms = append(arms, flags.Arm{Variant: r.Variant, Exposed: r.Exposed, Converted: r.Nonzero, Sum: r.Total, SumSq: r.TotalSq})
	}
	return arms, nil
}

// flagExperimentAICostCupedArms reads an ai_cost experiment's CUPED sums.
func (s *PgStore) flagExperimentAICostCupedArms(ctx context.Context, x FlagExperiment, minUnits int64) ([]flags.CupedArm, int64, error) {
	rows, err := sqlc.New().FlagExperimentAICostCupedArms(ctx, s.pool, sqlc.FlagExperimentAICostCupedArmsParams{ExperimentID: uuidToPgtype(x.ID), MinUnits: minUnits})
	if err != nil {
		return nil, 0, flagExperimentErr("cuped arms", err)
	}
	var arms []flags.CupedArm
	var pending int64
	for _, r := range rows {
		arms = append(arms, flags.CupedArm{Variant: r.Variant, N: r.N, SumY: r.SumY, SumY2: r.SumY2, SumX: r.SumX, SumX2: r.SumX2, SumXY: r.SumXy})
		pending += r.Pending
	}
	return arms, pending, nil
}

// flagExperimentSpendFrom is where a fold starts: the last folded minute,
// or the minute the experiment started.
func flagExperimentSpendFrom(x FlagExperiment) (time.Time, bool) {
	switch {
	case x.SpendThrough != nil:
		return x.SpendThrough.UTC(), true
	case x.StartedAt != nil:
		return x.StartedAt.UTC().Truncate(time.Minute), true
	}
	return time.Time{}, false
}

// FoldFlagExperimentSpend implements FlagExperimentSpendStore.
func (s *PgStore) FoldFlagExperimentSpend(ctx context.Context, x FlagExperiment, until time.Time) error {
	from, ok := flagExperimentSpendFrom(x)
	until = until.UTC().Truncate(time.Minute)
	if !ok || x.SubjectUnits() || !until.After(from) {
		return nil
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		window := func(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
		if _, err := q.FoldFlagExperimentAISpend(ctx, tx, sqlc.FoldFlagExperimentAISpendParams{
			AccountID: uuidToPgtype(x.AccountID), ExperimentID: uuidToPgtype(x.ID), ProjectID: uuidToPgtype(x.ProjectID),
			WindowFrom: window(from), WindowUntil: window(until)}); err != nil {
			return fmt.Errorf("flag experiment fold AI spend: %w", err)
		}
		// Issue events wait until their customer attribution has settled:
		// each window is folded once, so an event attributed later would
		// never count (ADR-20261215190241 amendment 1).
		if _, err := q.FoldFlagExperimentIssueSpend(ctx, tx, sqlc.FoldFlagExperimentIssueSpendParams{
			ExperimentID: uuidToPgtype(x.ID), ProjectID: uuidToPgtype(x.ProjectID), EnvironmentSlug: x.EnvironmentSlug,
			WindowFrom: window(from.Add(-api.FlagExperimentIssueFoldLag)), WindowUntil: window(until.Add(-api.FlagExperimentIssueFoldLag))}); err != nil {
			return fmt.Errorf("flag experiment fold issue spend: %w", err)
		}
		expected := pgtype.Timestamptz{}
		if x.SpendThrough != nil {
			expected = window(*x.SpendThrough)
		}
		n, err := q.SetFlagExperimentSpendThrough(ctx, tx, sqlc.SetFlagExperimentSpendThroughParams{
			ID: uuidToPgtype(x.ID), SpendThrough: window(until), ExpectedThrough: expected})
		if err != nil {
			return fmt.Errorf("flag experiment fold spend: %w", err)
		}
		if n == 0 {
			// Stopped, or another reconciler folded first: undo this fold.
			return errFlagExperimentSpendMoved
		}
		return nil
	})
	if errors.Is(err, errFlagExperimentSpendMoved) {
		return nil
	}
	return err
}

// errFlagExperimentSpendMoved rolls a fold back when the experiment's
// cursor is no longer the one it started from.
var errFlagExperimentSpendMoved = errors.New("flag experiment spend cursor moved")

// FlagExperimentSpendArms implements FlagExperimentSpendStore.
func (s *PgStore) FlagExperimentSpendArms(ctx context.Context, experimentID string) ([]FlagExperimentSpendArm, error) {
	rows, err := sqlc.New().FlagExperimentSpendArms(ctx, s.pool, uuidToPgtype(experimentID))
	if err != nil {
		return nil, fmt.Errorf("flag experiment spend arms: %w", err)
	}
	out := make([]FlagExperimentSpendArm, 0, len(rows))
	for _, r := range rows {
		out = append(out, FlagExperimentSpendArm{Variant: r.Variant, Exposed: r.Exposed, CustomersWithAI: r.CustomersWithAi,
			AIRequests: r.AiRequests, AITokens: r.AiTokens, AICostMillicents: r.AiCostMillicents,
			CustomersWithIssues: r.CustomersWithIssues, IssueEvents: r.IssueEvents, IssueDays: r.IssueDays})
	}
	return out, nil
}

// FoldFlagExperimentSpend mirrors the Postgres fold for the AI minutes
// seeded with SeedPlatformTenantAIUsage, counting one request per seeded
// minute. MemStore issue events carry no verified customer, so it folds no
// issues.
func (m *MemStore) FoldFlagExperimentSpend(_ context.Context, x FlagExperiment, until time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored := m.flagEventsLocked().experimentsLocked()[x.ID]
	if stored == nil || stored.Status != flags.ExperimentRunning || stored.SubjectUnits() {
		return nil
	}
	moved := (stored.SpendThrough == nil) != (x.SpendThrough == nil) ||
		(stored.SpendThrough != nil && !stored.SpendThrough.Equal(*x.SpendThrough))
	from, ok := flagExperimentSpendFrom(*stored)
	until = until.UTC().Truncate(time.Minute)
	if moved || !ok || !until.After(from) {
		return nil
	}
	for customer, u := range m.flagEvents.units[x.ID] {
		if u.subjectHash != nil {
			continue
		}
		exposed := u.firstExposed.UTC().Truncate(time.Minute)
		for _, row := range m.platformTenantAIUsage {
			at := row.minute.WindowStart
			app, known := m.apps[row.minute.AppID]
			if row.accountID != stored.AccountID || row.tenantID != customer || !known || app.ProjectID != stored.ProjectID ||
				at.Before(from) || !at.Before(until) || at.Before(exposed) {
				continue
			}
			u.aiRequests++
			u.aiTokens += row.minute.Tokens
			u.aiCost += row.minute.CostMillicents
		}
	}
	stored.SpendThrough = &until
	return nil
}

// FlagExperimentSpendArms mirrors the Postgres read.
func (m *MemStore) FlagExperimentSpendArms(_ context.Context, experimentID string) ([]FlagExperimentSpendArm, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	arms := map[string]*FlagExperimentSpendArm{}
	for _, u := range m.flagEventsLocked().units[experimentID] {
		if u.crossed || u.subjectHash != nil {
			continue
		}
		a := arms[u.variant]
		if a == nil {
			a = &FlagExperimentSpendArm{Variant: u.variant}
			arms[u.variant] = a
		}
		a.Exposed++
		if u.aiRequests > 0 {
			a.CustomersWithAI++
		}
		a.AIRequests += u.aiRequests
		a.AITokens += u.aiTokens
		a.AICostMillicents += u.aiCost
		if u.issueEvents > 0 {
			a.CustomersWithIssues++
		}
		a.IssueEvents += u.issueEvents
		a.IssueDays += u.issueDays
	}
	out := make([]FlagExperimentSpendArm, 0, len(arms))
	for _, a := range arms {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Variant < out[j].Variant })
	return out, nil
}

// SeedFlagExperimentUnitAICostForTest sets a unit's folded AI cost in
// millicents, for apid tests of the ai_cost metric.
func (m *MemStore) SeedFlagExperimentUnitAICostForTest(experimentID, customerID string, cost int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u := m.flagEventsLocked().units[experimentID][customerID]; u != nil {
		u.aiCost = cost
	}
}

// SeedFlagExperimentUnitIssuesForTest sets a unit's folded issue events, for
// apid tests: MemStore issue events carry no verified customer.
func (m *MemStore) SeedFlagExperimentUnitIssuesForTest(experimentID, customerID string, events, days int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u := m.flagEventsLocked().units[experimentID][customerID]; u != nil {
		u.issueEvents, u.issueDays = events, days
	}
}

// FillFlagExperimentAICostPreValues mirrors the Postgres fill.
func (m *MemStore) FillFlagExperimentAICostPreValues(_ context.Context, x FlagExperiment, preDays, limit int) (int64, error) {
	from, until, ok := flagExperimentAICostPrePeriod(x, preDays)
	if !ok {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	units := m.flagEventsLocked().units[x.ID]
	ids := make([]string, 0, len(units))
	for id, u := range units {
		if u.preValue == nil && u.subjectHash == nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	ids = ids[:min(len(ids), limit)]
	for _, id := range ids {
		var total float64
		for _, row := range m.platformTenantAIUsage {
			at := row.minute.WindowStart
			app, known := m.apps[row.minute.AppID]
			if row.accountID == x.AccountID && row.tenantID == id && known && app.ProjectID == x.ProjectID &&
				!at.Before(from) && at.Before(until) {
				total += float64(row.minute.CostMillicents)
			}
		}
		units[id].preValue = &total
	}
	return int64(len(ids)), nil
}

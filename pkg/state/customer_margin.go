package state

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CustomerMarginCheck is apid's latest margin check of an account
// (ADR-20261209093623 amendment 1): the month it ranked, when, and how many
// customers had a USD margin below zero.
type CustomerMarginCheck struct {
	AccountID         string
	PeriodStart       time.Time
	CheckedAt         time.Time
	NegativeCustomers int64
}

// CustomerMarginNegative is one customer of a check whose margin is below
// zero, in USD millicents.
type CustomerMarginNegative struct {
	TenantID          string
	Name              string
	ExternalRef       string
	MarginMillicents  int64
	CostMillicents    int64
	RevenueMillicents int64
}

// CustomerMarginStore keeps apid's margin checks for the
// negative_margin_customers alert metric. apid writes; meterd reads.
type CustomerMarginStore interface {
	// CustomerMarginRuleAccounts lists, in order, up to limit accounts
	// after the given one ("" for the first) with an enabled
	// negative_margin_customers rule.
	CustomerMarginRuleAccounts(ctx context.Context, after string, limit int) ([]string, error)
	// RecordCustomerMarginCheck replaces the account's check and its
	// negative customers.
	RecordCustomerMarginCheck(ctx context.Context, check CustomerMarginCheck, negatives []CustomerMarginNegative) error
	// CustomerMarginCheck reads the account's check and up to limit of its
	// negative customers, most negative first; false when it has none.
	CustomerMarginCheck(ctx context.Context, accountID string, limit int) (CustomerMarginCheck, []CustomerMarginNegative, bool, error)
}

type customerMarginRecord struct {
	check     CustomerMarginCheck
	negatives []CustomerMarginNegative
}

// CustomerMarginRuleAccounts implements CustomerMarginStore.
func (s *PgStore) CustomerMarginRuleAccounts(ctx context.Context, after string, limit int) ([]string, error) {
	rows, err := sqlc.New().CustomerMarginRuleAccounts(ctx, s.pool, sqlc.CustomerMarginRuleAccountsParams{
		After: uuidToPgtype(cmp.Or(after, zeroUUID)), RowLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("customer margin rule accounts: %w", err)
	}
	return pgUUIDStrings(rows), nil
}

// RecordCustomerMarginCheck implements CustomerMarginStore.
func (s *PgStore) RecordCustomerMarginCheck(ctx context.Context, check CustomerMarginCheck, negatives []CustomerMarginNegative) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		account := uuidToPgtype(check.AccountID)
		if err := q.UpsertCustomerMarginCheck(ctx, tx, sqlc.UpsertCustomerMarginCheckParams{AccountID: account,
			PeriodStart: pgTimestamptzUTC(check.PeriodStart), CheckedAt: pgTimestamptzUTC(check.CheckedAt),
			NegativeCustomers: int32(check.NegativeCustomers)}); err != nil {
			return err
		}
		if err := q.DeleteCustomerMarginNegatives(ctx, tx, account); err != nil {
			return err
		}
		for _, n := range negatives {
			if err := q.InsertCustomerMarginNegative(ctx, tx, sqlc.InsertCustomerMarginNegativeParams{AccountID: account,
				PlatformTenantID: uuidToPgtype(n.TenantID), MarginMillicents: n.MarginMillicents,
				CostMillicents: n.CostMillicents, RevenueMillicents: n.RevenueMillicents}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record customer margin check: %w", mapErr(err))
	}
	return nil
}

// CustomerMarginCheck implements CustomerMarginStore.
func (s *PgStore) CustomerMarginCheck(ctx context.Context, accountID string, limit int) (CustomerMarginCheck, []CustomerMarginNegative, bool, error) {
	q := sqlc.New()
	row, err := q.GetCustomerMarginCheck(ctx, s.pool, uuidToPgtype(accountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerMarginCheck{}, nil, false, nil
	}
	if err != nil {
		return CustomerMarginCheck{}, nil, false, fmt.Errorf("customer margin check: %w", err)
	}
	check := CustomerMarginCheck{AccountID: accountID, PeriodStart: row.PeriodStart.Time.UTC(),
		CheckedAt: row.CheckedAt.Time.UTC(), NegativeCustomers: int64(row.NegativeCustomers)}
	rows, err := q.ListCustomerMarginNegatives(ctx, s.pool, sqlc.ListCustomerMarginNegativesParams{
		AccountID: uuidToPgtype(accountID), RowLimit: int32(limit)})
	if err != nil {
		return check, nil, true, fmt.Errorf("customer margin negatives: %w", err)
	}
	out := make([]CustomerMarginNegative, 0, len(rows))
	for _, r := range rows {
		out = append(out, CustomerMarginNegative{TenantID: pgUUIDString(r.PlatformTenantID), Name: r.Name, ExternalRef: r.ExternalRef,
			MarginMillicents: r.MarginMillicents, CostMillicents: r.CostMillicents, RevenueMillicents: r.RevenueMillicents})
	}
	return check, out, true, nil
}

// CustomerMarginRuleAccounts implements CustomerMarginStore.
func (m *MemStore) CustomerMarginRuleAccounts(_ context.Context, after string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, r := range m.alertRules {
		if r.Enabled && r.Metric == AlertMetricNegativeMarginCustomers && r.AccountID > after && !slices.Contains(out, r.AccountID) {
			out = append(out, r.AccountID)
		}
	}
	slices.Sort(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// RecordCustomerMarginCheck implements CustomerMarginStore.
func (m *MemStore) RecordCustomerMarginCheck(_ context.Context, check CustomerMarginCheck, negatives []CustomerMarginNegative) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.customerMarginChecks == nil {
		m.customerMarginChecks = map[string]customerMarginRecord{}
	}
	rows := make([]CustomerMarginNegative, 0, len(negatives))
	for _, n := range negatives {
		t := m.platformTenants[n.TenantID]
		n.Name, n.ExternalRef = t.Name, t.ExternalRef
		rows = append(rows, n)
	}
	slices.SortStableFunc(rows, func(a, b CustomerMarginNegative) int {
		return cmp.Or(cmp.Compare(a.MarginMillicents, b.MarginMillicents), cmp.Compare(a.TenantID, b.TenantID))
	})
	m.customerMarginChecks[check.AccountID] = customerMarginRecord{check: check, negatives: rows}
	return nil
}

// CustomerMarginCheck implements CustomerMarginStore.
func (m *MemStore) CustomerMarginCheck(_ context.Context, accountID string, limit int) (CustomerMarginCheck, []CustomerMarginNegative, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.customerMarginChecks[accountID]
	if !ok {
		return CustomerMarginCheck{}, nil, false, nil
	}
	rows := rec.negatives
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rec.check, slices.Clone(rows), true, nil
}

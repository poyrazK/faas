package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrSavedAccountCohortMembershipChanged = errors.New("state: saved account cohort membership changed during capture")

type SavedAccountCohort struct {
	ID, EnvironmentID, Name string
	Source                  json.RawMessage
	CapturedAt              time.Time
	Accounts                int
	RetentionFollowUpResult *api.RetentionFollowUpProgress
	RetentionAlertAvailable *bool
}

type SavedAccountCohortStore interface {
	CreateSavedAccountCohort(ctx context.Context, accountID string, cohort SavedAccountCohort, customers []string, maxCohorts int) (SavedAccountCohort, error)
	ListSavedAccountCohorts(ctx context.Context, environmentID string) ([]SavedAccountCohort, error)
	// DeleteSavedAccountCohort removes a cohort with its members, closeouts
	// and queued notifications.
	DeleteSavedAccountCohort(ctx context.Context, environmentID, id string) error
}

type SavedAccountCohortCloseoutLister interface {
	ListSavedAccountCohortsWithCloseouts(ctx context.Context, environmentID string) ([]SavedAccountCohort, error)
}

type SavedAccountCohortEntries interface {
	AnalyticsEntriesFromSavedCohort(ctx context.Context, match AnalyticsMatch, cohortID string, maxUnits int) ([]AnalyticsEntry, error)
}

type SavedRetentionFollowUpStore interface {
	GetSavedAccountCohort(ctx context.Context, environmentID, id string) (SavedAccountCohort, error)
	CountSavedRetentionFollowUpReturns(ctx context.Context, match AnalyticsMatch, accountID, cohortID string) (RetentionFollowUpCounts, error)
}

type RetentionFollowUpCounts struct {
	Available int
	Returned  int
}

func savedAccountCohortFromRow(row sqlc.SavedAccountCohort) SavedAccountCohort {
	return SavedAccountCohort{
		ID: pgUUIDString(row.ID), EnvironmentID: pgUUIDString(row.EnvironmentID), Name: row.Name,
		Source: row.Source, CapturedAt: row.CapturedAt.Time.UTC(), Accounts: int(row.Accounts),
	}
}

func (s *PgStore) CreateSavedAccountCohort(ctx context.Context, accountID string, c SavedAccountCohort, customers []string, maxCohorts int) (SavedAccountCohort, error) {
	ids := make([]pgtype.UUID, 0, len(customers))
	for _, id := range customers {
		ids = append(ids, uuidToPgtype(id))
	}
	q := sqlc.New()
	environmentID := uuidToPgtype(c.EnvironmentID)
	var out SavedAccountCohort
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.LockSavedAccountCohortCreation(ctx, tx, environmentID); err != nil {
			return err
		}
		row, err := q.CreateSavedAccountCohort(ctx, tx, sqlc.CreateSavedAccountCohortParams{
			EnvironmentID: environmentID, Name: c.Name, Source: c.Source, Accounts: int32(len(ids)),
			CapturedAt: pgTimestamptzUTC(c.CapturedAt), MaxCohorts: int64(maxCohorts),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAnalyticsCohortLimit
		}
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		n, err := q.InsertSavedAccountCohortMembers(ctx, tx, sqlc.InsertSavedAccountCohortMembersParams{
			CohortID: row.ID, CustomerIds: ids, AccountID: uuidToPgtype(accountID),
		})
		if err != nil {
			return err
		}
		if n != int64(len(ids)) {
			return ErrSavedAccountCohortMembershipChanged
		}
		out = savedAccountCohortFromRow(row)
		return nil
	})
	if err != nil {
		return SavedAccountCohort{}, fmt.Errorf("create saved account cohort: %w", err)
	}
	return out, nil
}

func (s *PgStore) ListSavedAccountCohorts(ctx context.Context, environmentID string) ([]SavedAccountCohort, error) {
	rows, err := sqlc.New().ListSavedAccountCohorts(ctx, s.pool, uuidToPgtype(environmentID))
	if err != nil {
		return nil, fmt.Errorf("list saved account cohorts: %w", err)
	}
	out := make([]SavedAccountCohort, 0, len(rows))
	for _, row := range rows {
		out = append(out, savedAccountCohortFromRow(row))
	}
	return out, nil
}

func (s *PgStore) GetSavedAccountCohort(ctx context.Context, environmentID, id string) (SavedAccountCohort, error) {
	row, err := sqlc.New().GetSavedAccountCohort(ctx, s.pool, sqlc.GetSavedAccountCohortParams{EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(id)})
	if errors.Is(err, pgx.ErrNoRows) {
		return SavedAccountCohort{}, ErrNotFound
	}
	if err != nil {
		return SavedAccountCohort{}, fmt.Errorf("get saved account cohort: %w", err)
	}
	return savedAccountCohortFromRow(row), nil
}

func (s *PgStore) CountSavedRetentionFollowUpReturns(ctx context.Context, match AnalyticsMatch, accountID, cohortID string) (RetentionFollowUpCounts, error) {
	filter, err := analyticsFilter(match.Properties)
	if err != nil {
		return RetentionFollowUpCounts{}, err
	}
	row, err := sqlc.New().CountSavedRetentionFollowUpReturns(ctx, s.pool, sqlc.CountSavedRetentionFollowUpReturnsParams{
		EnvironmentID: uuidToPgtype(match.EnvironmentID), AccountID: uuidToPgtype(accountID), CohortID: uuidToPgtype(cohortID),
		Name: match.Name, Filter: filter, RangeFrom: pgTimestamptzUTC(match.From), RangeUntil: pgTimestamptzUTC(match.Until),
	})
	if err != nil {
		return RetentionFollowUpCounts{}, fmt.Errorf("count saved retention returns: %w", err)
	}
	return RetentionFollowUpCounts{Available: int(row.Available), Returned: int(row.Returned)}, nil
}

func (s *PgStore) AnalyticsEntriesFromSavedCohort(ctx context.Context, m AnalyticsMatch, cohortID string, maxUnits int) ([]AnalyticsEntry, error) {
	filter, err := analyticsFilter(m.Properties)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().AnalyticsEntriesFromSavedCohort(ctx, s.pool, sqlc.AnalyticsEntriesFromSavedCohortParams{
		EnvironmentID: uuidToPgtype(m.EnvironmentID), CohortID: uuidToPgtype(cohortID), Name: m.Name,
		RangeFrom: pgTimestamptzUTC(m.From), RangeUntil: pgTimestamptzUTC(m.Until),
		Filter: filter, MaxRows: int32(maxUnits),
	})
	if err != nil {
		return nil, fmt.Errorf("analytics entries from saved account cohort: %w", err)
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	out := make([]AnalyticsEntry, 0, len(rows))
	for _, row := range rows {
		if row.CustomerID.Valid {
			out = append(out, AnalyticsEntry{Unit: AnalyticsUnitRef{CustomerID: pgUUIDString(row.CustomerID)}, At: row.At.Time.UTC(),
				Properties: decodeStringMap(row.Properties), Flags: decodeStringMap(row.Flags)})
		}
	}
	return out, nil
}

type memSavedAccountCohort struct {
	recoveryFixID     string
	cohort            SavedAccountCohort
	members           map[string]struct{}
	retentionCloseout *memRetentionFollowUpCloseout
}

func (m *MemStore) CreateSavedAccountCohort(_ context.Context, accountID string, c SavedAccountCohort, customers []string, maxCohorts int) (SavedAccountCohort, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	if fe.savedAccountCohorts == nil {
		fe.savedAccountCohorts = make(map[string]memSavedAccountCohort)
	}
	n := 0
	for _, existing := range fe.savedAccountCohorts {
		if existing.cohort.EnvironmentID == c.EnvironmentID {
			if existing.cohort.Name == c.Name {
				return SavedAccountCohort{}, ErrConflict
			}
			n++
		}
	}
	if n >= maxCohorts {
		return SavedAccountCohort{}, ErrAnalyticsCohortLimit
	}
	members := make(map[string]struct{}, len(customers))
	for _, id := range customers {
		if tenant, ok := m.platformTenants[id]; ok && tenant.AccountID == accountID {
			members[id] = struct{}{}
		}
	}
	if len(members) != len(customers) {
		return SavedAccountCohort{}, ErrSavedAccountCohortMembershipChanged
	}
	c.ID, c.Accounts = uuid.NewString(), len(members)
	copied := c
	copied.Source = bytes.Clone(c.Source)
	fe.savedAccountCohorts[c.ID] = memSavedAccountCohort{cohort: copied, members: members, retentionCloseout: newMemRetentionFollowUpCloseout(copied.Source)}
	return c, nil
}

func (m *MemStore) ListSavedAccountCohorts(_ context.Context, environmentID string) ([]SavedAccountCohort, error) {
	return m.listSavedAccountCohorts(environmentID, false)
}

func (m *MemStore) ListSavedAccountCohortsWithCloseouts(_ context.Context, environmentID string) ([]SavedAccountCohort, error) {
	return m.listSavedAccountCohorts(environmentID, true)
}

func (m *MemStore) listSavedAccountCohorts(environmentID string, includeCloseouts bool) ([]SavedAccountCohort, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SavedAccountCohort{}
	for _, entry := range m.flagEventsLocked().savedAccountCohorts {
		if c := entry.cohort; c.EnvironmentID == environmentID {
			c.Source = bytes.Clone(c.Source)
			if includeCloseouts && entry.retentionCloseout != nil {
				if err := m.addSavedRetentionFollowUpCloseout(&c, entry.retentionCloseout); err != nil {
					return nil, err
				}
			}
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b SavedAccountCohort) int {
		if order := b.CapturedAt.Compare(a.CapturedAt); order != 0 {
			return order
		}
		return compareStrings(b.ID, a.ID)
	})
	return out, nil
}

func (m *MemStore) GetSavedAccountCohort(_ context.Context, environmentID, id string) (SavedAccountCohort, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.flagEventsLocked().savedAccountCohorts[id]
	if !ok || entry.cohort.EnvironmentID != environmentID {
		return SavedAccountCohort{}, ErrNotFound
	}
	cohort := entry.cohort
	cohort.Source = bytes.Clone(cohort.Source)
	return cohort, nil
}

func (m *MemStore) CountSavedRetentionFollowUpReturns(_ context.Context, match AnalyticsMatch, accountID, cohortID string) (RetentionFollowUpCounts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.flagEventsLocked().savedAccountCohorts[cohortID]
	if !ok || entry.cohort.EnvironmentID != match.EnvironmentID {
		return RetentionFollowUpCounts{}, ErrNotFound
	}
	available := make(map[string]struct{}, len(entry.members))
	for id := range entry.members {
		if tenant, ok := m.platformTenants[id]; ok && tenant.AccountID == accountID {
			available[id] = struct{}{}
		}
	}
	returned := m.analyticsEntriesLocked(match, AnalyticsUnitCustomer, len(available), available)
	return RetentionFollowUpCounts{Available: len(available), Returned: len(returned)}, nil
}

func (m *MemStore) AnalyticsEntriesFromSavedCohort(_ context.Context, match AnalyticsMatch, cohortID string, maxUnits int) ([]AnalyticsEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	entry, ok := fe.savedAccountCohorts[cohortID]
	if !ok || entry.cohort.EnvironmentID != match.EnvironmentID {
		return nil, ErrNotFound
	}
	return m.analyticsEntriesLocked(match, AnalyticsUnitCustomer, maxUnits, entry.members), nil
}

func (s *PgStore) DeleteSavedAccountCohort(ctx context.Context, environmentID, id string) error {
	n, err := sqlc.New().DeleteSavedAccountCohort(ctx, s.pool, sqlc.DeleteSavedAccountCohortParams{
		EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(id),
	})
	if err != nil {
		return fmt.Errorf("delete saved account cohort: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (m *MemStore) DeleteSavedAccountCohort(_ context.Context, environmentID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	entry, ok := fe.savedAccountCohorts[id]
	if !ok || entry.cohort.EnvironmentID != environmentID {
		return ErrNotFound
	}
	delete(fe.savedAccountCohorts, id)
	for key := range fe.recoveryCloseouts {
		if key.cohortID == id {
			delete(fe.recoveryCloseouts, key)
		}
	}
	for key := range fe.retentionCaptures {
		if key.cohortID == id {
			delete(fe.retentionCaptures, key)
		}
	}
	return nil
}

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
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

var ErrCacheSavedCheckLimit = errors.New("saved cache check limit reached")

// CacheSavedCheckVersionConfirmation identifies the check and version the
// customer saw when confirming a version change.
type CacheSavedCheckVersionConfirmation struct {
	CheckID                string
	ExpectedContentVersion string
}

func (c *CacheSavedCheckVersionConfirmation) matches(id, version string) bool {
	return c != nil && c.CheckID == id && c.ExpectedContentVersion == version
}

type CacheSavedCheckStore interface {
	ListCacheSavedChecks(context.Context, string) ([]api.CacheSavedCheck, error)
	CreateCacheSavedCheck(context.Context, string, api.CacheSavedCheckRequest) (api.CacheSavedCheck, error)
	SaveCacheSavedCheckWithVersion(context.Context, string, api.CacheSavedCheckRequest, string, *CacheSavedCheckVersionConfirmation) (api.CacheSavedCheck, error)
	GetCacheSavedCheck(context.Context, string, string) (api.CacheSavedCheck, error)
	SetCacheSavedCheckVersion(context.Context, string, string, string) (api.CacheSavedCheck, error)
	RecordCacheSavedCheckRun(context.Context, string, string, api.CacheSavedCheckRun) (api.CacheSavedCheck, error)
	DeleteCacheSavedCheck(context.Context, string, string) error
}

func readCacheSavedCheck(check api.CacheSavedCheck, lastRun []byte) (api.CacheSavedCheck, error) {
	if len(lastRun) != 0 {
		if err := json.Unmarshal(lastRun, &check.LastRun); err != nil {
			return api.CacheSavedCheck{}, err
		}
	}
	return check, nil
}

func pgCacheSavedCheck(row publishdb.ResponseCacheSavedCheck, err error) (api.CacheSavedCheck, error) {
	if err != nil {
		return api.CacheSavedCheck{}, mapErr(err)
	}
	return readCacheSavedCheck(api.CacheSavedCheck{
		ID: uuidString(row.ID), ExpectedContentVersion: row.ExpectedContentVersion,
		CacheSavedCheckRequest: api.CacheSavedCheckRequest{
			RuleID: uuidString(row.RuleID), Inspection: api.CacheInspectRequest{Host: row.Host, Path: row.Path},
		},
	}, row.LastRun)
}

func (s *PgStore) ListCacheSavedChecks(ctx context.Context, app string) ([]api.CacheSavedCheck, error) {
	appID, err := parsePgUUID(app)
	if err != nil {
		return nil, ErrInvalidArgument
	}
	rows, err := publishdb.New().ListCacheSavedChecks(ctx, s.pool, appID)
	if err != nil {
		return nil, mapErr(err)
	}
	checks := make([]api.CacheSavedCheck, 0, len(rows))
	for _, row := range rows {
		check, err := pgCacheSavedCheck(row, nil)
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	return checks, nil
}

func (s *PgStore) CreateCacheSavedCheck(ctx context.Context, app string, input api.CacheSavedCheckRequest) (api.CacheSavedCheck, error) {
	return s.SaveCacheSavedCheckWithVersion(ctx, app, input, "", nil)
}

func (s *PgStore) SaveCacheSavedCheckWithVersion(ctx context.Context, app string, input api.CacheSavedCheckRequest, version string, confirmation *CacheSavedCheckVersionConfirmation) (api.CacheSavedCheck, error) {
	appID, appErr := parsePgUUID(app)
	ruleID, ruleErr := parsePgUUID(input.RuleID)
	if appErr != nil || ruleErr != nil {
		return api.CacheSavedCheck{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.CacheSavedCheck{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	// Serialize duplicate detection and the per-app limit with other saves.
	if _, err := q.LockCacheDeployApp(ctx, tx, appID); err != nil {
		return api.CacheSavedCheck{}, mapErr(err)
	}
	// Pin the existing check while comparing the confirmation. Version edits
	// and deletes from the saved checks page also take this row lock.
	row, err := q.FindCacheSavedCheckForUpdate(ctx, tx, publishdb.FindCacheSavedCheckForUpdateParams{
		AppID: appID, RuleID: ruleID, Host: input.Inspection.Host, Path: input.Inspection.Path,
	})
	if err == nil {
		if version != row.ExpectedContentVersion && confirmation.matches(uuidString(row.ID), row.ExpectedContentVersion) {
			row, err = q.SetCacheSavedCheckVersion(ctx, tx, publishdb.SetCacheSavedCheckVersionParams{
				AppID: appID, CheckID: row.ID, ExpectedContentVersion: version,
			})
		}
		return commitCacheSavedCheck(ctx, tx, row, err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return api.CacheSavedCheck{}, mapErr(err)
	}
	if confirmation != nil {
		return api.CacheSavedCheck{}, ErrNotFound
	}
	rows, err := q.ListCacheSavedChecks(ctx, tx, appID)
	if err != nil {
		return api.CacheSavedCheck{}, mapErr(err)
	}
	if len(rows) >= api.CacheSavedChecksMaxPerApp {
		return api.CacheSavedCheck{}, ErrCacheSavedCheckLimit
	}
	row, err = q.InsertCacheSavedCheck(ctx, tx, publishdb.InsertCacheSavedCheckParams{
		AppID: appID, RuleID: ruleID, Host: input.Inspection.Host, Path: input.Inspection.Path,
		ExpectedContentVersion: version,
	})
	return commitCacheSavedCheck(ctx, tx, row, err)
}

func commitCacheSavedCheck(ctx context.Context, tx pgx.Tx, row publishdb.ResponseCacheSavedCheck, err error) (api.CacheSavedCheck, error) {
	check, err := pgCacheSavedCheck(row, err)
	if err != nil {
		return api.CacheSavedCheck{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return api.CacheSavedCheck{}, mapErr(err)
	}
	return check, nil
}

func (s *PgStore) GetCacheSavedCheck(ctx context.Context, app, id string) (api.CacheSavedCheck, error) {
	appID, appErr := parsePgUUID(app)
	checkID, checkErr := parsePgUUID(id)
	if appErr != nil || checkErr != nil {
		return api.CacheSavedCheck{}, ErrInvalidArgument
	}
	return pgCacheSavedCheck(publishdb.New().GetCacheSavedCheck(ctx, s.pool, publishdb.GetCacheSavedCheckParams{
		AppID: appID, CheckID: checkID,
	}))
}

func (s *PgStore) SetCacheSavedCheckVersion(ctx context.Context, app, id, version string) (api.CacheSavedCheck, error) {
	appID, appErr := parsePgUUID(app)
	checkID, checkErr := parsePgUUID(id)
	if appErr != nil || checkErr != nil {
		return api.CacheSavedCheck{}, ErrInvalidArgument
	}
	return pgCacheSavedCheck(publishdb.New().SetCacheSavedCheckVersion(ctx, s.pool, publishdb.SetCacheSavedCheckVersionParams{
		AppID: appID, CheckID: checkID, ExpectedContentVersion: version,
	}))
}

func (s *PgStore) RecordCacheSavedCheckRun(ctx context.Context, app, id string, run api.CacheSavedCheckRun) (api.CacheSavedCheck, error) {
	appID, appErr := parsePgUUID(app)
	checkID, checkErr := parsePgUUID(id)
	if appErr != nil || checkErr != nil {
		return api.CacheSavedCheck{}, ErrInvalidArgument
	}
	run.CheckedAt = run.CheckedAt.UTC().Truncate(time.Microsecond)
	data, err := json.Marshal(run)
	if err != nil {
		return api.CacheSavedCheck{}, err
	}
	return pgCacheSavedCheck(publishdb.New().RecordCacheSavedCheckRun(ctx, s.pool, publishdb.RecordCacheSavedCheckRunParams{
		AppID: appID, CheckID: checkID, CheckedAt: pgtypeFromTime(run.CheckedAt), LastRun: data,
	}))
}

func (s *PgStore) DeleteCacheSavedCheck(ctx context.Context, app, id string) error {
	appID, appErr := parsePgUUID(app)
	checkID, checkErr := parsePgUUID(id)
	if appErr != nil || checkErr != nil {
		return ErrInvalidArgument
	}
	removed, err := publishdb.New().DeleteCacheSavedCheck(ctx, s.pool, publishdb.DeleteCacheSavedCheckParams{
		AppID: appID, CheckID: checkID,
	})
	if err == nil && removed == 0 {
		return ErrNotFound
	}
	return mapErr(err)
}

type memCacheSavedCheck struct {
	expectedContentVersion string
	id                     string
	input                  api.CacheSavedCheckRequest
	checkedAt              time.Time
	lastRun                []byte
}

func (check memCacheSavedCheck) view() (api.CacheSavedCheck, error) {
	return readCacheSavedCheck(api.CacheSavedCheck{
		ID: check.id, CacheSavedCheckRequest: check.input, ExpectedContentVersion: check.expectedContentVersion,
	}, check.lastRun)
}

func (m *MemStore) ListCacheSavedChecks(_ context.Context, app string) ([]api.CacheSavedCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.cacheSavedChecks[app]
	checks := make([]api.CacheSavedCheck, 0, len(rows))
	for _, row := range rows {
		check, err := row.view()
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	return checks, nil
}

func (m *MemStore) CreateCacheSavedCheck(ctx context.Context, app string, input api.CacheSavedCheckRequest) (api.CacheSavedCheck, error) {
	return m.SaveCacheSavedCheckWithVersion(ctx, app, input, "", nil)
}

func (m *MemStore) SaveCacheSavedCheckWithVersion(_ context.Context, app string, input api.CacheSavedCheckRequest, version string, confirmation *CacheSavedCheckVersionConfirmation) (api.CacheSavedCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.apps[app]; !ok || a.Status == AppDeleted {
		return api.CacheSavedCheck{}, ErrNotFound
	}
	rows := m.cacheSavedChecks[app]
	for i := range rows {
		row := &rows[i]
		if row.input == input {
			if confirmation.matches(row.id, row.expectedContentVersion) {
				row.expectedContentVersion = version
			}
			return row.view()
		}
	}
	if confirmation != nil {
		return api.CacheSavedCheck{}, ErrNotFound
	}
	if len(rows) >= api.CacheSavedChecksMaxPerApp {
		return api.CacheSavedCheck{}, ErrCacheSavedCheckLimit
	}
	if m.cacheSavedChecks == nil {
		m.cacheSavedChecks = make(map[string][]memCacheSavedCheck)
	}
	row := memCacheSavedCheck{id: uuid.NewString(), input: input, expectedContentVersion: version}
	m.cacheSavedChecks[app] = append(rows, row)
	return row.view()
}

func (m *MemStore) GetCacheSavedCheck(_ context.Context, app, id string) (api.CacheSavedCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, row := range m.cacheSavedChecks[app] {
		if row.id == id {
			return row.view()
		}
	}
	return api.CacheSavedCheck{}, ErrNotFound
}

func (m *MemStore) SetCacheSavedCheckVersion(_ context.Context, app, id, version string) (api.CacheSavedCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.cacheSavedChecks[app]
	for i := range rows {
		if rows[i].id == id {
			rows[i].expectedContentVersion = version
			return rows[i].view()
		}
	}
	return api.CacheSavedCheck{}, ErrNotFound
}

func (m *MemStore) RecordCacheSavedCheckRun(_ context.Context, app, id string, run api.CacheSavedCheckRun) (api.CacheSavedCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run.CheckedAt = run.CheckedAt.UTC().Truncate(time.Microsecond)
	rows := m.cacheSavedChecks[app]
	for i := range rows {
		if rows[i].id != id {
			continue
		}
		if !rows[i].checkedAt.After(run.CheckedAt) {
			data, err := json.Marshal(run)
			if err != nil {
				return api.CacheSavedCheck{}, err
			}
			rows[i].lastRun, rows[i].checkedAt = data, run.CheckedAt
		}
		return rows[i].view()
	}
	return api.CacheSavedCheck{}, ErrNotFound
}

func (m *MemStore) DeleteCacheSavedCheck(_ context.Context, app, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.cacheSavedChecks[app]
	for i, row := range rows {
		if row.id == id {
			m.cacheSavedChecks[app] = slices.Delete(rows, i, i+1)
			return nil
		}
	}
	return ErrNotFound
}

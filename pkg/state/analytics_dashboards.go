package state

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrAnalyticsDashboardLimit = errors.New("state: analytics dashboard limit reached")
	// ErrAnalyticsDashboardNameTaken is a rename to another dashboard's name.
	ErrAnalyticsDashboardNameTaken = errors.New("state: analytics dashboard name already used")
)

type AnalyticsDashboard struct {
	ID, EnvironmentID, Name string
	ReportKeys              []string
	Revision                int
}

type AnalyticsDashboardStore interface {
	CreateAnalyticsDashboard(ctx context.Context, environmentID, name string, limit int) (AnalyticsDashboard, error)
	ListAnalyticsDashboards(ctx context.Context, environmentID string) ([]AnalyticsDashboard, error)
	GetAnalyticsDashboard(ctx context.Context, environmentID, id string) (AnalyticsDashboard, error)
	// UpdateAnalyticsDashboard replaces the name and ordered list if the
	// expected revision still matches.
	UpdateAnalyticsDashboard(ctx context.Context, dashboard AnalyticsDashboard) (AnalyticsDashboard, error)
	DeleteAnalyticsDashboard(ctx context.Context, environmentID, id string) error
}

func analyticsDashboardFromRow(row sqlc.AnalyticsDashboard) AnalyticsDashboard {
	return AnalyticsDashboard{
		ID: pgUUIDString(row.ID), EnvironmentID: pgUUIDString(row.EnvironmentID), Name: row.Name,
		ReportKeys: row.ReportKeys, Revision: int(row.Revision),
	}
}

func (s *PgStore) CreateAnalyticsDashboard(ctx context.Context, environmentID, name string, limit int) (AnalyticsDashboard, error) {
	var row sqlc.AnalyticsDashboard
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		id := uuidToPgtype(environmentID)
		// Saved report and board creates both serialize on the environment row.
		if err := q.LockSavedInsightEnvironment(ctx, tx, id); err != nil {
			return err
		}
		var err error
		row, err = q.CreateAnalyticsDashboard(ctx, tx, sqlc.CreateAnalyticsDashboardParams{
			EnvironmentID: id, Name: name, MaxDashboards: int32(limit),
		})
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return AnalyticsDashboard{}, ErrAnalyticsDashboardLimit
	case isUniqueViolation(err):
		return AnalyticsDashboard{}, ErrConflict
	case err != nil:
		return AnalyticsDashboard{}, fmt.Errorf("create analytics dashboard: %w", err)
	default:
		return analyticsDashboardFromRow(row), nil
	}
}

func (s *PgStore) ListAnalyticsDashboards(ctx context.Context, environmentID string) ([]AnalyticsDashboard, error) {
	rows, err := sqlc.New().ListAnalyticsDashboards(ctx, s.pool, uuidToPgtype(environmentID))
	if err != nil {
		return nil, fmt.Errorf("list analytics dashboards: %w", err)
	}
	out := make([]AnalyticsDashboard, 0, len(rows))
	for _, row := range rows {
		out = append(out, analyticsDashboardFromRow(row))
	}
	return out, nil
}

func (s *PgStore) GetAnalyticsDashboard(ctx context.Context, environmentID, id string) (AnalyticsDashboard, error) {
	row, err := sqlc.New().GetAnalyticsDashboard(ctx, s.pool, sqlc.GetAnalyticsDashboardParams{
		EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(id),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsDashboard{}, ErrNotFound
	}
	if err != nil {
		return AnalyticsDashboard{}, fmt.Errorf("get analytics dashboard: %w", err)
	}
	return analyticsDashboardFromRow(row), nil
}

func (s *PgStore) UpdateAnalyticsDashboard(ctx context.Context, board AnalyticsDashboard) (AnalyticsDashboard, error) {
	row, err := sqlc.New().UpdateAnalyticsDashboard(ctx, s.pool, sqlc.UpdateAnalyticsDashboardParams{
		EnvironmentID: uuidToPgtype(board.EnvironmentID), ID: uuidToPgtype(board.ID),
		ReportKeys: board.ReportKeys, Name: board.Name, Revision: int32(board.Revision),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsDashboard{}, ErrConflict
	}
	if isUniqueViolation(err) {
		return AnalyticsDashboard{}, ErrAnalyticsDashboardNameTaken
	}
	if err != nil {
		return AnalyticsDashboard{}, fmt.Errorf("update analytics dashboard: %w", err)
	}
	return analyticsDashboardFromRow(row), nil
}

func (m *MemStore) CreateAnalyticsDashboard(_ context.Context, environmentID, name string, limit int) (AnalyticsDashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, board := range m.analyticsDashboards {
		if board.EnvironmentID == environmentID {
			if board.Name == name {
				return AnalyticsDashboard{}, ErrConflict
			}
			count++
		}
	}
	if count >= limit {
		return AnalyticsDashboard{}, ErrAnalyticsDashboardLimit
	}
	if m.analyticsDashboards == nil {
		m.analyticsDashboards = make(map[string]AnalyticsDashboard)
	}
	board := AnalyticsDashboard{
		ID: uuid.NewString(), EnvironmentID: environmentID, Name: name, ReportKeys: []string{}, Revision: 1,
	}
	m.analyticsDashboards[board.ID] = board
	return board, nil
}

func (m *MemStore) ListAnalyticsDashboards(_ context.Context, environmentID string) ([]AnalyticsDashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsDashboard{}
	for _, board := range m.analyticsDashboards {
		if board.EnvironmentID == environmentID {
			board.ReportKeys = slices.Clone(board.ReportKeys)
			out = append(out, board)
		}
	}
	slices.SortFunc(out, func(a, b AnalyticsDashboard) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

func (m *MemStore) GetAnalyticsDashboard(_ context.Context, environmentID, id string) (AnalyticsDashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	board, ok := m.analyticsDashboards[id]
	if !ok || board.EnvironmentID != environmentID {
		return AnalyticsDashboard{}, ErrNotFound
	}
	board.ReportKeys = slices.Clone(board.ReportKeys)
	return board, nil
}

func (m *MemStore) UpdateAnalyticsDashboard(_ context.Context, board AnalyticsDashboard) (AnalyticsDashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.analyticsDashboards[board.ID]
	if !ok || current.EnvironmentID != board.EnvironmentID || current.Revision != board.Revision {
		return AnalyticsDashboard{}, ErrConflict
	}
	for id, other := range m.analyticsDashboards {
		if id != board.ID && other.EnvironmentID == board.EnvironmentID && other.Name == board.Name {
			return AnalyticsDashboard{}, ErrAnalyticsDashboardNameTaken
		}
	}
	current.Name = board.Name
	current.ReportKeys = slices.Clone(board.ReportKeys)
	current.Revision++
	m.analyticsDashboards[board.ID] = current
	current.ReportKeys = slices.Clone(current.ReportKeys)
	return current, nil
}

func (s *PgStore) DeleteAnalyticsDashboard(ctx context.Context, environmentID, id string) error {
	n, err := sqlc.New().DeleteAnalyticsDashboard(ctx, s.pool, sqlc.DeleteAnalyticsDashboardParams{
		EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(id),
	})
	if err != nil {
		return fmt.Errorf("delete analytics dashboard: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (m *MemStore) DeleteAnalyticsDashboard(_ context.Context, environmentID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	board, ok := m.analyticsDashboards[id]
	if !ok || board.EnvironmentID != environmentID {
		return ErrNotFound
	}
	delete(m.analyticsDashboards, id)
	return nil
}

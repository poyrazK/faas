package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsReleaseReviewStore interface {
	SaveFunnelReleaseReview(context.Context, string, api.AnalyticsReleaseReview) error
	GetFunnelReleaseReview(context.Context, string, string) (api.AnalyticsReleaseReview, error)
	ListFunnelReleaseReviews(ctx context.Context, environmentID string, includeDeployments bool) ([]api.AnalyticsReleaseReviewSummary, error)
}

func (s *PgStore) SaveFunnelReleaseReview(ctx context.Context, environmentID string, review api.AnalyticsReleaseReview) error {
	snapshot, err := json.Marshal(review)
	if err != nil {
		return err
	}
	if review.Kind == api.AnalyticsReviewFunnelDeploymentComparison {
		err := sqlc.New().InsertFunnelDeploymentComparisonReview(ctx, s.pool, sqlc.InsertFunnelDeploymentComparisonReviewParams{
			EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(review.ID), ChangeID: uuidToPgtype(review.ChangeID),
			ReportName: review.ReportName, CreatedAt: pgTimestamptzUTC(review.CreatedAt), Snapshot: snapshot,
		})
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return err
	}
	if review.Kind == api.AnalyticsReviewFunnelReleaseComparison {
		err := sqlc.New().InsertFunnelReleaseComparisonReview(ctx, s.pool, sqlc.InsertFunnelReleaseComparisonReviewParams{
			EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(review.ID), ReleaseID: uuidToPgtype(review.ReleaseID),
			ReportName: review.ReportName, CreatedAt: pgTimestamptzUTC(review.CreatedAt), Snapshot: snapshot,
		})
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return err
	}
	return sqlc.New().InsertFunnelReleaseReview(ctx, s.pool, sqlc.InsertFunnelReleaseReviewParams{
		EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(review.ID), Flag: review.Flag,
		ConfigVersion: review.ConfigVersion, ReportName: review.ReportName,
		CreatedAt: pgTimestamptzUTC(review.CreatedAt), Snapshot: snapshot,
	})
}

func (s *PgStore) GetFunnelReleaseReview(ctx context.Context, environmentID, id string) (api.AnalyticsReleaseReview, error) {
	raw, err := sqlc.New().GetFunnelReleaseReview(ctx, s.pool, sqlc.GetFunnelReleaseReviewParams{
		EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(id),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.AnalyticsReleaseReview{}, ErrNotFound
	}
	if err != nil {
		return api.AnalyticsReleaseReview{}, err
	}
	var review api.AnalyticsReleaseReview
	err = json.Unmarshal(raw, &review)
	return review, err
}

func (s *PgStore) ListFunnelReleaseReviews(ctx context.Context, environmentID string, includeDeployments bool) ([]api.AnalyticsReleaseReviewSummary, error) {
	rows, err := sqlc.New().ListFunnelReleaseReviews(ctx, s.pool, sqlc.ListFunnelReleaseReviewsParams{
		EnvironmentID: uuidToPgtype(environmentID), IncludeDeployments: includeDeployments,
	})
	if err != nil {
		return nil, err
	}
	items := make([]api.AnalyticsReleaseReviewSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, api.AnalyticsReleaseReviewSummary{
			ID: uuidString(row.ID), Flag: row.Flag, ConfigVersion: row.ConfigVersion,
			ReportName: row.ReportName, CreatedAt: row.CreatedAt.Time, Kind: row.Kind, ReleaseID: row.ReleaseID,
			ChangeID: row.ChangeID, App: row.App,
		})
	}
	return items, nil
}

type memFunnelReleaseReview struct {
	summary  api.AnalyticsReleaseReviewSummary
	snapshot []byte
}

func (m *MemStore) SaveFunnelReleaseReview(_ context.Context, environmentID string, review api.AnalyticsReleaseReview) error {
	raw, err := json.Marshal(review)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveFunnelReleaseReviewLocked(environmentID, review.AnalyticsReleaseReviewSummary, raw)
}

func (m *MemStore) saveFunnelReleaseReviewLocked(environmentID string, summary api.AnalyticsReleaseReviewSummary, raw []byte) error {
	if m.funnelReleaseReviews == nil {
		m.funnelReleaseReviews = make(map[string]map[string]memFunnelReleaseReview)
	}
	bucket := m.funnelReleaseReviews[environmentID]
	if bucket == nil {
		bucket = make(map[string]memFunnelReleaseReview)
		m.funnelReleaseReviews[environmentID] = bucket
	}
	if _, exists := bucket[summary.ID]; exists {
		return ErrConflict
	}
	bucket[summary.ID] = memFunnelReleaseReview{summary: summary, snapshot: raw}
	return nil
}

func (m *MemStore) GetFunnelReleaseReview(_ context.Context, environmentID, id string) (api.AnalyticsReleaseReview, error) {
	m.mu.Lock()
	row, ok := m.funnelReleaseReviews[environmentID][id]
	m.mu.Unlock()
	if !ok {
		return api.AnalyticsReleaseReview{}, ErrNotFound
	}
	var review api.AnalyticsReleaseReview
	err := json.Unmarshal(row.snapshot, &review)
	return review, err
}

func (m *MemStore) ListFunnelReleaseReviews(_ context.Context, environmentID string, includeDeployments bool) ([]api.AnalyticsReleaseReviewSummary, error) {
	m.mu.Lock()
	bucket := m.funnelReleaseReviews[environmentID]
	items := make([]api.AnalyticsReleaseReviewSummary, 0, len(bucket))
	for _, row := range bucket {
		if includeDeployments || !row.summary.ComparesDeployments() {
			items = append(items, row.summary)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(items, func(a, b api.AnalyticsReleaseReviewSummary) int {
		if order := b.CreatedAt.Compare(a.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(b.ID, a.ID)
	})
	return items[:min(len(items), 50)], nil
}

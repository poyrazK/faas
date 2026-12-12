package dataapiusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/dataapiusage/sqlc"
)

// RecordEmbeddings stores the embedding progress an app's runtime reports
// (ADR-20261129170000), received at now. Callers validate the report.
// ErrNotFound means the app left the account or was deleted.
func (s *Store) RecordEmbeddings(ctx context.Context, accountID, appID string, report api.DataAPIEmbeddingReport, now time.Time) error {
	body, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("dataapiusage: encode embedding report: %w", err)
	}
	n, err := s.q.UpsertEmbeddingReport(ctx, s.pool, sqlc.UpsertEmbeddingReportParams{AppID: appID, AccountID: accountID, ReportedAt: ts(now), Report: body})
	if err != nil {
		return fmt.Errorf("dataapiusage: store embedding report: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Embeddings returns the embedding progress an app's runtime last
// reported, or nil when it never reported.
func (s *Store) Embeddings(ctx context.Context, appID string) (*api.DataAPIEmbeddingStatus, error) {
	row, err := s.q.GetEmbeddingReport(ctx, s.pool, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("dataapiusage: read embedding report: %w", err)
	}
	var report api.DataAPIEmbeddingReport
	if err := json.Unmarshal(row.Report, &report); err != nil {
		return nil, fmt.Errorf("dataapiusage: decode embedding report: %w", err)
	}
	return &api.DataAPIEmbeddingStatus{ReportedAt: row.ReportedAt.Time.UTC(), Tables: report.Tables, LastEmbeddedAt: report.LastEmbeddedAt}, nil
}

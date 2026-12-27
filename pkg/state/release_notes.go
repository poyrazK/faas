package state

import (
	"context"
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

// ErrReleaseNoteSummaryLimit means the account asked for its day's summaries.
var ErrReleaseNoteSummaryLimit = errors.New("release note summary limit reached")

// ReleaseNoteSummary is one AI summary of the commits between two releases
// (ADR-20261225190000). Facts is what the model reads.
type ReleaseNoteSummary struct {
	api.ReleaseNotesSummary
	AccountID, DeploymentID, BaselineID, IntegrationID, Facts string
}

// ReleaseNotesStore is apid's side of the summaries; outboundd finishes them.
type ReleaseNotesStore interface {
	// RequestReleaseNoteSummary returns the pair's summary that is being
	// written or, when regenerate is false, its newest finished one. Without
	// either it adds one, at most perDay a UTC day for the account.
	RequestReleaseNoteSummary(ctx context.Context, s ReleaseNoteSummary, regenerate bool, perDay int) (out ReleaseNoteSummary, created bool, err error)
	// LatestReleaseNoteSummary reads the pair's newest summary. With
	// preferReady a finished one comes first, so that writing another, or
	// failing to, does not hide it.
	LatestReleaseNoteSummary(ctx context.Context, deploymentID, baselineID string, preferReady bool) (ReleaseNoteSummary, error)
	// ReleaseNoteIntegrationUsable reports an enabled AI integration of the
	// account that Gregale may call for it.
	ReleaseNoteIntegrationUsable(ctx context.Context, accountID, integrationID string) (bool, error)
}

var (
	_ ReleaseNotesStore = (*PgStore)(nil)
	_ ReleaseNotesStore = (*MemStore)(nil)
)

func (s *PgStore) RequestReleaseNoteSummary(ctx context.Context, in ReleaseNoteSummary, regenerate bool, perDay int) (ReleaseNoteSummary, bool, error) {
	var ids [4]pgtype.UUID
	for i, raw := range []string{in.AccountID, in.DeploymentID, in.BaselineID, in.IntegrationID} {
		id, err := parsePgUUID(raw)
		if err != nil {
			return ReleaseNoteSummary{}, false, ErrNotFound
		}
		ids[i] = id
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReleaseNoteSummary{}, false, fmt.Errorf("state: request release note summary: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	// The account lock keeps two requests from both passing the checks.
	if _, err := q.LockReleaseNoteAccount(ctx, tx, ids[0]); err != nil {
		return ReleaseNoteSummary{}, false, mapErr(err)
	}
	for _, preferReady := range []bool{false, true} {
		row, err := q.LatestReleaseNoteSummary(ctx, tx, sqlc.LatestReleaseNoteSummaryParams{DeploymentID: ids[1], BaselineID: ids[2], PreferReady: preferReady})
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return ReleaseNoteSummary{}, false, fmt.Errorf("state: read release note summary: %w", err)
		}
		if keepReleaseNoteSummary(row.Status, regenerate) {
			return releaseNoteSummary(row), false, nil
		}
	}
	used, err := q.CountReleaseNoteSummariesSince(ctx, tx, sqlc.CountReleaseNoteSummariesSinceParams{AccountID: ids[0],
		Since: pgtype.Timestamptz{Time: time.Now().UTC().Truncate(24 * time.Hour), Valid: true}})
	if err != nil {
		return ReleaseNoteSummary{}, false, fmt.Errorf("state: count release note summaries: %w", err)
	}
	if used >= int64(perDay) {
		return ReleaseNoteSummary{}, false, ErrReleaseNoteSummaryLimit
	}
	row, err := q.InsertReleaseNoteSummary(ctx, tx, sqlc.InsertReleaseNoteSummaryParams{AccountID: ids[0], DeploymentID: ids[1],
		BaselineID: ids[2], IntegrationID: ids[3], Model: in.Model, Facts: in.Facts})
	if err != nil {
		return ReleaseNoteSummary{}, false, fmt.Errorf("state: add release note summary: %w", err)
	}
	return releaseNoteSummary(row), true, tx.Commit(ctx)
}

func keepReleaseNoteSummary(status string, regenerate bool) bool {
	return status == api.ReleaseNotesSummaryWriting || status == api.ReleaseNotesSummaryReady && !regenerate
}

func (s *PgStore) LatestReleaseNoteSummary(ctx context.Context, deploymentID, baselineID string, preferReady bool) (ReleaseNoteSummary, error) {
	deployment, err := parsePgUUID(deploymentID)
	if err != nil {
		return ReleaseNoteSummary{}, ErrNotFound
	}
	baseline, err := parsePgUUID(baselineID)
	if err != nil {
		return ReleaseNoteSummary{}, ErrNotFound
	}
	row, err := sqlc.New().LatestReleaseNoteSummary(ctx, s.pool, sqlc.LatestReleaseNoteSummaryParams{DeploymentID: deployment, BaselineID: baseline, PreferReady: preferReady})
	if err != nil {
		return ReleaseNoteSummary{}, mapErr(err)
	}
	return releaseNoteSummary(row), nil
}

func (s *PgStore) ReleaseNoteIntegrationUsable(ctx context.Context, accountID, integrationID string) (bool, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return false, ErrNotFound
	}
	id, err := parsePgUUID(integrationID)
	if err != nil {
		return false, nil //nolint:nilerr // Not an ID, so not an integration of the account.
	}
	return sqlc.New().ReleaseNoteIntegrationUsable(ctx, s.pool, sqlc.ReleaseNoteIntegrationUsableParams{ID: id, AccountID: account})
}

func releaseNoteSummary(row sqlc.ReleaseNoteSummary) ReleaseNoteSummary {
	out := ReleaseNoteSummary{AccountID: pgUUIDString(row.AccountID), DeploymentID: pgUUIDString(row.DeploymentID),
		BaselineID: pgUUIDString(row.BaselineID), IntegrationID: pgUUIDString(row.IntegrationID), Facts: row.Facts,
		ReleaseNotesSummary: api.ReleaseNotesSummary{ID: pgUUIDString(row.ID), State: row.Status, Text: row.Summary,
			Model: row.Model, ErrorCode: row.ErrorCode, CreatedAt: row.CreatedAt.Time.UTC()}}
	if row.FinishedAt.Valid {
		at := row.FinishedAt.Time.UTC()
		out.FinishedAt = &at
	}
	return out
}

func (m *MemStore) RequestReleaseNoteSummary(_ context.Context, in ReleaseNoteSummary, regenerate bool, perDay int) (ReleaseNoteSummary, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	used, day := 0, time.Now().UTC().Truncate(24*time.Hour)
	for _, preferReady := range []bool{false, true} {
		if s, ok := m.latestReleaseNoteSummaryLocked(in.DeploymentID, in.BaselineID, preferReady); ok && keepReleaseNoteSummary(s.State, regenerate) {
			return s, false, nil
		}
	}
	for _, s := range m.releaseNoteSummaries {
		if s.AccountID == in.AccountID && !s.CreatedAt.Before(day) {
			used++
		}
	}
	if used >= perDay {
		return ReleaseNoteSummary{}, false, ErrReleaseNoteSummaryLimit
	}
	in.ID, in.State, in.CreatedAt = uuid.NewString(), api.ReleaseNotesSummaryWriting, time.Now().UTC()
	m.releaseNoteSummaries = append(m.releaseNoteSummaries, in)
	return in, true, nil
}

func (m *MemStore) LatestReleaseNoteSummary(_ context.Context, deploymentID, baselineID string, preferReady bool) (ReleaseNoteSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.latestReleaseNoteSummaryLocked(deploymentID, baselineID, preferReady); ok {
		return s, nil
	}
	return ReleaseNoteSummary{}, ErrNotFound
}

func (m *MemStore) latestReleaseNoteSummaryLocked(deploymentID, baselineID string, preferReady bool) (latest ReleaseNoteSummary, ok bool) {
	for _, s := range slices.Backward(m.releaseNoteSummaries) {
		if s.DeploymentID != deploymentID || s.BaselineID != baselineID {
			continue
		}
		if !preferReady || s.State == api.ReleaseNotesSummaryReady {
			return s, true
		}
		if !ok {
			latest, ok = s, true
		}
	}
	return latest, ok
}

// ReleaseNoteIntegrationUsable accepts any ID: MemStore keeps no integrations.
func (m *MemStore) ReleaseNoteIntegrationUsable(_ context.Context, _, integrationID string) (bool, error) {
	return uuid.Validate(integrationID) == nil, nil
}

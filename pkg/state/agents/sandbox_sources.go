package agents

// Sandbox git sources (ADR-20261129120000 §2): agentd fetches a session's
// repository at a commit through githubd and keeps the archive per account,
// so a later session of the same commit skips GitHub. Its sweep deletes the
// archives no session used for SandboxSourceRetentionDays.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// StoredSandboxSource is one kept archive of a commit.
type StoredSandboxSource struct {
	ID         string
	StorageKey string
	Bytes      int64
}

// UseSandboxSource returns the account's kept archive of the commit and
// marks it used; found is false when there is none.
func (s *Store) UseSandboxSource(ctx context.Context, accountID string, installationID int64, repository, commit string) (StoredSandboxSource, bool, error) {
	row, err := s.q.UseSandboxSource(ctx, s.pool, sqlc.UseSandboxSourceParams{AccountID: accountID, InstallationID: installationID,
		Repository: repository, CommitSha: commit})
	if errors.Is(err, pgx.ErrNoRows) {
		return StoredSandboxSource{}, false, nil
	}
	if err != nil {
		return StoredSandboxSource{}, false, fmt.Errorf("use sandbox source: %w", err)
	}
	return StoredSandboxSource{StorageKey: row.StorageKey, Bytes: row.Bytes}, true, nil
}

// RecordSandboxSource keeps an archive agentd stored for the commit.
func (s *Store) RecordSandboxSource(ctx context.Context, accountID string, installationID int64, repository, commit string, src StoredSandboxSource) error {
	if err := s.q.UpsertSandboxSource(ctx, s.pool, sqlc.UpsertSandboxSourceParams{AccountID: accountID, InstallationID: installationID,
		Repository: repository, CommitSha: commit, StorageKey: src.StorageKey, Bytes: src.Bytes}); err != nil {
		return fmt.Errorf("record sandbox source: %w", err)
	}
	return nil
}

// RecordSandboxSourceCommit records the commit a starting session's source
// resolved to. ErrLeaseLost: the session is no longer this caller's.
func (s *Store) RecordSandboxSourceCommit(ctx context.Context, id, token, commit string) error {
	n, err := s.q.RecordSandboxSessionSourceCommit(ctx, s.pool, sqlc.RecordSandboxSessionSourceCommitParams{Commit: commit,
		SessionID: id, LeaseToken: token})
	return fenced(n, err, "record session source commit")
}

// StaleSandboxSources lists kept archives unused since cutoff that no queued
// or starting session of their account names.
func (s *Store) StaleSandboxSources(ctx context.Context, cutoff time.Time, limit int) ([]StoredSandboxSource, error) {
	rows, err := s.q.StaleSandboxSources(ctx, s.pool, sqlc.StaleSandboxSourcesParams{Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true},
		MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list stale sandbox sources: %w", err)
	}
	out := make([]StoredSandboxSource, 0, len(rows))
	for _, r := range rows {
		out = append(out, StoredSandboxSource{ID: r.ID, StorageKey: r.StorageKey})
	}
	return out, nil
}

// DeleteSandboxSource forgets a kept archive unless a session used it since
// cutoff, and reports whether it did; only then may the caller delete its
// object, which no later session can find.
func (s *Store) DeleteSandboxSource(ctx context.Context, id string, cutoff time.Time) (bool, error) {
	n, err := s.q.DeleteSandboxSource(ctx, s.pool, sqlc.DeleteSandboxSourceParams{ID: id, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}})
	if err != nil {
		return false, fmt.Errorf("delete sandbox source: %w", err)
	}
	return n == 1, nil
}

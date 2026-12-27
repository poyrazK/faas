package agents

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// States and email outcomes of a trigger's branch (ADR-20261223224611
// amendment 8).
const (
	SandboxJobBranchFailing = "failing"
	SandboxJobBranchPassing = "passing"

	SandboxJobBranchNoticePending = "pending"
	SandboxJobBranchNoticeSent    = "sent"
	SandboxJobBranchNoticeSkipped = "skipped"
	SandboxJobBranchNoticeFailed  = "failed"
)

// SandboxJobBranchNotice is one claimed email about a push branch or a
// schedule that started to fail or passes again.
type SandboxJobBranchNotice struct {
	AccountID, Definition string
	Repository            string
	RepositoryID          int64
	Event, Branch         string
	// HeadSHA is empty for a schedule whose slot could not start;
	// ScheduleError then says why.
	HeadSHA, ScheduleError string
	State                  string
	ChangedAt              time.Time
	Attempts               int
	// Subject and Body are the first attempt's text, or empty.
	Subject, Body string
	// Skip is set when the trigger no longer wants the email.
	Skip bool
}

// SandboxJobBranchFailure is one failed run of a notice's commit.
type SandboxJobBranchFailure struct {
	Matrix, Workflow, Result, Reason, JobID, WorkflowRunID string
}

// RecordSandboxJobBranchHealth records the branches that started to fail or
// pass since the last call, and returns how many.
func (s *Store) RecordSandboxJobBranchHealth(ctx context.Context) (int64, error) {
	return s.q.RecordSandboxJobBranchHealth(ctx, s.pool, api.SandboxJobFailureEmailSpacingSeconds)
}

// ClaimSandboxJobBranchNotice leases the next due email.
func (s *Store) ClaimSandboxJobBranchNotice(ctx context.Context) (SandboxJobBranchNotice, error) {
	row, err := s.q.ClaimSandboxJobBranchNotice(ctx, s.pool, api.SandboxJobFailureEmailClaimSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxJobBranchNotice{}, ErrNotFound
	}
	if err != nil {
		return SandboxJobBranchNotice{}, err
	}
	return SandboxJobBranchNotice{
		AccountID: row.AccountID, Definition: row.Name, Repository: row.Repository, RepositoryID: row.RepositoryID, Event: row.Event, Branch: row.Branch,
		HeadSHA: row.HeadSha, ScheduleError: row.ScheduleError, State: row.State, ChangedAt: row.ChangedAt.Time, Attempts: int(row.Attempts),
		Subject: row.Subject, Body: row.Body, Skip: row.Skip,
	}, nil
}

// SandboxJobBranchFailures returns the failed runs of the notice's commit, one
// per matrix combination.
func (s *Store) SandboxJobBranchFailures(ctx context.Context, n SandboxJobBranchNotice) ([]SandboxJobBranchFailure, error) {
	rows, err := s.q.ListSandboxJobBranchFailures(ctx, s.pool, sqlc.ListSandboxJobBranchFailuresParams{
		AccountID: n.AccountID, Name: n.Definition, RepositoryID: n.RepositoryID, Event: n.Event, Branch: n.Branch, HeadSha: n.HeadSHA,
	})
	out := make([]SandboxJobBranchFailure, 0, len(rows))
	for _, row := range rows {
		out = append(out, SandboxJobBranchFailure(row))
	}
	return out, err
}

// SaveSandboxJobBranchNotice keeps the text for later attempts.
func (s *Store) SaveSandboxJobBranchNotice(ctx context.Context, n SandboxJobBranchNotice) error {
	return pullRequestRunWrite(s.q.SaveSandboxJobBranchNotice(ctx, s.pool, sqlc.SaveSandboxJobBranchNoticeParams{
		AccountID: n.AccountID, Name: n.Definition, RepositoryID: n.RepositoryID, Event: n.Event, Branch: n.Branch,
		ChangedAt: pgTime(n.ChangedAt), Attempts: int32(n.Attempts), Subject: n.Subject, Body: n.Body,
	}))
}

// FinishSandboxJobBranchNotice settles the claimed attempt. A pending outcome
// tries again after the delay.
func (s *Store) FinishSandboxJobBranchNotice(ctx context.Context, n SandboxJobBranchNotice, outcome string, delay time.Duration) error {
	return pullRequestRunWrite(s.q.FinishSandboxJobBranchNotice(ctx, s.pool, sqlc.FinishSandboxJobBranchNoticeParams{
		AccountID: n.AccountID, Name: n.Definition, RepositoryID: n.RepositoryID, Event: n.Event, Branch: n.Branch,
		ChangedAt: pgTime(n.ChangedAt), Attempts: int32(n.Attempts), Notice: outcome, DelaySeconds: int32(delay / time.Second),
	}))
}

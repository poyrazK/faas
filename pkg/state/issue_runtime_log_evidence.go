package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// IssueRuntimeLogEvidenceKey names one runtime occurrence (the issue_events
// key).
type IssueRuntimeLogEvidenceKey struct {
	AppID, DeploymentID, EventID string
}

// IssueRuntimeLogEvidence is a runtime occurrence waiting for its instance's
// archived log lines (ADR-20261215205834 slice 2).
type IssueRuntimeLogEvidence struct {
	IssueRuntimeLogEvidenceKey
	AccountID  string
	InstanceID string
	FailedAt   time.Time
	Attempts   int
}

// IssueRuntimeLogEvidenceStore queues and settles runtime log evidence. It is
// optional: only PgStore keeps Issues, so a store without it records runtime
// occurrences without lines.
type IssueRuntimeLogEvidenceStore interface {
	// EnqueueIssueRuntimeLogEvidence queues the stored occurrence for an
	// archive read at nextAttemptAt. It reports false when the occurrence was
	// not stored or is already queued.
	EnqueueIssueRuntimeLogEvidence(ctx context.Context, key IssueRuntimeLogEvidenceKey, accountID, instanceID string, failedAt, nextAttemptAt time.Time) (bool, error)
	// ListDueIssueRuntimeLogEvidence lists pending evidence due at now.
	ListDueIssueRuntimeLogEvidence(ctx context.Context, now time.Time, limit int) ([]IssueRuntimeLogEvidence, error)
	// SettleIssueRuntimeLogEvidence attaches lines (status attached), records
	// that none were archived (none), or schedules another read (pending).
	SettleIssueRuntimeLogEvidence(ctx context.Context, key IssueRuntimeLogEvidenceKey, status string, lines []api.IssueRuntimeLogLine, nextAttemptAt time.Time) error
}

// EnqueueIssueRuntimeLogEvidence runs the sqlc query.
func (s *PgStore) EnqueueIssueRuntimeLogEvidence(ctx context.Context, key IssueRuntimeLogEvidenceKey, accountID, instanceID string, failedAt, nextAttemptAt time.Time) (bool, error) {
	n, err := sqlc.New().EnqueueIssueRuntimeLogEvidence(ctx, s.pool, sqlc.EnqueueIssueRuntimeLogEvidenceParams{
		AccountID: issueUUID(accountID), InstanceID: issueUUID(instanceID), FailedAt: issueTime(failedAt), NextAttemptAt: issueTime(nextAttemptAt),
		AppID: issueUUID(key.AppID), DeploymentID: issueUUID(key.DeploymentID), EventID: issueUUID(key.EventID),
	})
	if err != nil {
		return false, fmt.Errorf("state: enqueue runtime log evidence: %w", err)
	}
	return n > 0, nil
}

// ListDueIssueRuntimeLogEvidence runs the sqlc query.
func (s *PgStore) ListDueIssueRuntimeLogEvidence(ctx context.Context, now time.Time, limit int) ([]IssueRuntimeLogEvidence, error) {
	rows, err := sqlc.New().ListDueIssueRuntimeLogEvidence(ctx, s.pool, sqlc.ListDueIssueRuntimeLogEvidenceParams{Now: issueTime(now), RowLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("state: list due runtime log evidence: %w", err)
	}
	out := make([]IssueRuntimeLogEvidence, 0, len(rows))
	for _, r := range rows {
		out = append(out, IssueRuntimeLogEvidence{
			IssueRuntimeLogEvidenceKey: IssueRuntimeLogEvidenceKey{AppID: issueID(r.AppID), DeploymentID: issueID(r.DeploymentID), EventID: issueID(r.EventID)},
			AccountID:                  issueID(r.AccountID), InstanceID: issueID(r.InstanceID), FailedAt: r.FailedAt.Time, Attempts: int(r.Attempts),
		})
	}
	return out, nil
}

// SettleIssueRuntimeLogEvidence runs the sqlc query. Settling evidence that
// is no longer pending (another apid settled it, or its occurrence expired)
// does nothing.
func (s *PgStore) SettleIssueRuntimeLogEvidence(ctx context.Context, key IssueRuntimeLogEvidenceKey, status string, lines []api.IssueRuntimeLogLine, nextAttemptAt time.Time) error {
	if lines == nil {
		lines = []api.IssueRuntimeLogLine{}
	}
	raw, err := json.Marshal(lines)
	if err != nil {
		return fmt.Errorf("state: settle runtime log evidence: %w", err)
	}
	if _, err := sqlc.New().SettleIssueRuntimeLogEvidence(ctx, s.pool, sqlc.SettleIssueRuntimeLogEvidenceParams{
		Status: status, Lines: raw, NextAttemptAt: issueTime(nextAttemptAt),
		AppID: issueUUID(key.AppID), DeploymentID: issueUUID(key.DeploymentID), EventID: issueUUID(key.EventID),
	}); err != nil {
		return fmt.Errorf("state: settle runtime log evidence: %w", err)
	}
	return nil
}

// attachIssueRuntimeLogs adds the log evidence of runtime occurrences to an
// issue detail page.
func attachIssueRuntimeLogs(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, appID pgtype.UUID, events []api.IssueOccurrence) error {
	var ids []pgtype.UUID
	for _, e := range events {
		if e.SourceKind == "runtime" {
			ids = append(ids, issueUUID(e.EventID))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.ListIssueRuntimeLogEvidence(ctx, tx, sqlc.ListIssueRuntimeLogEvidenceParams{AppID: appID, EventIds: ids})
	if err != nil {
		return fmt.Errorf("state: read runtime log evidence: %w", err)
	}
	byKey := make(map[[2]string]*api.IssueRuntimeLogs, len(rows))
	for _, r := range rows {
		logs := &api.IssueRuntimeLogs{Status: r.Status, Lines: []api.IssueRuntimeLogLine{}}
		if err := json.Unmarshal(r.Lines, &logs.Lines); err != nil {
			return fmt.Errorf("state: decode runtime log evidence: %w", err)
		}
		byKey[[2]string{issueID(r.DeploymentID), issueID(r.EventID)}] = logs
	}
	for i := range events {
		events[i].RuntimeLogs = byKey[[2]string{events[i].DeploymentID, events[i].EventID}]
	}
	return nil
}

package outbound

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ ReleaseNoteSummaryStore = (*PostgresBackend)(nil)

// ClaimReleaseNoteSummary leases the oldest waiting summary. claimed_until is
// empty until the first claim, so a summary is given up only after it was
// tried and its lease ended (one that keeps crashing its worker must not
// loop), or after a long wait in which no worker took it. The latter does not
// count against the account's daily limit.
func (b *PostgresBackend) ClaimReleaseNoteSummary(ctx context.Context) (ReleaseNoteSummaryJob, bool, error) {
	if _, err := b.pool.Exec(ctx, `
		UPDATE release_note_summaries
		   SET status = 'failed', facts = '', finished_at = now(), claimed_until = NULL,
		       error_code = CASE WHEN claimed_until IS NULL THEN $3 ELSE 'release_notes_summary_expired' END
		 WHERE status = 'writing'
		   AND (claimed_until < now() AND created_at < now() - make_interval(mins => $1::int)
		     OR claimed_until IS NULL AND created_at < now() - make_interval(mins => $2::int))`,
		api.ReleaseNotesSummaryExpiryMinutes, api.ReleaseNotesSummaryQueueMinutes, api.ReleaseNotesSummaryNotStarted); err != nil {
		return ReleaseNoteSummaryJob{}, false, err
	}
	var id, accountID, integrationID uuid.UUID
	var job ReleaseNoteSummaryJob
	err := b.pool.QueryRow(ctx, `
		UPDATE release_note_summaries s SET claimed_until = now() + make_interval(secs => $1::int)
		 WHERE s.id = (SELECT w.id FROM release_note_summaries w
		                WHERE w.status = 'writing' AND (w.claimed_until IS NULL OR w.claimed_until < now())
		                ORDER BY w.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING s.id, s.account_id, s.integration_id, s.model, s.facts`,
		api.ReleaseNotesSummaryLeaseSecs).Scan(&id, &accountID, &integrationID, &job.Model, &job.Facts)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseNoteSummaryJob{}, false, nil
	}
	if err != nil {
		return ReleaseNoteSummaryJob{}, false, err
	}
	job.ID, job.AccountID, job.IntegrationID = id.String(), accountID.String(), integrationID.String()
	return job, true, nil
}

// FinishReleaseNoteSummary stores the text or the failure and drops the
// commit subjects, which the row no longer needs.
func (b *PostgresBackend) FinishReleaseNoteSummary(ctx context.Context, id, text, errorCode string) error {
	_, err := b.pool.Exec(ctx, `
		UPDATE release_note_summaries
		   SET status = CASE WHEN $3 = '' THEN 'ready' ELSE 'failed' END, summary = $2, error_code = $3,
		       facts = '', claimed_until = NULL, finished_at = now()
		 WHERE id = $1 AND status = 'writing'`, id, text, errorCode)
	return err
}

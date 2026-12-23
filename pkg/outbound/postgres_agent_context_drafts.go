package outbound

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ AgentContextDraftStore = (*PostgresBackend)(nil)

// agentContextDraftExpiry fails drafts that no worker finished in time,
// so a draft that keeps crashing its worker does not loop forever.
const agentContextDraftExpiryMinutes = 30

// ClaimAgentContextDraft fails expired drafts, then leases the oldest
// drafting proposal with its base version's files (ADR-20261218233807 §8).
func (b *PostgresBackend) ClaimAgentContextDraft(ctx context.Context) (AgentContextDraftJob, bool, error) {
	if _, err := b.pool.Exec(ctx, `
		UPDATE agent_context_proposals SET status = 'failed', error_code = 'agent_context_draft_expired', claimed_until = NULL, updated_at = now()
		 WHERE status = 'drafting' AND created_at < now() - make_interval(mins => $1::int)`, agentContextDraftExpiryMinutes); err != nil {
		return AgentContextDraftJob{}, false, err
	}
	var id, accountID, packageID, integrationID uuid.UUID
	var base int
	job := AgentContextDraftJob{}
	err := b.pool.QueryRow(ctx, `
		UPDATE agent_context_proposals p SET claimed_until = now() + make_interval(secs => $1::int), updated_at = now()
		 WHERE p.id = (SELECT d.id FROM agent_context_proposals d
		                WHERE d.status = 'drafting' AND (d.claimed_until IS NULL OR d.claimed_until < now())
		                ORDER BY d.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING p.id, p.account_id, p.package_id, p.base_version, p.draft_with, p.model, p.correction, p.path`,
		api.AgentContextDraftLeaseSeconds).Scan(&id, &accountID, &packageID, &base, &integrationID, &job.Model, &job.Correction, &job.Path)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentContextDraftJob{}, false, nil
	}
	if err != nil {
		return AgentContextDraftJob{}, false, err
	}
	job.ID, job.AccountID, job.IntegrationID = id.String(), accountID.String(), integrationID.String()
	rows, err := b.pool.Query(ctx, `
		SELECT f.path, f.size, CASE WHEN sum(f.size) OVER () <= $3 THEN convert_from(blob.body, 'UTF8') ELSE '' END
		  FROM agent_context_version_files f
		  JOIN agent_context_blobs blob ON blob.account_id = f.account_id AND blob.sha256 = f.sha256
		 WHERE f.package_id = $1 AND f.version = $2
		 ORDER BY f.path`, packageID, base, api.AgentContextDraftInputMaxBytes)
	if err != nil {
		return AgentContextDraftJob{}, false, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var f AgentContextDraftFile
		var size int
		if err := rows.Scan(&f.Path, &size, &f.Text); err != nil {
			return AgentContextDraftJob{}, false, err
		}
		total += size
		job.Files = append(job.Files, f)
	}
	if err := rows.Err(); err != nil {
		return AgentContextDraftJob{}, false, err
	}
	job.TooLarge = total > api.AgentContextDraftInputMaxBytes
	return job, true, nil
}

// FinishAgentContextDraft stores a drafted diff for apid to apply, or
// fails the proposal.
func (b *PostgresBackend) FinishAgentContextDraft(ctx context.Context, id, diff, errorCode string) error {
	if len(diff) > 128<<10 {
		diff, errorCode = "", draftErrTooLarge
	}
	_, err := b.pool.Exec(ctx, `
		UPDATE agent_context_proposals
		   SET status = CASE WHEN $3 = '' THEN 'drafted' ELSE 'failed' END, draft_diff = $2, error_code = $3,
		       claimed_until = NULL, updated_at = now()
		 WHERE id = $1 AND status = 'drafting'`, id, diff, errorCode)
	return err
}

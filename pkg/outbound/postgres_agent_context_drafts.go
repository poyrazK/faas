package outbound

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentcontext"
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
	if job.Files, job.TooLarge, err = b.agentContextFiles(ctx, packageID, base); err != nil {
		return AgentContextDraftJob{}, false, err
	}
	return job, true, nil
}

// agentContextFiles reads a version's files for a model; tooLarge marks
// files over api.AgentContextDraftInputMaxBytes together, without their text.
func (b *PostgresBackend) agentContextFiles(ctx context.Context, packageID uuid.UUID, version int) (files []AgentContextDraftFile, tooLarge bool, err error) {
	rows, err := b.pool.Query(ctx, `
		SELECT f.path, f.size, CASE WHEN sum(f.size) OVER () <= $3 THEN convert_from(blob.body, 'UTF8') ELSE '' END
		  FROM agent_context_version_files f
		  JOIN agent_context_blobs blob ON blob.account_id = f.account_id AND blob.sha256 = f.sha256
		 WHERE f.package_id = $1 AND f.version = $2
		 ORDER BY f.path`, packageID, version, api.AgentContextDraftInputMaxBytes)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var f AgentContextDraftFile
		var size int
		if err := rows.Scan(&f.Path, &size, &f.Text); err != nil {
			return nil, false, err
		}
		total += size
		files = append(files, f)
	}
	return files, total > api.AgentContextDraftInputMaxBytes, rows.Err()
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

// ClaimAgentContextSuggestion fails expired requests for fixes, then leases
// the oldest pending one with its base version's files (ADR-20261218233807
// amendment 15).
func (b *PostgresBackend) ClaimAgentContextSuggestion(ctx context.Context) (AgentContextSuggestJob, bool, error) {
	if _, err := b.pool.Exec(ctx, `
		UPDATE agent_context_suggestions SET state = 'failed', error_code = 'agent_context_suggest_expired', evidence = '{}',
		       claimed_until = NULL, finished_at = now()
		 WHERE state = 'pending' AND created_at < now() - make_interval(mins => $1::int)`, agentContextDraftExpiryMinutes); err != nil {
		return AgentContextSuggestJob{}, false, err
	}
	var id, accountID, packageID, integrationID uuid.UUID
	var base int
	var evidence []byte
	job := AgentContextSuggestJob{}
	err := b.pool.QueryRow(ctx, `
		UPDATE agent_context_suggestions s SET claimed_until = now() + make_interval(secs => $1::int)
		 WHERE s.id = (SELECT p.id FROM agent_context_suggestions p
		                WHERE p.state = 'pending' AND (p.claimed_until IS NULL OR p.claimed_until < now())
		                ORDER BY p.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING s.id, s.account_id, s.package_id, s.base_version, s.integration_id, s.model, s.fixes_max, s.evidence`,
		api.AgentContextDraftLeaseSeconds).Scan(&id, &accountID, &packageID, &base, &integrationID, &job.Model, &job.MaxFixes, &evidence)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentContextSuggestJob{}, false, nil
	}
	if err != nil {
		return AgentContextSuggestJob{}, false, err
	}
	job.ID, job.AccountID, job.IntegrationID = id.String(), accountID.String(), integrationID.String()
	if err := json.Unmarshal(evidence, &job.Evidence); err != nil {
		return AgentContextSuggestJob{}, false, err
	}
	job.Files, job.TooLarge, err = b.agentContextFiles(ctx, packageID, base)
	return job, err == nil, err
}

// FinishAgentContextSuggestion stores the fixes for apid to propose, or
// fails the request.
func (b *PostgresBackend) FinishAgentContextSuggestion(ctx context.Context, id string, fixes []agentcontext.SuggestedFix, errorCode string) error {
	if fixes == nil {
		fixes = []agentcontext.SuggestedFix{}
	}
	drafts, err := json.Marshal(fixes)
	if err != nil {
		return err
	}
	_, err = b.pool.Exec(ctx, `
		UPDATE agent_context_suggestions
		   SET state = CASE WHEN $3 = '' THEN 'answered' ELSE 'failed' END, drafts = $2, error_code = $3, claimed_until = NULL,
		       evidence = CASE WHEN $3 = '' THEN evidence ELSE '{}' END, finished_at = CASE WHEN $3 = '' THEN NULL ELSE now() END
		 WHERE id = $1 AND state = 'pending'`, id, drafts, errorCode)
	return err
}

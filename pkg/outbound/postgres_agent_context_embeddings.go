package outbound

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ AgentContextEmbeddingStore = (*PostgresBackend)(nil)

// ClaimAgentContextEmbeddings leases the texts of one integration and model
// that waited longest (ADR-20261218233807 amendment 13). Texts that failed
// before are tried one at a time, so one that a provider refuses does not
// hold back the rest. The texts of busy accounts wait.
func (b *PostgresBackend) ClaimAgentContextEmbeddings(ctx context.Context, kind string, busy []string) (AgentContextEmbeddingJob, bool, error) {
	// A worker that died on its last try left them pending.
	if _, err := b.pool.Exec(ctx, `
		UPDATE agent_context_embeddings SET state = 'failed', error_code = $2, claimed_until = NULL, updated_at = now()
		 WHERE kind = $1 AND state = 'pending' AND attempts >= $3 AND (claimed_until IS NULL OR claimed_until < now())`,
		kind, embedErrCallFailed, api.AgentContextEmbedAttemptsMax); err != nil {
		return AgentContextEmbeddingJob{}, false, err
	}
	if busy == nil {
		busy = []string{} // NULL would match no row.
	}
	rows, err := b.pool.Query(ctx, `
		WITH head AS (
			SELECT integration_id, model, attempts FROM agent_context_embeddings
			 WHERE kind = $1 AND state = 'pending' AND (claimed_until IS NULL OR claimed_until < now()) AND account_id <> ALL($4::uuid[])
			 ORDER BY attempts, updated_at LIMIT 1),
		picked AS (
			SELECT e.integration_id, e.model, e.kind, e.sha256
			  FROM agent_context_embeddings e JOIN head h ON h.integration_id = e.integration_id AND h.model = e.model AND h.attempts = e.attempts
			 WHERE e.kind = $1 AND e.state = 'pending' AND (e.claimed_until IS NULL OR e.claimed_until < now())
			 ORDER BY e.updated_at LIMIT (SELECT CASE WHEN attempts > 0 THEN 1 ELSE $2::int END FROM head)
			   FOR UPDATE OF e SKIP LOCKED),
		claimed AS (
			UPDATE agent_context_embeddings e SET claimed_until = now() + make_interval(secs => $3::int), attempts = e.attempts + 1, updated_at = now()
			  FROM picked p
			 WHERE e.integration_id = p.integration_id AND e.model = p.model AND e.kind = p.kind AND e.sha256 = p.sha256
			RETURNING e.account_id, e.integration_id, e.model, e.sha256, e.query)
		SELECT c.account_id, c.integration_id, c.model, c.sha256,
		       CASE WHEN $1 = 'query' THEN c.query ELSE coalesce(convert_from(b.body, 'UTF8'), '') END
		  FROM claimed c LEFT JOIN agent_context_blobs b ON b.account_id = c.account_id AND b.sha256 = c.sha256
		 ORDER BY c.sha256`, kind, api.AgentContextEmbedClaimFiles, api.AgentContextEmbedLeaseSeconds, busy)
	if err != nil {
		return AgentContextEmbeddingJob{}, false, err
	}
	defer rows.Close()
	job := AgentContextEmbeddingJob{Kind: kind}
	for rows.Next() {
		var account, integration uuid.UUID
		var t AgentContextEmbeddingText
		if err := rows.Scan(&account, &integration, &job.Model, &t.SHA256, &t.Text); err != nil {
			return AgentContextEmbeddingJob{}, false, err
		}
		job.AccountID, job.IntegrationID = account.String(), integration.String()
		job.Texts = append(job.Texts, t)
	}
	return job, len(job.Texts) > 0, rows.Err()
}

// FinishAgentContextEmbeddings stores vectors and forgets a query's text.
func (b *PostgresBackend) FinishAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob, done []AgentContextEmbedding) error {
	return pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		for _, d := range done {
			if _, err := tx.Exec(ctx, `
				UPDATE agent_context_embeddings SET state = 'done', query = '', error_code = '', claimed_until = NULL,
				       dimensions = $5, lines = coalesce($6::int[], '{}'), vectors = coalesce($7::bytea, ''::bytea), updated_at = now()
				 WHERE integration_id = $1 AND model = $2 AND kind = $3 AND sha256 = $4 AND state = 'pending'`,
				job.IntegrationID, job.Model, job.Kind, d.SHA256, d.Dimensions, d.Lines, d.Vectors); err != nil {
				return err
			}
		}
		return nil
	})
}

// FailAgentContextEmbeddings fails the texts for good, or on their last try;
// otherwise they wait longer after each, a file long enough for a provider's
// limit per minute to pass.
func (b *PostgresBackend) FailAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob, code string, final bool) error {
	_, err := b.pool.Exec(ctx, `
		WITH mine AS (
			SELECT sha256 FROM agent_context_embeddings
			 WHERE integration_id = $1 AND model = $2 AND kind = $3 AND sha256 = ANY($4::text[]) AND state = 'pending'
			 ORDER BY sha256 FOR UPDATE)
		UPDATE agent_context_embeddings
		   SET state = CASE WHEN $6 OR attempts >= $7 THEN 'failed' ELSE 'pending' END, error_code = $5, updated_at = now(),
		       claimed_until = CASE WHEN $6 OR attempts >= $7 THEN NULL ELSE now() + make_interval(secs => CASE WHEN $3 = 'query' THEN 10 * attempts ELSE 30 * attempts * attempts END) END
		 WHERE integration_id = $1 AND model = $2 AND kind = $3 AND sha256 IN (SELECT sha256 FROM mine)`,
		job.IntegrationID, job.Model, job.Kind, embeddingDigests(job), code, final, api.AgentContextEmbedAttemptsMax)
	return err
}

// ReleaseAgentContextEmbeddings gives back texts that were not sent, for when
// the call that failed before them may work again.
func (b *PostgresBackend) ReleaseAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob) error {
	_, err := b.pool.Exec(ctx, `
		WITH mine AS (
			SELECT sha256 FROM agent_context_embeddings
			 WHERE integration_id = $1 AND model = $2 AND kind = $3 AND sha256 = ANY($4::text[]) AND state = 'pending'
			 ORDER BY sha256 FOR UPDATE)
		UPDATE agent_context_embeddings SET attempts = GREATEST(attempts - 1, 0), claimed_until = now() + interval '30 seconds', updated_at = now()
		 WHERE integration_id = $1 AND model = $2 AND kind = $3 AND sha256 IN (SELECT sha256 FROM mine)`,
		job.IntegrationID, job.Model, job.Kind, embeddingDigests(job))
	return err
}

func embeddingDigests(job AgentContextEmbeddingJob) []string {
	shas := make([]string, len(job.Texts))
	for i, t := range job.Texts {
		shas[i] = t.SHA256
	}
	return shas
}

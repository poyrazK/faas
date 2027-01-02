package outbound

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var (
	_ AgentMemoryStore    = (*PostgresBackend)(nil)
	_ AgentMemorySearcher = (*PostgresAgentRuns)(nil)
)

// ClaimAgentMemoryJob deletes expired facts and jobs that ran out of
// attempts, then leases the oldest waiting run and reads what it needs.
func (b *PostgresBackend) ClaimAgentMemoryJob(ctx context.Context) (AgentMemoryJob, bool, error) {
	if _, err := b.pool.Exec(ctx, `DELETE FROM agent_run_memories WHERE expires_at <= now()`); err != nil {
		return AgentMemoryJob{}, false, fmt.Errorf("expire agent memories: %w", err)
	}
	if _, err := b.pool.Exec(ctx, `DELETE FROM agent_run_memory_jobs WHERE attempts >= $1 AND claimed_until < now()`, api.AgentMemoryAttemptsMax); err != nil {
		return AgentMemoryJob{}, false, fmt.Errorf("drop failed agent memory jobs: %w", err)
	}
	var job AgentMemoryJob
	err := b.pool.QueryRow(ctx, `
		UPDATE agent_run_memory_jobs j SET claimed_until = now() + make_interval(secs => $1::int), attempts = attempts + 1
		 WHERE j.run_id = (SELECT w.run_id FROM agent_run_memory_jobs w
		                    WHERE (w.claimed_until IS NULL OR w.claimed_until < now()) AND w.attempts < $2
		                    ORDER BY w.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING j.run_id::text`, api.AgentMemoryLeaseSeconds, api.AgentMemoryAttemptsMax).Scan(&job.RunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentMemoryJob{}, false, nil
	}
	if err != nil {
		return AgentMemoryJob{}, false, fmt.Errorf("claim agent memory job: %w", err)
	}
	var plan string
	err = b.pool.QueryRow(ctx, `
		SELECT r.account_id::text, r.agent_id::text, coalesce(r.tenant_id::text, ''), a.plan, left(coalesce(r.prompt, ''), $2),
		       coalesce(v.model_integrations ->> (v.memory ->> 'provider'), ''), coalesce(v.memory ->> 'model', ''),
		       r.input_untrusted OR r.github_repository IS NOT NULL OR s.taint_source IS NOT NULL
		  FROM agent_runs r
		  JOIN accounts a ON a.id = r.account_id
		  JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
		  LEFT JOIN agent_run_capability_summaries s ON s.run_id = r.id
		 WHERE r.id = $1::uuid`, job.RunID, api.AgentMemoryPromptMaxChars).Scan(&job.AccountID, &job.AgentID, &job.TenantID, &plan, &job.Prompt,
		&job.IntegrationID, &job.Model, &job.Tainted)
	if err != nil {
		return AgentMemoryJob{}, false, fmt.Errorf("read the run to remember: %w", err)
	}
	job.Plan = api.Plan(plan)
	if job.Content, err = b.recordedContent(ctx, job.RunID, api.AgentMemoryInputMaxBytes); err != nil {
		return AgentMemoryJob{}, false, err
	}
	if job.Known, err = b.knownMemories(ctx, job); err != nil {
		return AgentMemoryJob{}, false, err
	}
	return job, true, nil
}

// recordedContent is the run's newest recorded content, oldest first, up to
// limit bytes. The
// event that crosses the limit is kept whole.
func (b *PostgresBackend) recordedContent(ctx context.Context, runID string, limit int) (string, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT part FROM (
			SELECT c.seq, c.part, sum(octet_length(c.part)) OVER (ORDER BY c.seq DESC) AS total
			  FROM (SELECT seq, concat_ws(E'\n', input, output) AS part FROM agent_run_event_contents WHERE run_id = $1::uuid) c) t
		 WHERE total - octet_length(part) < $2 ORDER BY seq`, runID, limit)
	if err != nil {
		return "", fmt.Errorf("read the run's content: %w", err)
	}
	parts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", fmt.Errorf("read the run's content: %w", err)
	}
	return strings.Join(parts, "\n"), nil
}

// knownMemories are active facts only: showing the model a pending one would
// let a clean run repeat it, and so accept it.
func (b *PostgresBackend) knownMemories(ctx context.Context, job AgentMemoryJob) ([]KnownMemory, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT id::text, body FROM agent_run_memories
		 WHERE agent_id = $1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2, '')::uuid AND state = 'active' AND expires_at > now()
		 ORDER BY confirmed_at DESC, id LIMIT $3`, job.AgentID, job.TenantID, api.AgentMemoryKnownFactsMax)
	if err != nil {
		return nil, fmt.Errorf("read known agent memories: %w", err)
	}
	known, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (k KnownMemory, err error) {
		return k, row.Scan(&k.ID, &k.Text)
	})
	if err != nil {
		return nil, fmt.Errorf("read known agent memories: %w", err)
	}
	return known, nil
}

// FinishAgentMemoryJob stores facts and drops the job in one transaction. A
// tainted run changes no active fact: its facts wait, naming what they would
// replace.
func (b *PostgresBackend) FinishAgentMemoryJob(ctx context.Context, job AgentMemoryJob, facts []NewMemory) error {
	return pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM agent_run_memory_jobs WHERE run_id = $1::uuid`, job.RunID)
		if err != nil {
			return fmt.Errorf("drop agent memory job: %w", err)
		}
		if tag.RowsAffected() == 0 || len(facts) == 0 || !job.Plan.Valid() {
			return nil // another worker finished it, or there is nothing to keep
		}
		// The row lock orders runs of one agent, and shows a deletion.
		var held int
		err = tx.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM agent_run_memories m WHERE m.account_id = a.account_id)
			  FROM agents a WHERE a.id = $1::uuid AND a.deleted_at IS NULL FOR NO KEY UPDATE`, job.AgentID).Scan(&held)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock the agent: %w", err)
		}
		room := api.AgentMemoryAccountFactsMax[job.Plan.PlanIndex()] - held
		for _, fact := range facts {
			added, err := insertMemory(ctx, tx, job, fact, room > 0)
			if err != nil {
				return err
			}
			room -= added
		}
		// Active and pending facts are counted apart, so a run that read a
		// hostile page cannot push out what the agent already knows.
		if _, err := tx.Exec(ctx, `
			DELETE FROM agent_run_memories WHERE id IN (
				SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY state ORDER BY confirmed_at DESC, id) AS n FROM agent_run_memories
				                 WHERE agent_id = $1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2, '')::uuid) t WHERE n > $3)`,
			job.AgentID, job.TenantID, api.AgentMemoryFactsMax[job.Plan.PlanIndex()]); err != nil {
			return fmt.Errorf("trim agent memories: %w", err)
		}
		return nil
	})
}

// insertMemory keeps one fact and returns how many rows that added. Without
// room it still renews a fact or replaces one, which adds none.
func insertMemory(ctx context.Context, tx pgx.Tx, job AgentMemoryJob, fact NewMemory, room bool) (int, error) {
	state, days := api.AgentMemoryActive, api.AgentMemoryUnconfirmedDays
	var waitsFor, takesOver *string
	switch {
	case job.Tainted:
		state, days = api.AgentMemoryPending, api.AgentMemoryPendingDays
		if fact.Replaces != "" && slices.ContainsFunc(job.Known, func(k KnownMemory) bool { return k.ID == fact.Replaces }) {
			waitsFor = &fact.Replaces
		}
	case fact.Replaces != "":
		takesOver = &fact.Replaces
	}
	// The replaced fact may have gone since it was read.
	var id string
	var added bool
	err := tx.QueryRow(ctx, `
		INSERT INTO agent_run_memories AS m (account_id, agent_id, tenant_id, body, state, source_run_id, replaces, expires_at)
		SELECT $1::uuid, $2::uuid, nullif($3::text, '')::uuid, $4::text, $5::text, $6::uuid,
		       (SELECT id FROM agent_run_memories WHERE id = $7::uuid AND agent_id = $2::uuid), now() + make_interval(days => $8::int)
		 WHERE $9::boolean OR EXISTS (
		       SELECT 1 FROM agent_run_memories k WHERE k.agent_id = $2::uuid AND k.tenant_id IS NOT DISTINCT FROM nullif($3::text, '')::uuid
		          AND (k.body = $4::text OR k.id = $10::uuid AND k.state = 'active'))
		ON CONFLICT (agent_id, tenant_id, body) DO UPDATE SET confirmed_at = clock_timestamp(), expires_at = excluded.expires_at
		 WHERE m.state = 'active' AND excluded.state = 'active'
		RETURNING m.id::text, m.xmax = 0`,
		job.AccountID, job.AgentID, job.TenantID, fact.Text, state, job.RunID, waitsFor, days, room, takesOver).Scan(&id, &added)
	if errors.Is(err, pgx.ErrNoRows) {
		// No room, or the same text waits for a person: the fact it would
		// replace stays.
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("keep agent memory: %w", err)
	}
	rows := 0
	if added {
		rows = 1
	}
	if takesOver == nil {
		return rows, nil
	}
	// The last turn of a conversation can still be taken back, which restores
	// the fact (ADR-20261224213000 amendment 8).
	var gone int
	err = tx.QueryRow(ctx, `
		WITH gone AS (
			DELETE FROM agent_run_memories WHERE id = $1::uuid AND agent_id = $2::uuid AND tenant_id IS NOT DISTINCT FROM nullif($3, '')::uuid
			   AND state = 'active' AND body <> $4
			RETURNING id, body, source_run_id, decided_by, created_at, confirmed_at, expires_at
		), kept AS (
			UPDATE agent_run_memories n SET superseded = to_jsonb(gone) || jsonb_build_object('by_run', $6::uuid) FROM gone
			 WHERE n.id = $5::uuid AND EXISTS (
			       SELECT 1 FROM agent_conversation_messages t WHERE t.run_id = $6::uuid AND t.role = 'user' AND t.replaced_by IS NULL
			          AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages l WHERE l.conversation_id = t.conversation_id
			                             AND l.role = 'user' AND l.seq > t.seq AND l.run_id IS NOT NULL))
		)
		SELECT count(*) FROM gone`, fact.Replaces, job.AgentID, job.TenantID, fact.Text, id, job.RunID).Scan(&gone)
	if err != nil {
		return 0, fmt.Errorf("replace agent memory: %w", err)
	}
	return rows - gone, nil
}

// SearchAgentMemory matches any keyword against the active facts of the
// run's own agent and tenant, best match first. The scope comes from the
// run, never from the caller.
func (a *PostgresAgentRuns) SearchAgentMemory(ctx context.Context, run AgentRunIdentity, query string) ([]string, error) {
	rows, err := a.pool.Query(ctx, `
		WITH q AS (SELECT replace(plainto_tsquery('simple', $3)::text, '&', '|')::tsquery AS query)
		SELECT m.body FROM q, agent_runs r JOIN agent_run_memories m
		    ON m.agent_id = r.agent_id AND m.account_id = r.account_id AND m.tenant_id IS NOT DISTINCT FROM r.tenant_id
		 WHERE r.id = $1::uuid AND r.account_id = $2::uuid AND m.state = 'active' AND m.expires_at > now() AND m.search @@ q.query
		 ORDER BY ts_rank(m.search, q.query) DESC, m.confirmed_at DESC LIMIT $4`,
		run.RunID, run.AccountID, query, api.AgentMemoryMatchesMax)
	if err != nil {
		return nil, fmt.Errorf("search agent memory: %w", err)
	}
	facts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("search agent memory: %w", err)
	}
	return facts, nil
}

// adr: 20261228150000
package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// PostgresTraceScoring hands the traces of agents that run outside Gregale to
// an AgentScoringWorker (ADR-20261228150000 amendment 1). In its jobs RunID is
// the trace's ID as a UUID and AgentID the agent's name.
type PostgresTraceScoring struct{ Backend *PostgresBackend }

var _ AgentScoringStore = PostgresTraceScoring{}

// ClaimAgentScoringJob is as PostgresBackend's, for traces.
func (s PostgresTraceScoring) ClaimAgentScoringJob(ctx context.Context) (AgentScoringJob, bool, error) {
	if _, err := s.Backend.pool.Exec(ctx, `
		UPDATE agent_trace_gradings SET finished_at = now(), claimed_until = NULL,
		       state = CASE WHEN attempts >= $1 THEN 'failed' ELSE 'skipped' END, reason = CASE WHEN attempts >= $1 THEN $2 ELSE $3 END
		 WHERE state = 'pending' AND (claimed_until IS NULL OR claimed_until < now())
		   AND (attempts >= $1 OR created_at < now() - make_interval(secs => $4::int))`,
		api.AgentScoringAttemptsMax, api.AgentGradingCallFailed, api.AgentGradingExpired, api.AgentScoringPendingMaxSec); err != nil {
		return AgentScoringJob{}, false, fmt.Errorf("end old trace gradings: %w", err)
	}
	accounts, err := s.accounts(ctx)
	if err != nil {
		return AgentScoringJob{}, false, err
	}
	for _, account := range accounts {
		job, ok, err := s.claim(ctx, account)
		if err != nil {
			return AgentScoringJob{}, false, err
		}
		if !ok {
			continue
		}
		if err := s.read(ctx, &job); err != nil {
			return AgentScoringJob{}, false, err
		}
		return job, true, nil
	}
	return AgentScoringJob{}, false, nil
}

// accounts lists those with a trace to grade and none leased, the one served
// longest ago first.
func (s PostgresTraceScoring) accounts(ctx context.Context) ([]string, error) {
	rows, err := s.Backend.pool.Query(ctx, `
		SELECT w.account_id::text FROM agent_trace_gradings w
		 WHERE w.state = 'pending' AND (w.claimed_until IS NULL OR w.claimed_until < now()) AND (w.next_attempt_at IS NULL OR w.next_attempt_at <= now())
		   AND NOT EXISTS (SELECT 1 FROM agent_trace_gradings o WHERE o.account_id = w.account_id AND o.state = 'pending' AND o.claimed_until >= now())
		 GROUP BY w.account_id
		 ORDER BY (SELECT max(t.claimed_at) FROM agent_trace_gradings t WHERE t.account_id = w.account_id) NULLS FIRST, min(w.created_at)
		 LIMIT $1`, 4*api.AgentScoringWorkers)
	if err != nil {
		return nil, fmt.Errorf("list accounts with trace gradings: %w", err)
	}
	accounts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list accounts with trace gradings: %w", err)
	}
	return accounts, nil
}

// claim leases an account's oldest due trace unless it has one leased. See
// claimScoringOf for the lock.
func (s PostgresTraceScoring) claim(ctx context.Context, account string) (job AgentScoringJob, ok bool, err error) {
	err = pgx.BeginFunc(ctx, s.Backend.pool, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('agent_trace_grading:' || $1, 0))`, account).Scan(&locked); err != nil || !locked {
			return err
		}
		err := tx.QueryRow(ctx, `
			UPDATE agent_trace_gradings j SET claimed_until = now() + make_interval(secs => $2::int), claimed_at = now(), next_attempt_at = NULL, attempts = attempts + 1
			 WHERE j.account_id = $1::uuid
			   AND j.trace_id = (SELECT w.trace_id FROM agent_trace_gradings w
			                      WHERE w.account_id = $1::uuid AND w.state = 'pending' AND (w.claimed_until IS NULL OR w.claimed_until < now())
			                        AND (w.next_attempt_at IS NULL OR w.next_attempt_at <= now())
			                        AND NOT EXISTS (SELECT 1 FROM agent_trace_gradings o WHERE o.account_id = w.account_id
			                                           AND o.state = 'pending' AND o.claimed_until >= now())
			                      ORDER BY w.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING j.trace_id::text, j.account_id::text, j.agent, j.attempts`, account, api.AgentScoringLeaseSec).
			Scan(&job.RunID, &job.AccountID, &job.AgentID, &job.Attempt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		ok = err == nil
		return err
	})
	if err != nil {
		return AgentScoringJob{}, false, fmt.Errorf("claim trace grading: %w", err)
	}
	return job, ok, nil
}

// read fills in what grading the trace needs. Nothing is read, and so nothing
// is sent, once the account stopped recording text or grading the agent.
func (s PostgresTraceScoring) read(ctx context.Context, job *AgentScoringJob) error {
	var plan string
	var scoring []byte
	var recording bool
	err := s.Backend.pool.QueryRow(ctx, `
		SELECT a.plan, coalesce(g.scoring, '{}'), coalesce(g.integration_id::text, ''), coalesce(c.record_content, false) AND g.agent IS NOT NULL,
		       coalesce((SELECT sum(d.spent_millicents) FROM agent_trace_scoring_days d WHERE d.account_id = a.id AND d.agent = $2
		                  AND d.day >= date_trunc('month', now() AT TIME ZONE 'utc')::date), 0)::bigint,
		       (coalesce((SELECT sum(d.graded) FROM agent_scoring_days d WHERE d.account_id = a.id AND d.day = (now() AT TIME ZONE 'utc')::date), 0)
		        + coalesce((SELECT sum(t.graded) FROM agent_trace_scoring_days t WHERE t.account_id = a.id AND t.day = (now() AT TIME ZONE 'utc')::date), 0))::int
		  FROM accounts a
		  LEFT JOIN agent_trace_accounts c ON c.account_id = a.id
		  LEFT JOIN agent_trace_scoring g ON g.account_id = a.id AND g.agent = $2
		 WHERE a.id = $1::uuid`, job.AccountID, job.AgentID).
		Scan(&plan, &scoring, &job.IntegrationID, &recording, &job.SpentMillicents, &job.GradedToday)
	if err != nil {
		return fmt.Errorf("read trace scoring: %w", err)
	}
	job.Plan = api.Plan(plan)
	if err := json.Unmarshal(scoring, &job.Scoring); err != nil {
		return fmt.Errorf("decode trace scoring: %w", err)
	}
	if !recording {
		// Without a budget the worker would call it spent.
		job.Scoring.MonthlyBudgetMillicents = max(job.Scoring.MonthlyBudgetMillicents, job.SpentMillicents+1)
		return nil
	}
	// The request is what the trace's first step read, and the answer what it
	// wrote. An SDK that puts no text there has it on the first and last model
	// calls.
	err = s.Backend.pool.QueryRow(ctx, `
		WITH step AS (
		  SELECT s.parent_id = '' AS root, s.kind = 'model' AS model, s.started_at, s.ended_at, s.span_id, c.input, c.output
		    FROM agent_trace_spans s JOIN agent_trace_span_contents c USING (account_id, trace_id, span_id)
		   WHERE s.account_id = $1::uuid AND s.trace_id = $2::uuid)
		SELECT coalesce((SELECT left(input, $3::int + 1) FROM step WHERE input <> '' ORDER BY root DESC, model DESC, started_at, span_id LIMIT 1), ''),
		       coalesce((SELECT left(output, $3::int + 1) FROM step WHERE output <> '' ORDER BY root DESC, model DESC, ended_at DESC, span_id LIMIT 1), '')`,
		job.AccountID, job.RunID, api.AgentScoringPartMaxBytes).Scan(&job.Request, &job.Reply)
	if err != nil {
		return fmt.Errorf("read the trace to grade: %w", err)
	}
	job.Steps, err = s.steps(ctx, *job)
	return err
}

// steps is the end of what the trace's tools read and wrote. Model calls
// repeat the conversation so far, so of them only the answers are here.
func (s PostgresTraceScoring) steps(ctx context.Context, job AgentScoringJob) (string, error) {
	rows, err := s.Backend.pool.Query(ctx, `
		SELECT part FROM (
		  SELECT part, started_at, span_id, sum(octet_length(part)) OVER (ORDER BY started_at DESC, span_id DESC) AS total FROM (
		    SELECT s.started_at, s.span_id,
		           concat_ws(E'\n', s.kind || ' ' || coalesce(nullif(s.tool, ''), s.name) || ':', CASE WHEN s.kind = 'tool' THEN nullif(c.input, '') END, nullif(c.output, ''), nullif(c.error, '')) AS part
		      FROM agent_trace_spans s JOIN agent_trace_span_contents c USING (account_id, trace_id, span_id)
		     WHERE s.account_id = $1::uuid AND s.trace_id = $2::uuid AND s.kind IN ('tool', 'model')) p) t
		 WHERE total - octet_length(part) < $3 ORDER BY started_at, span_id`, job.AccountID, job.RunID, api.AgentScoringStepsMaxBytes)
	if err != nil {
		return "", fmt.Errorf("read the trace's steps: %w", err)
	}
	parts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", fmt.Errorf("read the trace's steps: %w", err)
	}
	return safetext.TruncateTail(strings.Join(parts, "\n"), api.AgentScoringStepsMaxBytes+1), nil
}

// FinishAgentScoringJob is as PostgresBackend's, for traces. A trace deleted
// meanwhile keeps no grades, but what the call cost is counted.
func (s PostgresTraceScoring) FinishAgentScoringJob(ctx context.Context, job AgentScoringJob, result AgentScoringResult) error {
	return pgx.BeginFunc(ctx, s.Backend.pool, func(tx pgx.Tx) error {
		first := true
		if result.State == "" {
			if _, err := tx.Exec(ctx, `
				UPDATE agent_trace_gradings SET claimed_until = NULL, next_attempt_at = now() + make_interval(secs => $4::int)
				 WHERE account_id = $1::uuid AND trace_id = $2::uuid AND state = 'pending' AND attempts = $3`, job.AccountID, job.RunID, job.Attempt, api.AgentScoringRetrySec); err != nil {
				return fmt.Errorf("put off trace grading: %w", err)
			}
		} else {
			tag, err := tx.Exec(ctx, `
				UPDATE agent_trace_gradings SET state = $3, reason = nullif($4, ''), finished_at = now(), claimed_until = NULL
				 WHERE account_id = $1::uuid AND trace_id = $2::uuid AND state = 'pending'`, job.AccountID, job.RunID, result.State, result.Reason)
			if err != nil {
				return fmt.Errorf("end trace grading: %w", err)
			}
			first = tag.RowsAffected() > 0
		}
		if first {
			for _, grade := range result.Scores {
				if _, err := tx.Exec(ctx, `
					INSERT INTO agent_trace_scores (account_id, trace_id, name, source, rater, value, comment)
					VALUES ($1::uuid, $2::uuid, $3, 'auto', '', $4, $5)
					ON CONFLICT (account_id, trace_id, name, source, rater) DO UPDATE SET value = excluded.value, comment = excluded.comment, updated_at = now()`,
					job.AccountID, job.RunID, grade.Name, grade.Value, grade.Reason); err != nil {
					return fmt.Errorf("keep trace grade: %w", err)
				}
			}
		}
		graded := 0
		if result.Graded && first {
			graded = 1
		}
		if graded == 0 && result.CostMillicents == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_trace_scoring_days AS d (account_id, agent, day, graded, spent_millicents)
			VALUES ($1::uuid, $2, (now() AT TIME ZONE 'utc')::date, $3, $4)
			ON CONFLICT (account_id, agent, day) DO UPDATE SET graded = d.graded + excluded.graded, spent_millicents = d.spent_millicents + excluded.spent_millicents`,
			job.AccountID, job.AgentID, graded, result.CostMillicents); err != nil {
			return fmt.Errorf("count trace grading: %w", err)
		}
		return nil
	})
}

package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ AgentScoringStore = (*PostgresBackend)(nil)

// ClaimAgentScoringJob ends the runs that waited too long or ran out of
// attempts, then leases the oldest waiting run and reads what grading it
// needs. An account has one run leased at a time, so its budget is exceeded by
// at most the call that spends the last of it.
func (b *PostgresBackend) ClaimAgentScoringJob(ctx context.Context) (AgentScoringJob, bool, error) {
	if _, err := b.pool.Exec(ctx, `
		UPDATE agent_run_gradings SET finished_at = now(), claimed_until = NULL,
		       state = CASE WHEN attempts >= $1 THEN 'failed' ELSE 'skipped' END, reason = CASE WHEN attempts >= $1 THEN $2 ELSE $3 END
		 WHERE state = 'pending' AND (claimed_until IS NULL OR claimed_until < now())
		   AND (attempts >= $1 OR created_at < now() - make_interval(secs => $4::int))`,
		api.AgentScoringAttemptsMax, api.AgentGradingCallFailed, api.AgentGradingExpired, api.AgentScoringPendingMaxSec); err != nil {
		return AgentScoringJob{}, false, fmt.Errorf("end old agent gradings: %w", err)
	}
	var job AgentScoringJob
	var rubricVersion int
	err := b.pool.QueryRow(ctx, `
		UPDATE agent_run_gradings j SET claimed_until = now() + make_interval(secs => $1::int), attempts = attempts + 1
		 WHERE j.run_id = (SELECT w.run_id FROM agent_run_gradings w
		                    WHERE w.state = 'pending' AND (w.claimed_until IS NULL OR w.claimed_until < now())
		                      AND NOT EXISTS (SELECT 1 FROM agent_run_gradings o WHERE o.account_id = w.account_id
		                                         AND o.state = 'pending' AND o.claimed_until >= now())
		                    ORDER BY w.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING j.run_id::text, j.account_id::text, j.agent_id::text, j.rubric_version`, api.AgentScoringLeaseSec).
		Scan(&job.RunID, &job.AccountID, &job.AgentID, &rubricVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentScoringJob{}, false, nil
	}
	if err != nil {
		return AgentScoringJob{}, false, fmt.Errorf("claim agent grading: %w", err)
	}
	if err := b.readScoringJob(ctx, &job, rubricVersion); err != nil {
		return AgentScoringJob{}, false, err
	}
	return job, true, nil
}

func (b *PostgresBackend) readScoringJob(ctx context.Context, job *AgentScoringJob, rubricVersion int) error {
	var plan, prompt, inputs string
	var scoring []byte
	var recorded bool
	// One character more than fits, so that a cut text is known to be one.
	err := b.pool.QueryRow(ctx, `
		SELECT a.plan, coalesce(rubric.scoring, 'null'), coalesce(rubric.model_integrations ->> (rubric.scoring ->> 'provider'), ''),
		       left(v.prompt_template, $3::int + 1), left(coalesce(r.prompt, ''), $3::int + 1),
		       CASE WHEN r.inputs = '{}' THEN '' ELSE left(r.inputs::text, $3::int + 1) END,
		       left(coalesce(o.result::text, ''), $3::int + 1),
		       left(coalesce((SELECT m.content FROM agent_conversation_messages m WHERE m.run_id = r.id AND m.role = 'assistant' ORDER BY m.seq DESC LIMIT 1), ''), $3::int + 1),
		       v.record_content,
		       coalesce((SELECT sum(d.spent_millicents) FROM agent_scoring_days d WHERE d.agent_id = r.agent_id
		                  AND d.day >= date_trunc('month', now() AT TIME ZONE 'utc')::date), 0)::bigint,
		       coalesce((SELECT sum(d.graded) FROM agent_scoring_days d WHERE d.account_id = r.account_id AND d.day = (now() AT TIME ZONE 'utc')::date), 0)::int
		  FROM agent_runs r
		  JOIN accounts a ON a.id = r.account_id
		  JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
		  JOIN agent_versions rubric ON rubric.agent_id = r.agent_id AND rubric.version = $2
		  LEFT JOIN agent_run_outputs o ON o.run_id = r.id
		 WHERE r.id = $1::uuid`, job.RunID, rubricVersion, api.AgentScoringPartMaxBytes).Scan(&plan, &scoring, &job.IntegrationID, &job.Instructions,
		&prompt, &inputs, &job.Result, &job.Reply, &recorded, &job.SpentMillicents, &job.GradedToday)
	if err != nil {
		return fmt.Errorf("read the run to grade: %w", err)
	}
	job.Plan = api.Plan(plan)
	job.Request = prompt
	if inputs != "" {
		if job.Request != "" {
			job.Request += "\n\n"
		}
		job.Request += "Inputs: " + inputs
	}
	if err := json.Unmarshal(scoring, &job.Scoring); err != nil {
		return fmt.Errorf("decode agent scoring: %w", err)
	}
	if recorded {
		if job.Steps, err = b.recordedContent(ctx, job.RunID, api.AgentScoringStepsMaxBytes); err != nil {
			return err
		}
	}
	return nil
}

// FinishAgentScoringJob keeps the grades of a claimed run, or that it has
// none, and what the call cost, in one transaction. Without a state the run
// waits for its next attempt.
func (b *PostgresBackend) FinishAgentScoringJob(ctx context.Context, job AgentScoringJob, result AgentScoringResult) error {
	return pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		first := true
		if result.State != "" {
			tag, err := tx.Exec(ctx, `
				UPDATE agent_run_gradings SET state = $2, reason = nullif($3, ''), finished_at = now(), claimed_until = NULL
				 WHERE run_id = $1::uuid AND state = 'pending'`, job.RunID, result.State, result.Reason)
			if err != nil {
				return fmt.Errorf("end agent grading: %w", err)
			}
			// Another worker may have graded the run after this one's lease
			// ended. Its grades stand, but this call was paid for too.
			first = tag.RowsAffected() > 0
		}
		if first {
			for _, s := range result.Scores {
				if _, err := tx.Exec(ctx, `
					INSERT INTO agent_run_scores (run_id, account_id, name, source, rater, value, comment)
					VALUES ($1::uuid, $2::uuid, $3, 'auto', '', $4, $5)
					ON CONFLICT (run_id, name, source, rater) DO UPDATE SET value = excluded.value, comment = excluded.comment, updated_at = now()`,
					job.RunID, job.AccountID, s.Name, s.Value, s.Reason); err != nil {
					return fmt.Errorf("keep agent grade: %w", err)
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
			INSERT INTO agent_scoring_days AS d (agent_id, day, account_id, graded, spent_millicents)
			VALUES ($1::uuid, (now() AT TIME ZONE 'utc')::date, $2::uuid, $3, $4)
			ON CONFLICT (agent_id, day) DO UPDATE SET graded = d.graded + excluded.graded, spent_millicents = d.spent_millicents + excluded.spent_millicents`,
			job.AgentID, job.AccountID, graded, result.CostMillicents); err != nil {
			return fmt.Errorf("count agent grading: %w", err)
		}
		return nil
	})
}

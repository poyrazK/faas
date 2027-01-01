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
// attempts, then leases a waiting run and reads what grading it needs.
// Accounts take turns. An account has one run leased at a time, so its budget is exceeded by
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
	accounts, err := b.scoringAccounts(ctx)
	if err != nil {
		return AgentScoringJob{}, false, err
	}
	for _, account := range accounts {
		job, rubricVersion, ok, err := b.claimScoringOf(ctx, account)
		if err != nil {
			return AgentScoringJob{}, false, err
		}
		if !ok {
			continue
		}
		if err := b.readScoringJob(ctx, &job, rubricVersion); err != nil {
			return AgentScoringJob{}, false, err
		}
		return job, true, nil
	}
	return AgentScoringJob{}, false, nil
}

// scoringAccounts lists accounts with a run to grade and none leased, the one
// served longest ago first. There are more than workers, since others may take
// the first ones meanwhile.
func (b *PostgresBackend) scoringAccounts(ctx context.Context) ([]string, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT w.account_id::text FROM agent_run_gradings w
		 WHERE w.state = 'pending' AND (w.claimed_until IS NULL OR w.claimed_until < now()) AND (w.next_attempt_at IS NULL OR w.next_attempt_at <= now())
		   AND NOT EXISTS (SELECT 1 FROM agent_run_gradings o WHERE o.account_id = w.account_id AND o.state = 'pending' AND o.claimed_until >= now())
		 GROUP BY w.account_id
		 ORDER BY (SELECT max(t.claimed_at) FROM agent_run_gradings t WHERE t.account_id = w.account_id) NULLS FIRST, min(w.created_at)
		 LIMIT $1`, 4*api.AgentScoringWorkers)
	if err != nil {
		return nil, fmt.Errorf("list accounts with agent gradings: %w", err)
	}
	accounts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list accounts with agent gradings: %w", err)
	}
	return accounts, nil
}

// claimScoringOf leases an account's oldest due run unless it has one leased.
// The lock makes a lease that another replica is taking visible here: the
// UPDATE reads only after that one committed or gives up at once.
func (b *PostgresBackend) claimScoringOf(ctx context.Context, account string) (job AgentScoringJob, rubricVersion int, ok bool, err error) {
	err = pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('agent_scoring:' || $1, 0))`, account).Scan(&locked); err != nil || !locked {
			return err
		}
		err := tx.QueryRow(ctx, `
			UPDATE agent_run_gradings j SET claimed_until = now() + make_interval(secs => $2::int), claimed_at = now(), next_attempt_at = NULL, attempts = attempts + 1
			 WHERE j.run_id = (SELECT w.run_id FROM agent_run_gradings w
			                    WHERE w.account_id = $1::uuid AND w.state = 'pending' AND (w.claimed_until IS NULL OR w.claimed_until < now())
			                      AND (w.next_attempt_at IS NULL OR w.next_attempt_at <= now())
			                      AND NOT EXISTS (SELECT 1 FROM agent_run_gradings o WHERE o.account_id = w.account_id
			                                         AND o.state = 'pending' AND o.claimed_until >= now())
			                    ORDER BY w.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING j.run_id::text, j.account_id::text, j.agent_id::text, j.attempts, j.rubric_version`, account, api.AgentScoringLeaseSec).
			Scan(&job.RunID, &job.AccountID, &job.AgentID, &job.Attempt, &rubricVersion)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		ok = err == nil
		return err
	})
	if err != nil {
		return AgentScoringJob{}, 0, false, fmt.Errorf("claim agent grading: %w", err)
	}
	return job, rubricVersion, ok, nil
}

func (b *PostgresBackend) readScoringJob(ctx context.Context, job *AgentScoringJob, rubricVersion int) error {
	var plan, prompt, inputs, stepsRun string
	var scoring []byte
	var recorded bool
	// One character more than fits, so that a cut text is known to be one.
	err := b.pool.QueryRow(ctx, `
		SELECT a.plan, coalesce(rubric.scoring, 'null'), coalesce(rubric.model_integrations ->> (rubric.scoring ->> 'provider'), ''),
		       left(v.prompt_template, $3::int + 1), left(coalesce(r.prompt, ''), $3::int + 1),
		       CASE WHEN r.inputs = '{}' THEN '' ELSE left(r.inputs::text, $3::int + 1) END,
		       left(coalesce(o.result::text, ''), $3::int + 1),
		       left(coalesce((SELECT m.content FROM agent_conversation_messages m WHERE m.run_id = r.id AND m.role = 'assistant' ORDER BY m.seq DESC LIMIT 1), ''), $3::int + 1),
		       -- Both versions of a rollout are graded on the same evidence, so
		       -- with the steps only when both record them.
		       v.record_content AND (r.version_fixed OR NOT EXISTS (
		         SELECT 1 FROM agent_rollouts ro JOIN agent_versions side ON side.agent_id = ro.agent_id AND side.version IN (ro.from_version, ro.to_version)
		          WHERE ro.agent_id = r.agent_id AND ro.to_version = $2 AND ro.max_score_drop IS NOT NULL
		            AND r.agent_version IN (ro.from_version, ro.to_version) AND NOT side.record_content)),
		       -- Of a run that fanned out, the winner did the work.
		       coalesce((SELECT f.winner_run_id FROM agent_run_fanouts f WHERE f.run_id = r.id), r.id)::text,
		       coalesce((SELECT sum(d.spent_millicents) FROM agent_scoring_days d WHERE d.agent_id = r.agent_id
		                  AND d.day >= date_trunc('month', now() AT TIME ZONE 'utc')::date), 0)::bigint,
		       -- Outside traces count toward the same limit of a day.
		       (coalesce((SELECT sum(d.graded) FROM agent_scoring_days d WHERE d.account_id = r.account_id AND d.day = (now() AT TIME ZONE 'utc')::date), 0)
		        + coalesce((SELECT sum(t.graded) FROM agent_trace_scoring_days t WHERE t.account_id = r.account_id AND t.day = (now() AT TIME ZONE 'utc')::date), 0))::int
		  FROM agent_runs r
		  JOIN accounts a ON a.id = r.account_id
		  JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
		  JOIN agent_versions rubric ON rubric.agent_id = r.agent_id AND rubric.version = $2
		  LEFT JOIN agent_run_outputs o ON o.run_id = r.id
		 WHERE r.id = $1::uuid`, job.RunID, rubricVersion, api.AgentScoringPartMaxBytes).Scan(&plan, &scoring, &job.IntegrationID, &job.Instructions,
		&prompt, &inputs, &job.Result, &job.Reply, &recorded, &stepsRun, &job.SpentMillicents, &job.GradedToday)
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
		if job.Steps, err = b.recordedContent(ctx, stepsRun, api.AgentScoringStepsMaxBytes); err != nil {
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
		if result.State == "" {
			// The account's other runs go on meanwhile. A later claim of this
			// run keeps its lease.
			if _, err := tx.Exec(ctx, `
				UPDATE agent_run_gradings SET claimed_until = NULL, next_attempt_at = now() + make_interval(secs => $3::int)
				 WHERE run_id = $1::uuid AND state = 'pending' AND attempts = $2`, job.RunID, job.Attempt, api.AgentScoringRetrySec); err != nil {
				return fmt.Errorf("put off agent grading: %w", err)
			}
		} else {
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

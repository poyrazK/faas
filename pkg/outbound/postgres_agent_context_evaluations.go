package outbound

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ AgentContextEvaluationStore = (*PostgresBackend)(nil)

// ClaimAgentContextEvaluation fails evaluations that stopped mid-run, then
// claims the oldest pending one with the latest captured turns of runs
// that used the base version (ADR-20261218233807 §7.1): 2xx, request and
// response captured whole, sent by an app. The runs a suggested fix is about
// (amendment 15) come first.
func (b *PostgresBackend) ClaimAgentContextEvaluation(ctx context.Context) (AgentContextEvaluationJob, bool, error) {
	if _, err := b.pool.Exec(ctx, `
		UPDATE agent_context_evaluations SET state = 'failed', error_code = 'agent_context_evaluation_interrupted', finished_at = now()
		 WHERE state = 'running' AND started_at < now() - make_interval(mins => $1::int)`,
		api.AgentContextEvaluationInterruptedMin); err != nil {
		return AgentContextEvaluationJob{}, false, err
	}
	var id, accountID, packageID, judgeID uuid.UUID
	job := AgentContextEvaluationJob{}
	err := b.pool.QueryRow(ctx, `
		UPDATE agent_context_evaluations e SET state = 'running', started_at = now()
		  FROM agent_context_packages p
		 WHERE e.id = (SELECT pending.id FROM agent_context_evaluations pending
		                WHERE pending.state = 'pending' ORDER BY pending.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		   AND p.id = e.package_id
		RETURNING e.id, e.account_id, e.package_id, p.name, e.base_version, e.candidate_version, e.judge_integration_id,
		          e.judge_model, e.sample_size, e.max_loss_rate`).
		Scan(&id, &accountID, &packageID, &job.Package, &job.BaseVersion, &job.CandidateVersion, &judgeID, &job.JudgeModel,
			&job.SampleSize, &job.MaxLossRate)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentContextEvaluationJob{}, false, nil
	}
	if err != nil {
		return AgentContextEvaluationJob{}, false, err
	}
	job.ID, job.AccountID, job.JudgeIntegrationID = id.String(), accountID.String(), judgeID.String()
	rows, err := b.pool.Query(ctx, `
		SELECT run.run_key, turn.n, log.integration_id::text, log.model, content.request_path, content.request_body,
		       content.response_body, COALESCE(content.response_content_type, ''), log.cost_millicents
		  FROM agent_context_resolutions res
		  JOIN agent_context_runs run ON run.resolution_id = res.id
		  JOIN agent_context_turns turn ON turn.run_id = run.id
		  JOIN outbound_ai_request_log log
		    ON log.id = CASE WHEN turn.call_id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
		                     THEN turn.call_id::uuid END
		  JOIN outbound_ai_request_content content ON content.log_id = log.id
		 WHERE res.account_id = $1 AND res.root_package_id = $2 AND res.root_version = $3
		   AND run.account_id = $1 AND turn.content_kept AND turn.integration_id = log.integration_id
		   AND log.status BETWEEN 200 AND 299
		   AND log.caller NOT IN ('replay', 'moderation', 'evaluation', 'semantic_cache', 'sandbox_extract', 'agent_memory', 'agent_scoring')
		   AND NOT content.request_truncated AND NOT content.response_truncated
		 ORDER BY run.run_key IN (SELECT unnest(fix.run_keys) FROM agent_context_suggestion_fixes fix
		                             JOIN agent_context_proposals p ON p.id = fix.proposal_id WHERE p.package_id = $2 AND p.version = $5) DESC,
		          turn.created_at DESC, run.id, turn.n DESC
		 LIMIT $4`, accountID, packageID, job.BaseVersion, api.AgentContextEvaluationTurnsScanned, job.CandidateVersion)
	if err != nil {
		return AgentContextEvaluationJob{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var s AgentContextEvaluationSample
		if err := rows.Scan(&s.RunKey, &s.Turn, &s.IntegrationID, &s.Model, &s.RequestPath, &s.RequestBody, &s.ResponseBody,
			&s.ResponseContentType, &s.CostMillicents); err != nil {
			return AgentContextEvaluationJob{}, false, err
		}
		job.Samples = append(job.Samples, s)
	}
	return job, true, rows.Err()
}

// FinishAgentContextEvaluation stores an evaluation's items and totals and
// ends it. An evaluation no longer running (interrupted, or its package
// deleted) is left as it is.
func (b *PostgresBackend) FinishAgentContextEvaluation(ctx context.Context, job AgentContextEvaluationJob,
	items []AgentContextEvaluationItem, skipped int, errorCode string) error {
	evaluationID, err := uuid.Parse(job.ID)
	if err != nil {
		return err
	}
	verdicts := make([]AIEvaluationItem, len(items))
	for i, item := range items {
		verdicts[i].Verdict = item.Verdict
	}
	verdict := JudgeAIEvaluation(verdicts, job.MaxLossRate)
	if errorCode != "" && !replayErrorCode.MatchString(errorCode) {
		errorCode = "agent_context_evaluation_failed"
	}
	return pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE agent_context_evaluations
			   SET state = CASE WHEN $2 = '' THEN 'done' ELSE 'failed' END,
			       pass = CASE WHEN $2 = '' THEN $3::boolean END, error_code = $2,
			       wins = $4, ties = $5, losses = $6, candidate_errors = $7, judge_errors = $8, skipped = $9, finished_at = now()
			 WHERE id = $1 AND state = 'running'`, evaluationID, errorCode, verdict.Pass, verdict.Wins, verdict.Ties, verdict.Losses,
			verdict.CandidateErrors, verdict.JudgeErrors, skipped)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		for n, item := range items {
			if _, err := tx.Exec(ctx, `
				INSERT INTO agent_context_evaluation_items (evaluation_id, n, run_key, turn, verdict, candidate_status,
				       base_cost_millicents, candidate_cost_millicents)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, evaluationID, n+1, item.RunKey, item.Turn, item.Verdict,
				min(max(item.CandidateStatus, 0), 599), max(item.BaseCostMillicents, 0), max(item.CandidateCostMillicents, 0)); err != nil {
				return err
			}
		}
		return nil
	})
}

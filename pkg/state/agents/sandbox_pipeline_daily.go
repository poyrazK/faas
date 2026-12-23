package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Daily rejection is distinct from an exhausted per-run budget. A later
// resume can use a new UTC day's allowance without replacing the run plan.
type SandboxPipelineDailyRejection struct {
	Violations []api.SandboxPipelineUsageViolation
}

func (e *SandboxPipelineDailyRejection) Error() string {
	return "sandbox pipeline daily usage limit exceeded"
}

func dailyBalance(p *api.SandboxPipelineUsagePolicy, runs, used, reserved int64) api.SandboxPipelineDailyBalance {
	b := api.SandboxPipelineDailyBalance{Policy: p, Runs: runs, UsedComputeMBMillis: used, ReservedComputeMBMillis: reserved}
	if p == nil {
		return b
	}
	if p.DailyRuns > 0 {
		left := max(0, p.DailyRuns-runs)
		b.RemainingRuns = &left
	}
	if p.DailyComputeMBSeconds > 0 {
		left := max(0, p.DailyComputeMBSeconds*1000-used-reserved)
		b.RemainingComputeMBMillis = &left
	}
	return b
}

func (s *Store) readDailyUsage(ctx context.Context, db sqlc.DBTX, q sqlc.SandboxPipelineDailyUsageParams, policy *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, sqlc.SandboxPipelineDailyUsageRow, error) {
	var usage api.SandboxPipelineDailyUsage
	row, err := s.q.SandboxPipelineDailyUsage(ctx, db, q)
	if errors.Is(err, pgx.ErrNoRows) {
		return usage, row, ErrNotFound
	}
	if err != nil {
		return usage, row, fmt.Errorf("read sandbox pipeline daily usage: %w", err)
	}
	var appPolicy *api.SandboxPipelineUsagePolicy
	if err = json.Unmarshal(row.AppPolicy, &appPolicy); err != nil {
		return usage, row, err
	}
	for _, p := range []*api.SandboxPipelineUsagePolicy{appPolicy, policy} {
		if p != nil {
			if err := p.Validate(); err != nil {
				return usage, row, err
			}
		}
	}
	usage.ResetAt = row.UsageDay.Time.UTC().AddDate(0, 0, 1)
	usage.App = dailyBalance(appPolicy, row.AppRuns, row.AppUsed, row.AppReserved)
	if q.WorkflowName != "" {
		b := dailyBalance(policy, row.WorkflowRuns, row.WorkflowUsed, row.WorkflowReserved)
		usage.Workflow = &b
	}
	return usage, row, nil
}

func (s *Store) SandboxPipelineDailyUsage(ctx context.Context, account, app, workflow string, policy *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, error) {
	usage, _, err := s.readDailyUsage(ctx, s.pool, sqlc.SandboxPipelineDailyUsageParams{AccountID: account, AppID: app, WorkflowName: workflow}, policy)
	return usage, err
}

// Serialize app policy changes with all stages of the same account. A nil
// policy removes only the ceiling. Existing reservations and charges remain.
func (s *Store) SetSandboxPipelineAppPolicy(ctx context.Context, account, app string, p *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, error) {
	var out api.SandboxPipelineDailyUsage
	if p != nil {
		if err := p.Validate(); err != nil {
			return out, err
		}
	}
	err := s.locked(ctx, account, func(tx pgx.Tx) error {
		if p == nil {
			if err := s.q.DeleteSandboxPipelineAppPolicy(ctx, tx, sqlc.DeleteSandboxPipelineAppPolicyParams{AccountID: account, AppID: app}); err != nil {
				return err
			}
		} else {
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			n, err := s.q.PutSandboxPipelineAppPolicy(ctx, tx, sqlc.PutSandboxPipelineAppPolicyParams{AccountID: account, AppID: app, Policy: raw})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrNotFound
			}
		}
		var err error
		out, _, err = s.readDailyUsage(ctx, tx, sqlc.SandboxPipelineDailyUsageParams{AccountID: account, AppID: app}, nil)
		return err
	})
	return out, err
}

// Called under the account admission lock after matching shared work and
// before group replacement. Persist the same UTC date used for the check.
func (s *Store) checkDailyAdmission(ctx context.Context, tx pgx.Tx, account string, r *SandboxPipelineReport, req *SandboxJobInput) (pgtype.Date, error) {
	usage, row, err := s.readDailyUsage(ctx, tx, sqlc.SandboxPipelineDailyUsageParams{
		AccountID: account, AppID: r.AppID, WorkflowName: r.WorkflowName, RunID: r.RunID,
	}, r.Estimate.UsagePolicy)
	if err != nil {
		return pgtype.Date{}, err
	}
	req.UsageViolations = usage.Violations(!row.Counted, req.computeReservation())
	for _, v := range req.UsageViolations {
		if v.Action == "reject" {
			return pgtype.Date{}, &SandboxPipelineDailyRejection{Violations: req.UsageViolations}
		}
	}
	return row.UsageDay, nil
}

func (req *SandboxJobInput) computeReservation() int64 {
	return int64(req.AdmittedRAMMB) * int64(req.TimeoutSeconds) * 1000
}

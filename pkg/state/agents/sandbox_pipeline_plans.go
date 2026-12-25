package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Keep private boot settings out of the check response and workflow events.
// Commands are read from immutable definition revisions at dispatch.
type SandboxPipelinePlan struct {
	Check     api.SandboxPipelineCheck      `json:"check"`
	Pins      map[string]SandboxPipelinePin `json:"pins"`
	Signature string                        `json:"signature"`
	// Source is set when GitHub or a schedule started the run.
	Source *SandboxPipelineSource `json:"source,omitempty"`
}

type SandboxPipelinePin struct {
	InstallationID int64                    `json:"installation_id,omitempty"`
	TemplateID     string                   `json:"template_id,omitempty"`
	TemplateBuild  *SandboxJobTemplateBuild `json:"template_build,omitempty"`
	Snapshot       *api.SandboxSnapshot     `json:"snapshot,omitempty"`
}

func (s *Store) SandboxPipelineContext(ctx context.Context, stage SandboxWorkflowStage) (api.WorkflowSpec, *SandboxPipelinePlan, error) {
	return s.readSandboxPipelineContext(ctx, s.pool, stage)
}

func (s *Store) readSandboxPipelineContext(ctx context.Context, db sqlc.DBTX, stage SandboxWorkflowStage) (api.WorkflowSpec, *SandboxPipelinePlan, error) {
	var spec api.WorkflowSpec
	row, err := s.q.ReadSandboxPipelineContext(ctx, db, sqlc.ReadSandboxPipelineContextParams{AccountID: stage.AccountID, EventName: stage.EventName()})
	if errors.Is(err, pgx.ErrNoRows) {
		return spec, nil, ErrWorkflowStageInactive
	}
	if err != nil {
		return spec, nil, err
	}
	if err = json.Unmarshal(row.DefinitionSnapshot, &spec); err != nil {
		return spec, nil, err
	}
	var plan *SandboxPipelinePlan
	if err = json.Unmarshal(row.Plan, &plan); err != nil {
		return spec, nil, err
	}
	return spec, plan, nil
}

var ErrSandboxPipelineDebouncing = errors.New("sandbox pipeline is waiting for its debounce deadline")

func (s *Store) LockSandboxPipelinePlan(ctx context.Context, stage SandboxWorkflowStage, plan *SandboxPipelinePlan) (*SandboxPipelinePlan, error) {
	data, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	params := sqlc.LockSandboxPipelinePlanParams{Plan: data, AccountID: stage.AccountID, EventName: stage.EventName()}
	if plan.Check.Supersession == nil || stage.Generation != 0 {
		err = s.q.LockSandboxPipelinePlan(ctx, s.pool, params)
	} else {
		// Serialize the election with admission. Use the winning immutable
		// plan, even if another worker resolved a different branch head.
		var held bool
		err = s.locked(ctx, stage.AccountID, func(tx pgx.Tx) error {
			if err := s.q.LockSandboxPipelinePlan(ctx, tx, params); err != nil {
				return err
			}
			spec, winner, err := s.readSandboxPipelineContext(ctx, tx, stage)
			if err != nil {
				return err
			}
			if winner == nil {
				return ErrWorkflowStageInactive
			}
			policy := winner.Check.Supersession
			if policy == nil || len(winner.Check.Stages) == 0 || winner.Check.Stages[0].Decision.Skip {
				return nil
			}
			first := winner.Check.Stages[0]
			scope, err := json.Marshal([]any{stage.AccountID, stage.AppID, spec.Name, winner.Pins[first.Name].InstallationID, strings.ToLower(first.Repository), strings.TrimPrefix(first.Ref, "refs/heads/")})
			if err != nil {
				return err
			}
			key := fmt.Sprintf("%x", sha256.Sum256(scope))
			n, err := s.q.RegisterSandboxPipelineDispatch(ctx, tx, sqlc.RegisterSandboxPipelineDispatchParams{
				AccountID: stage.AccountID, RunID: stage.RunID, BranchKey: key,
				CancelInProgress: policy.CancelInProgress, DebounceSeconds: int32(policy.DebounceSeconds),
			})
			if err != nil {
				return err
			}
			if n > 0 {
				jobs, err := s.q.SupersedeSandboxPipelines(ctx, tx, key)
				if err != nil {
					return err
				}
				// Remove held tickets before releasing the same lock used by
				// queue promotion. Live followers keep their producer.
				for _, jobID := range jobs {
					if err := s.cancelUnsharedPipelineJobLocked(ctx, tx, stage.AccountID, jobID); err != nil {
						return err
					}
				}
			}
			n, err = s.q.HoldSandboxPipelineDispatch(ctx, tx, stage.EventName())
			held = n > 0
			return err
		})
		if err == nil && held {
			return nil, ErrSandboxPipelineDebouncing
		}
	}
	if err != nil {
		return nil, err
	}
	// Re-read after INSERT ... ON CONFLICT. A concurrent planner can win
	// with a different branch head or definition revision.
	_, locked, err := s.SandboxPipelineContext(ctx, stage)
	if err == nil && locked == nil {
		return nil, ErrWorkflowStageInactive
	}
	return locked, err
}

func (s *Store) LastSuccessfulSandboxPipelinePlan(ctx context.Context, account, app, name string) (*SandboxPipelinePlan, error) {
	raw, err := s.q.LastSuccessfulSandboxPipelinePlan(ctx, s.pool, sqlc.LastSuccessfulSandboxPipelinePlanParams{AccountID: account, AppID: app, WorkflowName: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var plan SandboxPipelinePlan
	if err = json.Unmarshal(raw, &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

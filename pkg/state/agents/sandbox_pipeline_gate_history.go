package agents

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

type SandboxPipelineGateSample struct {
	Current   SandboxPipelineReport
	Baseline  *SandboxPipelineReport
	Cancelled bool
}

// Fetch the window and its distinct baselines in a single database snapshot.
// Only stage status, execution identity and measurements enter the evaluator.
func (s *Store) SandboxPipelineGateHistory(ctx context.Context, account, run string, window int) ([]SandboxPipelineGateSample, error) {
	if !isUUID(run) || window < 1 || window > api.SandboxJobHistoryWindow {
		return nil, ErrNotFound
	}
	rows, err := s.q.SandboxPipelineGateHistory(ctx, s.pool, sqlc.SandboxPipelineGateHistoryParams{
		AccountID: account, RunID: run, PageSize: int32(window),
	})
	if err != nil {
		return nil, fmt.Errorf("read sandbox pipeline gate history: %w", err)
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	reports := make(map[string]*SandboxPipelineReport, len(rows))
	for _, row := range rows {
		r := &SandboxPipelineReport{RunID: row.RunID, WorkflowName: row.WorkflowName, Status: row.Status, Signature: row.Signature}
		for _, field := range []struct {
			raw []byte
			dst any
		}{
			{row.Stages, &r.Estimate.Stages}, {row.Statuses, &r.Statuses}, {row.GateResult, &r.GateResult},
			{row.Attempts, &r.Attempts}, {row.Receipts, &r.Receipts}, {row.Retries, &r.Retries},
		} {
			if err := json.Unmarshal(field.raw, field.dst); err != nil {
				return nil, fmt.Errorf("decode sandbox pipeline gate history: %w", err)
			}
		}
		reports[row.RunID] = r
	}
	samples := make([]SandboxPipelineGateSample, 0, window)
	for _, row := range rows {
		if row.Sampled {
			samples = append(samples, SandboxPipelineGateSample{Current: *reports[row.RunID], Baseline: reports[row.BaselineID], Cancelled: row.Cancelled})
		}
	}
	return samples, nil
}

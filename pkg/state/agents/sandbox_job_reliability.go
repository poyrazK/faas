package agents

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// The retained summary excludes XML, failure details, logs and test output.
type SandboxJobJUnit struct {
	Status  string                 `json:"status"`
	Totals  *SandboxJobJUnitTotals `json:"totals,omitempty"`
	Cases   []SandboxJobTestCase   `json:"cases,omitempty"`
	Omitted int                    `json:"omitted,omitempty"`
}

// Totals cover the full parsed report. Nil distinguishes older inventories
// that combined errors and failures and did not retain skipped counts.
type SandboxJobJUnitTotals struct {
	Executed int `json:"executed"`
	Skipped  int `json:"skipped"`
	Failures int `json:"failures"`
	Errors   int `json:"errors"`
}

type SandboxJobTestCase struct {
	Suite   string `json:"suite,omitempty"`
	Class   string `json:"class,omitempty"`
	Name    string `json:"name"`
	Failed  bool   `json:"failed,omitempty"`
	Errored bool   `json:"errored,omitempty"` // Also sets Failed for existing readers.
}

type SandboxJobReliabilityRun struct {
	ID, State, Repository, SnapshotSHA, BuildID, Network string
	Matrix                                               string
	RAMMB, InfrastructureRetry                           int
	ExtraInputs                                          bool
	Progress                                             SandboxJobProgress
}

func (s *Store) SandboxJobReliabilityHistory(ctx context.Context, account string, ref api.SandboxJobDefinitionRef) ([]SandboxJobReliabilityRun, error) {
	return s.sandboxJobHistory(ctx, account, ref, api.SandboxJobHistoryWindow, true)
}

func (s *Store) SandboxJobSimulationHistory(ctx context.Context, account string, ref api.SandboxJobDefinitionRef, window int) ([]SandboxJobReliabilityRun, error) {
	return s.sandboxJobHistory(ctx, account, ref, window, false)
}

func (s *Store) sandboxJobHistory(ctx context.Context, account string, ref api.SandboxJobDefinitionRef, window int, includeCancelled bool) ([]SandboxJobReliabilityRun, error) {
	if prob := api.ValidateSandboxJobDefinitionRef(ref.Name, ref.Revision); prob != nil || ref.Revision == 0 || window < 1 || window > api.SandboxJobHistoryWindow {
		return nil, ErrNotFound
	}
	rows, err := s.q.SandboxJobReliabilityHistory(ctx, s.pool, sqlc.SandboxJobReliabilityHistoryParams{
		AccountID: account, Definition: ref.Name, Revision: int32(ref.Revision), PageSize: int32(window), IncludeCancelled: includeCancelled,
	})
	if err != nil {
		return nil, fmt.Errorf("read sandbox job reliability: %w", err)
	}
	runs := make([]SandboxJobReliabilityRun, len(rows))
	for i, r := range rows {
		runs[i] = SandboxJobReliabilityRun{ID: r.JobID, State: r.State, Repository: r.Repository, SnapshotSHA: r.SnapshotSha,
			BuildID: r.BuildID, Network: r.Network, Matrix: r.Matrix, RAMMB: int(r.RamMb), ExtraInputs: r.ExtraInputs, InfrastructureRetry: int(r.InfrastructureRetry)}
		if err = json.Unmarshal(r.Progress, &runs[i].Progress); err != nil {
			return nil, fmt.Errorf("decode sandbox reliability receipt: %w", err)
		}
	}
	return runs, nil
}

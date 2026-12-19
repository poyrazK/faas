package agents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrSandboxJobDefinitionProtected = errors.New("sandbox job definition requires a protected publication")

// Version is internal. A replacement policy gets a fresh version even if
// the previous policy was removed while the gate was being evaluated.
type SandboxJobProtection struct {
	Policy  api.SandboxJobDefinitionProtection
	Version string
}

func (s *Store) SandboxJobDefinitionProtection(ctx context.Context, account, name string) (SandboxJobProtection, error) {
	return s.jobProtection(ctx, s.pool, account, name)
}

func (s *Store) jobProtection(ctx context.Context, db sqlc.DBTX, account, name string) (SandboxJobProtection, error) {
	var out SandboxJobProtection
	if prob := api.ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	row, err := s.q.GetSandboxJobDefinitionProtection(ctx, db, sqlc.GetSandboxJobDefinitionProtectionParams{AccountID: account, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if row.Version != "" {
		if err := json.Unmarshal(row.Policy, &out.Policy); err != nil {
			return out, err
		}
		if prob := out.Policy.Validate(name); prob != nil {
			return out, errors.New("invalid stored sandbox job definition protection")
		}
		out.Version = row.Version
	}
	return out, nil
}

// SetSandboxJobDefinitionProtection replaces the policy. A nil policy
// removes it. The account lock also serializes saves and activations.
func (s *Store) SetSandboxJobDefinitionProtection(ctx context.Context, account, name string, p *api.SandboxJobDefinitionProtection) error {
	if p != nil {
		if prob := p.Validate(name); prob != nil {
			return prob
		}
	}
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		if _, err := s.jobProtection(ctx, tx, account, name); err != nil {
			return err
		}
		if p == nil {
			return s.q.DeleteSandboxJobDefinitionProtection(ctx, tx, sqlc.DeleteSandboxJobDefinitionProtectionParams{AccountID: account, Name: name})
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		return s.q.PutSandboxJobDefinitionProtection(ctx, tx, sqlc.PutSandboxJobDefinitionProtectionParams{AccountID: account, Name: name, Policy: data})
	})
}

// The gate is computed by the control plane, never supplied by an API
// caller. Verify the verdict belongs to these revisions and covers every
// protected metric before publishing under the account lock.
func (p SandboxJobProtection) permits(name string, revision, expected int, gate *api.SandboxJobDefinitionGateResult) bool {
	policy := p.Policy
	if !policy.RequirePassingGate {
		return true
	}
	if gate == nil || gate.Outcome != "passed" || gate.Mode != "fail" || gate.Baseline == nil ||
		gate.Current.Definition != (api.SandboxJobDefinitionRef{Name: name, Revision: revision}) ||
		gate.Baseline.Definition != (api.SandboxJobDefinitionRef{Name: name, Revision: expected}) {
		return false
	}
	minimum := api.SandboxJobRecommendationMinRuns
	if policy.MinRuns != nil {
		minimum = *policy.MinRuns
	}
	if gate.MinRuns < minimum || gate.ComparablePairs < gate.MinRuns ||
		(gate.ComparisonMode != api.SandboxJobComparisonStrict && !(gate.ComparisonMode == api.SandboxJobComparisonMatched && policy.ComparisonMode == api.SandboxJobComparisonMatched)) {
		return false
	}
	limits := map[string]*int{
		"median_command_ms": policy.MaxRuntimeGrowthPercent, "mean_compute_mb_seconds": policy.MaxComputeGrowthPercent,
		"success_rate": policy.MaxSuccessRateDropPoints, "retry_rate": policy.MaxRetryRateGrowthPoints,
	}
	for _, check := range gate.Checks {
		if check.Outcome != "passed" || check.Observed == nil {
			return false
		}
		if limit := limits[check.Metric]; limit != nil && check.Limit > *limit {
			return false
		}
		delete(limits, check.Metric)
	}
	for _, limit := range limits {
		if limit != nil {
			return false
		}
	}
	return true
}

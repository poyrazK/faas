package mcpmanagement

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
)

const (
	comparisonAdvanceAction = "canary_advance"
	planCanaryAdvanceTool   = "gregale_plan_canary_advance"
	applyCanaryAdvanceTool  = "gregale_apply_canary_advance"
)

type planCanaryAdvanceArgs struct {
	App                  string `json:"app" jsonschema:"Parent app with diagnostic consent and default release write access"`
	ComparisonID         string `json:"comparison_id,omitempty" jsonschema:"Comparison UUID from the active balanced rollout"`
	PreviewComparisonURL string `json:"preview_comparison_url,omitempty" jsonschema:"Saved preview comparison URL of a balanced rollout"`
	ExpectedStep         *int   `json:"expected_step,omitempty" jsonschema:"Zero-based canary step from the rollout status"`
	Reason               string `json:"reason,omitempty" jsonschema:"Reason for advancing this canary one stage"`
}

func validComparisonAdvancePlan(p *releasePlan) bool {
	return p.Action == comparisonAdvanceAction && p.Scope == api.DefaultEnvScope && p.EnvironmentID == "" &&
		p.ComparisonAdvance != nil && p.ComparisonAdvance.Valid() && p.Reason == p.ComparisonAdvance.Guard.Reason
}

func (m *management) planCanaryAdvance(ctx context.Context, a planCanaryAdvanceArgs) (any, error) {
	if !m.opts.AllowWrites {
		return nil, invalid("writes_disabled", "comparison canary advancement requires reviewed release writes")
	}
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	if (a.PreviewComparisonURL == "" && !api.ValidProductionReplayComparisonID(a.ComparisonID) || a.PreviewComparisonURL != "" && a.ComparisonID != "") || a.ExpectedStep != nil && *a.ExpectedStep < 0 {
		return nil, invalid("invalid_argument", "pass a lowercase comparison UUID and a non-negative expected step")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	a.Reason = strings.TrimSpace(a.Reason)
	if a.Reason == "" {
		a.Reason = comparisonadvance.DefaultReason
	}
	if err := validateReason(a.App, a.Reason); err != nil {
		return nil, err
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	view, comparisonID, err := m.readComparisonCanary(ctx, a.App, app.ID, a.ComparisonID, a.PreviewComparisonURL)
	if err != nil {
		return nil, err
	}
	step := -1
	if a.ExpectedStep != nil {
		step = *a.ExpectedStep
	}
	review, err := comparisonadvance.SelectRollout(view, comparisonID, a.Reason, step)
	if err != nil {
		return nil, err
	}
	g := review.Guard
	p := &releasePlan{
		Action: comparisonAdvanceAction, AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile,
		AppID: app.ID, App: a.App, Scope: api.DefaultEnvScope, Reason: a.Reason, ExpiresAt: time.Now().Add(releasePlanTTL),
		ComparisonAdvance: &review, PreviewRolloutURL: a.PreviewComparisonURL,
		TrafficEffect: fmt.Sprintf("Advance canary %s from %d%% to %d%%. Move predecessor %s from %d%% to %d%%.",
			review.DeploymentID, g.TrafficPercent, g.NextTrafficPercent, g.PredecessorDeploymentID, 100-g.TrafficPercent, 100-g.NextTrafficPercent),
	}
	if err := m.checkIncidentApp(ctx, p.App, p.AppID); err != nil {
		return nil, err
	}
	return m.savePlan(p)
}

func (m *management) applyCanaryAdvance(ctx context.Context, a applyArgs) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.checkedPlan(ctx, a.PlanID, comparisonAdvanceAction)
	if err != nil {
		return nil, err
	}
	if !validComparisonAdvancePlan(p) {
		return nil, invalid("invalid_plan", "missing comparison canary advance review")
	}
	if err := m.checkIncidentApp(ctx, p.App, p.AppID); err != nil {
		return nil, err
	}
	var out *comparisonadvance.Observation
	if p.PreviewRolloutURL != "" {
		read := comparisonabort.SavedPreviewReader(m.client, p.App, p.AppID, p.PreviewRolloutURL, p.ComparisonAdvance.Guard.ComparisonID)
		out, err = comparisonadvance.ApplyRollout(ctx, m.client, p.AppID, *p.ComparisonAdvance, read)
	} else {
		out, err = comparisonadvance.Apply(ctx, m.client, p.App, p.AppID, *p.ComparisonAdvance)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"plan_id": p.ID, "app": p.App, "comparison_advance": out,
		"lookup": comparisonControlLookup(p, out.Receipt.ComparisonID),
	}, nil
}

func (m *management) comparisonAdvancePlanReference(ctx context.Context, app, appID, comparison, previewURL, candidate, path string, rollout *api.ComparisonRepairRollout) *savedPlanReference {
	if rollout == nil || rollout.Preset != api.ReleaseAutomationBalanced || rollout.Abort != nil || rollout.Step >= rollout.TotalSteps-1 ||
		(rollout.Status != "rolling_out" && rollout.Status != "pending") || rollout.TrafficPercent <= 0 || rollout.TrafficPercent >= 100 ||
		!m.opts.AllowWrites || m.defaultAccess(true) != nil || !m.requestReadAllowed(app, appID) ||
		!api.ValidProductionReplayComparisonID(comparison) || !m.toolListedForContext(ctx, planCanaryAdvanceTool) ||
		!m.toolListedForContext(ctx, applyCanaryAdvanceTool) || !comparisonadvance.ChecksPassed(rollout.Check, path, candidate, rollout.PredecessorDeploymentID) {
		return nil
	}
	if previewURL != "" {
		comparison = ""
	}
	return &savedPlanReference{Tool: planCanaryAdvanceTool, Arguments: planCanaryAdvanceArgs{App: app, ComparisonID: comparison, PreviewComparisonURL: previewURL, ExpectedStep: &rollout.Step, Reason: comparisonadvance.DefaultReason}}
}

func comparisonAdvanceVerification(out comparisonadvance.Observation) Verification {
	receipt := out.Receipt
	v := Verification{Status: "verified", Goal: "comparison_canary_advancement", CheckedAt: &receipt.CommittedAt,
		Checks: []verificationCheck{{"committed_canary_step", "verified", receipt.DeploymentID, "retained_advance_receipt"}}}
	if receipt.NextTrafficPercent == 100 {
		switch out.RolloutStatus {
		case "verified", "failed":
			v.Status = out.RolloutStatus
			if out.Verification == nil {
				v.Status = "unknown"
			} else {
				v.CheckedAt = &out.Verification.CheckedAt
			}
		case "verification_pending":
			v.Status = "pending"
		default:
			v.Status = "unknown"
		}
		v.Checks = append(v.Checks, verificationCheck{"exact_production_get", v.Status, receipt.DeploymentID, out.RolloutStatus})
	}
	return v
}

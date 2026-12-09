package mcpmanagement

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
)

const (
	comparisonAbortAction = "canary_abort"
	planCanaryAbortTool   = "gregale_plan_canary_abort"
	applyCanaryAbortTool  = "gregale_apply_canary_abort"
)

type planCanaryAbortArgs struct {
	App                  string `json:"app" jsonschema:"Parent app with diagnostic consent and default release write access"`
	ComparisonID         string `json:"comparison_id,omitempty" jsonschema:"Comparison UUID from the active balanced rollout"`
	PreviewComparisonURL string `json:"preview_comparison_url,omitempty" jsonschema:"Saved preview comparison URL of a balanced rollout"`
	Reason               string `json:"reason,omitempty" jsonschema:"Reason for aborting this canary"`
}

func validComparisonAbortPlan(p *releasePlan) bool {
	return p.Action == comparisonAbortAction && p.Scope == api.DefaultEnvScope && p.EnvironmentID == "" &&
		p.ComparisonAbort != nil && p.ComparisonAbort.Valid() && p.Reason == p.ComparisonAbort.Request.Reason
}

func (m *management) planCanaryAbort(ctx context.Context, a planCanaryAbortArgs) (any, error) {
	if !m.opts.AllowWrites {
		return nil, invalid("writes_disabled", "comparison canary abort requires reviewed release writes")
	}
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	if a.PreviewComparisonURL == "" && !api.ValidProductionReplayComparisonID(a.ComparisonID) || a.PreviewComparisonURL != "" && a.ComparisonID != "" {
		return nil, invalid("invalid_argument", "pass a lowercase production replay comparison UUID")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	a.Reason = strings.TrimSpace(a.Reason)
	if a.Reason == "" {
		a.Reason = comparisonabort.DefaultReason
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
	review, err := comparisonabort.SelectRollout(view, comparisonID, a.Reason)
	if err != nil {
		return nil, err
	}
	req := review.Request
	p := &releasePlan{
		Action: comparisonAbortAction, AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile,
		AppID: app.ID, App: a.App, Scope: api.DefaultEnvScope, Reason: a.Reason, ExpiresAt: time.Now().Add(releasePlanTTL),
		ComparisonAbort: &review, PreviewRolloutURL: a.PreviewComparisonURL,
		TrafficEffect: fmt.Sprintf("Abort %s at step %d with %d%% traffic and restore %s to 100%%. Verify GET %s.",
			req.DeploymentID, req.ComparisonAbort.Step, req.ComparisonAbort.TrafficPercent, req.ExpectedPredecessorDeploymentID, review.Path),
	}
	if err := m.checkIncidentApp(ctx, p.App, p.AppID); err != nil {
		return nil, err
	}
	return m.savePlan(p)
}

func (m *management) applyCanaryAbort(ctx context.Context, a applyArgs) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.checkedPlan(ctx, a.PlanID, comparisonAbortAction)
	if err != nil {
		return nil, err
	}
	if !validComparisonAbortPlan(p) {
		return nil, invalid("invalid_plan", "missing comparison canary abort review")
	}
	if err := m.checkIncidentApp(ctx, p.App, p.AppID); err != nil {
		return nil, err
	}
	var out *comparisonabort.Observation
	if p.PreviewRolloutURL != "" {
		read := comparisonabort.SavedPreviewReader(m.client, p.App, p.AppID, p.PreviewRolloutURL, p.ComparisonAbort.Request.ComparisonAbort.ComparisonID)
		out, err = comparisonabort.ApplyRollout(ctx, m.client, p.App, p.AppID, *p.ComparisonAbort, read)
	} else {
		out, err = comparisonabort.Apply(ctx, m.client, p.App, p.AppID, *p.ComparisonAbort)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"plan_id": p.ID, "app": p.App, "comparison_abort": out,
		"lookup": comparisonControlLookup(p, out.ComparisonID),
	}, nil
}

func (m *management) comparisonAbortPlanReference(ctx context.Context, app, appID, comparison, previewURL string, rollout *api.ComparisonRepairRollout) *savedPlanReference {
	if rollout == nil || rollout.Preset != api.ReleaseAutomationBalanced || rollout.Abort != nil ||
		(rollout.Status != "rolling_out" && rollout.Status != "pending") || rollout.TrafficPercent <= 0 || rollout.TrafficPercent >= 100 ||
		!m.opts.AllowWrites || m.defaultAccess(true) != nil || !m.requestReadAllowed(app, appID) ||
		!api.ValidProductionReplayComparisonID(comparison) || !m.toolListedForContext(ctx, planCanaryAbortTool) ||
		!m.toolListedForContext(ctx, applyCanaryAbortTool) {
		return nil
	}
	if previewURL != "" {
		comparison = ""
	}
	return &savedPlanReference{Tool: planCanaryAbortTool, Arguments: planCanaryAbortArgs{App: app, ComparisonID: comparison, PreviewComparisonURL: previewURL, Reason: comparisonabort.DefaultReason}}
}

func comparisonAbortVerification(out comparisonabort.Observation) Verification {
	status := "pending"
	switch out.VerificationStatus {
	case api.PromotionServingVerified, api.PromotionServingFailed:
		status = out.VerificationStatus
	case api.PromotionServingSuperseded, api.PromotionServingUnavailable:
		status = "unknown"
	}
	v := Verification{Status: status, Goal: "comparison_predecessor_restoration", Checks: []verificationCheck{
		{"restored_production_get", status, out.Receipt.PredecessorDeploymentID, out.VerificationStatus},
	}}
	if out.Restoration != nil {
		v.CheckedAt = &out.Restoration.CheckedAt
	}
	return v
}

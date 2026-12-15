package productionregression

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type timelines map[string]api.ReleaseTimeline

func (r timelines) GetReleaseTimeline(_ context.Context, deploymentID string) (api.ReleaseTimeline, error) {
	return r[deploymentID], nil
}

func TestFindProductionRegressionEvidenceGap(t *testing.T) {
	const (
		app     = "catalog"
		appID   = "89cc4ab7-566c-4e77-b4d9-624d4591c5bf"
		passing = "d5ff6801-3eff-4bf7-9609-8ee872d3ee80"
		middle  = "3d2d1aa9-36f1-4cfa-95b8-6a704a81cd8a"
		failing = "86b7a132-012e-4307-a519-df689ec52e74"
		attempt = "00000000000000000000000000000001"
	)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	proof := func(id string, at time.Time, status string, httpStatus int) api.PromotionServingVerification {
		return api.PromotionServingVerification{
			Status: status, ExpectedDeploymentID: id, ObservedDeploymentID: id,
			URL: "https://catalog.gregale.app/catalog", HTTPStatus: httpStatus, CheckedAt: at.Add(time.Second),
		}
	}
	receipt := api.DeploymentPromotionReceipt{AppID: appID, DeploymentID: failing, ExpectedServingDeploymentID: middle,
		Scope: api.DefaultEnvScope, AcceptedAt: now, AttemptID: attempt}
	anchor := proof(failing, now, api.PromotionServingFailed, 500)
	previous := func(id, predecessor string, age time.Duration, status string, httpStatus int) api.ReleaseTimeline {
		accepted := now.Add(-age)
		checked := proof(id, accepted, status, httpStatus)
		return api.ReleaseTimeline{DeploymentID: id, App: app, Scope: api.DefaultEnvScope,
			Evidence: &api.ReleaseEvidence{App: app, AppID: appID, Promotion: &api.ReleasePromotionEvidence{
				AttemptID: attempt, AcceptedAt: accepted, PredecessorDeploymentID: predecessor,
				Verification: &api.PromotionServingVerifications{Production: &checked},
			}}}
	}
	for _, tc := range []struct {
		name       string
		mutate     func(*api.ReleaseEvidence)
		reason     string
		keepsBound bool
	}{
		{"path changed", func(e *api.ReleaseEvidence) {
			e.Promotion.Verification.Production.URL = "https://catalog.gregale.app/search"
		}, "check_changed", true},
		{"no check", func(e *api.ReleaseEvidence) {
			e.Promotion.Verification = nil
		}, "check_unavailable", true},
		{"wrong release served", func(e *api.ReleaseEvidence) {
			e.Promotion.Verification.Production.ObservedDeploymentID = passing
		}, "check_unavailable", true},
		{"checked after successor", func(e *api.ReleaseEvidence) {
			e.Promotion.Verification.Production.CheckedAt = now.Add(time.Second)
		}, "check_unavailable", true},
		{"promoted again later", func(e *api.ReleaseEvidence) {
			e.Promotion.AcceptedAt = now.Add(time.Minute)
		}, "promotion_history_unavailable", false},
		{"different app", func(e *api.ReleaseEvidence) {
			e.AppID = "other-app"
		}, "history_unavailable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := previous(middle, passing, time.Minute, api.PromotionServingFailed, 500)
			tc.mutate(prior.Evidence)
			read := timelines{
				middle:  prior,
				passing: previous(passing, "", 2*time.Minute, api.PromotionServingVerified, 200),
			}
			r := Find(t.Context(), read, app, receipt, anchor)
			if r.Outcome != "inconclusive" || r.FirstFailing != nil || r.ReleaseDiff != nil ||
				r.EarliestObservedFailure.DeploymentID != failing || r.Gap == nil || r.Gap.DeploymentID != middle || r.Gap.Reason != tc.reason {
				t.Fatalf("unexpected regression result: %+v", r)
			}
			if tc.keepsBound && (r.LastPassing == nil || r.LastPassing.DeploymentID != passing) || !tc.keepsBound && r.LastPassing != nil {
				t.Fatalf("unexpected passing bound: %+v", r.LastPassing)
			}
		})
	}
}

package api

import (
	"testing"
	"time"
)

func TestProductionVerificationWaitPinsExactProof(t *testing.T) {
	const deployment = "11111111-1111-4111-8111-111111111111"
	const other = "22222222-2222-4222-8222-222222222222"
	const attempt = "11111111111111111111111111111111"
	const newerAttempt = "22222222222222222222222222222222"
	accepted := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	target := ProductionVerificationTarget{DeploymentID: deployment, App: "test-app", AppID: "test-app-id"}
	for _, test := range []struct {
		name         string
		pin          string
		promotion    string
		proofStatus  string
		response     string
		httpStatus   int
		serving      string
		staleTraffic bool
		want         string
	}{
		{"exact release", "", attempt, PromotionServingVerified, deployment, 200, deployment, false, PromotionServingVerified},
		{"other release returned 200", "", attempt, PromotionServingVerified, other, 200, deployment, false, PromotionServingPending},
		{"wrong release legacy failure", "", attempt, PromotionServingFailed, other, 200, deployment, false, PromotionServingPending},
		{"attributed failure", "", attempt, PromotionServingFailed, deployment, 500, deployment, false, PromotionServingFailed},
		{"new promotion of same deployment", attempt, newerAttempt, PromotionServingVerified, deployment, 200, deployment, false, PromotionServingSuperseded},
		{"historical proof and newer serving release", attempt, attempt, PromotionServingVerified, deployment, 200, other, false, PromotionServingSuperseded},
		{"traffic snapshot predates acceptance", attempt, attempt, PromotionServingVerified, deployment, 200, other, true, PromotionServingPending},
		{"verification unavailable", attempt, attempt, PromotionServingUnavailable, "", 0, deployment, false, PromotionServingUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			observed := accepted.Add(2 * time.Second)
			if test.staleTraffic {
				observed = accepted.Add(-time.Second)
			}
			receipt := ReleasePromotionEvidence{
				AttemptID: test.promotion, AcceptedAt: accepted,
				Verification: &PromotionServingVerifications{Production: &PromotionServingVerification{
					Status: test.proofStatus, HTTPStatus: test.httpStatus, ExpectedDeploymentID: deployment,
					ObservedDeploymentID: test.response, CheckedAt: accepted.Add(time.Second), URL: "https://test-app.example.com/catalog",
				}},
			}
			timeline := ReleaseTimeline{App: target.App, DeploymentID: deployment, Scope: DefaultEnvScope,
				Evidence: &ReleaseEvidence{App: target.App, AppID: target.AppID, Promotion: &receipt,
					CurrentTraffic: &ReleaseTrafficSnapshot{ObservedAt: observed,
						Deployments: []ReleaseTrafficDeployment{{DeploymentID: test.serving, TrafficPercent: 100}}}},
			}
			result := ProductionVerificationWaitResult{DeploymentID: deployment, PromotionAttemptID: test.pin, Status: PromotionServingPending}
			if err := result.observeTimeline(target, timeline); err != nil {
				t.Fatal(err)
			}
			if result.Status != test.want || result.PromotionAttemptID != attempt {
				t.Fatalf("want %s for the pinned attempt, got %+v", test.want, result)
			}
		})
	}
}

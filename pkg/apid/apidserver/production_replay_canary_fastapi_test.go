//go:build !no_pg

package apidserver

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionReplayComparisonCanaryFastAPI(t *testing.T) {
	t.Run("abort_at_one_percent", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, true, previewProductionReplayComparisonCanary)
	})
	t.Run("promote_to_one_hundred_percent", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonCanary)
	})
}

type comparisonCanaryFixture struct {
	activeRollout          *comparisonActiveRolloutFixture
	lastOutcome            *comparisonRolloutOutcomeFixture
	reviewedAdvance        *comparisonAdvanceFixture
	manualAbort            *comparisonAbortFixture
	healthCandidateRuntime string
	healthStageNewer       func(string) state.Deployment
	fail                   bool
	predecessorRuntime     string
	setProbe               func(comparisonFastAPIProbes)
	checks                 *githubd.PGCheckUpdateStore
	publisherPool          *pgxpool.Pool
}

type comparisonFastAPIProbes struct {
	status func(context.Context, string, string) (int, bool, error)
}

func (comparisonFastAPIProbes) Configured() bool { return true }
func (comparisonFastAPIProbes) Probe(context.Context, string, string, string, string, string) (routeprobe.Outcome, error) {
	return routeprobe.Unattributed, nil
}
func (p comparisonFastAPIProbes) ProbeStatus(ctx context.Context, _, id, token, method, path string) (int, bool, error) {
	if token == "" || method != http.MethodGet || path != "/catalog" {
		return 0, false, errors.New("expected a challenged GET /catalog")
	}
	return p.status(ctx, id, path)
}

func testComparisonCanaryOutcome(ctx context.Context, t *testing.T, f productionDiagnosisFixture, release productionRepairReleaseFixture,
	candidate, predecessor string, decoy *atomic.Bool, read func(string) previewrepro.ProductionFixRelease) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	accepted := read("rolling_out")
	if accepted.DeploymentID != candidate || !api.ValidDeploymentAttemptID(accepted.PromotionAttemptID) || accepted.Rollout == nil ||
		accepted.Rollout.TrafficPercent != 1 || accepted.Rollout.PredecessorDeploymentID != predecessor || accepted.Rollout.Step != 0 {
		t.Fatalf("comparison did not recover the accepted 1%% rollout: %+v", accepted)
	}
	attempt := accepted.PromotionAttemptID
	var publisher *comparisonCheckPublisher
	if release.canary.publisherPool != nil {
		publisher = newComparisonCheckPublisher(ctx, t, f, release.canary, candidate, accepted.ComparisonID)
	}
	publisher.publish(ctx, api.ReleaseGitHubCheckRollingOut, "1%", "Held until GET /catalog")
	assertHeld := func() {
		t.Helper()
		_, err := f.admin.AdvanceCanary(ctx, candidate, 0)
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Code != "comparison_canary_held" {
			t.Fatalf("advancement bypassed the comparison GET: %v", err)
		}
	}
	assertHeld()
	if release.canary.reviewedAdvance != nil {
		assertComparisonAdvanceUnavailable(t, f, accepted.ComparisonID)
	}
	if fixture := release.canary.manualAbort; fixture != nil {
		testApprovedComparisonCanaryAbort(ctx, t, f, release, *fixture, accepted)
		return
	}
	release.runVerifier()
	if decoy.Load() {
		t.Fatal("the verifier did not receive the HTTP 200 from the wrong release")
	}
	assertHeld()
	release.releaseLease(attempt)
	release.runVerifier()
	observed := read("rolling_out")
	if observed.Rollout.TrafficPercent != 1 || observed.Rollout.Check == nil ||
		observed.Rollout.Check.Candidate == nil || observed.Rollout.Check.Candidate.ObservedDeploymentID != candidate ||
		observed.Rollout.Check.Predecessor == nil || !observed.Rollout.Check.Predecessor.VerifiesExpectedDeployment() ||
		observed.Rollout.Check.Predecessor.ObservedDeploymentID != predecessor {
		t.Fatalf("the comparison canary lost its paired observations: %+v", observed.Rollout)
	}
	publisher.publish(ctx, api.ReleaseGitHubCheckRollingOut, "1%", "Canary GET /catalog", "Predecessor GET /catalog", candidate, predecessor)
	if release.canary.activeRollout != nil {
		testActiveProductionRollout(ctx, t, f, release, observed)
		return
	}
	if release.canary.reviewedAdvance != nil {
		testReviewedComparisonCanaryAdvance(ctx, t, f, release, observed)
		return
	}
	if release.canary.healthStageNewer != nil {
		testComparisonCanaryHealthEvidence(ctx, t, f, release, accepted, read)
		return
	}
	var notifications *comparisonRolloutWebhookFixture
	var investigation *rolloutInvestigationFixture
	if release.canary.lastOutcome != nil {
		notifications = release.canary.lastOutcome.webhooks
		investigation = release.canary.lastOutcome.investigation
		if notifications != nil {
			notifications.disconnect()
		}
		if investigation != nil {
			investigation.disconnect()
		}
	}
	if release.canary.fail {
		if observed.Rollout.Check.Candidate.HTTPStatus != http.StatusInternalServerError {
			t.Fatalf("the candidate did not return its own HTTP 500: %+v", observed.Rollout.Check)
		}
		assertHeld()
		release.releaseLease(attempt)
		release.runVerifier()
		publisher.publish(ctx, api.ReleaseGitHubCheckAborted, "Waiting for GET /catalog", predecessor)
		if notifications != nil {
			notifications.requireRetriedOutcome(t, accepted, api.ReleaseGitHubCheckAborted, 0)
			notifications.restart()
		}
		release.releaseLease(attempt)
		release.runVerifier()
		aborted := read("rollout_aborted")
		publisher.publish(ctx, api.ReleaseGitHubCheckAborted, "Canary GET /catalog returned HTTP 500 from "+candidate,
			"Restored predecessor GET /catalog returned HTTP 200 from "+predecessor)
		proof := aborted.Rollout.Check.Restoration
		stable, err := f.admin.GetDeployment(ctx, predecessor)
		must(err)
		if aborted.PromotionAttemptID != attempt || aborted.Rollout.TrafficPercent != 0 || aborted.Rollout.Step != 0 ||
			stable.TrafficPercent != 100 || proof == nil || proof.HTTPStatus != http.StatusOK ||
			proof.ObservedDeploymentID != predecessor || !proof.VerifiesExpectedDeployment() || proof.ProductionVerificationPath() != "/catalog" {
			t.Fatalf("canary abort did not verify the exact restored predecessor: %+v", aborted.Rollout)
		}
		t.Logf("Recovered rollout %s by comparison ID. Candidate %s stayed at 1%% through GET /catalog HTTP 500, then restored predecessor %s answered HTTP 200.", attempt, candidate, predecessor)
		if release.canary.lastOutcome != nil {
			assertRetainedProductionRolloutOutcome(ctx, t, f, release.canary.lastOutcome, accepted, api.ReleaseGitHubCheckAborted, predecessor, predecessor, http.StatusOK, false)
		}
		return
	}
	for step, percent := range []int{10, 50, 100} {
		result, err := f.admin.AdvanceCanary(ctx, candidate, step)
		must(err)
		if result.Deployment.TrafficPercent != percent {
			t.Fatalf("balanced step %d served %d%% instead of %d%%", step, result.Deployment.TrafficPercent, percent)
		}
	}
	publisher.publish(ctx, api.ReleaseGitHubCheckVerifying, "At 100%", "Waiting for GET /catalog")
	if notifications != nil {
		notifications.requireCutoverWithoutOutcome(ctx, t)
	}
	if investigation != nil {
		investigation.requireCount(ctx, t, release.canary.lastOutcome.pool, f.app.ID, 0)
	}
	release.releaseLease(attempt)
	release.runVerifier()
	if notifications != nil {
		status, code := api.ReleaseGitHubCheckVerified, http.StatusOK
		if release.canary.lastOutcome.failAfterCutover {
			status, code = api.ReleaseGitHubCheckFailed, http.StatusInternalServerError
		}
		notifications.requireRetriedOutcome(t, accepted, status, code)
		notifications.restart()
	}
	if outcome := release.canary.lastOutcome; outcome != nil && outcome.failAfterCutover {
		var retained *api.ProductionRolloutInvestigation
		if investigation != nil {
			retained = investigation.completeAfterRestart(ctx, t, f, outcome.pool, accepted)
			investigation.reconnect()
		}
		read("failed")
		assertRetainedProductionRolloutOutcome(ctx, t, f, outcome, accepted, api.ReleaseGitHubCheckFailed, candidate, candidate, http.StatusInternalServerError, true)
		newServing := outcome.replace(candidate)
		assertRetainedProductionRolloutOutcome(ctx, t, f, outcome, accepted, api.ReleaseGitHubCheckFailed, candidate, newServing, http.StatusInternalServerError, false)
		if investigation != nil {
			investigation.requireRetained(ctx, t, f, outcome, accepted, newServing, retained)
		}
		testProductionRolloutHistoryPages(ctx, t, f, outcome, accepted, newServing)
		return
	}
	verified := read("verified")
	publisher.publish(ctx, api.ReleaseGitHubCheckVerified, "Production GET /catalog returned HTTP 200 from "+candidate)
	proof := verified.Verification
	if verified.PromotionAttemptID != attempt || verified.Rollout.TrafficPercent != 100 || proof == nil ||
		proof.ObservedDeploymentID != candidate || !proof.VerifiesExpectedDeployment() || proof.ProductionVerificationPath() != "/catalog" {
		t.Fatalf("the final production GET did not identify the exact promoted release: %+v", verified)
	}
	t.Logf("Recovered rollout %s by comparison ID. GET /catalog passed on %s at 1%% and after promotion to 100%%.", attempt, candidate)
	if release.canary.lastOutcome != nil {
		assertRetainedProductionRolloutOutcome(ctx, t, f, release.canary.lastOutcome, accepted, api.ReleaseGitHubCheckVerified, candidate, candidate, http.StatusOK, false)
	}
}

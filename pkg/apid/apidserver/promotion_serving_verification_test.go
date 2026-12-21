package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPromotionServingVerificationSurvivesDisconnectAndRollback(t *testing.T) {
	const slug = "promotion-check"
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	create := func(percent int, predecessor string) state.Deployment {
		t.Helper()
		var stage json.RawMessage
		if predecessor != "" {
			stage, err = json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: predecessor})
			if err != nil {
				t.Fatal(err)
			}
		}
		d, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:" + strings.Repeat("a", 64), RootfsKey: "fixture/rootfs.ext4", TrafficPercent: percent, TrafficPercentExplicit: true,
			StageState: stage})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	base := create(100, "")
	candidate := create(0, base.ID)
	raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
		SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: candidate.ID,
		Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz", DeploymentID: candidate.ID, StatusCode: 200,
			Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertDeploymentHostingReceipt(ctx, candidate.ID, raw); err != nil {
		t.Fatal(err)
	}
	timeline := func() api.ReleaseTimeline {
		t.Helper()
		w := e.do(t, http.MethodGet, "/v1/deployments/"+candidate.ID+"/timeline", nil, nil)
		var view api.ReleaseTimeline
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Evidence == nil || view.DeploymentID != candidate.ID || view.Evidence.AppID != app.ID {
			t.Fatalf("exact release timeline: %d %s", w.Code, w.Body)
		}
		return view
	}
	staged := timeline()
	if staged.Phase != api.ReleasePhaseStaged || staged.Evidence.Staging == nil || staged.Evidence.Staging.HTTPStatus != 200 ||
		staged.Evidence.NextAction == nil || staged.Evidence.NextAction.Kind != api.ReleaseActionReviewPromotion ||
		soleReleaseEvidenceTarget(staged.Evidence.CurrentTraffic) != base.ID {
		t.Fatalf("staged evidence: %+v %+v", staged, staged.Evidence)
	}
	attempt := strings.Repeat("a", 32)
	patch := e.do(t, http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic",
		api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &base.ID},
		map[string]string{api.DeploymentPromotionAttemptHeader: attempt})
	if patch.Code != 200 {
		t.Fatalf("promotion: %d %s", patch.Code, patch.Body)
	}
	accepted := timeline().Evidence
	if accepted.Promotion == nil || accepted.Promotion.AttemptID != attempt || accepted.Promotion.Verification != nil ||
		accepted.NextAction == nil || accepted.NextAction.Kind != api.ReleaseActionResumeVerification || soleReleaseEvidenceTarget(accepted.CurrentTraffic) != candidate.ID {
		t.Fatalf("deployment lookup did not recover the accepted promotion: %+v", accepted)
	}
	path := "/v1/apps/" + slug + "/deployment-promotions/" + attempt + "/verify"
	calls := 0
	verifyCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	e.s.servingPromotionProbe = func(probeCtx context.Context, appSlug, _, path string) (routeprobe.ServingResult, error) {
		calls++
		if appSlug != slug || path != "/healthz" {
			t.Fatalf("wrong check target: %s%s", appSlug, path)
		}
		result := routeprobe.ServingResult{URL: "https://" + slug + ".gregale.app" + path, HTTPStatus: 503}
		if calls == 1 {
			return result, nil // no trustworthy upstream evidence yet
		}
		if calls == 2 {
			disconnect()
			if err := probeCtx.Err(); err != nil {
				t.Fatalf("client cancellation stopped the observation: %v", err)
			}
			result.DeploymentID = candidate.ID
		} else {
			result.DeploymentID, result.HTTPStatus = base.ID, 200
		}
		return result, nil
	}
	check := func(predecessor bool, want, id string, status int) api.PromotionServingVerification {
		t.Helper()
		w := e.do(t, http.MethodPost, path, api.PromotionServingVerificationRequest{Predecessor: predecessor}, nil)
		var result api.PromotionServingVerification
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil ||
			result.Status != want || result.ObservedDeploymentID != id || result.HTTPStatus != status {
			t.Fatalf("verify: %d %s", w.Code, w.Body)
		}
		return result
	}
	check(true, api.PromotionServingSuperseded, "", 0)
	check(false, api.PromotionServingUnavailable, "", 503)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{}`))).WithContext(verifyCtx)
	req.SetPathValue("slug", slug)
	req.SetPathValue("attempt_id", attempt)
	e.s.verifyDeploymentPromotion(httptest.NewRecorder(), req, e.acct)
	failed := check(false, api.PromotionServingFailed, candidate.ID, 503)
	if calls != 2 {
		t.Fatalf("resume issued another request: %d probes", calls)
	}
	broken := timeline().Evidence
	if broken.Promotion.Verification == nil || broken.Promotion.Verification.Production == nil || broken.Promotion.Verification.Production.HTTPStatus != 503 ||
		broken.NextAction == nil || broken.NextAction.Kind != api.ReleaseActionReviewRollback || broken.NextAction.ExpectedCurrentDeploymentID != candidate.ID ||
		!sameReleaseEvidenceID(broken.NextAction.TargetDeploymentID, base.ID) {
		t.Fatalf("missing attributed failure and guarded rollback: %+v", broken)
	}
	rollback := e.do(t, http.MethodPost, "/v1/apps/"+slug+"/rollback", api.RollbackRequest{
		TargetDeploymentID: &base.ID, ExpectedCurrentDeploymentID: &candidate.ID, Reason: "restore the verified predecessor",
	}, nil)
	var rollbackResponse api.DeploymentResponse
	if rollback.Code != 202 || json.Unmarshal(rollback.Body.Bytes(), &rollbackResponse) != nil || rollbackResponse.RollbackOperation == nil {
		t.Fatalf("guarded rollback: %d %s", rollback.Code, rollback.Body)
	}
	if err := e.store.MarkDeploymentLive(ctx, base.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.checkedRollbackSweep(ctx); err != nil {
		t.Fatal(err)
	}
	operation, err := e.store.GetCheckedRollback(ctx, e.acct.ID, app.ID, rollbackResponse.RollbackOperation.ID)
	if err != nil || operation.Status != "complete" {
		t.Fatalf("guarded rollback did not restore traffic: %+v %v", operation, err)
	}
	afterRollback := timeline().Evidence
	if afterRollback.Promotion.Verification == nil || afterRollback.Promotion.Verification.Production == nil ||
		afterRollback.Promotion.Verification.Production.ObservedDeploymentID != candidate.ID ||
		afterRollback.Promotion.Verification.Production.HTTPStatus != 503 || soleReleaseEvidenceTarget(afterRollback.CurrentTraffic) != base.ID ||
		afterRollback.NextAction == nil || afterRollback.NextAction.Kind != api.ReleaseActionVerifyPredecessor {
		raw, _ := json.Marshal(afterRollback)
		t.Fatalf("historical failure and restored traffic: %s", raw)
	}
	restored := check(true, api.PromotionServingVerified, base.ID, 200)
	receipt, err := e.store.DeploymentPromotionReceipt(ctx, app.ID, attempt)
	if err != nil || receipt.ServingVerification == nil || receipt.ServingVerification.Production == nil ||
		receipt.ServingVerification.Predecessor == nil || !receipt.ServingVerification.Production.CheckedAt.Equal(failed.CheckedAt) ||
		!receipt.ServingVerification.Predecessor.CheckedAt.Equal(restored.CheckedAt) {
		t.Fatalf("retained receipt: %+v %v", receipt, err)
	}
	if calls != 3 {
		t.Fatalf("unexpected requests: %d probes", calls)
	}
	confirmed := timeline().Evidence
	if confirmed.NextAction != nil || confirmed.Promotion.Verification.Predecessor == nil || confirmed.Promotion.Verification.Predecessor.ObservedDeploymentID != base.ID {
		t.Fatalf("confirmed predecessor evidence: %+v", confirmed)
	}
}

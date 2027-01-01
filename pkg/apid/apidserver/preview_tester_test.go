package apidserver_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101160000
func TestPreviewTesterAPI(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app, err := store.CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "tested"})
	if err != nil {
		t.Fatal(err)
	}
	const base = "/v1/apps/tested"
	var settings api.PreviewTester
	if rec := guardDo(t, e, http.MethodGet, base+"/preview-tester", nil, &settings); rec.Code != http.StatusOK || settings.Enabled || settings.Automatic != api.PreviewTesterOff {
		t.Fatalf("before it is on = %d %+v", rec.Code, settings)
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPost, base+"/preview-tests", api.CreatePreviewTestRequest{PullRequest: 42}, nil), http.StatusConflict, api.CodePreviewTesterOff)
	apidserver.AssertProblem(t, e.Do(t, http.MethodPost, base+"/preview-tests", api.CreatePreviewTestRequest{}, nil), http.StatusBadRequest, api.CodeValidation)
	apidserver.AssertProblem(t, e.Do(t, http.MethodPut, base+"/preview-tester", api.SetPreviewTesterRequest{Model: "m"}, nil), http.StatusBadRequest, api.CodeValidation)

	tests := state.PreviewTesterStore(store)
	if _, err := tests.SetPreviewTester(ctx, state.PreviewTester{AppID: app.ID, AccountID: app.AccountID, IntegrationID: uuid.NewString(), Model: "m",
		Automatic: api.PreviewTesterPush, MaxSteps: 30, UpdatedBy: "me"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	queued, err := tests.CreatePreviewTest(ctx, state.PreviewTest{AppID: app.ID, AccountID: app.AccountID, PullRequest: 42, DeploymentID: uuid.NewString(), RequestedBy: "me"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var list api.PreviewTestList
	if rec := guardDo(t, e, http.MethodGet, base+"/preview-tests?pull_request=42", nil, &list); rec.Code != http.StatusOK || len(list.Tests) != 1 || list.Tests[0].ID != queued.ID {
		t.Fatalf("list = %d %+v", rec.Code, list)
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodGet, base+"/preview-tests?pull_request=x", nil, nil), http.StatusBadRequest, api.CodeValidation)
	one := base + "/preview-tests/" + queued.ID
	for _, missing := range []string{base + "/preview-tests/" + uuid.NewString(), one + "/pictures/1", one + "/pictures/x"} {
		apidserver.AssertProblem(t, e.Do(t, http.MethodGet, missing, nil, nil), http.StatusNotFound, api.CodeNotFound)
	}
	var got api.PreviewTest
	for range 2 {
		// A test that ended answers as it is.
		if rec := guardDo(t, e, http.MethodPost, one+"/cancel", nil, &got); rec.Code != http.StatusOK || got.State != api.PreviewTestCancelled || got.FinishedAt == nil {
			t.Fatalf("cancel = %d %+v", rec.Code, got)
		}
	}
	if rec := e.Do(t, http.MethodDelete, base+"/preview-tester", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("turn off = %d %s", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, base+"/preview-tester", nil, &settings); rec.Code != http.StatusOK || settings.Enabled {
		t.Fatalf("after it is off = %d %+v", rec.Code, settings)
	}
}

func TestPreviewTesterNeedsAPaidPlan(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	if _, err := (*e.Store()).CreateApp(context.Background(), state.App{AccountID: (*e.Acct()).ID, Slug: "free-shop"}); err != nil {
		t.Fatal(err)
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPut, "/v1/apps/free-shop/preview-tester", api.SetPreviewTesterRequest{IntegrationID: uuid.NewString(), Model: "m"}, nil),
		http.StatusPaymentRequired, api.CodePlanPreviewTesterNotAllowed)
}

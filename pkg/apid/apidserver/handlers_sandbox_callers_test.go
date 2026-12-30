package apidserver_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223130000 §1 — an app takes no sandbox calls until it lists the
// environment, and a PATCH that leaves the field out keeps the list.
func TestSandboxCallerEnvironmentsCreateAndPatch(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	list := func(names ...string) *[]string { return &names }
	expect := func(step string, want ...string) {
		t.Helper()
		rec := e.Do(t, http.MethodGet, "/v1/apps/orders", nil, nil)
		var got api.AppResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", step, rec.Code, rec.Body)
		}
		if !slices.Equal(got.SandboxCallerEnvironments, want) {
			t.Fatalf("%s: %v, want %v", step, got.SandboxCallerEnvironments, want)
		}
		if len(want) == 0 && strings.Contains(rec.Body.String(), "sandbox_caller_environments") {
			t.Fatalf("%s: an empty list is shown", step)
		}
	}
	patch := func(req api.UpdateAppRequest, want int) {
		t.Helper()
		if rec := e.Do(t, http.MethodPatch, "/v1/apps/orders", req, nil); rec.Code != want {
			t.Fatalf("patch: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "orders"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	expect("default")
	patch(api.UpdateAppRequest{SandboxCallerEnvironments: list("staging", "production", "staging")}, http.StatusOK)
	expect("set", "production", "staging")
	patch(api.UpdateAppRequest{}, http.StatusOK)
	expect("left out", "production", "staging")
	patch(api.UpdateAppRequest{SandboxCallerEnvironments: list("sandbox")}, http.StatusBadRequest)
	expect("refused", "production", "staging")
	patch(api.UpdateAppRequest{SandboxCallerEnvironments: &[]string{}}, http.StatusOK)
	expect("cleared")
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "orders-two", SandboxCallerEnvironments: list("production")}, nil); rec.Code != http.StatusCreated ||
		!strings.Contains(rec.Body.String(), `"sandbox_caller_environments":["production"]`) {
		t.Fatalf("create with a list: %d %s", rec.Code, rec.Body)
	}
}

// adr: 20261225075804 §1, §2 — the lists for tenants' sessions and for sessions
// the app connects to are set, kept and cleared on their own.
func TestSandboxTenantCallerAndTargetEnvironments(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	list := func(names ...string) *[]string { return &names }
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "orders", TenantSandboxCallerEnvironments: list("production")}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct {
		req                       api.UpdateAppRequest
		status                    int
		callers, tenants, targets []string
	}{
		{api.UpdateAppRequest{}, http.StatusOK, nil, []string{"production"}, nil},
		{api.UpdateAppRequest{SandboxTargetEnvironments: list("staging", "production")}, http.StatusOK, nil, []string{"production"}, []string{"production", "staging"}},
		{api.UpdateAppRequest{SandboxCallerEnvironments: list("staging"), TenantSandboxCallerEnvironments: &[]string{}}, http.StatusOK, []string{"staging"}, nil, []string{"production", "staging"}},
		{api.UpdateAppRequest{SandboxTargetEnvironments: list("Not Valid")}, http.StatusBadRequest, []string{"staging"}, nil, []string{"production", "staging"}},
		{api.UpdateAppRequest{SandboxTargetEnvironments: &[]string{}}, http.StatusOK, []string{"staging"}, nil, nil},
	} {
		if rec := e.Do(t, http.MethodPatch, "/v1/apps/orders", tc.req, nil); rec.Code != tc.status {
			t.Fatalf("patch: %d %s", rec.Code, rec.Body)
		}
		rec := e.Do(t, http.MethodGet, "/v1/apps/orders", nil, nil)
		var got api.AppResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.SandboxCallerEnvironments, tc.callers) || !slices.Equal(got.TenantSandboxCallerEnvironments, tc.tenants) || !slices.Equal(got.SandboxTargetEnvironments, tc.targets) {
			t.Fatalf("after %+v: %s", tc.req, rec.Body)
		}
	}
}

// adr: 20261230130000 §1 — an app takes no agent's calls until it lists the
// environment for them; the lists for sandbox sessions are others.
func TestAgentCallerEnvironments(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	list := func(names ...string) *[]string { return &names }
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "orders", AgentCallerEnvironments: list("production")}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct {
		req    api.UpdateAppRequest
		status int
		want   []string
	}{
		{api.UpdateAppRequest{SandboxCallerEnvironments: list("staging")}, http.StatusOK, []string{"production"}},
		{api.UpdateAppRequest{AgentCallerEnvironments: list("staging", "production", "staging")}, http.StatusOK, []string{"production", "staging"}},
		{api.UpdateAppRequest{AgentCallerEnvironments: list("Not Valid")}, http.StatusBadRequest, []string{"production", "staging"}},
		{api.UpdateAppRequest{AgentCallerEnvironments: &[]string{}}, http.StatusOK, nil},
	} {
		if rec := e.Do(t, http.MethodPatch, "/v1/apps/orders", tc.req, nil); rec.Code != tc.status {
			t.Fatalf("patch: %d %s", rec.Code, rec.Body)
		}
		rec := e.Do(t, http.MethodGet, "/v1/apps/orders", nil, nil)
		var got api.AppResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.AgentCallerEnvironments, tc.want) || !slices.Equal(got.SandboxCallerEnvironments, []string{"staging"}) {
			t.Fatalf("after %+v: %s", tc.req, rec.Body)
		}
	}
}

// The list is the whole app's. A PATCH for one environment refuses it instead
// of saving a list the gateway never reads, and that environment's own
// settings keep showing the app's current list.
func TestSandboxCallerEnvironmentsAreTheWholeApps(t *testing.T) {
	srv, store, account, project, app := apidserver.NewProjectLifecycleFixture(t)
	ram, concurrency := 256, 2
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{RAMMB: &ram, MaxConcurrency: &concurrency}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(t.Context(), state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	patch := func(query, body string, want int) string {
		t.Helper()
		req, rec := apidserver.ProjectRequest(http.MethodPatch, "/v1/apps/"+app.Slug+query, app.Slug, []byte(body))
		srv.UpdateApp(rec, req, account)
		if rec.Code != want {
			t.Fatalf("patch %s %s: %d %s", query, body, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if body := patch("?environment=staging", `{"sandbox_caller_environments":["staging"]}`, http.StatusBadRequest); !strings.Contains(body, "whole app") {
		t.Fatalf("refusal does not say why: %s", body)
	}
	patch("?environment=staging", `{"ram_mb":512}`, http.StatusOK)
	patch("", `{"sandbox_caller_environments":["staging"]}`, http.StatusOK)
	req, rec := apidserver.ProjectRequest(http.MethodGet, "/v1/apps/"+app.Slug+"?environment=staging", app.Slug, nil)
	srv.GetApp(rec, req, account)
	if !strings.Contains(rec.Body.String(), `"sandbox_caller_environments":["staging"]`) {
		t.Fatalf("the environment does not show the app's list: %d %s", rec.Code, rec.Body)
	}
}

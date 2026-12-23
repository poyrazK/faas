package apidserver_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// adr: 20261223130000 §1 — an app takes no sandbox calls until it lists the
// environment, and a PATCH that leaves the field out keeps the list.
func TestSandboxCallerEnvironmentsCreateAndPatch(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	list := func(names ...string) *[]string { return &names }
	expect := func(step string, want ...string) {
		t.Helper()
		rec := e.Do(t, http.MethodGet, "/v1/apps/billing", nil, nil)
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
		if rec := e.Do(t, http.MethodPatch, "/v1/apps/billing", req, nil); rec.Code != want {
			t.Fatalf("patch: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "billing"}, nil); rec.Code != http.StatusCreated {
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
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "billing-two", SandboxCallerEnvironments: list("production")}, nil); rec.Code != http.StatusCreated ||
		!strings.Contains(rec.Body.String(), `"sandbox_caller_environments":["production"]`) {
		t.Fatalf("create with a list: %d %s", rec.Code, rec.Body)
	}
}

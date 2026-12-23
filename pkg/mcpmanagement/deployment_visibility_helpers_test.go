package mcpmanagement

import (
	"errors"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Consent refusals and vanished apps hide a row; check failures still fail.
func TestDeploymentAccessDenied(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{invalid("app_access_denied", "x"), true},
		{invalid("environment_access_denied", "x"), true},
		{&api.APIError{Problem: *api.NewProblem(http.StatusNotFound, "not_found", "Not found", "")}, true},
		{&api.APIError{Problem: *api.NewProblem(http.StatusServiceUnavailable, "capacity", "Busy", "")}, false},
		{invalid("invalid_response", "x"), false},
		{errors.New("dial tcp: refused"), false},
	} {
		if got := deploymentAccessDenied(tc.err); got != tc.want {
			t.Errorf("%v: got %v, want %v", tc.err, got, tc.want)
		}
	}
}

// A rollout changes status and traffic between two reads; identity must not.
func TestSameDeploymentIdentityIgnoresRolloutFields(t *testing.T) {
	a := api.DeploymentResponse{ID: "d1", AppID: "a", CreatedAt: "2026-12-01T12:00:00Z", Status: "building"}
	b := a
	b.Status = "live"
	if !sameDeploymentIdentity(a, b) {
		t.Fatal("status change broke identity")
	}
	b.CreatedAt = "2026-12-01T12:00:01Z"
	if sameDeploymentIdentity(a, b) {
		t.Fatal("shifted row kept identity")
	}
}

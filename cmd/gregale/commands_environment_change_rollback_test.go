package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A rollback held in a protected environment (ADR-20261205155648 slice 2)
// says it waits and how it is decided; approving it runs the rollback.
func TestHeldRollbackWaitsAndApprovalRunsIt(t *testing.T) {
	held := api.EnvironmentChange{ID: "chg-1", Project: "shop", Environment: "production", Kind: "rollback", App: "shop-api",
		RollbackTo: "dep-1", State: api.EnvironmentChangePending, RequestedBy: "dev", ExpiresAt: time.Now().Add(time.Hour)}
	var rollbacks []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop-api/rollback":
			var req api.RollbackRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			target := ""
			if req.TargetDeploymentID != nil {
				target = *req.TargetDeploymentID
			}
			rollbacks = append(rollbacks, target)
			w.WriteHeader(http.StatusAccepted)
			if len(rollbacks) == 1 {
				_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "dep-1", Status: "superseded", HeldChange: &held})
				return
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "dep-1", Status: "live"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/shop/environments/production/changes/chg-1/approve":
			approved := held
			approved.State = api.EnvironmentChangeApproved
			_ = json.NewEncoder(w).Encode(api.DecideEnvironmentChangeResponse{Change: approved})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_held_rollback_fixture")
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	exit, out, stderr := runCLI(t, "--non-interactive", "rollback", "shop-api", "--to", "dep-1")
	if all := out + stderr; exit != 0 || !strings.Contains(all, "waits for approval") || !strings.Contains(all, "gregale environment change approve shop production chg-1") {
		t.Fatalf("held rollback = exit %d\n%s\n%s", exit, out, stderr)
	}
	exit, out, stderr = runCLI(t, "--non-interactive", "environment", "change", "approve", "shop", "production", "chg-1")
	if exit != 0 || !strings.Contains(out+stderr, "Rolling shop-api back to dep-1") {
		t.Fatalf("approve = exit %d\n%s\n%s", exit, out, stderr)
	}
	if len(rollbacks) != 2 || rollbacks[1] != "dep-1" {
		t.Fatalf("rollbacks sent = %v, want the approval to run the rollback to dep-1", rollbacks)
	}
}

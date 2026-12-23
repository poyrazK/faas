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

// A rollback held in a protected environment (ADR-20261205155648 slice 2,
// amendment 6) fails with the held change and how it is decided; approving
// it does not run it, the requester repeats it.
func TestHeldRollbackWaitsAndRequesterRepeatsIt(t *testing.T) {
	held := api.EnvironmentChange{ID: "chg-1", Project: "shop", Environment: "production", Kind: "rollback", App: "shop-api",
		RollbackTo: "dep-1", State: api.EnvironmentChangePending, RequestedBy: "dev", ExpiresAt: time.Now().Add(time.Hour)}
	var rollbacks int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop-api/rollback":
			rollbacks++
			api.WriteProblem(w, api.ErrEnvironmentChangeApprovalRequired(held, "/v1/projects/shop/environments/production/changes/chg-1"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/shop/environments/production/changes/chg-1/approve":
			approved := held
			approved.State = api.EnvironmentChangeApproved
			w.Header().Set("Content-Type", "application/json")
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
	if all := out + stderr; exit == 0 || !strings.Contains(all, "waits for approval") || !strings.Contains(all, "gregale environment change approve shop production chg-1") {
		t.Fatalf("held rollback = exit %d, want a failure naming the approval\n%s\n%s", exit, out, stderr)
	}
	exit, out, stderr = runCLI(t, "--non-interactive", "environment", "change", "approve", "shop", "production", "chg-1")
	if exit != 0 || !strings.Contains(out+stderr, "applies when dev repeats") {
		t.Fatalf("approve = exit %d\n%s\n%s", exit, out, stderr)
	}
	if rollbacks != 1 {
		t.Fatalf("rollbacks sent = %d, want approving not to run the rollback", rollbacks)
	}
}

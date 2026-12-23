package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestCheckedRollbackAutoUndoCLI(t *testing.T) {
	id, undo := uuid.NewString(), uuid.NewString()
	now := time.Now().UTC()
	op := api.RollbackOperation{ID: id, AppID: "app", Scope: "default", TargetDeploymentID: checkTargetID, CurrentDeploymentID: checkCurrentID,
		Status: "preparing", CreatedAt: now, UpdatedAt: now, UndoOnHealthFailure: true, VerificationPaths: []string{"/ready"},
		Verification: &api.DatabaseSwitchVerification{Policy: api.DefaultDatabaseSwitchHealthPolicy()}}
	polls, posts := 0, 0
	outcome := "started"
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := json.NewEncoder(w).Encode
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = write(api.AppResponse{ID: "app", Slug: "shop"})
		case "POST /v1/apps/shop/rollback":
			posts++
			var req api.RollbackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Verify || !req.UndoOnHealthFailure || req.HealthPolicy == nil || *req.HealthPolicy != op.Verification.Policy || req.TargetDeploymentID == nil || *req.TargetDeploymentID != checkTargetID || req.ExpectedCurrentDeploymentID == nil || *req.ExpectedCurrentDeploymentID != checkCurrentID {
				t.Errorf("request %+v", req)
			}
			receipt := op
			if outcome == "legacy" {
				receipt.UndoOnHealthFailure = false
			}
			_ = write(api.DeploymentResponse{ID: checkTargetID, AppID: "app", Scope: "default", RollbackOperation: &receipt})
		case "GET /v1/apps/shop/rollbacks/" + id:
			polls++
			got := op
			got.Status, got.AuditID, got.CompletedAt = "complete", "42", &now
			got.Verification = &api.DatabaseSwitchVerification{Policy: op.Verification.Policy, Current: &api.DatabaseSwitchVerificationRun{ID: id, StartedAt: now, Status: "failed", Code: "health_http_error", FinishedAt: &now}}
			got.AutoUndoStatus = outcome
			switch {
			case polls == 1:
				got.AutoUndoStatus = "pending"
			case outcome == "started":
				got.UndoOperationID = undo
			case outcome == "blocked":
				got.AutoUndoCode = "auto_undo_failure_not_reproduced"
			}
			_ = write(got)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		}
	})
	run := func(ok bool, want string, args ...string) {
		t.Helper()
		code, out, stderr := runSwitchCLI(t, serve, append([]string{"rollback"}, args...)...)
		if (code == 0) != ok || !strings.Contains(out+stderr, want) {
			t.Fatalf("%v exit %d: %s %s", args, code, out, stderr)
		}
	}
	run(false, "requires --verify", "shop", "--undo-on-health-failure", "--last-healthy")
	run(false, "--verify", "shop", "--verify", "--undo-on-health-failure", "--restore-databases", "--to", "v3")
	flags := []string{"shop", "--to", checkTargetID, "--expected-current", checkCurrentID, "--verify", "--undo-on-health-failure", "--wait", "--poll-interval", "1ms", "--timeout", "3s"}
	follow := "gregale rollback status shop --operation " + undo + " --wait"
	run(false, follow, flags...)
	if polls != 2 || posts != 1 {
		t.Fatalf("polls %d submissions %d", polls, posts)
	}
	run(true, follow, "diagnose", "shop", "--operation", id)
	run(false, "already accepted", "verify", "shop", "--operation", id)
	outcome = "blocked"
	run(false, "auto_undo_failure_not_reproduced", "status", "shop", "--operation", id, "--json")
	outcome = "legacy"
	run(false, "did not confirm the automatic undo setting", flags...)
	if posts != 2 {
		t.Fatalf("unexpected resubmission %d", posts)
	}
}

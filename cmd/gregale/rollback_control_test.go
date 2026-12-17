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

func TestCheckedRollbackControlCLI(t *testing.T) {
	now := time.Now().UTC()
	deadline := now.Add(5 * time.Minute)
	op := api.RollbackOperation{ID: uuid.NewString(), AppID: "app", Scope: "default", CurrentDeploymentID: checkCurrentID, TargetDeploymentID: checkTargetID, Status: "preparing", CreatedAt: now, UpdatedAt: now, CutoverDeadline: &deadline}
	actor := uuid.NewString()
	path := "/v1/apps/shop/rollbacks/" + op.ID
	writes := 0
	bad := false
	pendingRestore := false
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := json.NewEncoder(w).Encode
		result := op
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = write(api.AppResponse{ID: "app", Slug: "shop"})
		case "POST /v1/apps/shop/rollback":
			var req api.RollbackRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CutoverWithinSeconds == nil || *req.CutoverWithinSeconds != 300 {
				t.Errorf("deadline %+v %v", req, err)
			}
			writes++
			if bad {
				result.CutoverDeadline = nil
			}
			_ = write(api.DeploymentResponse{ID: op.TargetDeploymentID, AppID: op.AppID, Scope: op.Scope, RollbackOperation: &result})
		case "POST " + path + "/cancel":
			writes++
			result.Status, result.Code, result.CancelledBy, result.StoppedAt = "failed", api.CodeRollbackCancelled, actor, &now
			if pendingRestore {
				result.Status, result.Progressive = "blocked", true
				result.Stages = []api.RollbackStage{{TrafficPercent: 10}}
			}
			if bad {
				result.ID = uuid.NewString()
			}
			_ = write(result)
		case "GET " + path:
			result.Status, result.Code, result.StoppedAt = "failed", api.CodeRollbackCutoverExpired, &deadline
			_ = write(result)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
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
	run(false, "--cutover-within", "shop", "--cutover-within", "5m")
	run(false, "--cutover-within", "shop", "--last-healthy", "--cutover-within", "0s")
	run(false, "--cutover-within", "shop", "--last-healthy", "--cutover-within", "1500ms")
	run(false, "--cutover-within", "shop", "--restore-databases", "--cutover-within", "1m")
	run(false, "usage", "cancel", "shop", "--operation", "wrong")
	if writes != 0 {
		t.Fatalf("invalid flags wrote %d requests", writes)
	}
	run(true, "Cutover deadline", "--cutover-within", "5m", "shop", "--to", checkTargetID, "--expected-current", checkCurrentID)
	run(true, "Cancelled by "+actor, "cancel", "shop", "--operation", op.ID)
	run(true, "rollback_cancelled", "cancel", "shop", "--operation", op.ID, "--json")
	pendingRestore = true
	run(true, "Cancellation recorded", "cancel", "shop", "--operation", op.ID)
	pendingRestore = false
	run(false, "rollback_cutover_expired", "status", "shop", "--operation", op.ID, "--wait")
	bad = true
	run(false, "Invalid cancellation receipt", "cancel", "shop", "--operation", op.ID)
	run(false, "did not confirm", "shop", "--cutover-within=5m", "--to", checkTargetID, "--expected-current", checkCurrentID)
	if writes != 6 {
		t.Fatalf("unexpected writes %d", writes)
	}
}

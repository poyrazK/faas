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

func TestAppRollbackUndoCLI(t *testing.T) {
	now := time.Now().UTC()
	until := now.Add(time.Hour)
	source := api.RollbackOperation{ID: uuid.NewString(), AppID: "app", Scope: "default", Status: "complete", AuditID: "7", CompletedAt: &now, UndoUntil: &until, CurrentDeploymentID: checkCurrentID, TargetDeploymentID: checkTargetID}
	preview := api.AppRollbackUndoPreview{AppID: source.AppID, OperationID: source.ID, AuditID: source.AuditID, UndoUntil: &until, CurrentDeploymentID: checkTargetID, TargetDeploymentID: checkCurrentID, CurrentRevision: 41, TargetRevision: 44, Ready: true, LayerBytes: 123}
	undo := api.RollbackOperation{ID: uuid.NewString(), UndoOf: source.ID, AppID: "app", Scope: "default", Status: "ready", CurrentDeploymentID: checkTargetID, TargetDeploymentID: checkCurrentID, CreatedAt: now, UpdatedAt: now}
	writes := 0
	path := "/v1/apps/shop/rollbacks/" + source.ID
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := json.NewEncoder(w).Encode
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = write(api.AppResponse{ID: "app", Slug: "shop"})
		case "GET " + path:
			_ = write(source)
		case "GET " + path + "/undo/preview":
			_ = write(preview)
		case "POST " + path + "/undo":
			writes++
			var req api.AppRollbackUndoRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ExpectedAuditID != "7" || req.Verify != req.VerifyBeforeCutover {
				t.Errorf("undo request %+v", req)
			}
			op := undo
			if req.Verify {
				op.Verification = &api.DatabaseSwitchVerification{Policy: api.DefaultDatabaseSwitchHealthPolicy()}
				op.VerificationPaths = []string{"/ready"}
				op.PreCutoverHealth = &api.RollbackPreCutoverHealth{Status: "pending"}
			}
			_ = write(op)
		case "GET /v1/apps/shop/rollbacks/" + undo.ID:
			op := undo
			op.Status, op.CompletedAt, op.AuditID = "complete", &now, "8"
			_ = write(op)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	})
	run := func(ok bool, want string, args ...string) {
		t.Helper()
		code, out, stderr := runSwitchCLI(t, serve, append([]string{"rollback", "undo", "shop", "--operation", source.ID}, args...)...)
		if (code == 0) != ok || !strings.Contains(out+stderr, want) {
			t.Fatalf("%v exit %d: %s %s", args, code, out, stderr)
		}
	}
	run(true, "v44", "--dry-run")
	run(true, "\"ready\"", "--dry-run", "--json")
	run(false, "usage", "--verify-before-cutover")
	run(false, "usage", "--dry-run", "--wait")
	preview.Ready, preview.Blocker = false, "newer release"
	run(false, "newer release")
	preview.Ready, preview.Blocker = true, ""
	preview.TargetDeploymentID = checkTargetID
	run(false, "Invalid undo preview")
	preview.TargetDeploymentID = checkCurrentID
	if writes != 0 {
		t.Fatalf("unexpected mutations %d", writes)
	}
	run(true, "Undo of "+source.ID, "--wait", "--poll-interval", "1ms")
	run(true, undo.ID, "--verify", "--verify-before-cutover")
	undo.UndoOf = uuid.NewString()
	run(false, "Invalid undo receipt")
	if writes != 3 {
		t.Fatalf("writes %d", writes)
	}
}

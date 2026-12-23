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

func TestCodeRollbackHealthCLI(t *testing.T) {
	opID, retryID := uuid.NewString(), uuid.NewString()
	now := time.Now().UTC()
	policy := api.DatabaseSwitchHealthPolicy{TimeoutSeconds: 120, StabilizeSeconds: 60, ConsecutiveSuccesses: 5}
	paths := []string{"/ready"}
	base := api.RollbackOperation{ID: opID, AppID: "app", Scope: "default", TargetDeploymentID: checkTargetID, CurrentDeploymentID: checkCurrentID, Status: "preparing", CreatedAt: now, UpdatedAt: now, VerificationPaths: paths}
	first := api.DatabaseSwitchVerificationRun{ID: opID, StartedAt: now, Status: "checking"}
	failed := first
	failed.Status, failed.Code, failed.FinishedAt = "failed", "health_http_error", &now
	failed.Probes = []api.DatabaseSwitchProbe{{Path: "/ready", Status: api.PromotionServingFailed, ObservedDeploymentID: checkTargetID, CheckedAt: now, HTTPStatus: 503}}
	writes, checks := 0, 0
	outcome := "failed"
	before := false
	pending := false
	receipt := func(run api.DatabaseSwitchVerificationRun) api.RollbackOperation {
		op := base
		op.Status, op.AuditID, op.CompletedAt = "complete", "42", &now
		op.Verification = &api.DatabaseSwitchVerification{Policy: policy, Current: &run}
		if before && outcome != "missing" {
			op.PreCutoverHealth = &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &now, CheckedAt: &now, Probes: []api.DatabaseSwitchProbe{{Path: "/ready", Status: api.PromotionServingVerified, HTTPStatus: 204, ObservedDeploymentID: checkTargetID, CheckedAt: now}}}
			if outcome == "wrong_before" {
				op.PreCutoverHealth.Probes[0].ObservedDeploymentID = checkCurrentID
			}
			if outcome == "failed_before" {
				op.Status, op.AuditID, op.CompletedAt, op.Code = "failed", "", nil, "rollback_pre_cutover_http_error"
				op.PreCutoverHealth.Status = "failed"
				op.PreCutoverHealth.Probes[0].Status = api.PromotionServingFailed
				op.PreCutoverHealth.Probes[0].HTTPStatus = 503
				op.Verification.Current = nil
			}
		}
		if run.ID == retryID {
			op.Verification.History = []api.DatabaseSwitchVerificationRun{failed}
		}
		return op
	}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := json.NewEncoder(w).Encode
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = write(api.AppResponse{ID: "app", Slug: "shop"})
		case "GET /v1/apps/shop/rollbacks/targets":
			until := now.Add(time.Hour)
			_ = write(api.AppRollbackTargets{AppID: "app", CurrentDeploymentID: checkCurrentID, LastHealthyDeploymentID: checkTargetID, Targets: []api.AppRollbackTarget{{AppRollbackProtection: api.AppRollbackProtection{DeploymentID: checkTargetID, AutomaticUntil: &until}, Health: "healthy", Source: "promotion", ObservedAt: &now, Ready: true}}})
		case "POST /v1/apps/shop/rollback":
			var req api.RollbackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Verify || !req.LastHealthy || req.HealthPolicy == nil || *req.HealthPolicy != policy || req.TargetDeploymentID == nil || *req.TargetDeploymentID != checkTargetID {
				t.Errorf("request %+v", req)
			}
			writes++
			if req.VerifyBeforeCutover != before {
				t.Errorf("pre-cutover flag %v", req.VerifyBeforeCutover)
			}
			op := base
			if before && outcome != "missing" {
				op.PreCutoverHealth = &api.RollbackPreCutoverHealth{Status: "pending"}
			}
			if outcome != "legacy" {
				op.Verification = &api.DatabaseSwitchVerification{Policy: policy}
			}
			pending = true
			_ = write(api.DeploymentResponse{ID: checkTargetID, AppID: "app", Scope: "default", RollbackOperation: &op})
		case "POST /v1/apps/shop/rollbacks/" + opID + "/recheck":
			var req api.RollbackHealthRecheckRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ExpectedRunID != opID {
				t.Errorf("recheck %+v", req)
			}
			checks++
			outcome = "retry"
			run := first
			run.ID = retryID
			_ = write(receipt(run))
		case "GET /v1/apps/shop/rollbacks/" + opID:
			if pending {
				pending = false
				_ = write(receipt(first))
				return
			}
			if outcome == "failed" {
				_ = write(receipt(failed))
				return
			}
			run := first
			if outcome == "retry" {
				run.ID = retryID
			}
			finish := now.Add(time.Minute)
			run.Status, run.Rounds, run.Successes, run.StableSince, run.FinishedAt = "passed", 7, 5, &now, &finish
			run.Probes = []api.DatabaseSwitchProbe{{Path: "/ready", Status: api.PromotionServingVerified, HTTPStatus: 204, CheckedAt: finish, ObservedDeploymentID: checkTargetID}}
			if outcome == "wrong" {
				run.Probes[0].ObservedDeploymentID = checkCurrentID
			}
			_ = write(receipt(run))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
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
	flags := []string{"shop", "--last-healthy", "--verify", "--stabilize-for", "60s", "--consecutive-successes", "5", "--wait", "--poll-interval", "1ms"}
	run(false, "health_http_error", flags...)
	run(true, "HTTP 503", "diagnose", "shop", "--operation", opID)
	if writes != 1 || checks != 0 {
		t.Fatal("diagnosis changed traffic or started checks")
	}
	run(true, "Production health verified", "verify", "shop", "--operation", opID, "--poll-interval", "1ms")
	run(true, "history", "diagnose", "shop", "--operation", opID, "--json")
	if writes != 1 || checks != 1 {
		t.Fatalf("verification resubmitted a rollback %d %d", writes, checks)
	}
	outcome = "wrong"
	run(false, "unconfirmed", flags...)
	outcome = "legacy"
	run(false, "did not confirm verification", flags...)
	outcome = "passed"
	run(true, "Production health verified", flags...)
	run(false, "--verify", "shop", "--verify")
	run(false, "--verify", "shop", "--verify", "--restore-databases", "--to", "v41")
	run(false, "--verify", "shop", "--verify", "--to", "v41")
	run(false, "--verify-before-cutover", "shop", "--last-healthy", "--verify-before-cutover")
	before = true
	guarded := append(flags, "--verify-before-cutover")
	run(true, "Pre-cutover health  passed", guarded...)
	outcome = "failed_before"
	run(false, "stopped before switching traffic", guarded...)
	run(true, "HTTP 503", "diagnose", "shop", "--operation", opID)
	outcome = "missing"
	run(false, "did not confirm pre-cutover verification", guarded...)
	outcome = "wrong_before"
	run(false, "different rollback", guarded...)
}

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

func TestCheckedRollbackRecoveryCLI(t *testing.T) {
	sourceID, undoID := uuid.NewString(), uuid.NewString()
	start := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	policy := api.DefaultDatabaseSwitchHealthPolicy()
	receipt := func(id, target, current string, at time.Time, generation int64) api.RollbackOperation {
		created := at.Add(-time.Second)
		finish, deadline := at.Add(time.Minute), at.Add(6*time.Minute)
		end, checked := at.Add(2*time.Minute), at.Add(3*time.Minute)
		probe := api.DatabaseSwitchProbe{Path: "/ready", ObservedDeploymentID: target, HTTPStatus: 204, Status: api.PromotionServingVerified, CheckedAt: finish}
		run := &api.DatabaseSwitchVerificationRun{ID: id, Status: "passed", Rounds: 3, Successes: 3,
			StartedAt: at, StableSince: &at, FinishedAt: &finish, Probes: []api.DatabaseSwitchProbe{probe}}
		op := api.RollbackOperation{ID: id, Scope: "default", AppID: "app", TargetDeploymentID: target, CurrentDeploymentID: current,
			Status: "complete", CreatedAt: created, UpdatedAt: checked, CompletedAt: &at, AuditID: "audit-" + id,
			Verification: &api.DatabaseSwitchVerification{Policy: policy, Current: run}, VerificationPaths: []string{"/ready"},
			LiveTraffic: &api.RollbackLiveTraffic{Status: "passed", MonitorRevision: 2, RouteGeneration: generation,
				Deadline: &deadline, CheckedAt: &checked, ObserveAfter: &at, WindowStart: &at, WindowEnd: &end}}
		if id == undoID {
			probe.CheckedAt = created
			op.UndoOf = sourceID
			op.PreCutoverHealth = &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &created, CheckedAt: &created, Probes: []api.DatabaseSwitchProbe{probe}}
		} else {
			op.UndoOnLiveTrafficFailure = true
		}
		return op
	}

	for _, tc := range []struct {
		name, status string
		wantUndo     bool
	}{
		{"verified", "verified", true}, {"healthy", "not_needed", false},
		{"resume", "verified", true}, {"blocked", "blocked", false}, {"manual", "skipped", false},
		{"sparse", "insufficient_evidence", true}, {"breach", "failed", true},
		{"wrong_link", "unconfirmed", true}, {"wrong_target", "unconfirmed", true},
		{"policy_change", "unconfirmed", true}, {"same_generation", "unconfirmed", true},
		{"legacy", "unconfirmed", true}, {"recursive", "unconfirmed", true},
		{"timeout", "unconfirmed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts, sourceReads, undoReads := 0, 0, 0
			serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				write := json.NewEncoder(w).Encode
				op := receipt(sourceID, checkTargetID, checkCurrentID, start, 8)
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/apps/shop":
					_ = write(api.AppResponse{ID: "app", Slug: "shop"})
					return
				case "POST /v1/apps/shop/rollback":
					posts++
					op.Status, op.AuditID, op.CompletedAt, op.Verification.Current = "preparing", "", nil, nil
					op.LiveTraffic = &api.RollbackLiveTraffic{Status: "pending", MonitorRevision: 2}
					_ = write(api.DeploymentResponse{ID: checkTargetID, AppID: "app", Scope: "default", RollbackOperation: &op})
					return
				case "GET /v1/apps/shop/rollbacks/" + sourceID:
					sourceReads++
					if tc.name == "healthy" {
						break
					}
					op.LiveTraffic.Status, op.LiveTraffic.Reason = "failed", "5xx_budget_exceeded"
					run := op.Verification.Current
					run.Status, run.Code, run.FinishedAt = "failed", "live_traffic_violated", op.LiveTraffic.CheckedAt
					op.AutoUndoStatus, op.UndoOperationID = "started", undoID
					if sourceReads == 1 && tc.name != "resume" {
						op.AutoUndoStatus, op.UndoOperationID = "pending", ""
					} else if tc.name == "blocked" {
						op.AutoUndoStatus, op.UndoOperationID = "blocked", ""
					} else if tc.name == "manual" {
						op.AutoUndoStatus, op.AutoUndoCode = "skipped", "manual_undo_started"
					}
				case "GET /v1/apps/shop/rollbacks/" + undoID:
					undoReads++
					op = receipt(undoID, checkCurrentID, checkTargetID, start.Add(4*time.Minute), 9)
					if undoReads == 1 || tc.name == "timeout" {
						op.LiveTraffic.Status, op.LiveTraffic.CheckedAt = "checking", nil
						break
					}
					switch tc.name {
					case "sparse", "breach":
						op.LiveTraffic.Status = "failed"
						run := op.Verification.Current
						run.Status, run.Code = "failed", "live_traffic_timeout"
						op.LiveTraffic.Reason = "insufficient_traffic"
						if tc.name == "breach" {
							run.Code, op.LiveTraffic.Reason = "live_traffic_violated", "5xx_budget_exceeded"
						}
					case "wrong_link":
						op.UndoOf = uuid.NewString()
					case "wrong_target":
						op.TargetDeploymentID = checkTargetID
					case "policy_change":
						op.LiveTraffic.MonitorRevision++
					case "same_generation":
						op.LiveTraffic.RouteGeneration = 8
					case "legacy":
						op.LiveTraffic = nil
					case "recursive":
						op.UndoOnLiveTrafficFailure = true
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				_ = write(op)
			})
			args := []string{"rollback", "shop", "--to", checkTargetID, "--expected-current", checkCurrentID, "--verify", "--verify-live-traffic", "--undo-on-live-traffic-failure"}
			if tc.name == "resume" {
				args = []string{"release", "rollback", "status", "shop", "--operation", sourceID}
			}
			timeout := "5s"
			if tc.name == "timeout" {
				timeout = "1s"
			}
			args = append(args, "--wait-for-recovery", "--poll-interval", "10ms", "--timeout", timeout, "--json")
			code, out, stderr := runSwitchCLI(t, serve, args...)
			var result struct {
				Status   string                 `json:"recovery_status"`
				Rollback api.RollbackOperation  `json:"rollback"`
				Undo     *api.RollbackOperation `json:"undo"`
				MS       *int64                 `json:"recovery_ms"`
			}
			if json.Unmarshal([]byte(out), &result) != nil || result.Status != tc.status || result.Rollback.ID != sourceID ||
				(code == 0) != (tc.name == "healthy") || (undoReads > 0) != tc.wantUndo || posts != 1 && tc.name != "resume" || tc.name == "resume" && posts != 0 {
				t.Fatalf("exit %d, posts %d, undo reads %d: %s %s", code, posts, undoReads, out, stderr)
			}
			if tc.status == "verified" {
				if result.MS == nil || *result.MS != (4*time.Minute).Milliseconds() || result.Undo == nil || !result.Undo.VerifiedProduction() ||
					result.Rollback.Verification.Current.Code != "live_traffic_violated" || undoReads < 2 {
					t.Fatalf("lost recovery or original failure %s", out)
				}
			} else if result.MS != nil {
				t.Fatal("unverified recovery reported a duration")
			}
		})
	}
}

func TestCheckedRollbackRecoveryFlags(t *testing.T) {
	for _, flags := range [][]string{
		{"--verify", "--verify-live-traffic"}, {"--verify", "--undo-on-health-failure"},
		{"--verify", "--verify-live-traffic", "--undo-on-live-traffic-failure", "--no-wait"},
	} {
		args := append([]string{"rollback", "shop", "--last-healthy", "--wait-for-recovery"}, flags...)
		code, out, stderr := runSwitchCLI(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("invalid flags reached the server")
		}), args...)
		if code == 0 || !strings.Contains(out+stderr, "--wait-for-recovery") {
			t.Fatalf("%v exit %d: %s %s", args, code, out, stderr)
		}
	}
}

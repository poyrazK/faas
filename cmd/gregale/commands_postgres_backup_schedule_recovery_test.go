package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresBackupScheduleRecoveryWaitCLI(t *testing.T) {
	const org = "commerce"
	now := time.Now().UTC()
	operationID, archiveID, runID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	schedule := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: "shop", ProjectID: uuid.NewString(), Database: "orders", DatabaseID: uuid.NewString(),
		Scope: api.BackupScheduleImpactProjectScope, Status: "delivery_failed", ErrorCode: "export_unavailable", ScheduleRevision: uuid.NewString(),
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{{
			Environment: "production", EnvironmentID: uuid.NewString(),
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: uuid.NewString()}},
		}},
	}.RecoveryScope(org)
	environment := schedule.Environments[0]
	verified := api.BackupScheduleRecoveryReceipt{
		Status: api.BackupScheduleRecoveryVerified, OperationID: operationID, RefreshState: "passed", StartedAt: &now, FinishedAt: &now,
		ArchiveID: archiveID, VerificationRunID: runID,
	}
	pending := api.BackupScheduleRecoveryReceipt{
		Status: api.BackupScheduleRecoveryInProgress, OperationID: operationID, RefreshState: "delivering", StartedAt: &now,
	}
	failed := api.BackupScheduleRecoveryReceipt{
		Status: api.BackupScheduleRecoveryFailed, OperationID: operationID, RefreshState: "failed",
		StartedAt: &now, FinishedAt: &now, ErrorCode: "verification_failed",
	}
	bound := false
	ready := &api.BackupSchedulePromotionRecheck{Status: api.BackupSchedulePromotionReady, Environments: []api.BackupSchedulePromotionEnvironmentCheck{{
		Environment: environment.Environment, EnvironmentID: environment.EnvironmentID, Status: "not_applicable",
		ReasonCode: "environment_backup_check_no_bindings", ReviewedDatabaseBound: &bound,
		BackupCheck: &api.ProjectEnvironmentBackupCheckResponse{
			ProjectSlug: schedule.Project, ProjectID: schedule.ProjectID, Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
			EvaluatedAt: now, InventoryComplete: true, Status: "not_applicable", Code: "environment_backup_check_no_bindings",
			MaxAgeSeconds: 86400, MaxAgeSource: "policy", Policy: &api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
			Workloads: environment.Workloads, Databases: []api.ProjectEnvironmentBackupDatabase{},
		},
	}}}
	incomplete := &api.BackupSchedulePromotionRecheck{Status: api.BackupSchedulePromotionIncomplete, Environments: []api.BackupSchedulePromotionEnvironmentCheck{{
		Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
		Status: api.BackupSchedulePromotionIncomplete, ReasonCode: api.BackupSchedulePromotionPolicyDisabled,
	}}}
	unavailable := &api.BackupSchedulePromotionRecheck{Status: api.BackupSchedulePromotionIncomplete, Environments: []api.BackupSchedulePromotionEnvironmentCheck{{
		Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
		Status: api.BackupSchedulePromotionIncomplete, ReasonCode: api.BackupSchedulePromotionCheckUnavailable,
	}}}
	partialCheck := *ready.Environments[0].BackupCheck
	partialCheck.Status, partialCheck.Code = api.BackupSchedulePromotionIncomplete, api.BackupSchedulePromotionEvidenceIncomplete
	partialCheck.InventoryComplete, partialCheck.Workloads = false, []api.ProjectEnvironmentBackupWorkload{}
	partial := &api.BackupSchedulePromotionRecheck{Status: api.BackupSchedulePromotionIncomplete, Environments: []api.BackupSchedulePromotionEnvironmentCheck{{
		Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
		Status: partialCheck.Status, ReasonCode: partialCheck.Code, BackupCheck: &partialCheck,
	}}}
	swapped := verified
	swapped.OperationID = uuid.NewString()

	type read struct {
		receipt    api.BackupScheduleRecoveryReceipt
		recheck    *api.BackupSchedulePromotionRecheck
		stall      bool
		retryAfter string
	}
	for _, tc := range []struct {
		name, timeout, outcome string
		reads                  []read
		last                   api.BackupScheduleRecoveryReceipt
		gate                   string
		recheckReason          string
		exit                   int
		resumable              bool
	}{
		{name: "wait_then_recheck_with_transient_reads", timeout: "30s", outcome: "verified",
			reads: []read{
				{retryAfter: "1"}, {receipt: pending}, {retryAfter: "1"}, {receipt: verified},
				{recheck: ready, retryAfter: "1"}, {receipt: verified, recheck: ready},
			},
			last: verified, gate: api.BackupSchedulePromotionReady},
		{name: "retry_unavailable_promotion_evidence", timeout: "30s", outcome: "verified",
			reads: []read{{receipt: verified}, {receipt: verified, recheck: unavailable}, {receipt: verified, recheck: partial}, {receipt: verified, recheck: ready}},
			last:  verified, gate: api.BackupSchedulePromotionReady},
		{name: "unavailable_promotion_evidence_times_out", timeout: "1s", outcome: "timed_out",
			reads: []read{{receipt: verified}, {receipt: verified, recheck: unavailable}}, last: verified,
			gate: api.BackupSchedulePromotionIncomplete, recheckReason: api.BackupSchedulePromotionCheckUnavailable, exit: 3, resumable: true},
		{name: "incomplete_promotion", timeout: "15s", outcome: "promotion_blocked",
			reads: []read{{receipt: verified}, {receipt: verified, recheck: incomplete}},
			last:  verified, gate: api.BackupSchedulePromotionIncomplete, exit: 1},
		{name: "failed", timeout: "15s", outcome: "failed", reads: []read{{receipt: failed}}, last: failed, exit: 1},
		{name: "not_started", timeout: "15s", outcome: "not_started", exit: 1,
			reads: []read{{receipt: api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryNotStarted}}},
			last:  api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryNotStarted}},
		{name: "timeout_preserves_receipt", timeout: "1s", outcome: "timed_out",
			reads: []read{{receipt: pending}}, last: pending, exit: 3, resumable: true},
		{name: "timeout_during_recheck", timeout: "1s", outcome: "timed_out",
			reads: []read{{receipt: verified}, {recheck: ready, stall: true}}, last: verified, exit: 3, resumable: true},
		{name: "retry_after_exceeds_wait_deadline", timeout: "5s", outcome: "timed_out",
			reads: []read{{receipt: verified}, {recheck: ready, retryAfter: "60"}}, last: verified, exit: 3, resumable: true},
		{name: "reject_replaced_operation", timeout: "15s", outcome: "read_failed",
			reads: []read{{receipt: verified}, {receipt: swapped, recheck: ready}}, last: verified, exit: 1, resumable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var linked atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				idx := int(calls.Add(1)) - 1
				wantDB := schedule.Database
				if linked.Load() {
					wantDB = schedule.DatabaseID
				}
				expectedPath := strings.SplitN(schedule.RecoveryStatusCheck(org).APIPath, "?", 2)[0]
				if idx >= len(tc.reads) || r.Method != http.MethodGet || r.URL.Path != expectedPath || r.URL.Query().Get("database") != wantDB {
					t.Errorf("unexpected recovery wait request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				step := tc.reads[idx]
				if (r.URL.Query().Get("check_promotion") == "true") != (step.recheck != nil) {
					t.Errorf("promotion recheck ran in the wrong phase %s", r.URL)
				}
				if step.stall {
					<-r.Context().Done()
					return
				}
				if step.retryAfter != "" {
					w.Header().Set("Retry-After", step.retryAfter)
					api.WriteProblem(w, api.ErrCapacity("The backup schedule recovery receipt could not be read."))
					return
				}
				linked.Store(true)
				_ = json.NewEncoder(w).Encode(api.ProjectBackupScheduleRecoveryStatus{
					ProjectBackupScheduleRecoveryScope: schedule, Recovery: step.receipt,
					PromotionChecks: schedule.RecoveryPromotionChecks(org), PromotionRecheck: step.recheck,
				})
			}))
			t.Cleanup(server.Close)
			main.SetupConnectionProfiles(t)
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			previous := *main.OsStdout
			*main.OsStdout = &stdout
			t.Cleanup(func() { *main.OsStdout = previous })
			args := []string{"--org", org, "postgres", "backup-schedule-recovery", schedule.Database,
				"--project", schedule.Project, "--plan-id", schedule.PlanID, "--status", "--wait", "--check-promotion", "--timeout", tc.timeout, "--json"}
			if tc.resumable {
				args = append([]string{"--profile", "staging"}, args...)
			}
			if exit := main.Run(args); exit != tc.exit || int(calls.Load()) != len(tc.reads) {
				t.Fatalf("wait exit=%d calls=%d, want %d and %d reads; output=%s", exit, calls.Load(), tc.exit, len(tc.reads), &stdout)
			}
			var result struct {
				api.ProjectBackupScheduleRecoveryStatus
				Wait struct {
					Status            string   `json:"status"`
					ResumeCommandArgs []string `json:"resume_command_args"`
				} `json:"wait"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Wait.Status != tc.outcome ||
				result.PlanID != schedule.PlanID || result.Recovery.OperationID != tc.last.OperationID ||
				result.Recovery.Status != tc.last.Status || result.Recovery.ArchiveID != tc.last.ArchiveID ||
				result.Recovery.VerificationRunID != tc.last.VerificationRunID {
				t.Fatalf("wait lost its outcome or receipt: %s (%v)", &stdout, err)
			}
			gotGate := ""
			if result.PromotionRecheck != nil {
				gotGate = result.PromotionRecheck.Status
			}
			if gotGate != tc.gate {
				t.Fatalf("promotion gate=%q, want %q", gotGate, tc.gate)
			}
			if tc.recheckReason != "" && (result.PromotionRecheck == nil || len(result.PromotionRecheck.Environments) != 1 ||
				result.PromotionRecheck.Environments[0].ReasonCode != tc.recheckReason) {
				t.Fatalf("wait lost the latest promotion evidence: %s", &stdout)
			}
			var resume []string
			if tc.resumable {
				duration, _ := time.ParseDuration(tc.timeout)
				resume = append([]string{"gregale", "--profile", "staging"}, schedule.RecoveryStatusCheck(org).CommandArgs[1:]...)
				resume = append(resume, "--wait", "--timeout", duration.String(), "--check-promotion")
			}
			if !slices.Equal(result.Wait.ResumeCommandArgs, resume) {
				t.Fatalf("resume arguments=%v, want %v", result.Wait.ResumeCommandArgs, resume)
			}
		})
	}
}

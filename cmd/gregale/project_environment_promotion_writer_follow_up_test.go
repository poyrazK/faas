package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/internal/promotionstatus"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentWriterFollowUpCLI(t *testing.T) {
	const unavailable = "postgres_writer_evidence_unavailable"
	const catalogOutage = "postgres_schema_evidence_unavailable"
	const drift = "postgres_schema_drift"
	const replaced = "postgres_writer_promotion_snapshot_changed"
	const passed = "writer_cases_passed"
	const staleAdvice = "Wait for writer evidence and inspect the promotion again."
	evidence := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "checkout", PR: 42, Migration: "--org=alt/apps/checkout/migrations/042's fix.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	gate := api.ProjectPromotionPostgresWriterGate{
		Status: "passed", Code: passed, NextStep: "Continue promotion preflight.", Evidence: evidence,
		WriterRunID: "88888888-8888-4888-8888-888888888888",
		Source:      &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "source", ReleaseSetID: "source-set", CommitSHA: evidence.HeadSHA},
		Destination: &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "target", ReleaseSetID: "target-set", CommitSHA: evidence.BaseSHA},
		Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
			Name: "old-writer", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
		}}},
	}
	statusArgs := []string{"gregale", "environment", "status", "shop", "promo-1", "--to", "production"}
	checkArgs := []string{
		"gregale", "environment", "writer", "evidence", "shop", "--from", "staging", "--to", "production",
		"--app", "checkout", "--pr", "42", "--migration=" + evidence.Migration, "--check",
	}
	for _, tc := range []struct {
		name, phase, status, code string
		expired                   bool
		exit                      int
		action, detail            string
		followUp                  []string
		schemaCode                string
	}{
		{"temporary writer outage", "queued", "running", unavailable, false, 3, "poll_promotion", "temporarily unavailable", statusArgs, ""},
		{"elapsed writer queue before reconciliation", "queued", "running", unavailable, true, 3, "review_new_plan", "deadline elapsed", checkArgs, ""},
		{"durable queue timeout", "failed", "failed", unavailable, true, 1, "review_new_plan", "deadline elapsed", checkArgs, ""},
		{"replacement rehearsal", "conflicted", "failed", replaced, false, 1, "review_new_plan", "writer rehearsal changed", checkArgs, ""},
		{"dispatched successfully", "succeeded", "succeeded", passed, true, 0, "none", "", nil, ""},
		{"temporary schema outage", "queued", "running", "", false, 3, "poll_promotion", "waiting for PostgreSQL schema evidence", statusArgs, catalogOutage},
		{"elapsed schema queue before reconciliation", "queued", "running", "", true, 3, "review_new_plan", "deadline elapsed", nil, catalogOutage},
		{"schema drift with writer outage", "conflicted", "failed", unavailable, false, 1, "review_new_plan", "schema drifted", nil, drift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			out, errOut := main.CaptureSuiteTestOutput(t)
			now := time.Now().UTC()
			admittedAt, dispatchAt := now.Add(-2*time.Minute), now.Add(-time.Minute)
			admission := api.ProjectPromotionAdmission{QueuedAt: admittedAt, WaitDeadline: now.Add(time.Hour), Reason: "account_capacity"}
			if tc.expired {
				admission.WaitDeadline = now.Add(-time.Second)
			}
			dispatch := gate
			switch tc.code {
			case unavailable:
				dispatch = api.ProjectPromotionPostgresWriterGate{Status: "insufficient_evidence", Code: unavailable, Evidence: evidence, NextStep: staleAdvice}
			case replaced:
				dispatch = api.ProjectPromotionPostgresWriterGate{Status: "stale", Code: replaced, Evidence: evidence, NextStep: "Review the current releases."}
				admission.Reason = "intent_changed"
			case passed:
				admission.StartedAt, admission.Reason = &dispatchAt, "started"
			}
			if tc.phase == "failed" {
				admission.Reason = "queue_timeout"
			} else if tc.phase == "conflicted" {
				admission.Reason = "intent_changed"
			}
			status := api.ProjectEnvironmentPromotionStatusResponse{
				PromotionID: "promo-1", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: tc.status,
				Health: &api.ProjectPromotionHealth{Phase: tc.phase, Admission: &admission},
				WriterReceipt: &api.ProjectPromotionPostgresWriterReceipt{
					Admission: api.ProjectPromotionPostgresWriterObservation{CheckedAt: admittedAt, Verdict: gate},
					Dispatch:  &api.ProjectPromotionPostgresWriterObservation{CheckedAt: dispatchAt, Verdict: dispatch},
				},
			}
			if tc.phase == "queued" {
				status.Health.Message = "Waiting for promotion capacity; workload preparation and health verification have not started."
			} else if tc.phase == "failed" {
				status.Health.Message = "Promotion expired while waiting for capacity; no workloads were started."
				status.Error, status.VerificationError, status.VerificationStatus = status.Health.Message, status.Health.Message, "failed"
			}
			if tc.code == "" {
				status.WriterReceipt = nil
			}
			fingerprint := strings.Repeat("c", 64)
			if tc.schemaCode != "" {
				original := api.ProjectPromotionPostgresSchemaGate{Status: "match", Code: "postgres_schema_matches_baselines", ManifestSHA256: fingerprint}
				recheck := api.ProjectPromotionPostgresSchemaGate{Status: "unknown", Code: tc.schemaCode, ManifestSHA256: fingerprint, NextStep: staleAdvice}
				if tc.schemaCode == drift {
					recheck.Status = "drift"
				}
				status.SchemaReceipt = &api.ProjectPromotionPostgresSchemaReceipt{
					Admission: api.ProjectPromotionPostgresSchemaObservation{CheckedAt: admittedAt, Verdict: original},
					Dispatch:  &api.ProjectPromotionPostgresSchemaObservation{CheckedAt: dispatchAt, Verdict: recheck},
				}
			}
			const prefix = "/v1/projects/shop/environments/production"
			var submissions atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET " + prefix + "/promotions/promo-1":
					main.WriteJSONTest(w, status)
				case "GET " + prefix + "/promotion-preview":
					var selection api.ProjectPromotionPostgresWriterSelection
					if raw := r.URL.Query().Get("postgres_writer_selection"); raw != "" {
						if json.Unmarshal([]byte(raw), &selection) != nil || selection != evidence.Selection() {
							t.Errorf("unexpected writer selection %q", raw)
						}
					}
					main.WriteJSONTest(w, api.ProjectEnvironmentPromotionPreviewResponse{
						ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", CanPromote: true, PromotionToken: "token",
						PostgresWriter: &gate, FromReleaseSet: &api.ProjectReleaseSetResponse{ID: "source-set"},
						ToReleaseSet: &api.ProjectReleaseSetResponse{ID: "target-set"},
						Changes:      []api.ProjectEnvironmentPromotionChange{{WorkloadSlug: "checkout", SourceDeploymentID: "source", TargetDeploymentID: "target"}},
					})
				case "POST " + prefix + "/promote":
					submissions.Add(1)
					w.WriteHeader(http.StatusAccepted)
					main.WriteJSONTest(w, api.ProjectEnvironmentPromotionResponse{
						PromotionID: "promo-1", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: "running",
					})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "test-token")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())

			type gateResult struct {
				promotionstatus.GateSummary
				FollowUp struct {
					Args []string `json:"command_args"`
				} `json:"follow_up"`
			}
			type gateResults struct {
				Schema gateResult `json:"postgres_schema"`
				Writer gateResult `json:"postgres_writer"`
				Gate   string     `json:"postgres_next_gate"`
			}
			validFollowUp := func(result gateResults) bool {
				gate, summary, code := "writer", result.Writer, tc.code
				if tc.schemaCode != "" {
					gate, summary, code = "schema", result.Schema, tc.schemaCode
					if summary.ManifestSHA256 != fingerprint {
						return false
					}
				}
				if tc.action == "none" {
					gate = ""
				}
				if tc.schemaCode == drift && (result.Writer.Code != unavailable || result.Writer.NextAction != "none") {
					return false
				}
				return result.Gate == gate && summary.Phase == "dispatch" && summary.Code == code &&
					summary.NextAction == tc.action && slices.Equal(summary.FollowUp.Args, tc.followUp)
			}
			var statusResult struct {
				api.ProjectEnvironmentPromotionStatusResponse
				gateResults
			}
			if exit := main.Run(append(slices.Clone(statusArgs[1:]), "--json")); exit != 0 || json.Unmarshal(out.Bytes(), &statusResult) != nil ||
				statusResult.PromotionID != status.PromotionID || (statusResult.WriterReceipt != nil) != (tc.code != "") ||
				(statusResult.SchemaReceipt != nil) != (tc.schemaCode != "") || !validFollowUp(statusResult.gateResults) {
				t.Fatalf("status exit %d, output %s, stderr %s", exit, out, errOut)
			}
			out.Reset()
			errOut.Reset()
			if exit := main.Run(append(slices.Clone(statusArgs[1:]), "--json=false")); exit != 0 || strings.Contains(out.String(), staleAdvice) ||
				!strings.Contains(out.String(), tc.detail) || strings.Contains(strings.ToLower(out.String()), "waiting for promotion capacity") ||
				strings.Contains(out.String(), "expired while waiting for capacity") {
				t.Fatalf("human status exit %d, output %s, stderr %s", exit, out, errOut)
			}

			out.Reset()
			errOut.Reset()
			var waitResult struct {
				gateResults
				Promotion     api.ProjectEnvironmentPromotionStatusResponse `json:"promotion"`
				Succeeded     bool                                          `json:"succeeded"`
				TimedOut      bool                                          `json:"timed_out"`
				ResumeCommand string                                        `json:"resume_command"`
				NextAction    string                                        `json:"next_action"`
			}
			exit := main.Run([]string{"environment", "promote", "shop", "--from", "staging", "--to", "production", "--yes", "--wait", "--timeout", "1", "--json"})
			if exit != tc.exit || json.Unmarshal(out.Bytes(), &waitResult) != nil || waitResult.Promotion.PromotionID != status.PromotionID ||
				waitResult.Succeeded != (tc.exit == 0) || waitResult.TimedOut != (tc.exit == 3) ||
				!validFollowUp(waitResult.gateResults) ||
				(tc.schemaCode == drift && !strings.Contains(waitResult.NextAction, "schema drifted")) ||
				(waitResult.ResumeCommand != "") != (tc.action == "poll_promotion") || strings.Contains(waitResult.NextAction, staleAdvice) ||
				submissions.Load() != 1 {
				t.Fatalf("wait exit %d, output %s, stderr %s", exit, out, errOut)
			}
			if tc.code == replaced {
				out.Reset()
				errOut.Reset()
				var check struct {
					Manifest api.ProjectPromotionPostgresWriterEvidence `json:"manifest"`
					Path     string                                     `json:"path"`
				}
				review := append(slices.Clone(waitResult.Writer.FollowUp.Args[1:]), "--json")
				if exit := main.Run(review); exit != 0 || json.Unmarshal(out.Bytes(), &check) != nil ||
					check.Manifest != evidence || check.Path != "" || submissions.Load() != 1 {
					t.Fatalf("review exit %d, output %s, stderr %s", exit, out, errOut)
				}
			}
		})
	}
}

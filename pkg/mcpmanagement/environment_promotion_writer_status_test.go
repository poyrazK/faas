package mcpmanagement

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPromotionWriterStatusFollowUp(t *testing.T) {
	const unavailable = "postgres_writer_evidence_unavailable"
	const changed = "postgres_writer_promotion_snapshot_changed"
	for _, tc := range []struct {
		name, phase, dispatchCode string
		expired, releaseOnly      bool
		scope                     string
		detached                  bool
		action, followUp, detail  string
		schema                    string
	}{
		{
			name: "temporary evidence outage", phase: "queued", dispatchCode: unavailable, scope: api.ScopeManagedPostgresRead,
			action: "poll_promotion", followUp: environmentPromotionStatusTool, detail: "temporarily unavailable",
		},
		{
			name: "rehearsal replaced", phase: "conflicted", dispatchCode: changed, scope: api.ScopeManagedPostgresRead,
			action: "review_new_plan", followUp: postgresWriterEvidenceTool, detail: "writer rehearsal changed",
		},
		{
			name: "queue deadline elapsed before reconciliation", phase: "queued", dispatchCode: unavailable, expired: true, scope: api.ScopeManagedPostgresRead,
			action: "review_new_plan", followUp: postgresWriterEvidenceTool, detail: "deadline elapsed",
		},
		{
			name: "durable queue timeout", phase: "failed", dispatchCode: unavailable, expired: true, scope: api.ScopeManagedPostgresRead,
			action: "review_new_plan", followUp: postgresWriterEvidenceTool, detail: "deadline elapsed",
		},
		{
			name: "waiting for first dispatch check", phase: "queued", scope: api.ScopeManagedPostgresRead,
			action: "poll_promotion", followUp: environmentPromotionStatusTool, detail: "is queued",
		},
		{
			name: "queued inputs changed after a recorded outage", phase: "conflicted", dispatchCode: unavailable, scope: api.ScopeManagedPostgresRead,
			action: "review_new_plan", followUp: postgresWriterEvidenceTool, detail: "queued promotion inputs changed",
		},
		{
			name: "successful promotion remains a rollback candidate", phase: "succeeded", dispatchCode: "writer_cases_passed", expired: true, scope: api.ScopeManagedPostgresRead,
			action: "none", detail: "passed the dispatch recheck",
		},
		{
			name: "release toolset alone", phase: "conflicted", dispatchCode: "postgres_writer_destination_release_changed", releaseOnly: true,
			scope: api.ScopeManagedPostgresRead, action: "review_new_plan", detail: "destination release changed",
		},
		{name: "no postgres scope", phase: "queued", dispatchCode: unavailable},
		{name: "detached writer workload", phase: "queued", dispatchCode: unavailable, scope: api.ScopeManagedPostgresRead, detached: true},
		{name: "schema catalog outage without PostgreSQL read", phase: "queued", schema: "unknown"},
		{
			name: "schema review takes priority over writer outage", phase: "conflicted", dispatchCode: unavailable,
			scope: api.ScopeManagedPostgresRead, action: "none", detail: "Check the promotion status", schema: "drift",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newWriterPromotionFixture(t)
			now := time.Now().UTC()
			admittedAt, dispatchedAt := now.Add(-2*time.Minute), now.Add(-time.Minute)
			admission := &api.ProjectPromotionAdmission{
				QueuedAt: admittedAt, WaitDeadline: now.Add(time.Hour), Reason: "account_capacity",
			}
			if tc.expired {
				admission.WaitDeadline = now.Add(-time.Second)
			}
			switch tc.phase {
			case "failed":
				admission.Reason = "queue_timeout"
			case "conflicted":
				admission.Reason = "intent_changed"
			case "succeeded":
				admission.StartedAt = &dispatchedAt
				admission.Reason = "started"
			}
			gate := *f.gate
			if tc.detached {
				gate.Evidence.App = "former-worker"
			}
			receipt := &api.ProjectPromotionPostgresWriterReceipt{
				Admission: api.ProjectPromotionPostgresWriterObservation{CheckedAt: admittedAt, Verdict: gate},
			}
			wantPhase, wantVerdict, wantCode, wantCheckedAt := "admission", "passed", gate.Code, admittedAt
			if tc.dispatchCode != "" {
				dispatch := gate
				switch tc.dispatchCode {
				case unavailable:
					dispatch = api.ProjectPromotionPostgresWriterGate{
						Evidence: gate.Evidence, Status: "insufficient_evidence", Code: tc.dispatchCode,
						NextStep: "Wait for writer evidence and inspect the promotion again.",
					}
				case changed, "postgres_writer_destination_release_changed":
					dispatch = api.ProjectPromotionPostgresWriterGate{
						Evidence: gate.Evidence, Status: "stale", Code: tc.dispatchCode,
						NextStep: "Preview the current releases and review writer evidence before approving a new promotion.",
					}
				}
				receipt.Dispatch = &api.ProjectPromotionPostgresWriterObservation{CheckedAt: dispatchedAt, Verdict: dispatch}
				wantPhase, wantVerdict, wantCode, wantCheckedAt = "dispatch", dispatch.Status, dispatch.Code, dispatchedAt
			}
			promotionStatus := "running"
			switch tc.phase {
			case "failed", "conflicted":
				promotionStatus = "failed"
			case "succeeded":
				promotionStatus = "succeeded"
			}
			args := environmentPromotionArgs{Project: "shop", Environment: "production", PromotionID: "promotion-one"}
			const database = "db-private"
			fingerprint := strings.Repeat("e", 64)
			var schema *api.ProjectPromotionPostgresSchemaReceipt
			var schemaCode string
			if tc.schema != "" {
				rows := []api.ProjectPromotionPostgresSchemaRow{{DatabaseID: database, Status: tc.schema}}
				schemaCode = "postgres_schema_evidence_unavailable"
				if tc.schema == "drift" {
					schemaCode = "postgres_schema_drift"
				}
				schema = &api.ProjectPromotionPostgresSchemaReceipt{
					Admission: api.ProjectPromotionPostgresSchemaObservation{CheckedAt: admittedAt, Verdict: api.ProjectPromotionPostgresSchemaGate{
						ManifestSHA256: fingerprint, Status: "match", Code: "postgres_schema_matches_baselines", Databases: rows,
					}},
					Dispatch: &api.ProjectPromotionPostgresSchemaObservation{CheckedAt: dispatchedAt, Verdict: api.ProjectPromotionPostgresSchemaGate{
						ManifestSHA256: fingerprint, Status: tc.schema, Code: schemaCode, Databases: rows,
					}},
				}
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/projects/shop/environments/production/promotions/promotion-one":
					if r.Method != http.MethodGet {
						t.Errorf("unexpected status request %s %s", r.Method, r.URL)
					}
					_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentPromotionStatusResponse{
						PromotionID: args.PromotionID, ProjectSlug: args.Project, FromEnvironment: "staging", ToEnvironment: args.Environment,
						Status: promotionStatus, PromotionHash: f.hash, Health: &api.ProjectPromotionHealth{Phase: tc.phase, Admission: admission},
						WriterReceipt: receipt, SchemaReceipt: schema,
					})
				case "/v1/projects/shop/environments/production/promotion-preview":
					t.Error("status read unexpectedly checked live promotion evidence")
					w.WriteHeader(http.StatusInternalServerError)
				default:
					f.serve(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			opts := environmentTestOptions(srv, false)
			opts.AllowWrites = false
			opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, tc.scope}
			opts.Toolsets = []string{ToolsetRelease}
			if !tc.releaseOnly {
				opts.Toolsets = append(opts.Toolsets, ToolsetDiagnose)
			}
			cs, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			out := callTool(t, ctx, cs, environmentPromotionStatusTool, args, false)
			if tc.schema != "" {
				var summary environmentPromotionGateStatus
				err := json.Unmarshal(out["postgres_schema"], &summary)
				if err != nil || string(out["postgres_next_gate"]) != `"schema"` || summary.Phase != "dispatch" ||
					summary.Status != tc.schema || summary.Code != schemaCode || summary.ManifestSHA256 != fingerprint ||
					strings.Contains(string(out["postgres_schema"]), database) ||
					strings.Contains(string(out["schema_receipt"]), database) != (tc.scope != "") {
					t.Fatalf("unexpected schema summary %s or receipt %s (%v)", out["postgres_schema"], out["schema_receipt"], err)
				}
				if tc.schema == "drift" {
					if summary.NextAction != "review_new_plan" || summary.FollowUp != nil || !strings.Contains(summary.NextStep, "approved schema baseline") {
						t.Fatalf("unexpected schema review %s", out["postgres_schema"])
					}
				} else {
					if summary.NextAction != "poll_promotion" || summary.FollowUp == nil || summary.FollowUp.Tool != environmentPromotionStatusTool {
						t.Fatalf("unexpected schema retry %s", out["postgres_schema"])
					}
					exact, _ := summary.FollowUp.Arguments.(map[string]any)
					if !maps.Equal(exact, map[string]any{"project": args.Project, "environment": args.Environment, "promotion_id": args.PromotionID}) {
						t.Fatalf("unexpected schema poll arguments %v", exact)
					}
				}
			}
			if tc.action == "" {
				if out["postgres_writer"] != nil || out["writer_receipt"] != nil {
					t.Fatalf("writer evidence escaped consent: summary=%s receipt=%s", out["postgres_writer"], out["writer_receipt"])
				}
				return
			}
			var summary environmentPromotionGateStatus
			if err := json.Unmarshal(out["postgres_writer"], &summary); err != nil {
				t.Fatalf("decode writer summary %s: %v", out["postgres_writer"], err)
			}
			if summary.Phase != wantPhase || summary.Status != wantVerdict || summary.Code != wantCode ||
				!summary.CheckedAt.Equal(wantCheckedAt) || summary.WaitDeadline == nil || !summary.WaitDeadline.Equal(admission.WaitDeadline) ||
				summary.NextAction != tc.action || !strings.Contains(summary.NextStep, tc.detail) ||
				out["writer_receipt"] == nil || strings.Contains(string(out["postgres_writer"]), gate.WriterRunID) {
				t.Fatalf("unexpected writer summary %s", out["postgres_writer"])
			}
			if tc.phase == "succeeded" {
				plan := callTool(t, ctx, cs, "gregale_plan_environment_rollback", map[string]any{
					"project": args.Project, "environment": args.Environment, "promotion_id": args.PromotionID,
					"reason": "restore the previous production release",
				}, false)
				if environmentPlanID(t, plan) == "" {
					t.Fatal("rollback plan was not created for the writer-gated promotion")
				}
			}
			if tc.followUp == "" {
				if summary.FollowUp != nil {
					t.Fatalf("unexpected follow-up %s", out["postgres_writer"])
				}
				return
			}
			if summary.FollowUp == nil || summary.FollowUp.Tool != tc.followUp {
				t.Fatalf("unexpected follow-up %s", out["postgres_writer"])
			}
			wantArgs := any(args)
			if tc.followUp == postgresWriterEvidenceTool {
				wantArgs = postgresWriterEvidenceArgs{
					Project: "shop", FromEnvironment: "staging", ToEnvironment: "production",
					App: f.manifest.App, PR: f.manifest.PR, Migration: f.manifest.Migration,
				}
			}
			var want map[string]any
			raw, err := json.Marshal(wantArgs)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}
			actual, _ := summary.FollowUp.Arguments.(map[string]any)
			if !maps.Equal(actual, want) {
				t.Fatalf("follow-up arguments %v, want %v", actual, want)
			}
			if tc.followUp == environmentPromotionStatusTool {
				polled := callTool(t, ctx, cs, summary.FollowUp.Tool, actual, false)
				if string(polled["promotion_id"]) != string(out["promotion_id"]) {
					t.Fatalf("follow-up did not poll exact promotion: %s", polled["promotion_id"])
				}
			}
		})
	}
}

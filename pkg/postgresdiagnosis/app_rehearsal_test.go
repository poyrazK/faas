package postgresdiagnosis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAppRecoveryRehearsalPlanPinsCurrentServingInputs(t *testing.T) {
	const appID = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const bindingID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const servingID = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
	const candidateID = "5b19b323-33c8-4ca2-946f-9a298a0ed663"
	const projectID = "b52ac231-a2ab-420c-8a35-171c2acb1ad8"
	const environmentID = "9e833586-acf7-4e38-ba47-a8e4546f248b"
	const scope = "production"
	const point = "2026-12-13T10:00:00Z"
	const probeRunID = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
	req, err := ParseAppRehearsalRequest(point, "/api/recovery-proof", strings.Repeat("a", 64), "")
	if err != nil {
		t.Fatal(err)
	}
	target := IncidentTarget{App: "checkout", AppID: appID, Scope: scope, ProjectID: projectID, EnvironmentID: environmentID,
		Organization: "commerce", DatabaseID: databaseID}
	for _, tc := range []struct {
		name, status, code, execution  string
		changeBinding, extra, offPoint bool
		split, noCheck, latest         bool
		probeStatus                    int
		history, probeHistory          string
	}{
		{name: "ready", status: "ready", code: "rehearsal_preflight_ready", execution: "requires_approval"},
		{name: "hosted disabled", status: "ready", code: "rehearsal_preflight_ready", execution: "blocked"},
		{name: "host predates admission route", status: "ready", code: "rehearsal_preflight_ready", execution: "unknown"},
		{name: "missing HTTP expectation", status: "blocked", code: "http_check_required", noCheck: true},
		{name: "multiple runtime bindings", status: "blocked", code: "unsupported_binding", extra: true},
		{name: "split release", status: "blocked", code: "multiple_serving_releases", split: true},
		{name: "unavailable point", status: "blocked", code: "restore_point_unavailable", offPoint: true},
		{name: "binding disappeared", status: "unknown", code: "rehearsal_target_changed", changeBinding: true},
		{name: "latest pins confirmed point", status: "ready", code: "rehearsal_preflight_ready", execution: "requires_approval", latest: true},
		{name: "reuse previous probe with a fresh point", status: "ready", code: "rehearsal_preflight_ready", execution: "requires_approval", latest: true, probeStatus: http.StatusOK},
		{name: "ineligible probe blocks admission", status: "blocked", code: "rehearsal_probe_not_eligible", latest: true, probeStatus: http.StatusConflict},
		{name: "last passing older than the newest failed run", status: "ready", code: "rehearsal_preflight_ready", execution: "requires_approval", latest: true, probeHistory: "failed", probeStatus: http.StatusOK},
		{name: "no last passing probe", status: "blocked", code: "rehearsal_probe_missing", latest: true, probeHistory: "missing"},
		{name: "unavailable rehearsal history", status: "unknown", code: "rehearsal_probe_history_unavailable", latest: true, probeHistory: "unknown"},
		{name: "history from a replacement environment", status: "unknown", code: "rehearsal_probe_history_unavailable", latest: true, probeHistory: "replaced"},
		{name: "future completion time", status: "unknown", code: "rehearsal_probe_history_unavailable", latest: true, probeHistory: "future"},
		{name: "latest policy-only suggestion", status: "unknown", code: "restore_history_bounds_unverified", latest: true, history: "policy"},
		{name: "latest pins native candidate", status: "ready", code: "rehearsal_preflight_ready", execution: "requires_approval", latest: true, history: "native policy"},
		{name: "latest suggestion outside confirmed bounds", status: "unknown", code: "restore_window_unknown", latest: true, history: "outside range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var inventoryReads, restoreReads, admissionReads, probeReads, historyReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
				switch r.URL.Path {
				case "/v1/apps/checkout":
					encode(api.AppResponse{ID: appID, Slug: "checkout", Type: "app", WorkloadClass: "http", ProjectID: projectID})
				case "/v1/apps/checkout/release-review":
					if r.URL.Query().Get("environment") != scope {
						t.Errorf("wrong release scope %s", r.URL.RawQuery)
					}
					serving := []string{servingID}
					if tc.split {
						serving = append(serving, candidateID)
					}
					encode(api.AppReleaseReview{AppID: appID, Scope: scope, ProjectID: projectID, EnvironmentID: environmentID,
						ServingDeploymentIDs: serving, LatestDeploymentID: candidateID, ConfigurationHash: strings.Repeat("b", 64)})
				case "/v1/apps/checkout/resource-inventory":
					if r.URL.Query().Get("environment") != scope || r.URL.Query().Get("kind") != "databases" {
						t.Errorf("unexpected inventory query %s", r.URL.RawQuery)
					}
					items := []api.AppResourceInventoryItem{}
					if inventoryReads.Add(1) == 1 || !tc.changeBinding {
						binding := api.AppResourceInventoryBinding{ID: bindingID, DatabaseID: databaseID, AppID: appID, Scope: scope,
							Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"}
						items = append(items, api.AppResourceInventoryItem{ID: databaseID, AppID: appID, Scope: scope, Binding: &binding})
						second := binding
						second.ID, second.Access, second.EnvironmentKey = projectID, "migration", "MIGRATION_URL"
						if tc.extra {
							second.Access = "read_only"
						}
						items = append(items, api.AppResourceInventoryItem{ID: databaseID, AppID: appID, Scope: scope, Binding: &second})
					}
					encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: scope, ProjectID: projectID,
						EnvironmentID: environmentID, Kind: "databases", Total: int64(len(items)), Items: items})
				case "/v1/orgs/commerce/postgres/databases/" + databaseID + "/restore-drill-runs/plan":
					restoreReads.Add(1)
					if query := r.URL.Query(); query.Get("app_rehearsal") != "true" ||
						tc.latest && query.Has("point_in_time") || !tc.latest && query.Get("point_in_time") != point {
						t.Errorf("wrong restore point query %s", r.URL.RawQuery)
					}
					result := api.ManagedPostgresRestoreDrillPlan{SourceDatabaseID: databaseID, EvaluatedAt: req.PointInTime.Add(time.Hour),
						PointInTime: &req.PointInTime, Status: "ready", Code: "rehearsal_restore_ready", NextAction: "review_rehearsal_plan",
						CopyTTLSeconds: 7200, Billing: "standard_branch_usage",
						BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 2, Used: 1, Available: 1}}
					if tc.latest {
						result.RestoreReadiness = &api.ManagedPostgresRestoreReadiness{Status: "available", Code: "restore_window_available",
							Range: &api.ManagedPostgresRestoreRange{Earliest: req.PointInTime.Add(-time.Hour).Format(time.RFC3339Nano),
								Latest: req.PointInTime.Add(time.Minute).Format(time.RFC3339Nano)}}
					}
					switch tc.history {
					case "policy":
						result.Status, result.Code, result.NextAction = "unknown", "restore_history_bounds_unverified", "verify_restore_point"
						result.RestoreReadiness.Status, result.RestoreReadiness.Code, result.RestoreReadiness.Range = "unknown", result.Code, nil
						result.CommandArgs = nil
					case "native policy":
						result.Code = api.RestoreRehearsalPolicyCandidate
						result.RestoreReadiness.Status, result.RestoreReadiness.Code, result.RestoreReadiness.Range = "unknown", "restore_window_unknown", nil
						result.RestoreReadiness.ConfiguredWindowSeconds = int64((24 * time.Hour).Seconds())
					case "outside range":
						result.RestoreReadiness.Range.Latest = point
					}
					if tc.offPoint {
						result.Status, result.Code, result.NextAction = "blocked", "restore_drill_point_outside_window", "choose_restore_point"
						result.CommandArgs = nil
					}
					encode(result)
				case "/v1/apps/checkout/postgres/app-recovery-rehearsals/check":
					historyReads.Add(1)
					q := r.URL.Query()
					if q.Get("database_id") != databaseID || q.Get("scope") != scope || q.Get("max_age") != "24h0m0s" {
						t.Errorf("history read used the wrong target: %s", r.URL)
					}
					check := api.PostgresAppRehearsalCheck{
						App: target.App, AppID: appID, Scope: scope, ProjectID: projectID, EnvironmentID: environmentID,
						SourceDatabaseID: databaseID, EvaluatedAt: req.PointInTime, MaxAgeSeconds: (24 * time.Hour).Seconds(),
						Status: "missing", Code: "rehearsal_evidence_missing", Detail: "No rehearsals.", NextAction: "plan_rehearsal",
					}
					switch tc.probeHistory {
					case "unknown":
						check.Status, check.Code, check.NextAction = "unknown", "rehearsal_evidence_unavailable", "retry_rehearsal_check"
					case "failed", "replaced", "future":
						if tc.probeHistory == "replaced" {
							check.EnvironmentID = "40b650fc-c6df-4d96-b029-bb5fb9ca09da"
						}
						finished, matched := req.PointInTime.Add(-3*24*time.Hour), true
						if tc.probeHistory == "future" {
							finished = req.PointInTime.Add(time.Hour)
						}
						check.Status, check.Code, check.NextAction = "failed", "rehearsal_evidence_failed", "inspect_rehearsal_status"
						check.LastSuccess = &api.PostgresAppRehearsal{
							ID: probeRunID, App: target.App, SourceDatabaseID: databaseID, Scope: scope,
							ProjectID: projectID, EnvironmentID: check.EnvironmentID,
							FinishedAt: &finished, Status: api.APISandboxRunPassed, HTTPStatus: http.StatusOK,
							BodyMatched: &matched, Cleanup: "complete",
						}
						newer := *check.LastSuccess
						newer.ID, newer.Status, newer.FinishedAt, newer.BodyMatched = candidateID, api.APISandboxRunFailed, nil, nil
						check.LatestAttempt = &newer
					}
					encode(check)
				case "/v1/apps/checkout/postgres/app-recovery-rehearsals/" + probeRunID + "/probe":
					probeReads.Add(1)
					query := r.URL.Query()
					if query.Get("database_id") != databaseID || query.Get("scope") != scope ||
						query.Get("project_id") != projectID || query.Get("environment_id") != environmentID ||
						query.Has("point_in_time") || query.Has("deployment_id") {
						t.Errorf("reusable probe read did not pin only the reviewed scope: %s", r.URL)
					}
					if tc.probeStatus == http.StatusConflict {
						api.WriteProblem(w, api.NewProblem(http.StatusConflict, "rehearsal_probe_not_eligible", "Ineligible probe", "Choose a completed passing rehearsal."))
						return
					}
					encode(api.PostgresAppRehearsalProbe{RunID: probeRunID, App: target.App, AppID: appID,
						Scope: scope, ProjectID: projectID, EnvironmentID: environmentID, SourceDatabaseID: databaseID,
						ProbePath: req.ProbePath, ExpectedSHA256: req.ExpectedBodySHA256})
				case "/v1/apps/checkout/postgres/app-recovery-rehearsals/preflight":
					admissionReads.Add(1)
					q := r.URL.Query()
					for key, want := range map[string]string{
						"scope": scope, "project_id": projectID, "environment_id": environmentID, "app_id": appID,
						"deployment_id": servingID, "configuration_hash": strings.Repeat("b", 64),
						"source_database_id": databaseID, "source_binding_id": bindingID, "environment_key": "DATABASE_URL",
						"point_in_time": point,
					} {
						if got := q.Get(key); got != want {
							t.Errorf("admission query %s = %q, want %q", key, got, want)
						}
					}
					if q.Has("probe_path") || q.Has("approved") {
						t.Error("admission read included an HTTP probe or approval")
					}
					if tc.execution == "unknown" {
						http.NotFound(w, r)
						return
					}
					admission := api.PostgresAppRehearsalAdmission{
						Status: "requires_approval", Code: "rehearsal_admission_ready", Detail: "Ready for review.",
						RuntimeConfigFingerprint: strings.Repeat("e", 64),
						NextAction:               "review_and_submit_rehearsal", CheckedAt: req.PointInTime.Add(time.Hour),
						AppCapacity: &api.PostgresAppRehearsalAppCapacity{Limit: 2, Used: 1, Available: 1},
					}
					if tc.execution == "blocked" {
						admission.Status, admission.Code, admission.Detail = "blocked", "rehearsal_hosted_disabled", "Hosted rehearsals are disabled."
						admission.NextAction, admission.AppCapacity = "check_hosted_rehearsal_availability", nil
						admission.RuntimeConfigFingerprint = ""
					}
					encode(admission)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			inputs := req
			if tc.latest {
				var parseErr error
				inputs, parseErr = ParseAppRehearsalRequest("latest", req.ProbePath, req.ExpectedBodySHA256, "")
				if parseErr != nil || !inputs.PointInTime.IsZero() {
					t.Fatalf("latest input = %+v (%v)", inputs, parseErr)
				}
			}
			if tc.noCheck {
				inputs.ProbePath, inputs.ExpectedBodySHA256 = "", ""
			}
			if tc.probeStatus != 0 || tc.probeHistory != "" {
				probeSource := probeRunID
				if tc.probeHistory != "" {
					probeSource = AppRehearsalProbeLastPassing
				}
				var parseErr error
				inputs, parseErr = ParseAppRehearsalRequest("latest", "", "", probeSource)
				if parseErr != nil {
					t.Fatal(parseErr)
				}
			}
			plan, err := ReadAppRehearsalPlan(t.Context(), api.NewClient(server.URL, "fixture"), target, inputs)
			execution := "unavailable"
			if tc.execution != "" {
				execution = tc.execution
			}
			if err != nil || plan.Status != tc.status || plan.Code != tc.code || plan.ExecutionStatus != execution {
				t.Fatalf("plan = %+v (%v), want %s %s", plan, err, tc.status, tc.code)
			}
			if tc.status == "ready" && (plan.ServingDeploymentID != servingID || plan.SourceBinding == nil ||
				plan.SourceBinding.ID != bindingID || plan.PlannedAccess != "read_only" || plan.BranchCapacity == nil ||
				plan.BranchCapacity.Available != 1 || plan.AppRehearsalRequest != req || inventoryReads.Load() != 2) {
				t.Fatalf("plan lost the exact serving release, restore point, or binding: %+v", plan)
			}
			if tc.status == "ready" {
				if admissionReads.Load() != 1 || plan.Admission == nil || plan.Admission.Status != execution ||
					plan.NextAction != plan.Admission.NextAction {
					t.Fatalf("plan lost the hosted admission verdict: %+v", plan)
				}
				if execution == "requires_approval" && (plan.Admission.AppCapacity == nil || plan.Admission.AppCapacity.Available != 1 ||
					plan.Admission.RuntimeConfigFingerprint != strings.Repeat("e", 64)) {
					t.Fatalf("ready admission lost the observed app capacity or runtime fingerprint: %+v", plan.Admission)
				}
				if execution == "unknown" && plan.Admission.Code != "rehearsal_admission_unverified" {
					t.Fatalf("older host looked eligible: %+v", plan.Admission)
				}
			} else if admissionReads.Load() != 0 {
				t.Fatal("unreviewed inputs reached hosted admission")
			}
			if (tc.split || tc.extra) && restoreReads.Load() != 0 {
				t.Fatal("an unsupported app reached the database restore plan")
			}
			if (historyReads.Load() == 1) != (tc.probeHistory != "") || historyReads.Load() > 1 {
				t.Fatalf("unexpected number of probe history reads: %d", historyReads.Load())
			}
			if (probeReads.Load() == 1) != (tc.probeStatus != 0) || probeReads.Load() > 1 {
				t.Fatalf("unexpected number of selected probe reads: %d", probeReads.Load())
			}
			if tc.noCheck || tc.probeHistory == "missing" {
				setup := plan.ProbeSetup
				if plan.NextAction != "configure_http_check" || setup == nil ||
					!slices.Equal(setup.CLIFlags, []string{"--path", "--expect-body-file"}) ||
					!slices.Equal(setup.MCPFields, []string{"probe_path", "expected_body_sha256"}) {
					t.Fatalf("missing probe lost the first-run action: %+v", plan)
				}
			} else if plan.ProbeSetup != nil {
				t.Fatalf("unexpected first-run hint for %s: %+v", plan.Code, plan.ProbeSetup)
			}
			if tc.probeStatus == http.StatusOK && plan.ProbeSourceRunID != probeRunID {
				t.Fatalf("plan lost its probe provenance: %+v", plan)
			}
			if tc.probeStatus == http.StatusConflict && (plan.ProbeSourceRunID != "" || plan.ProbePath != "") {
				t.Fatalf("plan exposed an ineligible probe: %+v", plan)
			}
			if tc.latest && tc.status != "ready" && tc.probeStatus == 0 && tc.probeHistory == "" {
				raw, err := json.Marshal(plan)
				if err != nil || !plan.PointInTime.IsZero() || strings.Contains(string(raw), `"point_in_time":`) {
					t.Fatalf("unconfirmed suggestion appeared in the rehearsal plan: %s (%v)", raw, err)
				}
				if tc.history == "policy" && plan.NextAction != "verify_restore_point" {
					t.Fatalf("provider blocker lost its follow-up: %+v", plan)
				}
			}
			if tc.changeBinding && (plan.ServingDeploymentID != "" || plan.SourceBinding != nil) {
				t.Fatal("the plan kept a release or binding after they could not be confirmed")
			}
		})
	}
}

func TestAppRehearsalRequestRequiresAnExactContentCheck(t *testing.T) {
	const point = "2026-12-13T10:00:00Z"
	digest := strings.Repeat("a", 64)
	for _, invalid := range []struct{ point, path, digest, run string }{
		{"", "/proof", digest, ""},
		{point, "//external.example/proof", digest, ""},
		{point, "/proof?token=abc", digest, ""},
		{point, "/proof", "", ""},
		{point, "/proof", strings.Repeat("g", 64), ""},
		{point, "", "", "bad-run"},
		{"latest", "/proof", digest, "bc055def-22ce-4fd0-9a7c-e76073d81aa5"},
		{"latest", "/proof", digest, AppRehearsalProbeLastPassing},
	} {
		if _, err := ParseAppRehearsalRequest(invalid.point, invalid.path, invalid.digest, invalid.run); err == nil {
			t.Fatal("accepted an invalid HTTP recovery check")
		}
	}
}

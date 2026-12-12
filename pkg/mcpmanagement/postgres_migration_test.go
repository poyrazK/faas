package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestPostgresMigrationStatusUsesSuppliedEvidence(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("inspecting the artifact called the backend: %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	args := postgresMigrationStatusArgs{RunID: "12345.2", BaseSHA: base, HeadSHA: head, Report: fmt.Sprintf(`{
		"schema_version":2,"run_id":"12345.2","base_sha":%q,"head_sha":%q,"status":"failed",
		"failed_step":"base_smoke","failed_log":"base-smoke.log","runtime_checks":{
		"base":{"status":"failed","log":"base-smoke.log"},"candidate":{"status":"passed","log":"candidate-smoke.log"}},"schema_diff":[]}`, base, head)}
	got := callTool(t, ctx, cs, getPostgresMigrationStatusTool, args, false)
	if string(got["failed_step"]) != `"base_smoke"` || !strings.Contains(string(got["runtime_checks"]), `"status":"passed"`) {
		t.Fatalf("unexpected runtime result: %v", got)
	}
	args.HeadSHA = strings.Repeat("c", 40)
	callTool(t, ctx, cs, getPostgresMigrationStatusTool, args, true)
}

func TestManagedPostgresMigrationRunReadsAppStatus(t *testing.T) {
	const id = "3226f622-5923-4b47-b5f6-b1a645274070"
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/"+id {
			t.Errorf("unexpected managed read: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PostgresMigrationRehearsal{RunID: id, BaseSHA: base, HeadSHA: head, Status: "failed", Step: "base_smoke"})
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	args := managedMigrationRunArgs{App: "orders", RunID: id, BaseSHA: base, HeadSHA: head}
	got := callTool(t, ctx, cs, getManagedPostgresMigrationRunTool, args, false)
	if string(got["step"]) != `"base_smoke"` {
		t.Fatalf("unexpected managed rehearsal: %v", got)
	}
	args.HeadSHA = strings.Repeat("c", 40)
	callTool(t, ctx, cs, getManagedPostgresMigrationRunTool, args, true)
}

func TestPostgresMigrationPullRequestTool(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	risk := api.PostgresMigrationLockRisk{
		Code: api.PostgresMigrationIndexBuildBlocksWrites, Path: "apps/orders/migrations/002.sql", Line: 2,
		NextAction: api.PostgresMigrationLockRiskAction(api.PostgresMigrationIndexBuildBlocksWrites),
	}
	probe := api.PostgresMigrationLockProbe{Outcome: api.PostgresMigrationContentionObserved,
		Path: risk.Path, Line: risk.Line, Schema: "public", Table: "orders",
		LockBudgetMS: api.PostgresMigrationLockBudgetMS, NextAction: risk.NextAction}
	traffic := api.PostgresMigrationTraffic{Outcome: api.PostgresMigrationTrafficNotMeasured,
		Code: "no_observed_overlap", Path: risk.Path, LockBudgetMS: api.PostgresMigrationTrafficLockBudgetMS,
		Baseline: &api.PostgresMigrationTrafficPhase{Read: &api.PostgresMigrationTrafficSample{Status: "completed"}},
	}
	setup := &api.PostgresMigrationTrafficSetup{Status: api.PostgresMigrationTrafficSetupEnabled, Code: "traffic_workload_enabled",
		Path: "apps/orders/.gregale/postgres-migration-traffic.json", Revision: "base",
		NextAction: api.PostgresMigrationTrafficSetupAction(api.PostgresMigrationTrafficSetupEnabled, "traffic_workload_enabled"),
		Measurement: &api.PostgresMigrationTrafficMeasurement{Status: traffic.Outcome, Code: traffic.Code,
			NextAction: api.PostgresMigrationTrafficMeasurementAction(traffic.Outcome, traffic.Code)},
	}
	budget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficSamplesMissing)
	setup.Coverage = api.PostgresMigrationTrafficAllFlagged
	coverage := &api.PostgresMigrationTrafficCoverage{Mode: setup.Coverage, ProbeLimit: api.MaxPostgresMigrationTrafficProbes,
		Files: []api.PostgresMigrationTrafficFile{{Path: risk.Path, Status: "unmeasured", Code: traffic.Code, Traffic: &traffic, Budget: &budget}}}
	smoke := &api.PostgresMigrationSmoke{Status: "passed"}
	run := &api.PostgresMigrationRehearsal{RunID: "3226f622-5923-4b47-b5f6-b1a645274070",
		BaseSHA: base, HeadSHA: head, Status: "passed", Step: "complete", BaseSmoke: smoke, HeadSmoke: smoke, TestedPostgresMajor: 16}
	writers := &api.PostgresMigrationWriterCompatibility{
		Status: "failed", Code: "writer_cases_failed", Path: "apps/orders/migrations/003.sql",
		FixturePath: "apps/orders/rehearsal/writers/003.json", RunID: postgresrehearsal.WriterRehearsalID(run.RunID), PostgresMajor: 16,
		Cases: []api.PostgresMigrationWriterCase{{
			PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
				Name: "legacy-writer", Status: "failed", Code: "writer_parity_mismatch", Check: "parity",
			},
			VerifyArgs: []string{"postgres", "migration", "suggest", "--base-ref", base, "--head-ref", head, "--writer-case", "legacy-writer"},
		}},
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/pull-requests/42" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PostgresMigrationPullRequest{
			App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "passed", AppRoot: "apps/orders",
			LockRisks: &[]api.PostgresMigrationLockRisk{risk}, LockProbe: &probe, Traffic: &traffic, TrafficSetup: setup, TrafficBudget: &budget,
			TrafficCoverage: coverage, Run: run, WriterCompatibility: writers,
		})
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	args := postgresMigrationPullRequestArgs{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head}
	got := callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	var risks []api.PostgresMigrationLockRisk
	if err := json.Unmarshal(got["lock_risks"], &risks); err != nil || len(risks) != 1 || risks[0] != risk ||
		string(got["status"]) != `"passed"` || got["run"] == nil {
		t.Fatalf("unexpected PR projection: %v", got)
	}
	var gotProbe api.PostgresMigrationLockProbe
	if err := json.Unmarshal(got["lock_probe"], &gotProbe); err != nil || gotProbe != probe {
		t.Fatalf("unexpected lock probe: %v (%v)", got["lock_probe"], err)
	}
	var gotTraffic api.PostgresMigrationTraffic
	if err := json.Unmarshal(got["traffic"], &gotTraffic); err != nil || gotTraffic.Outcome != traffic.Outcome ||
		gotTraffic.Code != traffic.Code || gotTraffic.During != nil || gotTraffic.Baseline == nil || gotTraffic.Baseline.Read == nil ||
		*gotTraffic.Baseline.Read != *traffic.Baseline.Read {
		t.Fatalf("unexpected workload measurement: %v (%v)", got["traffic"], err)
	}
	var gotSetup api.PostgresMigrationTrafficSetup
	if err := json.Unmarshal(got["traffic_setup"], &gotSetup); err != nil || gotSetup.Status != setup.Status ||
		gotSetup.Path != setup.Path || gotSetup.Measurement == nil || *gotSetup.Measurement != *setup.Measurement {
		t.Fatalf("unexpected traffic setup: %v (%v)", got["traffic_setup"], err)
	}
	var gotCoverage api.PostgresMigrationTrafficCoverage
	if err := json.Unmarshal(got["traffic_coverage"], &gotCoverage); err != nil || gotCoverage.Mode != coverage.Mode ||
		len(gotCoverage.Files) != 1 || gotCoverage.Files[0].Path != risk.Path || gotCoverage.Files[0].Budget == nil ||
		*gotCoverage.Files[0].Budget != budget {
		t.Fatalf("unexpected per-file traffic coverage: %v (%v)", got["traffic_coverage"], err)
	}
	var gotWriters api.PostgresMigrationWriterCompatibility
	if err := json.Unmarshal(got["writer_compatibility"], &gotWriters); err != nil || gotWriters.RunID != writers.RunID ||
		len(gotWriters.Cases) != 1 || gotWriters.Cases[0].Code != "writer_parity_mismatch" ||
		!slices.Equal(gotWriters.Cases[0].VerifyArgs, writers.Cases[0].VerifyArgs) {
		t.Fatalf("unexpected writer advisory: %s (%v)", got["writer_compatibility"], err)
	}
	args.RequireTrafficPass = true
	got = callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	var readiness postgresrehearsal.PullRequestReadiness
	var gotBudget api.PostgresMigrationTrafficBudget
	if err := json.Unmarshal(got["readiness"], &readiness); err != nil || readiness.Passed ||
		readiness.Status != budget.Status || readiness.Code != budget.Code {
		t.Fatalf("unexpected required traffic projection: %v (%v)", got, err)
	}
	if err := json.Unmarshal(got["traffic_budget"], &gotBudget); err != nil || gotBudget != budget {
		t.Fatalf("unexpected traffic budget: %v (%v)", got["traffic_budget"], err)
	}
	args.RequireTrafficPass = false
	args.RequireWriterPass = true
	callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, true)
	args.WriterMigration = writers.Path
	got = callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	if err := json.Unmarshal(got["readiness"], &readiness); err != nil || readiness.Passed ||
		readiness.Status != "failed" || readiness.Code != "writer_cases_failed" {
		t.Fatalf("unexpected required writer projection: %v (%v)", got, err)
	}
	args.RequireWriterPass, args.WriterMigration = false, ""
	args.BaseSHA = strings.Repeat("c", 40)
	callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, true)
	args.RequirePass = true
	got = callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	if err := json.Unmarshal(got["readiness"], &readiness); err != nil || readiness.Passed ||
		readiness.Status != "stale" || readiness.Code != "commit_pair_changed" || got["writer_compatibility"] != nil {
		t.Fatalf("unexpected gated PR projection: %v (%v)", got, err)
	}
	args.BaseSHA = ""
	callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, true)
}

func TestPostgresMigrationPullRequestFixSuggestion(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const file = "apps/orders/migrations/042.sql"
	const widening = "apps/orders/migrations/043.sql"
	budget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficLockTimeout)
	budget.Path, budget.Operation, budget.Workload = file, "write", "inventory-sync"
	passedBudget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficBudgetPassed)
	smoke := &api.PostgresMigrationSmoke{Status: "passed"}
	projection := api.PostgresMigrationPullRequest{
		App: "orders", PR: 42, AppRoot: "apps/orders", BaseSHA: base, HeadSHA: head, Status: "passed",
		Run: &api.PostgresMigrationRehearsal{RunID: "3226f622-5923-4b47-b5f6-b1a645274070", Status: "passed", Step: "complete",
			BaseSHA: base, HeadSHA: head, TestedPostgresMajor: 16, BaseSmoke: smoke, HeadSmoke: smoke},
		LockRisks: &[]api.PostgresMigrationLockRisk{
			{Code: api.PostgresMigrationIndexBuildBlocksWrites, Path: file, Line: 3,
				NextAction: api.PostgresMigrationLockRiskAction(api.PostgresMigrationIndexBuildBlocksWrites)},
			{Code: api.PostgresMigrationColumnTypeMayRewrite, Path: widening, Line: 2,
				NextAction: api.PostgresMigrationLockRiskAction(api.PostgresMigrationColumnTypeMayRewrite)},
		},
		TrafficBudget: &budget,
		TrafficSetup: &api.PostgresMigrationTrafficSetup{Status: "enabled", Code: "traffic_workload_enabled",
			NextAction: "Inspect workload results.", Workloads: []string{"checkout", "inventory-sync"}},
		TrafficWorkloads: []api.PostgresMigrationTrafficWorkload{
			{Status: "passed", Name: "checkout", Budget: &passedBudget},
			{Status: "failed", Name: "inventory-sync", Budget: &budget},
		},
	}
	postgresrehearsal.AttachTrafficWorkloadReplayArgs(&projection)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(projection)
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	args := postgresMigrationPullRequestArgs{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, RequireTrafficPass: true}
	got := callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	var fixes []postgresrehearsal.MigrationFixSuggestion
	if err := json.Unmarshal(got["fix_suggestions"], &fixes); err != nil || len(fixes) != 2 ||
		fixes[0].Path != file || fixes[0].Line != 3 || fixes[0].Code != postgresrehearsal.ConcurrentIndexSuggestionCode ||
		fixes[0].Workload != "inventory-sync" ||
		len(fixes[0].VerifyArgs) == 0 || fixes[0].VerifyArgs[len(fixes[0].VerifyArgs)-1] != "16" {
		t.Fatalf("unexpected suggestions: %s (%v)", got["fix_suggestions"], err)
	}
	if staged := fixes[1]; staged.Path != widening || staged.Line != 2 ||
		staged.Code != postgresrehearsal.StagedColumnChangeSuggestionCode || len(staged.Blockers) != 1 ||
		len(staged.Stages) != 6 || staged.Stages[0].ID != "expand" || staged.Stages[0].SQL != "" {
		t.Fatalf("unexpected staged guidance: %+v", staged)
	}
	var workloads []api.PostgresMigrationTrafficWorkload
	if err := json.Unmarshal(got["traffic_workloads"], &workloads); err != nil || len(workloads) != 2 ||
		workloads[1].Name != "inventory-sync" || len(workloads[1].ReplayArgs) < 2 ||
		workloads[1].ReplayArgs[len(workloads[1].ReplayArgs)-1] != "inventory-sync" {
		t.Fatalf("missing workload replay arguments: %s (%v)", got["traffic_workloads"], err)
	}
	args.HeadSHA = strings.Repeat("c", 40)
	got = callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	if got["fix_suggestions"] != nil {
		t.Fatalf("stale query returned suggestions: %s", got["fix_suggestions"])
	}
	workloads = nil
	if err := json.Unmarshal(got["traffic_workloads"], &workloads); err != nil || len(workloads) != 2 ||
		len(workloads[1].ReplayArgs) != 0 {
		t.Fatalf("stale query exposed workload replay args: %s (%v)", got["traffic_workloads"], err)
	}
}

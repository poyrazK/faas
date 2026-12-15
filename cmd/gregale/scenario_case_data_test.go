package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestHasTestCaseData(t *testing.T) {
	for _, tc := range []struct {
		cases []main.TestDataCase
		want  bool
	}{
		{cases: []main.TestDataCase{{}}},
		{cases: []main.TestDataCase{{Name: "row-1"}}, want: true},
		{cases: []main.TestDataCase{{Name: "row-1"}, {Name: "row-2"}}, want: true},
	} {
		if got := main.HasTestCaseData(tc.cases); got != tc.want {
			t.Fatalf("main.HasTestCaseData(%+v) = %t, want %t", tc.cases, got, tc.want)
		}
	}
}

// Features whose evidence belongs to one whole run are refused when rows
// share a deploy; a plain request/check scenario is accepted.
func TestValidateRealVMCaseData(t *testing.T) {
	if err := main.ValidateRealVMCaseData(main.TestScenario{Requests: []main.TestHTTPRequest{{Name: "get"}}}, false); err != nil {
		t.Fatalf("plain scenario refused: %v", err)
	}
	for _, tc := range []struct {
		name      string
		scenario  main.TestScenario
		baselines bool
		want      string
	}{
		{name: "steps", scenario: main.TestScenario{Steps: []main.TestScenarioStep{{Name: "a"}}}, want: "staged steps"},
		{name: "chaos", scenario: main.TestScenario{Chaos: &main.TestChaosSpec{}}, want: "chaos"},
		{name: "resilience", scenario: main.TestScenario{Resilience: &main.TestResilienceSpec{}}, want: "resilience"},
		{name: "load", scenario: main.TestScenario{Load: &main.TestLoadSpec{}}, want: "load"},
		{name: "contained commands", scenario: main.TestScenario{CommandExecution: main.NewTestCommandExecutionSpec()}, want: "contained commands"},
		{name: "baselines", baselines: true, want: "baseline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := main.ValidateRealVMCaseData(tc.scenario, tc.baselines)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestWithTestEnvReplacesKeys(t *testing.T) {
	got := main.WithTestEnv([]string{"A=1", "GREGALE_TEST_RUN_ID=deploy", "B=2"}, map[string]string{"GREGALE_TEST_RUN_ID": "row", "C": "3"})
	slices.Sort(got)
	want := []string{"A=1", "B=2", "C=3", "GREGALE_TEST_RUN_ID=row"}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

// Each row runs with its own run ID, data and environment; deploy phases
// advance once; the deploy receipt keeps no row results.
func TestRunTestCaseRows(t *testing.T) {
	deploy := main.TestRunReceipt{RunID: "deploy-run"}
	cases := []main.TestDataCase{{Name: "row-1", Values: map[string]any{"sku": "a"}}, {Name: "row-2", Values: map[string]any{"sku": "b"}}}
	var phases []string
	type call struct {
		runID string
		env   map[string]string
		sku   any
	}
	var calls []call
	rows := main.RunTestCaseRows(&deploy, []string{"GREGALE_TEST_RUN_ID=deploy-run", "KEEP=1"}, cases, func(name string) { phases = append(phases, name) },
		func(runID string, env []string, data map[string]any, phase func(string)) bool {
			phase("trigger")
			values := map[string]string{}
			for _, entry := range env {
				key, value, _ := strings.Cut(entry, "=")
				values[key] = value
			}
			calls = append(calls, call{runID: runID, env: values, sku: data["sku"]})
			deploy.Requests = append(deploy.Requests, main.TestHTTPRequestEvidence{Name: "get-" + data["sku"].(string)})
			if data["sku"] == "b" {
				deploy.Error = "application check: boom"
			}
			return false
		})
	if len(rows) != 2 || len(calls) != 2 {
		t.Fatalf("rows=%d calls=%d", len(rows), len(calls))
	}
	if rows[0].RunID == "" || rows[0].RunID == rows[1].RunID || rows[0].RunID == "deploy-run" {
		t.Fatalf("row run IDs not fresh: %q %q", rows[0].RunID, rows[1].RunID)
	}
	for i, c := range calls {
		if c.runID != rows[i].RunID || c.env["GREGALE_TEST_RUN_ID"] != rows[i].RunID || c.env["GREGALE_TEST_DEPLOY_RUN_ID"] != "deploy-run" ||
			c.env["GREGALE_TEST_CASE"] != cases[i].Name || c.env["KEEP"] != "1" || c.sku != cases[i].Values["sku"] {
			t.Fatalf("call %d = %+v", i, c)
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(c.env["GREGALE_TEST_DATA_JSON"]), &data); err != nil || data["sku"] != cases[i].Values["sku"] {
			t.Fatalf("call %d data json = %q", i, c.env["GREGALE_TEST_DATA_JSON"])
		}
	}
	if !slices.Equal(phases, []string{"trigger"}) {
		t.Fatalf("phases = %v, want one trigger", phases)
	}
	if len(rows[0].Requests) != 1 || rows[0].Requests[0].Name != "get-a" || rows[0].Error != "" {
		t.Fatalf("row 1 = %+v", rows[0])
	}
	if len(rows[1].Requests) != 1 || rows[1].Requests[0].Name != "get-b" || rows[1].Error != "application check: boom" {
		t.Fatalf("row 2 = %+v", rows[1])
	}
	if deploy.Error != "" || deploy.Requests != nil {
		t.Fatalf("deploy kept row results: %+v", deploy)
	}
	if !main.CaseRowsFailed(rows) || main.CaseRowsFailed(rows[:1]) {
		t.Fatal("CaseRowsFailed does not follow the rows' errors")
	}
}

// The deploy keeps every row's invocations, so lifecycle evidence can prove
// an async-routed service ran hot; a row that never ran reports none.
func TestRunTestCaseRowsKeepsInvocationsForLifecycle(t *testing.T) {
	deploy := main.TestRunReceipt{RunID: "deploy-run"}
	cases := []main.TestDataCase{{Name: "row-1"}, {Name: "row-2"}}
	rows := main.RunTestCaseRows(&deploy, nil, cases, func(string) {}, func(runID string, _ []string, _ map[string]any, _ func(string)) bool {
		deploy.Invocations = append(deploy.Invocations, main.TestInvocationEvidence{Service: "worker", ID: runID})
		return false
	})
	if len(deploy.Invocations) != 2 || deploy.Invocations[0].ID != rows[0].RunID || deploy.Invocations[1].ID != rows[1].RunID {
		t.Fatalf("deploy invocations = %+v", deploy.Invocations)
	}
	expanded := main.ExpandTestCaseReceipts(deploy, append(cases, main.TestDataCase{Name: "row-3"}), rows)
	if len(expanded[0].Invocations) != 1 || len(expanded[2].Invocations) != 0 {
		t.Fatalf("row invocations = %+v / %+v", expanded[0].Invocations, expanded[2].Invocations)
	}
}

// Rows share one deploy, so its timeout and workload estimate scale by rows.
func TestCaseRunCount(t *testing.T) {
	if got := main.CaseRunCount([]main.TestDataCase{{}}); got != 1 {
		t.Fatalf("no data = %d", got)
	}
	if got := main.CaseRunCount([]main.TestDataCase{{Name: "row-1"}, {Name: "row-2"}, {Name: "row-3"}}); got != 3 {
		t.Fatalf("three rows = %d", got)
	}
}

func TestExpandTestCaseReceipts(t *testing.T) {
	cases := []main.TestDataCase{{Name: "row-1"}, {Name: "row-2"}, {Name: "row-3"}}
	rows := []main.TestCaseRun{
		{Case: "row-1", RunID: "r1", Requests: []main.TestHTTPRequestEvidence{{Name: "a"}}},
		{Case: "row-2", RunID: "r2", Error: "application check: boom"},
	}
	deploy := main.TestRunReceipt{RunID: "deploy", Status: "passed", Profile: "warm", Evidence: &main.TestWakeEvidence{WakeID: "w"}, Replay: &main.TestReplayManifest{}}
	got := main.ExpandTestCaseReceipts(deploy, cases, rows)
	if len(got) != 3 {
		t.Fatalf("receipts = %d", len(got))
	}
	for i, receipt := range got {
		if receipt.Case != cases[i].Name || receipt.DeployRunID != "deploy" || receipt.Replay != nil || receipt.Evidence == nil || receipt.Profile != "warm" {
			t.Fatalf("receipt %d = %+v", i, receipt)
		}
	}
	if got[0].Status != "passed" || got[0].RunID != "r1" || len(got[0].Requests) != 1 {
		t.Fatalf("row 1 = %+v", got[0])
	}
	if got[1].Status != "failed" || got[1].Error != "application check: boom" {
		t.Fatalf("row 2 = %+v", got[1])
	}
	if got[2].Status != "failed" || got[2].RunID != "" || !strings.Contains(got[2].Error, "not run") {
		t.Fatalf("row 3 = %+v", got[2])
	}

	// A deploy failure fails every row with the deploy's error.
	failed := main.ExpandTestCaseReceipts(main.TestRunReceipt{RunID: "deploy", Status: "failed", Error: "source deployment failed"}, cases[:2], nil)
	for _, receipt := range failed {
		if receipt.Status != "failed" || receipt.Error != "source deployment failed" {
			t.Fatalf("deploy failure row = %+v", receipt)
		}
	}
	// A lifecycle error after the rows ran fails passing rows too.
	lifecycle := main.ExpandTestCaseReceipts(main.TestRunReceipt{RunID: "deploy", Status: "failed", Error: "lifecycle evidence: no wake"}, cases[:1], rows[:1])
	if lifecycle[0].Status != "failed" || lifecycle[0].Error != "lifecycle evidence: no wake" {
		t.Fatalf("lifecycle row = %+v", lifecycle[0])
	}
}

// `gregale test --validate --data` accepts real-VM case data for a plain
// request scenario and refuses it on the simulated engine, before any
// platform call. main.ValidateRealVMCaseData covers the refused features.
func TestCmdTestValidateRealVMCaseData(t *testing.T) {
	dir := t.TempDir()
	writeCaseDataTestFile(t, dir+"/app/package.json", `{"name":"app","scripts":{"start":"node server.js"}}`)
	writeCaseDataTestFile(t, dir+"/app/server.js", `require("http").createServer((q, s) => s.end("ok")).listen(process.env.PORT)`)
	writeCaseDataTestFile(t, dir+"/cases.json", `[{"sku":"a"},{"sku":"b"}]`)
	writeCaseDataTestFile(t, dir+"/gregale-test.yaml", `version: 1
scenarios:
  plain:
    project: plain-app
    source: ./app
    requests:
      - {name: get, method: GET, path: '/items/${data.sku}', expect: {status: 200}}
`)
	manifest := dir + "/gregale-test.yaml"
	if code := main.CmdTest([]string{"--validate", "--scenario", "plain", "--manifest", manifest, "--data", dir + "/cases.json"}); code != 0 {
		t.Fatalf("plain real-vm case data: exit %d", code)
	}
	if code := main.CmdTest([]string{"--validate", "--engine", "simulated", "--scenario", "plain", "--manifest", manifest, "--data", dir + "/cases.json"}); code == 0 {
		t.Fatal("simulated case data was accepted")
	}
}

func writeCaseDataTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

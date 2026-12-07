package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHasTestCaseData(t *testing.T) {
	for _, tc := range []struct {
		cases []testDataCase
		want  bool
	}{
		{cases: []testDataCase{{}}},
		{cases: []testDataCase{{Name: "row-1"}}, want: true},
		{cases: []testDataCase{{Name: "row-1"}, {Name: "row-2"}}, want: true},
	} {
		if got := hasTestCaseData(tc.cases); got != tc.want {
			t.Fatalf("hasTestCaseData(%+v) = %t, want %t", tc.cases, got, tc.want)
		}
	}
}

// Features whose evidence belongs to one whole run are refused when rows
// share a deploy; a plain request/check scenario is accepted.
func TestValidateRealVMCaseData(t *testing.T) {
	if err := validateRealVMCaseData(testScenario{Requests: []testHTTPRequest{{Name: "get"}}}, false); err != nil {
		t.Fatalf("plain scenario refused: %v", err)
	}
	for _, tc := range []struct {
		name      string
		scenario  testScenario
		baselines bool
		want      string
	}{
		{name: "steps", scenario: testScenario{Steps: []testScenarioStep{{Name: "a"}}}, want: "staged steps"},
		{name: "chaos", scenario: testScenario{Chaos: &testChaosSpec{}}, want: "chaos"},
		{name: "resilience", scenario: testScenario{Resilience: &testResilienceSpec{}}, want: "resilience"},
		{name: "load", scenario: testScenario{Load: &testLoadSpec{}}, want: "load"},
		{name: "baselines", baselines: true, want: "baseline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRealVMCaseData(tc.scenario, tc.baselines)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestWithTestEnvReplacesKeys(t *testing.T) {
	got := withTestEnv([]string{"A=1", "GREGALE_TEST_RUN_ID=deploy", "B=2"}, map[string]string{"GREGALE_TEST_RUN_ID": "row", "C": "3"})
	slices.Sort(got)
	want := []string{"A=1", "B=2", "C=3", "GREGALE_TEST_RUN_ID=row"}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

// Each row runs with its own run ID, data and environment; deploy phases
// advance once; the deploy receipt keeps no row results.
func TestRunTestCaseRows(t *testing.T) {
	deploy := testRunReceipt{RunID: "deploy-run"}
	cases := []testDataCase{{Name: "row-1", Values: map[string]any{"sku": "a"}}, {Name: "row-2", Values: map[string]any{"sku": "b"}}}
	var phases []string
	type call struct {
		runID string
		env   map[string]string
		sku   any
	}
	var calls []call
	rows := runTestCaseRows(&deploy, []string{"GREGALE_TEST_RUN_ID=deploy-run", "KEEP=1"}, cases, func(name string) { phases = append(phases, name) },
		func(runID string, env []string, data map[string]any, phase func(string)) bool {
			phase("trigger")
			values := map[string]string{}
			for _, entry := range env {
				key, value, _ := strings.Cut(entry, "=")
				values[key] = value
			}
			calls = append(calls, call{runID: runID, env: values, sku: data["sku"]})
			deploy.Requests = append(deploy.Requests, testHTTPRequestEvidence{Name: "get-" + data["sku"].(string)})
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
}

func TestExpandTestCaseReceipts(t *testing.T) {
	cases := []testDataCase{{Name: "row-1"}, {Name: "row-2"}, {Name: "row-3"}}
	rows := []testCaseRun{
		{Case: "row-1", RunID: "r1", Requests: []testHTTPRequestEvidence{{Name: "a"}}},
		{Case: "row-2", RunID: "r2", Error: "application check: boom"},
	}
	deploy := testRunReceipt{RunID: "deploy", Status: "passed", Profile: "warm", Evidence: &testWakeEvidence{WakeID: "w"}, Replay: &testReplayManifest{}}
	got := expandTestCaseReceipts(deploy, cases, rows)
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
	failed := expandTestCaseReceipts(testRunReceipt{RunID: "deploy", Status: "failed", Error: "source deployment failed"}, cases[:2], nil)
	for _, receipt := range failed {
		if receipt.Status != "failed" || receipt.Error != "source deployment failed" {
			t.Fatalf("deploy failure row = %+v", receipt)
		}
	}
	// A lifecycle error after the rows ran fails passing rows too.
	lifecycle := expandTestCaseReceipts(testRunReceipt{RunID: "deploy", Status: "failed", Error: "lifecycle evidence: no wake"}, cases[:1], rows[:1])
	if lifecycle[0].Status != "failed" || lifecycle[0].Error != "lifecycle evidence: no wake" {
		t.Fatalf("lifecycle row = %+v", lifecycle[0])
	}
}

// `gregale test --validate --data` accepts real-VM case data for a plain
// request scenario and refuses it for a staged one, before any platform call.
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
  staged:
    project: staged-app
    source: ./app
    steps:
      - {name: one, requests: [{name: get, method: GET, path: '/items/${data.sku}', expect: {status: 200}}]}
      - {name: two, requests: [{name: get, method: GET, path: /, expect: {status: 200}}]}
      - {name: three, requests: [{name: get, method: GET, path: /, expect: {status: 200}}]}
`)
	manifest := dir + "/gregale-test.yaml"
	if code := cmdTest([]string{"--validate", "--scenario", "plain", "--manifest", manifest, "--data", dir + "/cases.json"}); code != 0 {
		t.Fatalf("plain real-vm case data: exit %d", code)
	}
	if code := cmdTest([]string{"--validate", "--scenario", "staged", "--manifest", manifest, "--data", dir + "/cases.json"}); code == 0 {
		t.Fatal("staged real-vm case data was accepted")
	}
	if code := cmdTest([]string{"--validate", "--engine", "simulated", "--scenario", "plain", "--manifest", manifest, "--data", dir + "/cases.json"}); code == 0 {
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

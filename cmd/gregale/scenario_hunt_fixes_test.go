package main_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/chaos"
)

func TestScenarioTestSessionLeaseFollowsTimeout(t *testing.T) {
	for _, tc := range []struct{ timeout, want time.Duration }{
		{5 * time.Minute, time.Hour},
		{45 * time.Minute, 75 * time.Minute},
		{2 * time.Hour, 150 * time.Minute},
	} {
		if got := main.TestSessionLease(tc.timeout); got != tc.want {
			t.Errorf("TestSessionLease(%s) = %s, want %s", tc.timeout, got, tc.want)
		}
	}
}

type recordingRegistrar struct {
	requests []api.RegisterScenarioTestRequest
	errs     []error
}

func (r *recordingRegistrar) RegisterScenarioTest(_ context.Context, _ string, req api.RegisterScenarioTestRequest) error {
	r.requests = append(r.requests, req)
	if len(r.errs) == 0 {
		return nil
	}
	err := r.errs[0]
	r.errs = r.errs[1:]
	return err
}

func problem(status int, detail string) error {
	return &api.APIError{Problem: api.Problem{Status: status, Detail: detail}}
}

func TestRegisterScenarioTestRunMarksRunAndFallsBackForOlderServers(t *testing.T) {
	members := []api.ScenarioTestWorkload{{Workload: "export-api", AppSlug: "export-api-dev"}}
	cases := []struct {
		name      string
		errs      []error
		wantCalls int
		wantErr   bool
		wantFinal bool
	}{
		{"marked registration accepted", nil, 1, false, true},
		{"older server refuses the marker", []error{problem(http.StatusBadRequest, `json: unknown field "scenario_test"`)}, 2, false, false},
		{"gate refusal is not retried", []error{problem(http.StatusNotFound, "not found")}, 1, true, true},
		{"other bad request is not retried", []error{problem(http.StatusBadRequest, "members must not be empty")}, 1, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registrar := &recordingRegistrar{errs: tc.errs}
			err := main.RegisterScenarioTestRun(context.Background(), registrar, "run-1", api.RegisterScenarioTestRequest{Members: members})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if len(registrar.requests) != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", len(registrar.requests), tc.wantCalls)
			}
			if !registrar.requests[0].ScenarioTest {
				t.Fatal("first registration was not marked as a scenario test")
			}
			if got := registrar.requests[len(registrar.requests)-1].ScenarioTest; got != tc.wantFinal {
				t.Fatalf("last registration ScenarioTest = %v, want %v", got, tc.wantFinal)
			}
		})
	}
}

func TestScenarioTestsOptInHintOnlyForNotFound(t *testing.T) {
	if hint := main.ScenarioTestsOptInHint(problem(http.StatusNotFound, "no such API route")); !strings.Contains(hint, "gregale previews join scenario_tests") {
		t.Fatalf("404 hint = %q", hint)
	}
	for _, err := range []error{nil, errors.New("dial tcp: refused"), problem(http.StatusForbidden, "forbidden"), problem(http.StatusNotFound, "test developer session is unavailable")} {
		if hint := main.ScenarioTestsOptInHint(err); hint != "" {
			t.Fatalf("hint for %v = %q, want none", err, hint)
		}
	}
}

func TestScenarioPreflightExplainsOptInAndSlots(t *testing.T) {
	scenario := main.TestScenario{Project: "export-api", Services: map[string]main.TestService{"worker": {}, "sink": {}}}
	optedOut := api.CapabilitiesResponse{Capabilities: []api.CapabilityStatus{{Key: "scenario-tests", Enabled: false}}}
	hobby := api.AccountResponse{Plan: "hobby", Limits: api.AccountLimits{DeveloperApps: 2}}
	pro := api.AccountResponse{Plan: "pro", Limits: api.AccountLimits{DeveloperApps: 5}, DeveloperAppCount: 4}
	cases := []struct {
		name         string
		account      api.AccountResponse
		capabilities api.CapabilitiesResponse
		check        string
		wantDetail   string
	}{
		{"not joined", pro, optedOut, "scenario tests", "gregale previews join scenario_tests"},
		{"plan too small", hobby, api.CapabilitiesResponse{}, "developer environments", "upgrade the plan"},
		{"slots in use", pro, api.CapabilitiesResponse{}, "developer environments", "gregale dev list"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := main.AssessTestPreflight("export", scenario, []string{"warm"}, 1, tc.account, tc.capabilities)
			if result.Ready {
				t.Fatalf("preflight ready: %+v", result)
			}
			for _, check := range result.Checks {
				if check.Name == tc.check {
					if check.Passed || !strings.Contains(check.Detail, tc.wantDetail) {
						t.Fatalf("%s check = %+v, want failed with %q", tc.check, check, tc.wantDetail)
					}
					return
				}
			}
			t.Fatalf("no %q check in %+v", tc.check, result.Checks)
		})
	}
	// An installation that lists no scenario-tests capability does not block.
	ready := main.AssessTestPreflight("export", scenario, []string{"warm"}, 1, api.AccountResponse{Plan: "pro", Limits: api.AccountLimits{DeveloperApps: 5}}, api.CapabilitiesResponse{})
	if !ready.Ready {
		t.Fatalf("preflight without the capability listed = %+v", ready)
	}
}

func TestTestManifestYAMLErrorUsesManifestTerms(t *testing.T) {
	err := main.TestManifestYAMLError(errors.New("yaml: unmarshal errors:\n  line 4: field memberz not found in type main.testSuite"))
	if got := err.Error(); got != "line 4: unknown field memberz" {
		t.Fatalf("unknown field = %q", got)
	}
	err = main.TestManifestYAMLError(errors.New("yaml: unmarshal errors:\n  line 7: cannot unmarshal !!seq into Go struct field testScenario.Timeout of type string"))
	if got := err.Error(); got != "line 7: cannot unmarshal !!seq into a string field" {
		t.Fatalf("type mismatch = %q", got)
	}
}

func TestChaosErrorsUseManifestFieldsAndProjectName(t *testing.T) {
	err := main.ChaosManifestError(errors.New("duration_ms must be between 1000 and 300000"))
	if got := err.Error(); got != "duration must be between 1s and 5m0s" {
		t.Fatalf("duration = %q", got)
	}
	err = main.ChaosManifestError(errors.New("rule 2 latency_ms must be between 1 and 30000"))
	if got := err.Error(); got != "rule 2 latency must be between 1ms and 30s" {
		t.Fatalf("latency = %q", got)
	}
	scenario := main.TestScenario{Project: "export-api", Services: map[string]main.TestService{"inventory": {}}}
	rule := main.TestChaosRule{From: "app", To: "inventory", Kind: chaos.KindHTTPStatus, StatusCode: 503, Percent: 100}
	err = main.ValidateScenarioChaosSpec(scenario, &main.TestChaosSpec{Duration: "1m", Rules: []main.TestChaosRule{rule}})
	if err == nil || !strings.Contains(err.Error(), `by its project, "export-api"`) {
		t.Fatalf("app as chaos source = %v", err)
	}
	rule.From = "inventory"
	err = main.ValidateScenarioChaosSpec(scenario, &main.TestChaosSpec{Duration: "1m", Rules: []main.TestChaosRule{rule}})
	if err == nil || !strings.Contains(err.Error(), "source and target are both") {
		t.Fatalf("self-targeting rule = %v", err)
	}
	rule.From = "export-api"
	if err := main.ValidateScenarioChaosSpec(scenario, &main.TestChaosSpec{Duration: "1m", Rules: []main.TestChaosRule{rule}}); err != nil {
		t.Fatalf("project as chaos source: %v", err)
	}
}

func TestScenarioSecretsRejectPlatformNames(t *testing.T) {
	scenario := main.TestScenario{Project: "export-api"}
	for _, key := range []string{"PORT", api.PlatformAppIDEnv, api.PlatformDeploymentIDEnv} {
		if err := main.ValidateTestSecrets("app", map[string]string{key: "x"}, scenario); err == nil || !strings.Contains(err.Error(), "set by the platform") {
			t.Errorf("secret %s = %v, want a platform-name refusal", key, err)
		}
	}
	for _, key := range []string{"STRIPE_KEY", "GREGALE_TCP_CAMPAIGN_FIXTURE"} {
		if err := main.ValidateTestSecrets("app", map[string]string{key: "x"}, scenario); err != nil {
			t.Fatalf("app-settable secret %s refused: %v", key, err)
		}
	}
}

func TestScenarioServiceNamesAndRestartTargets(t *testing.T) {
	const header = `version: 1
scenarios:
  customer-export:
    project: export-api
    source: .
    command: [true]
`
	cases := []struct {
		name, body, wantErr string
	}{
		// `app` is reserved only when restart steps use it; manifests
		// without restarts keep loading.
		{"service named app without restarts", "    services:\n      app:\n        fixture: delivery-sink\n", ""},
		{"service named like the project", "    services:\n      export-api:\n        fixture: delivery-sink\n", "project"},
		{"unknown key", "    servicez: {}\n", "unknown field servicez"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "gregale-test.yaml")
			if err := os.WriteFile(path, []byte(header+tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, err := main.ReadTestManifestDocument(path, func(string, main.TestScenario) []string { return nil })
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want the manifest to load", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %s", err, tc.wantErr)
			}
		})
	}
	_, _, err := main.ReadTestManifestDocument(filepath.Join(t.TempDir(), "missing.yaml"), func(string, main.TestScenario) []string { return nil })
	if err == nil || !strings.Contains(err.Error(), "gregale test init") {
		t.Fatalf("missing manifest = %v, want the init hint", err)
	}
}

func TestReportOutputsAreAbsoluteAndSkipEmpty(t *testing.T) {
	paths := main.AbsoluteTestOutputPaths("report.json", "", "/tmp/r.html")
	if len(paths) != 2 || !filepath.IsAbs(paths[0]) || paths[1] != "/tmp/r.html" {
		t.Fatalf("paths = %v", paths)
	}
}

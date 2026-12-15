package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// scenarioTestsCapabilityKey is the capability a `gregale test` run needs.
// It is a beta on every plan (ADR-20261208170000): the `scenario_tests` flag
// is on by default, so an account without it was turned off by an operator
// rule or a rollback, which joining cannot override.
const scenarioTestsCapabilityKey = "scenario-tests"

// scenarioTestsOffDetail explains an account the scenario-tests gate refuses.
const scenarioTestsOffDetail = "scenario tests are turned off for this account"

// scenarioTestsOptInHint explains a registration the server refused because
// scenario tests are off for the account. The server answers such a
// request as a missing route, so a bare 404 is all the CLI sees.
func scenarioTestsOptInHint(err error) string {
	var apiErr *api.APIError
	// Only the gate's missing-route answer; a 404 for a reaped session has
	// its own detail and nothing to do with the gate.
	if !errors.As(err, &apiErr) || apiErr.Problem.Status != http.StatusNotFound ||
		(apiErr.Problem.Detail != "" && apiErr.Problem.Detail != "no such API route") {
		return ""
	}
	return "; " + scenarioTestsOffDetail
}

type scenarioTestRegistrar interface {
	RegisterScenarioTest(context.Context, string, api.RegisterScenarioTestRequest) error
}

// registerScenarioTestRun registers a test run, marked as one so the server
// applies the scenario-tests gate. A server from before the marker refuses
// the unknown field; that server gates only non-member registrations, so the
// CLI repeats the request without the marker rather than failing the run.
func registerScenarioTestRun(ctx context.Context, client scenarioTestRegistrar, runID string, registration api.RegisterScenarioTestRequest) error {
	registration.ScenarioTest = true
	err := client.RegisterScenarioTest(ctx, runID, registration)
	var apiErr *api.APIError
	if err != nil && errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusBadRequest &&
		strings.Contains(apiErr.Problem.Detail, "scenario_test") {
		registration.ScenarioTest = false
		return client.RegisterScenarioTest(ctx, runID, registration)
	}
	return err
}

// testReportSourceExcludes lists this invocation's report outputs. A report
// written inside the scenario source (the documented `--report
// test-results.json` at the repository root) would otherwise be packed into
// the next run's upload: every rerun then missed the artifact cache and the
// previous report shipped inside the app image.
var testReportSourceExcludes []string

func absoluteTestOutputPaths(paths ...string) []string {
	var out []string
	for _, path := range paths {
		if path == "" {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			out = append(out, abs)
		}
	}
	return out
}

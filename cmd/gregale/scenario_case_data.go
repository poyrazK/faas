package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Real-VM case data shares one deploy per profile: each data row runs the
// scenario's trigger, requests, waits, checks and command on that deploy with
// a fresh run ID, and reports as its own receipt. Rows share application
// state, and only the first row meets a cold or restored VM.

// testCaseRun is one data row's results on a shared real-VM deploy.
type testCaseRun struct {
	Case        string
	RunID       string
	StartedAt   time.Time
	FinishedAt  time.Time
	Requests    []testHTTPRequestEvidence
	Invocations []testInvocationEvidence
	Outputs     []testOutputEvidence
	Deliveries  []testDeliveryEvidence
	QueueIdle   bool
	Error       string
}

// hasTestCaseData reports whether cases came from a --data file rather than
// the single unnamed case readTestData returns without one.
func hasTestCaseData(cases []testDataCase) bool {
	return len(cases) > 1 || (len(cases) == 1 && cases[0].Name != "")
}

// validateRealVMCaseData refuses scenario features whose evidence belongs to
// one whole run and would be ambiguous when rows share a deploy.
func validateRealVMCaseData(scenario testScenario, baselines bool) error {
	switch {
	case len(scenario.Steps) > 0:
		return errors.New("real-vm case data does not support staged steps; use --engine local or drop --data")
	case scenario.Chaos != nil:
		return errors.New("real-vm case data does not support scenario chaos rules")
	case scenario.Resilience != nil:
		return errors.New("real-vm case data does not support resilience campaigns")
	case scenario.Behavior != nil:
		return errors.New("real-vm case data does not support behavior comparison")
	case scenario.Load != nil:
		return errors.New("real-vm case data does not support load")
	case scenario.CommandExecution != nil:
		return errors.New("real-vm case data does not support contained commands (command_execution)")
	case scenario.efficiencyIdleGap > 0:
		return errors.New("real-vm case data does not support efficiency sampling")
	case baselines:
		return errors.New("baseline comparison does not support real-vm case data yet")
	}
	return nil
}

// runTestCaseRows runs exercise once per row. Each row gets a fresh run ID
// for ${run.id} and GREGALE_TEST_RUN_ID; GREGALE_TEST_DEPLOY_RUN_ID names the
// shared deploy. Deploy phases advance only for the first row.
func runTestCaseRows(receipt *testRunReceipt, env []string, cases []testDataCase, advancePhase func(string), exercise func(string, []string, map[string]any, func(string)) bool) []testCaseRun {
	rows := make([]testCaseRun, 0, len(cases))
	for i, data := range cases {
		row := testCaseRun{Case: data.Name, StartedAt: time.Now().UTC()}
		phase := advancePhase
		if i > 0 {
			phase = func(string) {}
		}
		values := data.Values
		if values == nil {
			values = map[string]any{}
		}
		dataJSON, err := encodeTestDataCase(values)
		if err == nil {
			row.RunID, err = newTestCaseRunID()
		}
		if err != nil {
			row.Error = fmt.Sprintf("prepare case %s: %v", data.Name, err)
		} else {
			rowEnv := withTestEnv(env, map[string]string{
				"GREGALE_TEST_RUN_ID":        row.RunID,
				"GREGALE_TEST_DEPLOY_RUN_ID": receipt.RunID,
				"GREGALE_TEST_CASE":          data.Name,
				"GREGALE_TEST_DATA_JSON":     string(dataJSON),
			})
			receipt.Requests, receipt.Invocations, receipt.Outputs, receipt.Deliveries, receipt.QueueIdle, receipt.Error = nil, nil, nil, nil, false, ""
			exercise(row.RunID, rowEnv, values, phase)
			row.Requests, row.Invocations, row.Outputs, row.Deliveries, row.QueueIdle, row.Error = receipt.Requests, receipt.Invocations, receipt.Outputs, receipt.Deliveries, receipt.QueueIdle, receipt.Error
		}
		row.FinishedAt = time.Now().UTC()
		rows = append(rows, row)
	}
	// The deploy keeps every row's invocations: lifecycle evidence uses them
	// to prove async-routed services ran hot.
	var invocations []testInvocationEvidence
	for _, row := range rows {
		invocations = append(invocations, row.Invocations...)
	}
	receipt.Requests, receipt.Invocations, receipt.Outputs, receipt.Deliveries, receipt.QueueIdle, receipt.Error = nil, invocations, nil, nil, false, ""
	return rows
}

// testCaseRunCount is how many runs share a real-VM deploy: one per data
// row, or one without data.
func testCaseRunCount(cases []testDataCase) int {
	if hasTestCaseData(cases) {
		return len(cases)
	}
	return 1
}

func testCaseRowsFailed(rows []testCaseRun) bool {
	for _, row := range rows {
		if row.Error != "" {
			return true
		}
	}
	return false
}

func newTestCaseRunID() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("create case run identity: %w", err)
	}
	return hex.EncodeToString(random), nil
}

// withTestEnv returns env with the given keys replaced or added.
func withTestEnv(env []string, set map[string]string) []string {
	out := make([]string, 0, len(env)+len(set))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := set[key]; !replaced {
			out = append(out, entry)
		}
	}
	for key, value := range set {
		out = append(out, key+"="+value)
	}
	return out
}

// expandTestCaseReceipts turns a shared deploy's receipt into one receipt per
// row. Deploy-level evidence (wake, services, cleanup, phases) is shared; a
// deploy failure fails every row, including rows that never ran.
func expandTestCaseReceipts(deploy testRunReceipt, cases []testDataCase, rows []testCaseRun) []testRunReceipt {
	out := make([]testRunReceipt, 0, len(cases))
	for i, data := range cases {
		receipt := deploy
		receipt.Case = data.Name
		receipt.DeployRunID = deploy.RunID
		receipt.Replay = nil
		var rowError string
		if i < len(rows) {
			row := rows[i]
			receipt.RunID = row.RunID
			receipt.StartedAt, receipt.FinishedAt = row.StartedAt, row.FinishedAt
			receipt.DurationMS = row.FinishedAt.Sub(row.StartedAt).Milliseconds()
			receipt.Requests, receipt.Invocations, receipt.Outputs, receipt.Deliveries, receipt.QueueIdle = row.Requests, row.Invocations, row.Outputs, row.Deliveries, row.QueueIdle
			rowError = row.Error
		} else {
			receipt.RunID = ""
			receipt.Invocations = nil
			if deploy.Error == "" {
				rowError = "case not run on the shared deploy"
			}
		}
		receipt.Error = joinTestErrors(rowError, deploy.Error)
		receipt.Status = "failed"
		if receipt.Error == "" && receipt.CleanupError == "" && deploy.Status == "passed" {
			receipt.Status = "passed"
		}
		out = append(out, receipt)
	}
	return out
}

func joinTestErrors(messages ...string) string {
	kept := make([]string, 0, len(messages))
	for _, message := range messages {
		if message != "" {
			kept = append(kept, message)
		}
	}
	return strings.Join(kept, "; ")
}

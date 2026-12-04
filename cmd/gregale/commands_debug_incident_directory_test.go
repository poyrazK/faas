package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugIncidentDirectoryWorkflow(t *testing.T) {
	const rollbackID = "00000000-0000-4000-8000-000000000569"
	const rolloutID = "00000000-0000-4000-8000-000000000570"
	const replacementID = "00000000-0000-4000-8000-000000000571"
	const otherID = "00000000-0000-4000-8000-000000000572"
	var reads atomic.Int32
	var scopeRateLimited atomic.Bool
	var healthRateLimited atomic.Bool
	var requestEvidenceReads atomic.Int32
	var rolloutStarted, rolloutCompleted atomic.Bool
	var replaced, multipleReplacements atomic.Bool
	var replacementCompleted atomic.Bool
	var requestExpired atomic.Bool
	var diffUnavailable atomic.Bool
	var afterHealthRead atomic.Pointer[func()]
	var completedAt, replacementCompletedAt time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/checkout":
			if scopeRateLimited.Load() {
				problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
				api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
				return
			}
			_ = enc.Encode(api.AppResponse{ID: "app-1", Slug: "checkout", ProjectID: "project-1"})
		case "/v1/apps/checkout/rollbacks/" + rollbackID:
			_ = enc.Encode(api.RollbackOperation{
				ID: rollbackID, AppID: "app-1", Scope: "staging",
				TargetDeploymentID: "rollback-release", Status: "preparing",
			})
		case "/v1/deployments/release-1":
			_ = enc.Encode(api.DeploymentResponse{
				ID: "release-1", AppID: "app-1", Scope: "staging", Status: "live", TrafficPercent: 100,
			})
		case "/v1/deployments/" + rolloutID:
			deployment := api.DeploymentResponse{
				ID: rolloutID, AppID: "app-1", Scope: "staging", Status: "live", TrafficPercent: 25, RolloutState: "rolling_out",
			}
			if rolloutCompleted.Load() {
				deployment.TrafficPercent, deployment.RolloutState, deployment.RolloutCompletedAt = 100, "complete", &completedAt
			}
			_ = enc.Encode(deployment)
		case "/v1/deployments/" + replacementID:
			deployment := api.DeploymentResponse{
				ID: replacementID, AppID: "app-1", Scope: "staging", Status: "live", TrafficPercent: 50, RolloutState: "rolling_out",
			}
			if replacementCompleted.Load() {
				deployment.TrafficPercent, deployment.RolloutState, deployment.RolloutCompletedAt = 100, "complete", &replacementCompletedAt
			}
			_ = enc.Encode(deployment)
		case "/v1/deployments/" + replacementID + "/diff":
			if against := r.URL.Query().Get("against"); against != rolloutID {
				t.Errorf("unexpected comparison target %q", against)
			}
			if diffUnavailable.Load() {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "service_unavailable", "Service unavailable", "release diff temporarily unavailable"))
				return
			}
			_ = enc.Encode(api.ReleaseDiff{
				App: "checkout", From: &api.ReleaseDiffSide{DeploymentID: rolloutID},
				To: api.ReleaseDiffSide{DeploymentID: replacementID}, Summary: "1 package changed",
				Config: api.ReleaseDiffConfig{Known: true}, Dependencies: api.ReleaseDiffDependencies{
					Known: true, Changed: []api.ReleaseDiffPackage{{Name: "pg", From: "1.0", To: "2.0"}},
				},
			})
		case "/v1/apps/checkout/debug/requests/replacement-request/evidence":
			requestEvidenceReads.Add(1)
			if requestExpired.Load() {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not Found", "request telemetry not found"))
				return
			}
			_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{
				ID: "telemetry-row", RequestID: "replacement-request", DeploymentID: replacementID,
				Status: 503, LatencyMS: 81,
			}})
		case "/v1/apps/checkout/health":
			if r.URL.Query().Get("environment") != "staging" {
				t.Errorf("unexpected scope: %s", r.URL)
			}
			if healthRateLimited.Load() {
				problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
				api.WriteProblem(w, problem.WithHeader("Retry-After", "1"))
				return
			}
			at := time.Now().UTC().Format(time.RFC3339Nano)
			serving := []string{"release-1"}
			errors := int64(20)
			switch {
			case replacementCompleted.Load():
				serving, errors = []string{replacementID}, 0
			case replaced.Load():
				serving = []string{replacementID, "release-1"}
				if multipleReplacements.Load() {
					serving = append(serving, otherID)
				}
			case rolloutCompleted.Load():
				serving = []string{rolloutID}
				errors = 0
			case rolloutStarted.Load():
				serving = []string{rolloutID, "release-1"}
			}
			_ = enc.Encode(api.AppHealthResponse{
				AppID: "app-1", ProjectID: "project-1", EnvironmentID: "stage-1", Scope: "staging",
				Status: "degraded", Phase: "serving", EvaluatedAt: at, MetricsAsOf: at, ValidForSeconds: 120,
				ServingDeploymentIDs: serving,
				Checks:               []api.AppHealthCheck{{Code: "requests", Status: "fail", Detail: "Recurring checkout 5xx."}},
				Requests: &api.AppHealthRequests{Known: true, Coverage: "serving_deployments", DeploymentIDs: serving,
					WindowSeconds: 300, RequestCount: 100, ServerErrors: errors},
			})
			if hook := afterHealthRead.Swap(nil); hook != nil {
				(*hook)()
			}
		default:
			t.Errorf("unexpected API read: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	path := filepath.Join(t.TempDir(), "checkout incident")
	capture := []string{"--json", "debug", "bundle", "checkout", "--environment", "staging", "--incident-dir", path}
	if code := Run(capture); code != 0 {
		t.Fatalf("capture exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	bundlePath := filepath.Join(path, debugIncidentBundleName)
	original, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{path: 0o700, bundlePath: 0o600} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("expected %q mode %o: %v %v", name, mode, info, err)
		}
	}
	checksBefore := reads.Load()
	latestArgs := []string{"--json", "debug", "verify", "--incident-dir", path, "--resume-latest"}
	out.Reset()
	stderr.Reset()
	if code := Run(latestArgs[1:]); code != 1 || reads.Load() != checksBefore ||
		!strings.Contains(stderr.String(), "has no verification reports") {
		t.Fatalf("empty resume exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	continueArgs := []string{"--json", "debug", "continue", "--incident-dir", path}
	out.Reset()
	stderr.Reset()
	code := Run(continueArgs)
	var advanced debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &advanced); err != nil || code != 0 || advanced.ActionTaken != "verify" ||
		advanced.Verdict != "inconclusive" || advanced.Next.Kind != "provide_change" ||
		advanced.ChangeDetection == nil || advanced.ChangeDetection.Reason != "baseline_deployment_still_serving" ||
		advanced.Next.Reason != "change_time_unavailable" || len(advanced.Next.Inputs) != 2 ||
		advanced.Next.Inputs[0] != (debugIncidentActionInput{Flag: "--after", Format: "RFC3339"}) ||
		advanced.Next.Inputs[1] != (debugIncidentActionInput{Flag: "--rollback-operation", Format: "UUID"}) ||
		!strings.HasSuffix(advanced.Next.Command, ` --after "$CHANGE_TIME"`) || reads.Load() <= checksBefore {
		t.Fatalf("initial continue exit=%d error=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	checksBefore = reads.Load()
	out.Reset()
	actionableArgs := []string{"debug", "continue", "--latest", "--actionable", "--root", filepath.Dir(path), "--app", "checkout", "--environment", "staging"}
	if code := Run(actionableArgs); code != 0 || reads.Load() != checksBefore ||
		!strings.Contains(out.String(), "Incident directory \""+path+"\"") ||
		!strings.Contains(out.String(), "Set CHANGE_TIME") || !strings.Contains(out.String(), "--rollback-operation") {
		t.Fatalf("continue did not prompt for missing change offline: exit=%d stdout=%s", code, &out)
	}
	out.Reset()
	previewArgs := append(append([]string{"--json"}, actionableArgs...), "--dry-run")
	code = Run(previewArgs)
	var manualPlan debugIncidentContinuationPreview
	if err := json.Unmarshal(out.Bytes(), &manualPlan); err != nil || code != 0 || manualPlan.IncidentDir != path ||
		manualPlan.ActionTaken != "none" || manualPlan.Action != "none" || manualPlan.Reason != "manual_action" ||
		manualPlan.Command != "" || manualPlan.Next.Kind != "provide_change" || len(manualPlan.Next.Inputs) != 2 ||
		reads.Load() != checksBefore {
		t.Fatalf("preview should show the required change input offline: exit=%d decode=%v stdout=%s", code, err, &out)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "incidents", "note", "--incident-dir", path, "--kind", "next_step", "--text", "Verify recovery"})
	var followUp debugIncidentNoteReceipt
	if err := json.Unmarshal(out.Bytes(), &followUp); err != nil || code != 0 || followUp.NoteID == "" {
		t.Fatalf("create follow-up: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	linkedContinue := append(slices.Clone(continueArgs), "--for-follow-up", followUp.NoteID)
	code = Run(linkedContinue)
	var needChange debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &needChange); err != nil || code != 0 || needChange.ActionTaken != "none" ||
		needChange.Next.Kind != "provide_change" || reads.Load() != checksBefore ||
		!strings.HasSuffix(needChange.Next.Command, ` --after "$CHANGE_TIME" --for-follow-up `+followUp.NoteID) {
		t.Fatalf("change handoff dropped the follow-up: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	for _, invalid := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--after="}, "--after requires an RFC3339 timestamp"},
		{[]string{"--after", time.Now().Add(time.Hour).Format(time.RFC3339)}, "--after requires an RFC3339 timestamp"},
		{[]string{"--rollback-operation", "not-a-uuid"}, "--rollback-operation requires an exact rollback operation UUID"},
		{[]string{"--rollback-operation", rollbackID, "--after="}, "mutually exclusive"},
		{[]string{"--expect-plan", "not-a-fingerprint"}, "--expect-plan requires a SHA-256 plan fingerprint"},
	} {
		stderr.Reset()
		if code := Run(append(continueArgs[1:], invalid.flags...)); code != 1 ||
			reads.Load() != checksBefore || !strings.Contains(stderr.String(), invalid.want) {
			t.Fatalf("invalid continue flags %v exit=%d stderr=%s", invalid.flags, code, &stderr)
		}
	}

	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.root.Close() }()
	digest := debugVerificationIncidentDigest(original)
	out.Reset()
	stderr.Reset()
	after := time.Now().UTC().Format(time.RFC3339Nano)
	for _, input := range [][]string{{"--after", after}, {"--rollback-operation", rollbackID}} {
		out.Reset()
		args := append(append([]string{}, previewArgs...), input...)
		code := Run(append(args, "--wait", "2m"))
		var plan debugIncidentContinuationPreview
		command := " debug continue --incident-dir " + recoveryArgument(path) + " " + input[0] + " " + recoveryArgument(input[1]) + " --wait 2m0s"
		if err := json.Unmarshal(out.Bytes(), &plan); err != nil || code != 0 || plan.IncidentDir != path ||
			plan.ActionTaken != "none" || plan.Action != "verify" || len(plan.Fingerprint) != 64 ||
			!strings.HasSuffix(plan.Command, command+" --expect-plan "+plan.Fingerprint) ||
			reads.Load() != checksBefore {
			t.Fatalf("preview did not pin the verification and its options: exit=%d decode=%v stdout=%s", code, err, &out)
		}
	}
	reports, err := dir.reportNames()
	if err != nil || len(reports) != 1 {
		t.Fatalf("preview changed the saved verification reports: %v %v", reports, err)
	}
	verificationArgs := append(linkedContinue, "--after", after)
	out.Reset()
	code = Run(append(verificationArgs, "--dry-run"))
	var approved debugIncidentContinuationPreview
	if err := json.Unmarshal(out.Bytes(), &approved); err != nil || code != 0 || len(approved.Fingerprint) != 64 {
		t.Fatalf("expected a verification fingerprint: exit=%d decode=%v stdout=%s", code, err, &out)
	}
	guarded := append(verificationArgs, "--expect-plan", approved.Fingerprint)
	checkChanged := func(t *testing.T, args []string) debugIncidentContinuationPreview {
		t.Helper()
		out.Reset()
		code := Run(args)
		var changed debugIncidentContinuationPreview
		if err := json.Unmarshal(out.Bytes(), &changed); err != nil || code != 1 ||
			changed.Outcome != "plan_changed" || changed.ActionTaken != "none" || changed.Action != "verify" ||
			changed.Fingerprint == "" || changed.Fingerprint == approved.Fingerprint ||
			!strings.HasSuffix(changed.Command, " --expect-plan "+changed.Fingerprint) || reads.Load() != checksBefore {
			t.Fatalf("stale plan should return a fresh preview before API calls: exit=%d decode=%v stdout=%s", code, err, &out)
		}
		return changed
	}
	checkChanged(t, append(guarded, "--wait", "1m"))
	t.Run("recheck after changing the API endpoint", func(t *testing.T) {
		var otherReads atomic.Int32
		otherServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			otherReads.Add(1)
			http.NotFound(w, r)
		}))
		defer otherServer.Close()
		t.Setenv("GREGALE_API_URL", otherServer.URL)
		checkChanged(t, guarded)
		if otherReads.Load() != 0 {
			t.Fatal("the guarded command contacted the new endpoint before rejecting the plan")
		}
	})
	reportPath := filepath.Join(path, reports[0])
	reportBytes, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	// Change the saved report bytes while retaining the same verdict and stage.
	if err := os.WriteFile(reportPath, append(reportBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	refreshed := checkChanged(t, guarded)
	if current, err := dir.reportNames(); err != nil || len(current) != 1 {
		t.Fatalf("a stale plan wrote verification artifacts: %v %v", current, err)
	}
	out.Reset()
	code = Run(append(verificationArgs, "--expect-plan", refreshed.Fingerprint))
	var supplied debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &supplied); err != nil || code != 0 || supplied.ActionTaken != "verify" ||
		supplied.Next.Reason != "post_change_window_pending" || supplied.Next.Kind != "resume_verification" ||
		supplied.Next.RetryAt == nil || len(supplied.Next.Inputs) != 0 ||
		supplied.FollowUpProgress == nil || supplied.FollowUpProgress.FollowUpNoteID != followUp.NoteID || supplied.FollowUpProgress.ResultNoteID == "" {
		t.Fatalf("continue with a change time exit=%d error=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	first, err := dir.latestReport(digest)
	if err != nil || first.Resume == nil || first.Resume.After == nil || first.Resume.After.Format(time.RFC3339Nano) != after {
		t.Fatalf("continue did not save the change time: %+v %v", first, err)
	}
	for _, tc := range []struct {
		name, command, wait string
		expectPlan          bool
		keepCompletedCheck  bool
	}{
		{name: "guarded continue", command: "continue", wait: "5s", expectPlan: true},
		{name: "continue", command: "continue", wait: "5s"},
		{name: "verify", command: "verify", wait: "5s"},
		{name: "verify with a shorter wait than the cooldown", command: "verify", wait: "50ms"},
		{name: "verify after a completed check", command: "verify", wait: "5s", keepCompletedCheck: true},
		{name: "continue after a completed check", command: "continue", wait: "5s", keepCompletedCheck: true},
	} {
		t.Run(tc.name+" stops when the follow-up closes during the wait", func(t *testing.T) {
			incidentPath := filepath.Join(t.TempDir(), "incident")
			incident, err := openDebugIncidentDirectory(incidentPath, true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = incident.root.Close() })
			if err := incident.writeArtifact(debugIncidentBundleName, original); err != nil {
				t.Fatal(err)
			}
			step, err := incident.appendNote(debugIncidentNote{
				SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: digest, Kind: "next_step", Text: "Verify recovery.",
			})
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"debug", tc.command, "--incident-dir", incidentPath, "--for-follow-up", step.NoteID, "--wait", tc.wait}
			waitMarker := "Waiting until the saved retry time"
			if tc.keepCompletedCheck {
				args = append(args, "--after", after)
				healthRateLimited.Store(true)
				t.Cleanup(func() { healthRateLimited.Store(false) })
				waitMarker = "Waiting — The scoped health assessment is unavailable."
			} else {
				pending := first
				result := *first.RecoveryVerification
				result.RetryAt = new(time.Now().Add(2 * time.Second).UTC())
				pending.RecoveryVerification = &result
				reportPath, err := incident.appendReport(pending)
				if err != nil {
					t.Fatal(err)
				}
				if tc.command == "verify" {
					args = append(args, "--resume", reportPath)
				}
			}
			if tc.expectPlan {
				out.Reset()
				var preview debugIncidentContinuationPreview
				code := Run(append(append([]string{"--json"}, args...), "--dry-run"))
				if err := json.Unmarshal(out.Bytes(), &preview); err != nil || code != 0 || preview.Action != "resume_verification" || preview.Fingerprint == "" {
					t.Fatalf("failed to preview the open follow-up: exit=%d decode=%v output=%s", code, err, &out)
				}
				args = append(args, "--expect-plan", preview.Fingerprint)
			}

			var closed bool
			waitWriter := &debugContinueWaitWriter{Buffer: &stderr, marker: waitMarker, onWait: func() {
				_, err := incident.appendNote(debugIncidentNote{
					SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: digest, Kind: "test_result",
					Text: "The team confirmed recovery.", Completes: step.NoteID,
				})
				if err != nil {
					t.Errorf("close the follow-up: %v", err)
				}
				closed = err == nil
			}}
			priorReads := reads.Load()
			out.Reset()
			stderr.Reset()
			savedStderr := osStderr
			osStderr = waitWriter
			defer func() { osStderr = savedStderr }()
			code := Run(args)
			osStderr = savedStderr
			wantCode, wantReads := 1, int32(0)
			message, want := stderr.String(), "no open follow-up"
			if tc.expectPlan {
				message, want = out.String(), "The selected follow-up is no longer open."
			}
			if tc.keepCompletedCheck {
				wantReads = 3
				wantCode = 2
				if tc.command == "continue" {
					wantCode = 0
				}
				want = "Could not record follow-up progress: no open follow-up"
			}
			if code != wantCode || !closed || reads.Load()-priorReads != wantReads || !strings.Contains(message, want) ||
				strings.Contains(out.String(), " --for-follow-up "+step.NoteID) {
				t.Fatalf("closed follow-up did not stop the wait: exit=%d closed=%v reads=%d stdout=%s stderr=%s", code, closed, reads.Load()-priorReads, &out, &stderr)
			}
			reports, err := incident.reportNames()
			if err != nil || len(reports) != 1 {
				t.Fatalf("expected one saved verification: reports=%v error=%v", reports, err)
			}
			if tc.keepCompletedCheck {
				saved, err := incident.readReport(reports[0])
				if err != nil || saved.Reason != "health_unavailable" || saved.RetryAt == nil || saved.WaitTimedOut {
					t.Fatalf("closure lost the completed check: report=%+v error=%v", saved, err)
				}
			}

			if !tc.expectPlan {
				return
			}
			out.Reset()
			code = Run(append([]string{"--json"}, args...))
			var changed debugIncidentContinuationPreview
			if err := json.Unmarshal(out.Bytes(), &changed); err != nil || code != 1 || reads.Load() != priorReads ||
				changed.ActionTaken != "none" || changed.Action != "none" || changed.Reason != debugIncidentFollowUpUnavailable ||
				changed.Outcome != debugIncidentPlanChanged || changed.Command != "" {
				t.Fatalf("closed follow-up did not return a changed plan: exit=%d decode=%v output=%s", code, err, &out)
			}
		})
	}
	t.Run("receipt shows the saved report despite a faster clock", func(t *testing.T) {
		secondPath := filepath.Join(t.TempDir(), "incident")
		second, err := openDebugIncidentDirectory(secondPath, true)
		if err != nil {
			t.Fatal(err)
		}
		defer second.root.Close()
		if err := second.writeArtifact(debugIncidentBundleName, original); err != nil {
			t.Fatal(err)
		}
		peer := first
		peerResult := *first.RecoveryVerification
		peerResult.CheckedAt = first.CheckedAt.Add(time.Hour)
		peerResult.Verdict, peerResult.Reason, peerResult.Summary = "recovered", "http_5xx_below_threshold", "The peer observed recovery."
		peer.RecoveryVerification, peer.Resume = &peerResult, nil
		peerPath, err := second.appendReport(peer)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"--json", "debug", "continue", "--incident-dir", secondPath, "--after", after}
		out.Reset()
		code := Run(args)
		var receipt debugIncidentContinuation
		if err := json.Unmarshal(out.Bytes(), &receipt); code != 0 || err != nil || receipt.ActionTaken != "verify" ||
			receipt.Verdict != "inconclusive" || receipt.Next.Reason != "post_change_window_pending" {
			t.Fatalf("continue returned a stale verdict: exit=%d decode=%v stdout=%s", code, err, &out)
		}
		names, err := second.reportNames()
		if err != nil || len(names) != 2 {
			t.Fatalf("expected both reports: %v %v", names, err)
		}
		current := names[0]
		if current == filepath.Base(peerPath) {
			current = names[1]
		}
		if !strings.HasSuffix(receipt.Next.Command, " --resume "+recoveryArgument(filepath.Join(secondPath, current))) {
			t.Fatalf("the receipt did not pin the retry to the report just saved: %+v", receipt.Next)
		}

		// The eligible retry saves a fresh check, then the new retry time
		// defers the next command to that exact report.
		eligible, err := second.readReport(current)
		if err != nil {
			t.Fatal(err)
		}
		eligible.CheckedAt = time.Now().UTC()
		eligible.RetryAt = nil
		retryPath, err := second.appendReport(eligible)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, filepath.Base(retryPath))
		for _, live := range []bool{true, false} {
			priorReads := reads.Load()
			out.Reset()
			code = Run([]string{"--json", "debug", "verify", "--incident-dir", secondPath, "--resume", retryPath})
			var retry debugVerificationReport
			if err := json.Unmarshal(out.Bytes(), &retry); code != 2 || err != nil || retry.Reason != "post_change_window_pending" ||
				(reads.Load() > priorReads) != live {
				t.Fatalf("explicit retry (live=%t) exit=%d decode=%v stdout=%s", live, code, err, &out)
			}
			saved, err := second.reportNames()
			if live {
				if err != nil || len(saved) != len(names)+1 {
					t.Fatalf("expected one new exact retry report: %v %v", saved, err)
				}
				for _, name := range saved {
					if !slices.Contains(names, name) {
						retryPath = filepath.Join(secondPath, name)
					}
				}
			} else if err != nil || !slices.Equal(saved, names) {
				t.Fatalf("deferred retry changed the saved history: %v %v", saved, err)
			}
			if !strings.HasSuffix(retry.NextCommand, " --resume "+recoveryArgument(retryPath)) {
				t.Fatalf("retry lost the path to the exact saved report: %q", retry.NextCommand)
			}
			names = saved
		}
	})
	t.Run("recheck during publication", func(t *testing.T) {
		secondPath := filepath.Join(t.TempDir(), "incident")
		second, err := openDebugIncidentDirectory(secondPath, true)
		if err != nil {
			t.Fatal(err)
		}
		defer second.root.Close()
		if err := second.writeArtifact(debugIncidentBundleName, original); err != nil {
			t.Fatal(err)
		}
		args := []string{"--json", "debug", "continue", "--incident-dir", secondPath, "--after", after}
		out.Reset()
		if code := Run(append(args, "--dry-run")); code != 0 {
			t.Fatalf("preview exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
		var preview debugIncidentContinuationPreview
		if err := json.Unmarshal(out.Bytes(), &preview); err != nil || preview.Fingerprint == "" {
			t.Fatalf("missing preview fingerprint: %v %s", err, &out)
		}
		publish := func() {
			if _, err := second.appendReport(first); err != nil {
				t.Errorf("intervening verification could not be saved: %v", err)
			}
		}
		afterHealthRead.Store(&publish)
		out.Reset()
		code := Run(append(args, "--expect-plan", preview.Fingerprint))
		var stale debugIncidentContinuationPreview
		if err := json.Unmarshal(out.Bytes(), &stale); err != nil || code != 1 ||
			stale.Outcome != "plan_changed" || stale.ActionTaken != "none" || stale.Fingerprint == preview.Fingerprint {
			t.Fatalf("in-flight verification published a stale report: exit=%d decode=%v stdout=%s", code, err, &out)
		}
		if names, err := second.reportNames(); err != nil || len(names) != 1 {
			t.Fatalf("expected only the intervening report: %v %v", names, err)
		}
	})
	t.Run("verification leaves a completed follow-up closed", func(t *testing.T) {
		second, err := openDebugIncidentDirectory(filepath.Join(t.TempDir(), "incident"), true)
		if err != nil {
			t.Fatal(err)
		}
		defer second.root.Close()
		if err := second.writeArtifact(debugIncidentBundleName, original); err != nil {
			t.Fatal(err)
		}
		step, err := second.appendNote(debugIncidentNote{SchemaVersion: debugIncidentNoteSchema,
			IncidentSHA256: digest, Kind: "next_step", Text: "Verify checkout recovery"})
		if err != nil {
			t.Fatal(err)
		}
		complete := func() {
			if _, err := second.appendNote(debugIncidentNote{SchemaVersion: debugIncidentNoteSchema,
				IncidentSHA256: digest, Kind: "test_result", Text: "Closed during verification", Completes: step.NoteID}); err != nil {
				t.Errorf("could not complete the follow-up during the health read: %v", err)
			}
		}
		afterHealthRead.Store(&complete)
		t.Cleanup(func() { afterHealthRead.Store(nil) })
		out.Reset()
		code := Run([]string{"--json", "debug", "verify", "--incident-dir", second.path, "--after", after, "--for-follow-up", step.NoteID})
		var verification debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &verification); err != nil || code != 2 || verification.FollowUpProgress == nil ||
			verification.FollowUpProgress.ResultNoteID != "" || !strings.Contains(verification.FollowUpProgress.Error, "already completed") {
			t.Fatalf("verification accepted progress on a completed step: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		if reports, err := second.reportNames(); err != nil || len(reports) != 1 {
			t.Fatalf("expected verification to be saved: reports=%v err=%v", reports, err)
		}
		if notes, err := second.artifactNames(debugIncidentNotePrefix); err != nil || len(notes) != 2 {
			t.Fatalf("expected only the step and its completion: notes=%v err=%v", notes, err)
		}
	})
	out.Reset()
	checksBefore = reads.Load()
	code = Run(append(latestArgs, "--wait", "1ns"))
	var resumed debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &resumed); err != nil || code != 2 || resumed.RecoveryVerification == nil ||
		reads.Load() != checksBefore || !resumed.WaitTimedOut || !resumed.CheckedAt.Equal(first.CheckedAt) ||
		resumed.Resume == nil || resumed.Resume.After == nil || !resumed.Resume.After.Equal(*first.Resume.After) {
		t.Fatalf("directory resume exit=%d error=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	// Advance the saved eligibility time while retaining the original change options.
	eligible := resumed
	copyOfCheck := *resumed.RecoveryVerification
	eligible.RecoveryVerification = &copyOfCheck
	eligible.CheckedAt = time.Now().UTC()
	eligible.RetryAt = new(eligible.CheckedAt)
	eligible.WaitTimedOut = false
	if _, err := dir.appendReport(eligible); err != nil {
		t.Fatal(err)
	}
	t.Run("expired wait reuses verification without reporting an action", func(t *testing.T) {
		reports, err := dir.reportNames()
		if err != nil {
			t.Fatal(err)
		}
		priorReads := reads.Load()
		out.Reset()
		code := Run(append(slices.Clone(continueArgs), "--wait", "1ns"))
		var deferred debugIncidentContinuation
		if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 0 || deferred.ActionTaken != "none" ||
			!deferred.WaitTimedOut || !deferred.RecordedAt.Equal(eligible.CheckedAt) || reads.Load() != priorReads {
			t.Fatalf("deferred continuation exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		if after, err := dir.reportNames(); err != nil || !slices.Equal(after, reports) {
			t.Fatalf("deferred continuation changed verification history: %v %v", after, err)
		}
	})
	checksBefore = reads.Load()
	out.Reset()
	code = Run(continueArgs)
	var advancedRetry debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &advancedRetry); err != nil || code != 0 ||
		advancedRetry.ActionTaken != "resume_verification" || advancedRetry.Next.Reason != first.Reason ||
		advancedRetry.Next.RetryAt == nil || reads.Load() <= checksBefore {
		t.Fatalf("eligible continue exit=%d error=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	latest, err := dir.latestReport(digest)
	if err != nil || latest.Resume == nil || latest.Resume.After == nil || !latest.Resume.After.Equal(*first.Resume.After) {
		t.Fatalf("continue did not preserve the original change time: %+v %v", latest, err)
	}
	out.Reset()
	code = Run(append(continueArgs, "--rollback-operation", rollbackID))
	var rollback debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &rollback); err != nil || code != 0 || rollback.ActionTaken != "verify" ||
		rollback.Next.Reason != "rollback_pending" || rollback.Next.Kind != "resume_verification" {
		t.Fatalf("continue with rollback exit=%d error=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	latest, err = dir.latestReport(digest)
	if err != nil || latest.Resume == nil || latest.Resume.RollbackOperationID != rollbackID || latest.Resume.After != nil {
		t.Fatalf("continue did not save the rollback operation: %+v %v", latest, err)
	}
	rolloutStarted.Store(true)
	out.Reset()
	code = Run([]string{"--json", "debug", "verify", "--incident-dir", path})
	var pending debugVerificationReport
	inspectCommand := " release get " + rolloutID
	if err := json.Unmarshal(out.Bytes(), &pending); err != nil || code != 2 ||
		pending.Reason != "change_time_unavailable" || pending.ChangeDetection == nil ||
		pending.ChangeDetection.Reason != "rollout_in_progress" || pending.ChangeDetection.DeploymentID != rolloutID ||
		!strings.HasSuffix(pending.NextCommand, inspectCommand) {
		t.Fatalf("verification did not explain the ongoing rollout: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "https://offline.example.invalid")
	out.Reset()
	code = Run([]string{"--json", "debug", "status", "--incident-dir", path})
	var savedStatus debugIncidentStatus
	if err := json.Unmarshal(out.Bytes(), &savedStatus); err != nil || code != 0 ||
		savedStatus.ChangeDetection == nil || savedStatus.ChangeDetection.Reason != "rollout_in_progress" ||
		savedStatus.Next.Kind != "inspect_rollout" || !strings.HasSuffix(savedStatus.Next.Command, inspectCommand) {
		t.Fatalf("offline status lost the rollout evidence: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	reports, err = dir.reportNames()
	if err != nil || len(reports) != 6 {
		t.Fatalf("expected the ongoing rollout check to be saved: %v %v", reports, err)
	}
	out.Reset()
	code = Run([]string{"debug", "verify", "--report", filepath.Join(path, reports[len(reports)-1])})
	if code != 2 || !strings.Contains(out.String(), "rollout is still in progress") ||
		!strings.Contains(out.String(), "Serving deployments  "+rolloutID) || !strings.Contains(out.String(), inspectCommand) {
		t.Fatalf("offline report review lost rollout guidance: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "handoff", "--incident-dir", path})
	var handoff debugHandoffReport
	if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || code != 0 || len(handoff.Timeline) != 6 ||
		handoff.Latest == nil || !handoff.Latest.CheckedAt.Equal(pending.CheckedAt) ||
		handoff.Latest.ChangeDetection == nil || handoff.Latest.ChangeDetection.DeploymentID != rolloutID ||
		handoff.Incident.Finding != "Recurring checkout 5xx." ||
		handoff.Timeline[0].Association != "bundle_digest" {
		t.Fatalf("directory handoff exit=%d error=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	out.Reset()
	waitArgs := []string{"--json", "debug", "verify", "--incident-dir", path, "--wait", "1s"}
	code = Run(waitArgs)
	var timedOut debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &timedOut); err != nil || code != 2 || !timedOut.WaitTimedOut ||
		timedOut.RetryAt == nil || timedOut.Resume == nil || timedOut.Resume.Rollout == nil ||
		timedOut.Resume.Rollout.DeploymentID != rolloutID || !timedOut.Resume.Rollout.CompletedAt.IsZero() ||
		!strings.HasSuffix(timedOut.NextCommand, " --resume-latest --wait 1s") {
		t.Fatalf("rollout wait lost its pinned retry: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "status", "--incident-dir", path})
	if err := json.Unmarshal(out.Bytes(), &savedStatus); err != nil || code != 0 ||
		savedStatus.Next.Kind != "resume_verification" || savedStatus.Next.RetryAt == nil || !savedStatus.Next.RetryAt.Equal(*timedOut.RetryAt) {
		t.Fatalf("status lost the saved rollout retry: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	latest, err = dir.latestReport(digest)
	if err != nil {
		t.Fatal(err)
	}
	// Record a fresh eligible observation to advance the fixture.
	latest.CheckedAt = time.Now().UTC()
	latest.RetryAt = new(latest.CheckedAt)
	if _, err = dir.appendReport(latest); err != nil {
		t.Fatal(err)
	}
	scopeRateLimited.Store(true)
	out.Reset()
	start := time.Now()
	code = Run(append(slices.Clone(latestArgs), "--wait", "1s"))
	scopeRateLimited.Store(false)
	var limited debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &limited); err != nil || code != 2 || !limited.WaitTimedOut ||
		limited.RetryAt == nil || limited.RetryAt.Sub(start) < 90*time.Second || !limited.CheckedAt.Equal(latest.CheckedAt) {
		t.Fatalf("resumed verification lost the first backoff: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	checksBefore = reads.Load()
	out.Reset()
	code = Run(continueArgs)
	var rateDeferred debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &rateDeferred); err != nil || code != 0 || rateDeferred.ActionTaken != "none" ||
		reads.Load() != checksBefore || rateDeferred.Next.RetryAt == nil || !rateDeferred.Next.RetryAt.Equal(*limited.RetryAt) {
		t.Fatalf("continue ignored the saved verify backoff: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	latest.CheckedAt = time.Now().UTC()
	latest.RetryAt = new(latest.CheckedAt)
	if _, err := dir.appendReport(latest); err != nil {
		t.Fatal(err)
	}
	completedAt = latest.CheckedAt
	rolloutCompleted.Store(true)
	out.Reset()
	code = Run(latestArgs)
	var completed debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &completed); err != nil || code != 2 || completed.Reason != "post_change_window_pending" ||
		completed.Change == nil || completed.Change.DeploymentID != rolloutID || !completed.Change.At.Equal(completedAt) ||
		completed.Resume == nil || completed.Resume.Rollout == nil || !completed.Resume.Rollout.CompletedAt.Equal(completedAt) {
		t.Fatalf("resume did not follow the rollout into its post-change window: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	latest, err = dir.latestReport(digest)
	if err != nil {
		t.Fatal(err)
	}
	latest.CheckedAt = time.Now().UTC()
	latest.RetryAt = new(latest.CheckedAt)
	if _, err = dir.appendReport(latest); err != nil {
		t.Fatal(err)
	}
	replaced.Store(true)
	multipleReplacements.Store(true)
	out.Reset()
	saveLatestArgs := append(slices.Clone(latestArgs), "--save-on-failure", "--for-follow-up", followUp.NoteID)
	followUpOptions := " --save-on-failure --for-follow-up " + followUp.NoteID
	code = Run(saveLatestArgs)
	var stopped debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &stopped); err != nil || code != 2 || stopped.Reason != "saved_rollout_not_serving" ||
		stopped.RolloutReplacement == nil || stopped.RolloutReplacement.PreviousDeploymentID != rolloutID ||
		!slices.Equal(stopped.RolloutReplacement.CandidateDeploymentIDs, []string{replacementID, otherID}) ||
		stopped.FollowUpProgress == nil || stopped.FollowUpProgress.ResultNoteID == "" ||
		!strings.HasSuffix(stopped.NextCommand, ` --follow-replacement "$DEPLOYMENT_ID"`+followUpOptions) {
		t.Fatalf("verification lost its replacement candidates: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "status", "--incident-dir", path})
	var replacementStatus debugIncidentStatus
	if err := json.Unmarshal(out.Bytes(), &replacementStatus); err != nil || code != 0 ||
		replacementStatus.Next.Kind != "choose_replacement" || replacementStatus.Next.DeploymentID != "" ||
		replacementStatus.RolloutReplacement == nil || !slices.Equal(replacementStatus.RolloutReplacement.CandidateDeploymentIDs, []string{replacementID, otherID}) {
		t.Fatalf("ambiguous status selected a replacement: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	checksBefore = reads.Load()
	out.Reset()
	code = Run(append(slices.Clone(continueArgs), "--save-on-failure"))
	var manual debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &manual); err != nil || code != 0 || manual.ActionTaken != "none" || reads.Load() != checksBefore ||
		manual.Next.Kind != "choose_replacement" || !strings.HasSuffix(manual.Next.Command, ` --follow-replacement "$DEPLOYMENT_ID" --save-on-failure`) {
		t.Fatalf("continue selected a replacement without an explicit ID: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	otherArgs := append(slices.Clone(continueArgs), "--follow-replacement", otherID)
	code = Run(append(otherArgs, "--dry-run"))
	var preview debugIncidentContinuationPreview
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || code != 0 || preview.Action != "follow_replacement" ||
		preview.Fingerprint == "" || reads.Load() != checksBefore {
		t.Fatalf("failed to preview the selected replacement offline: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	multipleReplacements.Store(false)
	out.Reset()
	code = Run(saveLatestArgs)
	stopped = debugVerificationReport{}
	if err := json.Unmarshal(out.Bytes(), &stopped); err != nil || code != 2 || stopped.RolloutReplacement == nil ||
		!slices.Equal(stopped.RolloutReplacement.CandidateDeploymentIDs, []string{replacementID}) ||
		!strings.HasSuffix(stopped.NextCommand, " --follow-replacement "+replacementID+followUpOptions) {
		t.Fatalf("verification did not recommend the exact replacement: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	checksBefore = reads.Load()
	out.Reset()
	code = Run(append(otherArgs, "--expect-plan", preview.Fingerprint))
	var stale debugIncidentContinuationPreview
	if err := json.Unmarshal(out.Bytes(), &stale); err != nil || code != 1 || stale.Outcome != "plan_changed" ||
		stale.Next.Kind != "follow_replacement" || stale.Next.DeploymentID != replacementID || reads.Load() != checksBefore {
		t.Fatalf("stale preview attempted to follow a replacement: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	followArgs := append(slices.Clone(continueArgs), "--follow-replacement", replacementID, "--save-on-failure", "--for-follow-up", followUp.NoteID)
	code = Run(append(slices.Clone(followArgs), "--dry-run"))
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || code != 0 || !strings.Contains(preview.Command, followUpOptions+" --expect-plan ") {
		t.Fatalf("replacement plan dropped the follow-up: exit=%d decode=%v stdout=%s", code, err, &out)
	}
	out.Reset()
	code = Run(append(followArgs, "--expect-plan", preview.Fingerprint))
	var followed debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &followed); err != nil || code != 0 || followed.ActionTaken != "follow_replacement" ||
		followed.Next.Reason != "rollout_pending" || followed.Next.Kind != "resume_verification" || followed.Next.RetryAt == nil ||
		!strings.HasSuffix(followed.Next.Command, followUpOptions) || !strings.Contains(followed.Next.Command, " --resume ") ||
		followed.FollowUpProgress == nil || followed.FollowUpProgress.FollowUpNoteID != followUp.NoteID || followed.FollowUpProgress.ResultNoteID == "" {
		t.Fatalf("continue did not verify the selected replacement: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	latest, err = dir.latestReport(digest)
	if err != nil || latest.Resume == nil || latest.Resume.Rollout == nil || latest.Resume.Rollout.DeploymentID != replacementID {
		t.Fatalf("continue did not save the exact replacement for retry: %+v %v", latest, err)
	}
	wantTarget := debugVerificationTarget{DeploymentID: replacementID, ReplacementOf: rolloutID}
	if latest.VerificationTarget == nil || *latest.VerificationTarget != wantTarget {
		t.Fatalf("saved verification lost the replacement link: %+v", latest.VerificationTarget)
	}
	checksBefore = reads.Load()
	for _, dryRun := range []bool{false, true} {
		args := append(slices.Clone(continueArgs), "--save-on-failure")
		if dryRun {
			args = append(args, "--dry-run")
		}
		out.Reset()
		code = Run(args)
		var deferred debugIncidentContinuation
		if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 0 || deferred.ActionTaken != "none" ||
			reads.Load() != checksBefore || deferred.Next.Kind != "resume_verification" ||
			!strings.HasSuffix(deferred.Next.Command, " --save-on-failure") {
			t.Fatalf("deferred verification (dry run %t) lost the evidence option: exit=%d decode=%v stdout=%s", dryRun, code, err, &out)
		}
	}
	latest.CheckedAt = time.Now().UTC()
	latest.RetryAt = new(latest.CheckedAt)
	pendingReplacementPath, err := dir.appendReport(latest)
	if err != nil {
		t.Fatal(err)
	}
	replacementCompletedAt = latest.CheckedAt
	replacementCompleted.Store(true)
	out.Reset()
	code = Run(latestArgs)
	var replacementRetry debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &replacementRetry); err != nil || code != 2 ||
		replacementRetry.Reason != "post_change_window_pending" || replacementRetry.Change == nil ||
		replacementRetry.VerificationTarget == nil || *replacementRetry.VerificationTarget != wantTarget {
		t.Fatalf("fresh retry lost the replacement link: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	checksBefore = reads.Load()
	out.Reset()
	code = Run([]string{"--json", "debug", "verify", "--incident-dir", path, "--resume", pendingReplacementPath})
	var pendingRetry debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &pendingRetry); err != nil || code != 2 || reads.Load() != checksBefore ||
		replacementRetry.RetryAt == nil || pendingRetry.RetryAt == nil || !pendingRetry.RetryAt.Equal(*replacementRetry.RetryAt) ||
		pendingRetry.Resume == nil || pendingRetry.Resume.Rollout == nil || !pendingRetry.Resume.Rollout.CompletedAt.IsZero() {
		t.Fatalf("pending pin bypassed the confirmed rollout's retry time: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	stderr.Reset()
	if code := Run(capture[1:]); code != 1 || !strings.Contains(stderr.String(), "already has a bundle") {
		t.Fatalf("duplicate capture exit=%d stderr=%s", code, &stderr)
	}
	if current, err := os.ReadFile(bundlePath); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("capture replaced the original bundle: %v", err)
	}
	failed := replacementRetry
	failedVerification := *replacementRetry.RecoveryVerification
	failed.RecoveryVerification = &failedVerification
	failed.Verdict, failed.Reason, failed.Summary = "still_failing", "http_5xx_threshold_met", "The replacement still serves 5xx errors."
	failed.CheckedAt = failed.CheckedAt.Add(10 * time.Minute)
	failed.RetryAt, failed.Resume = nil, nil
	failed.Recovery = mcpmanagement.RequestEvidenceRecovery("checkout", "replacement-request")
	if _, err := dir.appendReport(failed); err != nil {
		t.Fatal(err)
	}
	statusArgs := []string{"--json", "debug", "status", "--incident-dir", path}
	checksBefore = reads.Load()
	out.Reset()
	code = Run(statusArgs)
	var emptyEvidence debugIncidentStatus
	if err := json.Unmarshal(out.Bytes(), &emptyEvidence); err != nil || code != 0 || emptyEvidence.InvestigationEvidence == nil ||
		emptyEvidence.InvestigationEvidence.State != "not_collected" || emptyEvidence.Next.Kind != "collect_investigation" ||
		emptyEvidence.EvidenceSummary == nil || len(emptyEvidence.EvidenceSummary.Findings) != 1 ||
		len(emptyEvidence.EvidenceSummary.Gaps) != 2 ||
		!strings.HasSuffix(emptyEvidence.Next.Command, " --save") || reads.Load() != checksBefore {
		t.Fatalf("status did not direct the first collection: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	code = Run([]string{"debug", "evidence", "--incident-dir", path, "--summary"})
	var emptyBatch debugEvidenceBatch
	if err := json.Unmarshal(out.Bytes(), &emptyBatch); err != nil || code != 1 || len(emptyBatch.Results) != 3 ||
		len(emptyBatch.Results[0].Value) == 0 || emptyBatch.Results[1].Error == "" || emptyBatch.Results[2].Error == "" ||
		reads.Load() != checksBefore {
		t.Fatalf("missing evidence hid the saved failed check: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	investigate := []string{"--json", "debug", "investigate", "--incident-dir", path}
	var requestArtifact, diffArtifact string
	for _, expired := range []bool{false, true} {
		requestExpired.Store(expired)
		diffUnavailable.Store(!expired)
		out.Reset()
		code = Run(append(investigate, "--save"))
		var evidence debugInvestigateReceipt
		wantRequest, wantDiff := "available", "unavailable"
		if expired {
			wantRequest, wantDiff = "evidence_expired", "available"
		}
		if err := json.Unmarshal(out.Bytes(), &evidence); err != nil || code != 0 || evidence.Result.Status != "partial" ||
			len(evidence.Result.Verifications) != 1 || evidence.Result.Verifications[0].Request.Status != wantRequest ||
			evidence.Result.Verifications[0].ReleaseDiff.Status != wantDiff || evidence.SavedArtifact == "" {
			t.Fatalf("investigation lost one evidence result: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		if info, err := os.Stat(evidence.SavedArtifact); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("investigation was not saved privately: %v %v", info, err)
		}
		if !expired {
			requestArtifact = filepath.Base(evidence.SavedArtifact)
			checksBefore = reads.Load()
			out.Reset()
			code = Run(statusArgs)
			var partial debugIncidentStatus
			if err := json.Unmarshal(out.Bytes(), &partial); err != nil || code != 0 || partial.InvestigationEvidence == nil ||
				partial.InvestigationEvidence.State != "partial" || partial.InvestigationEvidence.Request.SavedAt.IsZero() ||
				!partial.InvestigationEvidence.ReleaseDiff.Retryable || partial.InvestigationEvidence.Request.Retryable ||
				!strings.HasSuffix(partial.InvestigationEvidence.ReviewCommand, " --offline") ||
				partial.Next.Kind != "retry_investigation" || !strings.HasSuffix(partial.Next.Command, " --retry-missing") || reads.Load() != checksBefore {
				t.Fatalf("status did not identify the retryable diff: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			requestExpired.Store(true)
			diffUnavailable.Store(false)
			requestsBefore := requestEvidenceReads.Load()
			out.Reset()
			code = Run(append(investigate, "--retry-missing"))
			var retried debugInvestigateReceipt
			if err := json.Unmarshal(out.Bytes(), &retried); err != nil || code != 0 || retried.Result.Status != "available" ||
				len(retried.Result.Verifications) != 1 || retried.Result.Request != nil || retried.Result.ReleaseDiff == nil ||
				retried.SavedArtifact == "" || requestEvidenceReads.Load() != requestsBefore {
				t.Fatalf("retry did not fetch just the missing release diff: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			item := retried.Result.Verifications[0]
			if item.Request.Source != "saved" || item.Request.Summary == nil || item.Request.Summary.HTTPStatus != 503 ||
				!item.Request.ObservedAt.Equal(evidence.Result.Verifications[0].CollectedAt) || item.ReleaseDiff.Source != "live" ||
				item.ReleaseDiff.Status != "available" || item.VerificationSHA256 != evidence.Result.Verifications[0].VerificationSHA256 {
				t.Fatalf("retry lost provenance or targeted a different verification: %+v", item)
			}
		} else {
			diffArtifact = filepath.Base(evidence.SavedArtifact)
		}
	}
	checksBefore = reads.Load()
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "https://offline.example.invalid")
	out.Reset()
	code = Run(append(investigate, "--offline"))
	var offlineEvidence debugInvestigateReceipt
	if err := json.Unmarshal(out.Bytes(), &offlineEvidence); err != nil || code != 0 || offlineEvidence.Result.Status != "saved_only" ||
		len(offlineEvidence.Result.Verifications) != 3 || reads.Load() != checksBefore {
		t.Fatalf("offline investigation lost saved attempts: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	code = Run(append(investigate, "--retry-missing"))
	var noRetry debugInvestigateReceipt
	if err := json.Unmarshal(out.Bytes(), &noRetry); err != nil || code != 0 || noRetry.Result.Status != "saved_only" ||
		len(noRetry.Result.Verifications) != 3 || noRetry.SavedArtifact != "" || reads.Load() != checksBefore {
		t.Fatalf("an ineligible retry made a read or wrote a saved attempt: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	diffCommand := "release diff " + replacementID + " --against " + rolloutID + " --app checkout"
	requestCommand := "debug requests inspect -- checkout replacement-request"
	out.Reset()
	code = Run(statusArgs)
	var failedStatus debugIncidentStatus
	if err := json.Unmarshal(out.Bytes(), &failedStatus); err != nil || code != 0 ||
		failedStatus.ReleaseDiff == nil || failedStatus.ReleaseDiff.DeploymentID != replacementID ||
		failedStatus.ReleaseDiff.AgainstDeploymentID != rolloutID || !strings.HasSuffix(failedStatus.ReleaseDiff.Command, diffCommand) ||
		failedStatus.InspectRequest == nil || !strings.HasSuffix(failedStatus.InspectRequest.Command, requestCommand) ||
		failedStatus.Next.Kind != "review_investigation" || !strings.HasSuffix(failedStatus.Next.Command, " --offline") ||
		failedStatus.InvestigationEvidence == nil || failedStatus.InvestigationEvidence.State != "saved" ||
		failedStatus.InvestigationEvidence.Request.Status != "evidence_expired" ||
		failedStatus.InvestigationEvidence.Request.SavedAt.IsZero() || failedStatus.InvestigationEvidence.Request.Retryable ||
		failedStatus.InvestigationEvidence.ReleaseDiff.SavedAt.IsZero() {
		t.Fatalf("status lost the exact release comparison or failing request: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	summary := failedStatus.EvidenceSummary
	if summary == nil || len(summary.Findings) != 3 || len(summary.Gaps) != 1 ||
		summary.Findings[0].Source.JSONPointer != "/summary" ||
		summary.Findings[1].Kind != "retained_request" || summary.Findings[1].Source.Artifact != requestArtifact ||
		summary.Findings[1].Source.JSONPointer != "/request/summary" ||
		summary.Findings[2].Kind != "release_diff" || summary.Findings[2].Source.Artifact != diffArtifact ||
		summary.Findings[2].Source.JSONPointer != "/release_diff/summary/dependencies/changed/0" ||
		summary.Gaps[0].Kind != "request_evidence_expired" || summary.Gaps[0].Source.Artifact != diffArtifact ||
		summary.Gaps[0].Source.JSONPointer != "/request/status" {
		t.Fatalf("status lost exact source references or saved evidence: %+v", summary)
	}
	for _, note := range append(slices.Clone(summary.Findings), summary.Gaps...) {
		source, err := os.ReadFile(filepath.Join(path, note.Source.Artifact))
		if err != nil || debugVerificationIncidentDigest(source) != note.Source.SHA256 {
			t.Fatalf("evidence reference does not match the artifact: %+v %v", note.Source, err)
		}
		if !strings.HasPrefix(note.Command, "gregale debug evidence --incident-dir "+recoveryArgument(path)+" --source ") {
			t.Fatalf("status did not attach a copyable evidence command: %q", note.Command)
		}
	}
	out.Reset()
	if code := Run([]string{"debug", "status", "--incident-dir", path}); code != 0 ||
		!strings.Contains(out.String(), diffCommand) || !strings.Contains(out.String(), requestCommand) ||
		!strings.Contains(out.String(), "evidence expired · saved at ") || !strings.Contains(out.String(), " --offline") ||
		!strings.Contains(out.String(), "What the evidence shows") || !strings.Contains(out.String(), "pg changing from 1.0 to 2.0.") ||
		!strings.Contains(out.String(), "Request replacement-request returned HTTP 503.") ||
		!strings.Contains(out.String(), "gregale debug evidence --incident-dir "+recoveryArgument(path)+" --source ") {
		t.Fatalf("status did not render both actions: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	out.Reset()
	if code := Run([]string{"debug", "handoff", "--incident-dir", path}); code != 0 ||
		!strings.Contains(out.String(), replacementID+" (replaces "+rolloutID+")") ||
		!strings.Contains(out.String(), "**Compare releases** gregale "+diffCommand) ||
		!strings.Contains(out.String(), "**Inspect failing request** gregale "+requestCommand) ||
		!strings.Contains(out.String(), "Request replacement-request (HTTP 503)") ||
		!strings.Contains(out.String(), "Request replacement-request has expired.") ||
		!strings.Contains(out.String(), "## What the evidence shows") || !strings.Contains(out.String(), "](#saved-verification-evidence)") ||
		!strings.Contains(out.String(), "**Open this check**") ||
		!strings.Contains(out.String(), " --summary --verification-sha256 "+summary.Findings[0].Source.SHA256) ||
		!strings.Contains(out.String(), "gregale debug evidence --incident-dir "+recoveryArgument(path)+" --source ") {
		t.Fatalf("handoff lost the rollout relationship or an action: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	archive := filepath.Join(t.TempDir(), "checkout.incident.json")
	out.Reset()
	if code := Run([]string{"debug", "incidents", "export", "--incident-dir", path, "--output", archive}); code != 0 {
		t.Fatalf("export exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "handoff", "--archive", archive})
	var archived debugHandoffReport
	if err := json.Unmarshal(out.Bytes(), &archived); err != nil || code != 0 || archived.Latest == nil ||
		archived.Latest.VerificationTarget == nil || *archived.Latest.VerificationTarget != wantTarget || reads.Load() != checksBefore {
		t.Fatalf("archive handoff lost the verification target or was not offline: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	archiveSummary := debugVerificationEvidenceSummary{Findings: slices.Clone(summary.Findings), Gaps: slices.Clone(summary.Gaps)}
	archiveSummary.setCommands("--archive", archive)
	failedSHA := summary.Findings[0].Source.SHA256
	wantArchiveCommand := "gregale debug evidence --archive " + recoveryArgument(archive) + " --summary --verification-sha256 " + failedSHA
	if latest := archived.Latest; latest.ReleaseDiff == nil || latest.ReleaseDiff.DeploymentID != replacementID ||
		latest.ReleaseDiff.AgainstDeploymentID != rolloutID || latest.ReleaseDiff.Command != "gregale "+diffCommand ||
		latest.InspectRequest == nil || latest.InspectRequest.RequestID != "replacement-request" ||
		len(latest.InvestigationEvidence) != 3 || latest.InvestigationEvidence[0].Request.Summary == nil ||
		latest.InvestigationEvidence[0].Request.Summary.HTTPStatus != 503 || latest.EvidenceSummary == nil ||
		latest.OpenCheckCommand != wantArchiveCommand ||
		!slices.Equal(latest.EvidenceSummary.Findings, archiveSummary.Findings) || !slices.Equal(latest.EvidenceSummary.Gaps, archiveSummary.Gaps) {
		t.Fatalf("archive handoff lost typed verification actions: %+v", latest)
	}
	for _, input := range [][2]string{{"--incident-dir", path}, {"--archive", archive}} {
		for _, finding := range summary.Findings {
			source, err := json.Marshal(finding.Source)
			if err != nil {
				t.Fatal(err)
			}
			out.Reset()
			if code := Run([]string{"debug", "evidence", input[0], input[1], "--source", string(source)}); code != 0 || reads.Load() != checksBefore {
				t.Fatalf("evidence inspection was not offline: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			switch finding.Kind {
			case "failed_verification":
				var message string
				if err := json.Unmarshal(out.Bytes(), &message); err != nil || message != failed.Summary {
					t.Fatalf("selected verification summary = %s, decode=%v", &out, err)
				}
			case "retained_request":
				var request debugSavedInvestigationRequest
				if err := json.Unmarshal(out.Bytes(), &request); err != nil || request.RequestID != "replacement-request" || request.HTTPStatus != 503 {
					t.Fatalf("selected request evidence = %s, decode=%v", &out, err)
				}
			case "release_diff":
				var change api.ReleaseDiffPackage
				if err := json.Unmarshal(out.Bytes(), &change); err != nil || change.Name != "pg" || change.From != "1.0" || change.To != "2.0" {
					t.Fatalf("selected package change = %s, decode=%v", &out, err)
				}
			}
		}
	}
	unverified := summary.Findings[1].Source
	unverified.SHA256 = strings.Repeat("0", 64)
	source, err := json.Marshal(unverified)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := Run([]string{"debug", "evidence", "--incident-dir", path, "--source", string(source)}); code != 1 ||
		out.Len() != 0 || !strings.Contains(stderr.String(), "fingerprint mismatch") {
		t.Fatalf("unverified evidence was readable: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	recovered := failed
	recoveredCheck := *failed.RecoveryVerification
	recovered.RecoveryVerification = &recoveredCheck
	recovered.Verdict, recovered.Reason, recovered.Summary = "recovered", "http_5xx_below_threshold", "The replacement recovered."
	recovered.CheckedAt = recovered.CheckedAt.Add(time.Minute)
	if _, err := dir.appendReport(recovered); err != nil {
		t.Fatal(err)
	}
	for _, input := range [][2]string{{"--incident-dir", path}, {"--archive", archive}} {
		out.Reset()
		stderr.Reset()
		code := Run([]string{"debug", "evidence", input[0], input[1], "--summary"})
		var batch debugEvidenceBatch
		if err := json.Unmarshal(out.Bytes(), &batch); err != nil || code != 0 ||
			batch.Verification != summary.Findings[0].Source.debugVerificationArtifact ||
			!batch.CheckedAt.Equal(failed.CheckedAt) || len(batch.Results) != len(summary.Findings)+len(summary.Gaps) ||
			reads.Load() != checksBefore {
			t.Fatalf("batch did not open the latest failed check offline: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		for i, finding := range append(slices.Clone(summary.Findings), summary.Gaps...) {
			item := batch.Results[i]
			if item.Kind != finding.Kind || item.Source != finding.Source || item.Error != "" || len(item.Value) == 0 {
				t.Fatalf("batch failed to open exact source %+v: %+v", finding.Source, item)
			}
		}
	}
	newer := failed
	newerCheck := *failed.RecoveryVerification
	newer.RecoveryVerification = &newerCheck
	newer.CheckedAt, newer.Summary = recovered.CheckedAt.Add(time.Minute), "A later check of the replacement found another failure."
	if _, err := dir.appendReport(newer); err != nil {
		t.Fatal(err)
	}
	newerReport, err := dir.latestReport(digest)
	if err != nil || newerReport.artifactFingerprint == failedSHA {
		t.Fatalf("failed to save a later check: %+v %v", newerReport, err)
	}
	advancedArchive, err := dir.readIncidentArchive()
	if err != nil {
		t.Fatal(err)
	}
	advancedPath := filepath.Join(t.TempDir(), "advanced incident.json")
	if err := advancedArchive.write(advancedPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "handoff", "--archive", advancedPath})
	var advancedHandoff debugHandoffReport
	if err := json.Unmarshal(out.Bytes(), &advancedHandoff); err != nil || code != 0 || advancedHandoff.Latest == nil ||
		!strings.HasSuffix(advancedHandoff.Latest.OpenCheckCommand, " --verification-sha256 "+newerReport.artifactFingerprint) ||
		!slices.ContainsFunc(advancedHandoff.Timeline, func(check debugHandoffCheck) bool {
			return check.CheckedAt.Equal(failed.CheckedAt) && strings.HasSuffix(check.OpenCheckCommand, " --verification-sha256 "+failedSHA)
		}) || slices.ContainsFunc(advancedHandoff.Timeline, func(check debugHandoffCheck) bool {
		return check.NextEvidenceAction != nil || (check.Verdict != "still_failing" && check.OpenCheckCommand != "")
	}) {
		t.Fatalf("handoff did not pin the failed checks separately: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	for _, input := range [][2]string{{"--incident-dir", path}, {"--archive", advancedPath}} {
		args := []string{"debug", "evidence", input[0], input[1], "--summary", "--verification-sha256"}
		out.Reset()
		code = Run(append(args, strings.ToUpper(failedSHA)))
		var pinned debugEvidenceBatch
		if err := json.Unmarshal(out.Bytes(), &pinned); err != nil || code != 0 ||
			pinned.Verification.SHA256 != failedSHA || !pinned.CheckedAt.Equal(failed.CheckedAt) ||
			len(pinned.Results) != len(summary.Findings)+len(summary.Gaps) || reads.Load() != checksBefore {
			t.Fatalf("pinned lookup did not open the older failure: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		out.Reset()
		stderr.Reset()
		if code := Run(append(args, strings.Repeat("0", 64))); code != 1 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), "no readable failed replacement verification with SHA-256") {
			t.Fatalf("missing pinned check fell back to another report: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
	}
	damaged, err := readDebugIncidentArchive(archive)
	if err != nil {
		t.Fatal(err)
	}
	for i := range damaged.Files {
		if damaged.Files[i].Name == diffArtifact {
			damaged.Files[i].Data = append(damaged.Files[i].Data, '\n')
		}
	}
	damagedPath := filepath.Join(t.TempDir(), "damaged incident.json")
	if err := damaged.write(damagedPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	code = Run([]string{"debug", "evidence", "--archive", damagedPath, "--summary"})
	var partialBatch debugEvidenceBatch
	if err := json.Unmarshal(out.Bytes(), &partialBatch); err != nil || code != 1 ||
		!slices.ContainsFunc(partialBatch.Results, func(item debugEvidenceBatchResult) bool {
			return item.Source.Artifact == diffArtifact && strings.Contains(item.Error, "fingerprint mismatch") && len(item.Value) == 0
		}) || !slices.ContainsFunc(partialBatch.Results, func(item debugEvidenceBatchResult) bool {
		return item.Kind == "retained_request" && item.Source.Artifact == requestArtifact && item.Error == "" && len(item.Value) != 0
	}) {
		t.Fatalf("corrupt evidence hid verified results: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	for i := range advancedArchive.Files {
		if advancedArchive.Files[i].SHA256 == failedSHA {
			advancedArchive.Files[i].Data = append(slices.Clone(advancedArchive.Files[i].Data), '\n')
		}
	}
	tamperedCheck := filepath.Join(t.TempDir(), "tampered verification.json")
	if err := advancedArchive.write(tamperedCheck); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := Run([]string{"debug", "evidence", "--archive", tamperedCheck, "--summary", "--verification-sha256", failedSHA}); code != 1 ||
		out.Len() != 0 || !strings.Contains(stderr.String(), "pinned verification is unavailable: fingerprint mismatch") {
		t.Fatalf("a changed pinned check was readable or fell back: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	if slices.ContainsFunc(archived.Timeline, func(check debugHandoffCheck) bool {
		return check.Verdict != "still_failing" && (check.ReleaseDiff != nil || len(check.InvestigationEvidence) != 0)
	}) {
		t.Fatal("archive handoff offered a release comparison for a check without a failing verdict")
	}
	if !slices.ContainsFunc(archived.Timeline, func(check debugHandoffCheck) bool {
		return check.Reason == "saved_rollout_not_serving" && check.VerificationTarget != nil && check.VerificationTarget.DeploymentID == rolloutID
	}) {
		t.Fatalf("archive timeline lost the stopped rollout: %+v", archived.Timeline)
	}
	destination := filepath.Join(t.TempDir(), "merged incident")
	if err := os.Mkdir(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, debugIncidentBundleName), original, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := Run([]string{"debug", "incidents", "merge", archive, "--incident-dir", destination}); code != 0 {
		t.Fatalf("merge exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	merged, err := openDebugIncidentDirectory(destination, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = merged.root.Close() }()
	history, err := merged.handoff()
	if err != nil || history.Latest == nil || len(history.Latest.InvestigationEvidence) != 3 {
		t.Fatalf("merged handoff lost the report's investigation evidence: %+v %v", history.Latest, err)
	}

	t.Run("investigate a pinned historical failure", func(t *testing.T) {
		latest := recovered
		latestCheck := *recovered.RecoveryVerification
		latest.RecoveryVerification = &latestCheck
		latest.CheckedAt = newer.CheckedAt.Add(time.Minute)
		recoveredPath, err := dir.appendReport(latest)
		if err != nil {
			t.Fatal(err)
		}
		recoveredReport, err := dir.readReport(filepath.Base(recoveredPath))
		if err != nil {
			t.Fatal(err)
		}
		sha := newerReport.artifactFingerprint
		pinned := append(slices.Clone(investigate), "--verification-sha256", strings.ToUpper(sha))
		checkAction := func(kind, flag, label string) {
			t.Helper()
			before := reads.Load()
			out.Reset()
			stderr.Reset()
			handoffArgs := []string{"--json", "debug", "handoff", "--incident-dir", path}
			code := Run(handoffArgs)
			var handoff debugHandoffReport
			if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || code != 0 ||
				handoff.Latest == nil || handoff.Latest.Verdict != "recovered" || reads.Load() != before {
				t.Fatalf("local handoff exit=%d decode=%v stderr=%s", code, err, &stderr)
			}
			index := slices.IndexFunc(handoff.Timeline, func(check debugHandoffCheck) bool {
				return check.CheckedAt.Equal(newer.CheckedAt)
			})
			if index < 0 {
				t.Fatal("the pinned failed check is missing from the timeline")
			}
			action := handoff.Timeline[index].NextEvidenceAction
			for i, check := range handoff.Timeline {
				if i != index && check.NextEvidenceAction != nil {
					t.Fatalf("unrelated check at %s offered a live action: %+v", check.CheckedAt, check.NextEvidenceAction)
				}
			}
			if kind == "" {
				if action != nil {
					t.Fatalf("completed evidence still offered an action: %+v", action)
				}
				return
			}
			want := " debug investigate --incident-dir " + recoveryArgument(path) + " --verification-sha256 " + sha + " " + flag
			if action == nil || action.Kind != kind || !strings.HasSuffix(action.Command, want) {
				t.Fatalf("wrong pinned action: %+v", action)
			}
			out.Reset()
			if code := Run(handoffArgs[1:]); code != 0 || reads.Load() != before ||
				!strings.Contains(out.String(), "**"+label+"**") || !strings.Contains(out.String(), want) {
				t.Fatalf("Markdown omitted the pinned action: exit=%d stderr=%s", code, &stderr)
			}
		}
		checkAction("collect_investigation", "--save", "Collect evidence")

		t.Setenv("FAAS_API", server.URL)
		t.Setenv("FAAS_TOKEN", "fp_live_test")
		requestExpired.Store(false)
		diffUnavailable.Store(true)
		out.Reset()
		code := Run(append(pinned, "--save"))
		var collected debugInvestigateReceipt
		if err := json.Unmarshal(out.Bytes(), &collected); err != nil || code != 0 ||
			collected.VerificationSHA256 != sha || collected.SavedArtifact == "" ||
			len(collected.Result.Verifications) != 1 || collected.Result.Verifications[0].VerificationSHA256 != sha ||
			collected.Result.Verifications[0].Request.Status != "available" || !collected.Result.Verifications[0].ReleaseDiff.Retryable {
			t.Fatalf("pinned collection exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		checkAction("retry_investigation", "--retry-missing", "Retry missing reads")

		diffUnavailable.Store(false)
		requestsBefore := requestEvidenceReads.Load()
		out.Reset()
		code = Run(append(pinned, "--retry-missing"))
		var retried debugInvestigateReceipt
		if err := json.Unmarshal(out.Bytes(), &retried); err != nil || code != 0 || retried.VerificationSHA256 != sha ||
			retried.SavedArtifact == "" || len(retried.Result.Verifications) != 1 ||
			retried.Result.Verifications[0].VerificationSHA256 != sha || retried.Result.Verifications[0].Request.Source != "saved" ||
			retried.Result.Verifications[0].ReleaseDiff.Status != "available" || requestEvidenceReads.Load() != requestsBefore {
			t.Fatalf("pinned retry exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		checkAction("", "", "")

		before := reads.Load()
		out.Reset()
		code = Run(append(pinned, "--offline"))
		var saved debugInvestigateReceipt
		if err := json.Unmarshal(out.Bytes(), &saved); err != nil || code != 0 || saved.VerificationSHA256 != sha ||
			saved.Result.Status != "saved_only" || len(saved.Result.Verifications) != 2 || reads.Load() != before {
			t.Fatalf("pinned offline review exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}

		failPin := func(fingerprint, want string) {
			t.Helper()
			out.Reset()
			stderr.Reset()
			args := append(slices.Clone(investigate[1:]), "--verification-sha256", fingerprint, "--save")
			if code := Run(args); code != 1 || out.Len() != 0 || reads.Load() != before || !strings.Contains(stderr.String(), want) {
				t.Fatalf("invalid pin exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
		}
		failPin("", "requires a 64-character hexadecimal fingerprint")
		failPin(strings.Repeat("0", 64), "no readable verification with SHA-256")
		failPin(recoveredReport.artifactFingerprint, "the pinned verification is not a failed replacement")
		reportPath := filepath.Join(path, newerReport.artifactName)
		reportBytes, err := os.ReadFile(reportPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(reportPath, append(reportBytes, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		failPin(sha, "no readable verification with SHA-256")
	})
}

type debugContinueWaitWriter struct {
	*bytes.Buffer
	marker string
	onWait func()
}

func (w *debugContinueWaitWriter) Write(p []byte) (int, error) {
	if w.onWait != nil && bytes.Contains(p, []byte(w.marker)) {
		w.onWait()
		w.onWait = nil
	}
	return w.Buffer.Write(p)
}

func TestDebugIncidentDirectoryConcurrentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "incident")
	first, err := newDebugBundleOutput("", path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.close()
	second, err := newDebugBundleOutput("", path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	type result struct {
		data string
		err  error
	}
	saved := make(chan result, 2)
	go func() { saved <- result{"first", first.save([]byte("first"))} }()
	go func() { saved <- result{"second", second.save([]byte("second"))} }()
	var winner string
	for range 2 {
		r := <-saved
		if r.err == nil && winner == "" {
			winner = r.data
		} else if !errors.Is(r.err, os.ErrExist) {
			t.Fatalf("expected an existing bundle error, got %v", r.err)
		}
	}
	if data, err := os.ReadFile(first.dir.bundlePath()); err != nil || winner == "" || string(data) != winner {
		t.Fatalf("bundle=%q winner=%q error=%v", data, winner, err)
	}
	report := newDebugVerificationReport(nil, true, "")
	errorsFound := make(chan error, 2)
	for _, target := range []*debugIncidentDirectory{first.dir, second.dir} {
		go func() {
			_, err := target.appendReport(report)
			errorsFound <- err
		}()
	}
	for range 2 {
		if err := <-errorsFound; err != nil {
			t.Fatal(err)
		}
	}
	names, err := first.dir.reportNames()
	if err != nil || len(names) != 2 {
		t.Fatalf("concurrent appends produced %v: %v", names, err)
	}
	for _, name := range names {
		info, err := first.dir.root.Stat(name)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("report %q should be private: %v %v", name, info, err)
		}
	}
}

func TestDebugIncidentConcurrentFollowUpTransitions(t *testing.T) {
	output, err := newDebugBundleOutput("", filepath.Join(t.TempDir(), "incident"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.close()
	bundle, err := json.Marshal(debugIncidentBundle{
		SchemaVersion: debugIncidentBundleSchema,
		AppSlug:       "checkout",
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		Request:       api.DebugTelemetryRequestItem{RequestID: "retained-request"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := output.save(bundle); err != nil {
		t.Fatal(err)
	}
	incident := debugVerificationIncidentDigest(bundle)
	step, err := output.dir.appendNote(debugIncidentNote{
		SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, Kind: "next_step", Text: "Review the request",
	})
	if err != nil {
		t.Fatal(err)
	}
	progress, err := output.dir.appendNote(debugIncidentNote{
		SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, Kind: "test_result",
		ForFollowUp: step.NoteID, Text: "Reviewed the request",
	})
	if err != nil {
		t.Fatal(err)
	}
	raceNotes := func(notes []debugIncidentNote, conflict string) debugIncidentNoteReceipt {
		t.Helper()
		type result struct {
			receipt debugIncidentNoteReceipt
			err     error
		}
		start := make(chan struct{})
		results := make(chan result, len(notes))
		for _, note := range notes {
			go func() {
				<-start
				receipt, err := output.dir.appendNote(note)
				results <- result{receipt: receipt, err: err}
			}()
		}
		close(start)
		var saved debugIncidentNoteReceipt
		successful := 0
		for range notes {
			out := <-results
			if out.err == nil {
				saved = out.receipt
				successful++
			} else if !strings.Contains(out.err.Error(), conflict) {
				t.Fatal(out.err)
			}
		}
		if successful != 1 {
			t.Fatalf("saved %d competing transitions, want 1", successful)
		}
		return saved
	}
	completion := raceNotes([]debugIncidentNote{
		{SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, Kind: "test_result", Completes: step.NoteID, Text: "Confirmed the timeout"},
		{SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, Kind: "test_result", Completes: step.NoteID, FromResult: progress.NoteID},
	}, "already completed")
	raceNotes([]debugIncidentNote{
		{SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, Kind: "reopen", Reopens: completion.NoteID, Text: "Timeout returned"},
		{SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, Kind: "reopen", Reopens: completion.NoteID, Text: "New errors appeared"},
	}, "already open")
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreSwitchVerifyWait(t *testing.T) {
	const (
		switchID   = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
		appID      = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		priorID    = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		attemptID  = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		switchPath = "/v1/apps/checkout/database-switches/" + switchID
	)
	for _, tc := range []struct {
		name, phase, code string
		exit, probes      int32
		pending, timeout  bool
		cancel, loseReply bool
		redirect          bool
	}{
		{name: "pending then completed", phase: "completed", code: "restore_switch_probe_matched", probes: 1, pending: true},
		{name: "already complete", phase: "completed", code: "restore_switch_probe_matched", probes: 1},
		{name: "failed cutover", phase: "failed", code: "restore_switch_incomplete", exit: 3, pending: true},
		{name: "cancelled cutover", phase: "cancelled", code: "restore_switch_incomplete", exit: 3},
		{name: "wait deadline", phase: "restoring", code: "restore_switch_wait_timeout", exit: 3, timeout: true},
		{name: "local cancellation", phase: "restoring", code: "restore_switch_wait_cancelled", exit: 130, cancel: true},
		{name: "lost verification reply", phase: "completed", code: "restore_switch_verification_outcome_unknown", exit: 1, probes: 1, loseReply: true},
		{name: "redirect would replay", phase: "completed", code: "restore_switch_verification_outcome_unknown", exit: 1, probes: 1, redirect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var reads, probes atomic.Int32
			now := time.Now().UTC()
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.RequestURI() {
				case "GET " + switchPath + "/restore/verification":
					call := reads.Add(1)
					if tc.cancel && call == 2 {
						cancel()
						<-r.Context().Done()
						return
					}
					phase := tc.phase
					if tc.pending && call == 1 {
						phase = "restoring"
					}
					out := api.PostgresRestoreSwitchStatus{
						App: "checkout", Switch: api.DatabaseSwitch{ID: switchID, AppID: appID, Scope: "staging", Phase: phase},
					}
					if tc.loseReply || tc.redirect {
						out.LatestAttempt = &api.PostgresRestoreSwitchVerification{
							App: "checkout", SwitchID: switchID, SwitchPhase: "completed", AppID: appID, Scope: "staging",
							AttemptID: priorID, AttemptedAt: &now,
							Verification: api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationFailed,
								Code: "restore_switch_probe_body_mismatch", Detail: "Earlier mismatch.", NextAction: "inspect_probe"},
						}
					}
					_ = json.NewEncoder(w).Encode(out)
				case "POST " + switchPath + "/restore/verification":
					probes.Add(1)
					if r.Header.Get("Idempotency-Key") != "" || r.ContentLength != 0 {
						t.Error("verification was marked replayable or sent a body")
					}
					if tc.phase != "completed" || reads.Load() == 0 || tc.pending && reads.Load() < 2 {
						t.Error("verification started before a completed status read")
						w.WriteHeader(http.StatusConflict)
						return
					}
					if tc.loseReply {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
						return
					}
					if tc.redirect {
						http.Redirect(w, r, "/replayed", http.StatusTemporaryRedirect)
						return
					}
					_ = json.NewEncoder(w).Encode(api.PostgresRestoreSwitchVerification{
						App: "checkout", SwitchID: switchID, SwitchPhase: "completed", AppID: appID, Scope: "staging",
						DeploymentID: appID, TargetDatabaseID: appID, RehearsalRunID: appID,
						AttemptID: attemptID, AttemptedAt: &now,
						Verification: api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationPassed,
							Code: "restore_switch_probe_matched", Detail: "Matched.", ContentCheck: "passed",
							CheckedAt: &now, HTTPStatus: http.StatusOK, EnvironmentKey: "DATABASE_URL"},
					})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer backend.Close()
			var output bytes.Buffer
			previousStdout, previousJSON := osStdout, jsonOutput
			osStdout, jsonOutput = &output, true
			t.Cleanup(func() { osStdout, jsonOutput = previousStdout, previousJSON })
			client := api.NewClient(backend.URL, "test-token")
			client.SetCompletionCache(nil)
			timeout, interval := 3*time.Second, time.Millisecond
			if tc.timeout {
				timeout, interval = 500*time.Millisecond, time.Hour
			}
			var exit int
			if tc.cancel {
				exit = verifyPostgresRestoreSwitchAfterWait(ctx, client, "checkout", switchID, timeout, interval)
			} else {
				t.Setenv("FAAS_API", backend.URL)
				t.Setenv("FAAS_TOKEN", "fp_live_test")
				exit = Run([]string{"postgres", "restore-switch", "verify", switchID, "--app", "checkout", "--json", "--wait",
					"--timeout", timeout.String(), "--poll-interval", interval.String()})
			}
			var out postgresRestoreSwitchWaitResult
			if err := json.Unmarshal(output.Bytes(), &out); err != nil || out.SwitchID != switchID || out.SwitchPhase != tc.phase ||
				out.Verification.Code != tc.code || int32(exit) != tc.exit || probes.Load() != tc.probes {
				t.Fatalf("exit=%d reads=%d probes=%d output=%s err=%v", exit, reads.Load(), probes.Load(), &output, err)
			}
			if tc.exit != 0 && (out.Verification.NextAction != "read_switch_status" || out.ResumeCommand == "") {
				t.Fatalf("interrupted verification omitted its status handoff: %+v", out)
			}
			if (tc.loseReply || tc.redirect) && out.PreviousAttemptID != priorID {
				t.Fatalf("uncertain verification did not identify the earlier receipt: %+v", out)
			}
		})
	}
}

func TestPostgresRestoreSwitchVerifyWaitOptions(t *testing.T) {
	const switchID = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
	for _, args := range [][]string{
		{"--timeout", "1s"},
		{"--wait", "--timeout", "0s"},
		{"--wait", "--poll-interval", "0s"},
	} {
		if exit := cmdPostgresRestoreSwitchVerification(slices.Concat([]string{"verify", switchID}, args)); exit != 1 {
			t.Fatalf("invalid wait flags %v exited %d", args, exit)
		}
	}
}

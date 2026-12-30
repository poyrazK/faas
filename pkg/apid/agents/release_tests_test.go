// adr: 20261223120000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// releaseTestStore holds one case; Store is nil, so any call the worker
// should not make panics.
type releaseTestStore struct {
	Store
	run       agentstore.Run
	result    json.RawMessage
	startErr  error
	cancelled bool
	did       string
	detail    string
}

func (f *releaseTestStore) Run(context.Context, string, string) (agentstore.Run, error) {
	return f.run, nil
}
func (f *releaseTestStore) CancelRun(context.Context, string, string) (agentstore.Run, error) {
	f.cancelled = true
	return f.run, nil
}
func (f *releaseTestStore) ReleaseTests(context.Context, string) ([]api.DeploymentAgentTest, error) {
	return nil, nil
}
func (f *releaseTestStore) ClaimReleaseTests(context.Context, time.Duration, int) ([]agentstore.ReleaseTest, error) {
	return nil, nil
}
func (f *releaseTestStore) ReleaseTestCase(context.Context, agentstore.ReleaseTest) (api.AgentTest, error) {
	return api.AgentTest{Name: "main", Expect: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}}}, nil
}
func (f *releaseTestStore) StartReleaseTest(context.Context, agentstore.ReleaseTest, api.AgentTest, agentstore.AdmitLimits) error {
	f.did = "start"
	return f.startErr
}
func (f *releaseTestStore) RunResult(context.Context, string, string) (json.RawMessage, error) {
	return f.result, nil
}
func (f *releaseTestStore) WaitReleaseTest(context.Context, string, time.Duration) error {
	f.did = "wait"
	return nil
}
func (f *releaseTestStore) RetryReleaseTest(_ context.Context, _, detail string, _ time.Duration) error {
	f.did, f.detail = "retry", detail
	return nil
}
func (f *releaseTestStore) FinishReleaseTest(_ context.Context, _, end, detail string) error {
	f.did, f.detail = end, detail
	return nil
}

func TestAdvanceReleaseTest(t *testing.T) {
	now := time.Now()
	exit := 1
	pending := agentstore.ReleaseTest{State: api.AgentTestPending, CreatedAt: now, Wanted: true}
	running := agentstore.ReleaseTest{State: api.AgentTestRunning, RunID: "run-1", Attempt: 1, CreatedAt: now, Wanted: true}
	with := func(c agentstore.ReleaseTest, change func(*agentstore.ReleaseTest)) agentstore.ReleaseTest {
		change(&c)
		return c
	}
	ended := func(end string, exit *int) agentstore.Run {
		return agentstore.Run{State: end, FinishedAt: &now, ExitCode: exit}
	}
	for name, tc := range map[string]struct {
		test      agentstore.ReleaseTest
		run       agentstore.Run
		result    string
		startErr  error
		want      string
		cancelled bool
	}{
		"starts":                  {test: pending, want: "start"},
		"waits its turn":          {test: pending, startErr: &agentstore.LimitError{Limit: "AgentRunsPerDay"}, want: "retry"},
		"still runs":              {test: running, run: agentstore.Run{State: "running"}, want: "wait"},
		"meets the checks":        {test: running, run: ended("succeeded", nil), result: `{"ok":true}`, want: api.AgentTestPassed},
		"misses a check":          {test: running, run: ended("succeeded", nil), result: `{"ok":false}`, want: api.AgentTestFailed},
		"harness failed":          {test: running, run: ended("failed", &exit), want: api.AgentTestFailed},
		"files not kept":          {test: running, run: agentstore.Run{State: "failed", FinishedAt: &now, ExitCode: &exit, OutcomeCode: "outputs_unavailable"}, want: "retry"},
		"unreadable result":       {test: running, run: agentstore.Run{State: "failed", FinishedAt: &now, ExitCode: &exit, OutcomeCode: "invalid_result"}, want: api.AgentTestFailed},
		"timed out":               {test: running, run: ended("timed_out", nil), want: api.AgentTestFailed},
		"VM lost":                 {test: running, run: ended("failed", nil), want: "retry"},
		"VM lost on last attempt": {test: with(running, func(c *agentstore.ReleaseTest) { c.Attempt = api.AgentTestAttempts }), run: ended("failed", nil), want: api.AgentTestUnavailable},
		"deployment ended":        {test: with(running, func(c *agentstore.ReleaseTest) { c.Wanted = false }), want: api.AgentTestUnavailable, cancelled: true},
		"took too long": {test: with(running, func(c *agentstore.ReleaseTest) {
			c.CreatedAt = now.Add(-time.Duration(api.AgentTestGateMaxSec+60) * time.Second)
		}), want: api.AgentTestUnavailable, cancelled: true},
	} {
		t.Run(name, func(t *testing.T) {
			store := &releaseTestStore{run: tc.run, result: json.RawMessage(tc.result), startErr: tc.startErr}
			h := &Handler{Store: store, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Audit:   func(context.Context, string, string, map[string]any) {},
				Account: func(context.Context, string) (state.Account, error) { return state.Account{Plan: api.PlanPro}, nil }}
			if err := h.advanceReleaseTest(t.Context(), store, tc.test); err != nil {
				t.Fatal(err)
			}
			if store.did != tc.want || store.cancelled != tc.cancelled {
				t.Fatalf("did %q (%s), cancelled %v; want %q, %v", store.did, store.detail, store.cancelled, tc.want, tc.cancelled)
			}
		})
	}
	store := &releaseTestStore{startErr: errors.New("connection reset")}
	h := &Handler{Store: store, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Account: func(context.Context, string) (state.Account, error) { return state.Account{Plan: api.PlanPro}, nil }}
	if err := h.advanceReleaseTest(t.Context(), store, pending); err == nil || store.did != "start" {
		t.Fatalf("a passing fault decided the case: %q, %v", store.did, err)
	}
}

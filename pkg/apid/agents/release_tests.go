package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Test cases of a release (ADR-20261223120000 §5). imaged queues the cases of
// a candidate and waits; the worker here runs them and records the results,
// which are all the gate reads.

// ReleaseTestStore is the store side; *agentstore.Store implements it.
type ReleaseTestStore interface {
	ReleaseTests(ctx context.Context, deploymentID string) ([]api.DeploymentAgentTest, error)
	ClaimReleaseTests(ctx context.Context, lease time.Duration, limit int) ([]agentstore.ReleaseTest, error)
	ReleaseTestCase(ctx context.Context, t agentstore.ReleaseTest) (api.AgentTest, error)
	StartReleaseTest(ctx context.Context, t agentstore.ReleaseTest, c api.AgentTest, limits agentstore.AdmitLimits) error
	RunResult(ctx context.Context, accountID, runID string) (json.RawMessage, error)
	WaitReleaseTest(ctx context.Context, id string, delay time.Duration) error
	RetryReleaseTest(ctx context.Context, id, detail string, delay time.Duration) error
	FinishReleaseTest(ctx context.Context, id, state, detail string) error
}

const (
	// releaseTestLease holds a case while one worker handles it.
	releaseTestLease = time.Minute
	// releaseTestRetryDelay spaces the attempts of a case that could not run.
	releaseTestRetryDelay = 30 * time.Second
)

// DeploymentTests writes the test cases of a deployment the caller may read.
func (h *Handler) DeploymentTests(w http.ResponseWriter, r *http.Request, acct state.Account, deploymentID string) {
	store, ok := h.Store.(ReleaseTestStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent tests are unavailable on this control-plane host"))
		return
	}
	tests, err := store.ReleaseTests(r.Context(), deploymentID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.tests", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.DeploymentAgentTests{Tests: tests})
}

// RunReleaseTests runs queued cases until ctx ends. Replicas share the work.
func (h *Handler) RunReleaseTests(ctx context.Context) {
	store, ok := h.Store.(ReleaseTestStore)
	if !ok || h.Account == nil {
		return
	}
	ticker := time.NewTicker(api.AgentTestPoll)
	defer ticker.Stop()
	for {
		h.runReleaseTestsOnce(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) runReleaseTestsOnce(ctx context.Context, store ReleaseTestStore) {
	due, err := store.ClaimReleaseTests(ctx, releaseTestLease, api.AgentTestBatch)
	if err != nil {
		if ctx.Err() == nil {
			h.Log.Warn("agents: claim release tests", slog.Any("err", err))
		}
		return
	}
	for _, t := range due {
		if err := h.advanceReleaseTest(ctx, store, t); err != nil && ctx.Err() == nil {
			h.Log.Warn("agents: release test", slog.String("deployment_id", t.DeploymentID), slog.String("agent", t.Agent),
				slog.String("case", t.Case), slog.Any("err", err))
		}
	}
}

// advanceReleaseTest does the next step of one case. An error leaves the case
// due again once its lease ends.
func (h *Handler) advanceReleaseTest(ctx context.Context, store ReleaseTestStore, t agentstore.ReleaseTest) error {
	expired := h.now().Sub(t.CreatedAt) > time.Duration(api.AgentTestGateMaxSec)*time.Second
	if !t.Wanted || expired {
		if err := h.stopReleaseTest(ctx, t); err != nil {
			return err
		}
		detail := "the deployment ended before the case did"
		if t.Wanted {
			detail = "the case did not finish in time"
		}
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestUnavailable, detail)
	}
	if t.State == api.AgentTestPending {
		return h.startReleaseTest(ctx, store, t)
	}
	if t.RunID == "" {
		return retryReleaseTest(ctx, store, t, "the run was removed")
	}
	run, err := h.Store.Run(ctx, t.AccountID, t.RunID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return retryReleaseTest(ctx, store, t, "the run was removed")
	}
	if err != nil {
		return err
	}
	if run.FinishedAt == nil {
		return store.WaitReleaseTest(ctx, t.ID, api.AgentTestPoll)
	}
	return h.judgeReleaseTest(ctx, store, t, run)
}

func (h *Handler) stopReleaseTest(ctx context.Context, t agentstore.ReleaseTest) error {
	if t.RunID == "" || t.State != api.AgentTestRunning {
		return nil
	}
	_, err := h.Store.CancelRun(ctx, t.AccountID, t.RunID)
	if errors.Is(err, agentstore.ErrFinished) || errors.Is(err, agentstore.ErrNotFound) {
		return nil
	}
	return err
}

func (h *Handler) startReleaseTest(ctx context.Context, store ReleaseTestStore, t agentstore.ReleaseTest) error {
	acct, err := h.Account(ctx, t.AccountID)
	if err != nil {
		return fmt.Errorf("read account: %w", err)
	}
	c, err := store.ReleaseTestCase(ctx, t)
	if errors.Is(err, agentstore.ErrNotFound) {
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestUnavailable, "the version has no such case")
	}
	if err != nil {
		return err
	}
	err = store.StartReleaseTest(ctx, t, c, agentstore.PlanLimits(acct.Plan))
	if err == nil {
		h.Audit(ctx, "agent_test.started", t.AccountID, map[string]any{"deployment_id": t.DeploymentID, "agent": t.Agent,
			"version": t.Version, "case": t.Case})
		return nil
	}
	var limit *agentstore.LimitError
	if errors.As(err, &limit) {
		// A full queue drains, and the daily limit resets, so the case waits
		// its turn until the gate's own deadline.
		return store.RetryReleaseTest(ctx, t.ID, h.problem(acct, "agent.test", err).Detail, releaseTestRetryDelay)
	}
	if problem := h.problem(acct, "agent.test", err); problem.Status < http.StatusInternalServerError {
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestUnavailable, problem.Detail)
	}
	return err
}

// judgeReleaseTest records what a finished run means. A run whose harness did
// not end by itself says nothing about the agent, so its case runs again.
func (h *Handler) judgeReleaseTest(ctx context.Context, store ReleaseTestStore, t agentstore.ReleaseTest, run agentstore.Run) error {
	switch run.State {
	case agentstore.StateSucceeded:
	case agentstore.StateFailed:
		if run.ExitCode == nil && run.OutcomeCode != outcomeInvalidResult {
			return retryReleaseTest(ctx, store, t, runEnd(run))
		}
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestFailed, runEnd(run))
	default:
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestFailed, runEnd(run))
	}
	c, err := store.ReleaseTestCase(ctx, t)
	if err != nil {
		return err
	}
	result, err := store.RunResult(ctx, t.AccountID, run.ID)
	if err != nil {
		return err
	}
	if failures := agenttests.Evaluate(c.Expect, result); len(failures) > 0 {
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestFailed, strings.Join(failures, "; "))
	}
	return store.FinishReleaseTest(ctx, t.ID, api.AgentTestPassed, "")
}

// outcomeInvalidResult is agentd's code for a harness that ended by itself
// and left a result.json that cannot be read.
const outcomeInvalidResult = "invalid_result"

func runEnd(run agentstore.Run) string {
	detail := "the run ended as " + run.State
	if run.OutcomeCode != "" {
		detail += " (" + run.OutcomeCode + ")"
	}
	if run.OutcomeMessage != "" {
		detail += ": " + run.OutcomeMessage
	}
	return detail
}

func retryReleaseTest(ctx context.Context, store ReleaseTestStore, t agentstore.ReleaseTest, detail string) error {
	if t.Attempt >= api.AgentTestAttempts {
		return store.FinishReleaseTest(ctx, t.ID, api.AgentTestUnavailable, detail)
	}
	return store.RetryReleaseTest(ctx, t.ID, detail, releaseTestRetryDelay)
}

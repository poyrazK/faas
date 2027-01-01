package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/outbound"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxDesktopRunEnabled is the run worker's switch (ADR-20261215080439
// §10): runs wait in queued until it is on.
func sandboxDesktopRunEnabled(getenv func(string) string) bool {
	return getenv("FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUNS") == "1"
}

// sandboxDesktopRunClaimStale is how long a claim lasts before another
// worker may take the run over: two model calls (a schema retry) and
// slack, so a live call is never taken over.
var sandboxDesktopRunClaimStale = 2*time.Duration(api.SandboxDesktopRunCallTimeoutSec)*time.Second + time.Minute

// sandboxDesktopRunStore adapts the agents store's desktop runs to the
// worker.
type sandboxDesktopRunStore struct{ store *agentstore.Store }

func (s sandboxDesktopRunStore) ClaimSandboxDesktopRun(ctx context.Context) (outbound.SandboxDesktopRunJob, bool, error) {
	c, ok, err := s.store.ClaimSandboxDesktopRun(ctx, sandboxDesktopRunClaimStale)
	if err != nil || !ok {
		return outbound.SandboxDesktopRunJob{}, ok, err
	}
	steps, err := s.store.SandboxDesktopRunSteps(ctx, c.ID)
	if err != nil {
		return outbound.SandboxDesktopRunJob{}, false, fmt.Errorf("read run %s's steps: %w", c.ID, err)
	}
	job := outbound.SandboxDesktopRunJob{ID: c.ID, SessionID: c.SessionID, AccountID: c.AccountID, Goal: c.Goal,
		IntegrationID: c.IntegrationID, Model: c.Model, Schema: c.Schema, MaxSteps: c.MaxSteps,
		View: c.View, Confirm: c.Confirm, StartURL: c.StartURL, SkipAnswer: c.SkipAnswer, FilesMode: c.FilesMode, InputFiles: c.InputFiles, Claim: c}
	if len(c.Replay) > 0 {
		if err := json.Unmarshal(c.Replay, &job.Replay); err != nil {
			return outbound.SandboxDesktopRunJob{}, false, fmt.Errorf("read run %s's recipe: %w", c.ID, err)
		}
	}
	if c.ReplayStopStep > 0 {
		job.ReplayStop = &desktoprun.ReplayStop{Done: c.ReplayStopReason == "", Step: c.ReplayStopStep, Reason: c.ReplayStopReason}
	}
	for _, t := range c.TypedCredentials {
		job.Typed = append(job.Typed, desktoprun.TypedCredential{Name: t.Name, Hosts: t.Hosts, TOTP: t.TOTP})
	}
	for _, st := range steps {
		if !st.Acted {
			// A thinking run's last step has every result; one without is a
			// store that changed underneath (cancelled and reused): skip it.
			return outbound.SandboxDesktopRunJob{}, false, errors.New("run " + c.ID + " is thinking with an unanswered step")
		}
		step := desktoprun.Step{Content: st.Content}
		for _, r := range st.Results {
			step.Results = append(step.Results, desktoprun.Result{ToolUseID: r.ToolUseID, Toolset: r.Toolset, IsError: r.IsError,
				Text: r.Text, Image: r.Image})
		}
		job.Steps = append(job.Steps, step)
	}
	return job, true, nil
}

func (s sandboxDesktopRunStore) RecordSandboxDesktopRunTurn(ctx context.Context, job outbound.SandboxDesktopRunJob,
	t outbound.SandboxDesktopRunTurn) (bool, error) {
	c, _ := job.Claim.(agentstore.ClaimedSandboxDesktopRun)
	c.Steps = len(job.Steps)
	return s.store.RecordSandboxDesktopRunTurn(ctx, c, agentstore.SandboxDesktopRunTurn{Content: t.Content, Note: t.Note,
		AIRequestID: t.AIRequestID, Usage: t.Usage})
}

func (s sandboxDesktopRunStore) FinishSandboxDesktopRun(ctx context.Context, job outbound.SandboxDesktopRunJob,
	o outbound.SandboxDesktopRunOutcome) (bool, error) {
	c, _ := job.Claim.(agentstore.ClaimedSandboxDesktopRun)
	return s.store.FinishClaimedSandboxDesktopRun(ctx, c, agentstore.SandboxDesktopRunOutcome{Answer: o.Answer, Data: o.Data,
		GoalReached: o.GoalReached, GoalProblem: o.GoalProblem, ErrorCode: o.ErrorCode, ErrorDetail: o.ErrorDetail, Usage: o.Usage})
}

func (s sandboxDesktopRunStore) StopSandboxDesktopRunReplay(ctx context.Context, job outbound.SandboxDesktopRunJob,
	stop desktoprun.ReplayStop) (bool, error) {
	c, _ := job.Claim.(agentstore.ClaimedSandboxDesktopRun)
	return s.store.StopSandboxDesktopRunReplay(ctx, c, stop.Step, stop.Reason)
}

func (s sandboxDesktopRunStore) SweepSandboxDesktopRuns(ctx context.Context) error {
	if _, err := s.store.FailSandboxDesktopRunsOfEndedSessions(ctx); err != nil {
		return err
	}
	_, err := s.store.ClearEndedSandboxDesktopRunImages(ctx, 100)
	return err
}

// startSandboxDesktopRunWorker runs the desktop run worker, woken by
// sandbox_desktop_run_changed and polling as a fallback.
func startSandboxDesktopRunWorker(ctx context.Context, pool *pgxpool.Pool, handler *outbound.Handler, log *slog.Logger) {
	wake := make(chan struct{}, 1)
	if notes, err := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifySandboxDesktopRunChanged}, log); err != nil {
		log.Warn("outboundd: sandbox desktop runs are picked up by polling only", "err", err)
	} else {
		go func() {
			for range notes {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}()
	}
	worker := &outbound.SandboxDesktopRunWorker{Store: sandboxDesktopRunStore{store: agentstore.New(pool)}, Handler: handler, Wake: wake, Log: log}
	go worker.Run(ctx)
}

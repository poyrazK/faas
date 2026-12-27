package githubd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxJobCheckStore holds the delivery state of the Checks for sandbox jobs
// on pull requests (ADR-20261223224611 §7). apid owns the runs and jobs.
type SandboxJobCheckStore interface {
	ClaimSandboxJobPullRequestCheck(ctx context.Context, start bool) (agentstore.SandboxJobPullRequestCheck, error)
	SandboxPipelineProgress(ctx context.Context, account, runID string) (agentstore.SandboxPipelineProgress, error)
	RenewSandboxJobPullRequestCheck(context.Context, agentstore.SandboxJobPullRequestCheck) (agentstore.SandboxJobPullRequestCheck, error)
	SaveSandboxJobPullRequestCheck(context.Context, agentstore.SandboxJobPullRequestCheck) error
	DelaySandboxJobPullRequestCheck(context.Context, agentstore.SandboxJobPullRequestCheck, time.Duration) error
	SandboxJob(ctx context.Context, account, id string) (agentstore.SandboxJob, error)
}

var _ SandboxJobCheckStore = (*agentstore.Store)(nil)

const sandboxJobCheckPollEvery = 2 * time.Second

// RunSandboxJobCheckWorker delivers Checks until ctx ends. With start off it
// follows no new runs, but the Checks it already follows get their results.
func RunSandboxJobCheckWorker(ctx context.Context, store SandboxJobCheckStore, checks *ChecksAPI, start bool, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	ticker := time.NewTicker(sandboxJobCheckPollEvery)
	defer ticker.Stop()
	for {
		for ctx.Err() == nil {
			// The lease outlives the step, so two writers never overlap.
			step, stop := context.WithTimeout(ctx, (api.SandboxJobCheckClaimSeconds-10)*time.Second)
			err := DeliverSandboxJobCheck(step, store, checks, start, log)
			stop()
			if errors.Is(err, agentstore.ErrNotFound) {
				break
			}
			if err != nil && !errors.Is(err, agentstore.ErrSandboxJobPullRequestCheckLost) {
				if ctx.Err() == nil {
					log.Error("githubd: deliver sandbox job Check", "err", err)
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// DeliverSandboxJobCheck brings one changed run's Check up to date. It returns
// the store's ErrNotFound when none is due. A GitHub failure is not an error:
// the Check is tried again later.
func DeliverSandboxJobCheck(ctx context.Context, store SandboxJobCheckStore, checks *ChecksAPI, start bool, log *slog.Logger) error {
	check, err := store.ClaimSandboxJobPullRequestCheck(ctx, start)
	if err != nil {
		return err
	}
	var job *agentstore.SandboxJob
	if check.JobID != "" {
		found, err := store.SandboxJob(ctx, check.AccountID, check.JobID)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return err
		}
		if err == nil {
			job = &found
		}
	}
	var pipeline *agentstore.SandboxPipelineProgress
	if check.WorkflowRunID != "" {
		found, err := store.SandboxPipelineProgress(ctx, check.AccountID, check.WorkflowRunID)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return err
		}
		if err == nil {
			pipeline = &found
		}
	}
	payload, report := sandboxJobCheckPayload(check, job, pipeline)
	if !report {
		return store.SaveSandboxJobPullRequestCheck(ctx, check)
	}
	completed := payload.Status == checkCompleted
	if check.Completed && (!completed || check.Restarted) {
		if check, err = store.RenewSandboxJobPullRequestCheck(ctx, check); err != nil {
			return err
		}
	}
	payload.ExternalID = sandboxJobCheckExternalID(check.RunID, check.Number)
	digest, err := sandboxJobCheckDigest(payload)
	if err != nil {
		return err
	}
	if digest == check.Delivered {
		return store.SaveSandboxJobPullRequestCheck(ctx, check)
	}
	id, err := checks.writeSandboxJobCheck(ctx, check, payload)
	if err != nil {
		return retrySandboxJobCheck(ctx, store, check, err, log)
	}
	check.ID, check.Completed, check.Delivered = id, completed, digest
	return store.SaveSandboxJobPullRequestCheck(ctx, check)
}

func sandboxJobCheckDigest(payload checkRunRequest) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode sandbox job Check: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// retrySandboxJobCheck backs off. When it gives up, only a change of the run
// makes the Check due again.
func retrySandboxJobCheck(ctx context.Context, store SandboxJobCheckStore, check agentstore.SandboxJobPullRequestCheck, cause error, log *slog.Logger) error {
	if ctx.Err() != nil {
		return ctx.Err() // The lease expires and the next claim tries again.
	}
	limit := api.SandboxJobCheckRefusalsMax
	if errors.Is(cause, ci.ErrGitHubUnavailable) {
		limit = api.SandboxJobCheckAttemptsMax
	}
	giveUp := check.Attempts+1 >= limit
	log.Warn("githubd: sandbox job Check not delivered", "account_id", check.AccountID, "run_id", check.RunID,
		"attempt", check.Attempts+1, "gave_up", giveUp, "err", cause)
	if giveUp {
		return store.SaveSandboxJobPullRequestCheck(ctx, check)
	}
	return store.DelaySandboxJobPullRequestCheck(ctx, check, min(5*time.Second<<min(check.Attempts, 8), 15*time.Minute))
}

func (c *ChecksAPI) writeSandboxJobCheck(ctx context.Context, check agentstore.SandboxJobPullRequestCheck, payload checkRunRequest) (int64, error) {
	return c.putCheck(ctx, checkRunTarget{InstallationID: check.InstallationID, Repository: check.Repository, HeadSHA: check.HeadSHA, ID: check.ID}, payload)
}

// checkRunTarget is the commit a Check belongs to, and the Check's ID once
// GitHub gave it one.
type checkRunTarget struct {
	InstallationID int64
	Repository     string
	HeadSHA        string
	ID             int64
}

// putCheck creates or updates the Check and returns its ID. The
// external ID finds a Check whose create was answered but never recorded.
func (c *ChecksAPI) putCheck(ctx context.Context, check checkRunTarget, payload checkRunRequest) (int64, error) {
	token, err := c.Tokens.Token(ctx, check.InstallationID)
	if err != nil {
		return 0, fmt.Errorf("%w: installation token: %w", ci.ErrGitHubUnavailable, err)
	}
	id := check.ID
	if id == 0 {
		if id, err = c.findRepositoryCheck(ctx, token, check.Repository, check.HeadSHA, payload.Name, payload.ExternalID, c.AppID); err != nil {
			return 0, err
		}
	}
	method, endpoint := http.MethodPost, GitHubAPI+"/repos/"+check.Repository+"/check-runs"
	payload.HeadSHA = check.HeadSHA
	if id > 0 {
		method, endpoint, payload.HeadSHA = http.MethodPatch, endpoint+"/"+strconv.FormatInt(id, 10), ""
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("encode Check: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, fmt.Errorf("build Check request: %w", err)
	}
	setGitHubHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ci.ErrGitHubUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := ciGitHubStatus(resp); err != nil {
		return 0, err
	}
	var result checkRunResponse
	if err := decodeGitHubJSON(resp.Body, &result); err != nil || result.ID <= 0 || id > 0 && result.ID != id {
		return 0, fmt.Errorf("%w: Check response without its ID", ci.ErrGitHubUnavailable)
	}
	return result.ID, nil
}

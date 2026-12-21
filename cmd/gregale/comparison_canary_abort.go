package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
)

type savedComparisonAbortReview struct {
	AppID     string                 `json:"app_id"`
	Review    comparisonabort.Review `json:"review"`
	ExpiresAt time.Time              `json:"expires_at"`
}

func runComparisonCanaryAbort(ctx context.Context, client *api.Client, app, comparison, reason string, yes, wait bool) int {
	appInfo, err := client.GetApp(ctx, app)
	if err != nil {
		return printErr("Read comparison app", err)
	}
	draft, err := client.GetProductionReplayDraft(ctx, app, comparison)
	if err != nil {
		return printErr("Read comparison status", err)
	}
	out, err := comparisonabort.Observe(draft, app, appInfo.ID, comparison)
	if err != nil {
		return printErr("Read comparison abort", err)
	}
	if out == nil {
		out, err = submitComparisonCanaryAbort(ctx, client, app, appInfo.ID, comparison, strings.TrimSpace(reason), draft, yes)
		if err != nil {
			return printErr("Abort comparison canary", err)
		}
		if out == nil {
			return 1
		}
	}
	if wait && out.VerificationStatus == api.PromotionServingPending {
		out = waitForComparisonRestoration(ctx, client, app, appInfo.ID, out)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	receipt := out.Receipt
	_, _ = fmt.Fprintf(osStdout, "Comparison %s canary aborted, audit %s\n", comparison, receipt.AuditID)
	_, _ = fmt.Fprintf(osStdout, "  Restored %s to %d%% at %s\n", receipt.PredecessorDeploymentID, receipt.RestoredTrafficPercent, receipt.CommittedAt.Format(time.RFC3339))
	if out.CurrentTraffic != nil {
		for _, serving := range out.CurrentTraffic.Deployments {
			_, _ = fmt.Fprintf(osStdout, "  Current traffic %s at %d%%\n", serving.DeploymentID, serving.TrafficPercent)
		}
	}
	if out.Restoration != nil {
		_, _ = fmt.Fprintf(osStdout, "  GET %s returned HTTP %d from %s\n", out.Path, out.Restoration.HTTPStatus, out.Restoration.ObservedDeploymentID)
	} else {
		_, _ = fmt.Fprintf(osStdout, "  GET %s verification %s\n", out.Path, out.VerificationStatus)
		_, _ = fmt.Fprintf(osStdout, "  Resume with gregale rollouts recover %s --action abort --from-comparison %s --wait\n", app, comparison)
	}
	return 0
}

func submitComparisonCanaryAbort(ctx context.Context, client *api.Client, app, appID, comparison, reason string, draft api.ProductionReplayDraft, yes bool) (*comparisonabort.Observation, error) {
	account, err := client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	dir, _, err := gregaleStateHome()
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(client.BaseURL() + "\x00" + account.ID + "\x00" + appID + "\x00" + comparison))
	path := filepath.Join(dir, "comparison-aborts", fmt.Sprintf("%x.json", key))
	lock, err := lockDeploySession(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()

	saved, err := readComparisonAbortReview(path)
	if err != nil {
		return nil, err
	}
	if saved != nil && (saved.AppID != appID || saved.Review.Request.ComparisonAbort.ComparisonID != comparison) {
		return nil, errors.New("saved comparison abort review belongs to another release")
	}
	if saved != nil && reason != "" && reason != saved.Review.Request.Reason {
		return nil, errors.New("omit --reason or use the reason from the retained abort review")
	}
	if saved == nil {
		if reason == "" {
			reason = comparisonabort.DefaultReason
		}
		review, err := comparisonabort.Select(draft, app, appID, comparison, reason)
		if err != nil {
			return nil, err
		}
		saved = &savedComparisonAbortReview{AppID: appID, Review: review, ExpiresAt: time.Now().Add(15 * time.Minute)}
		if err := writePrivateDeployState(path, saved); err != nil {
			return nil, err
		}
	}
	req := saved.Review.Request
	_, _ = fmt.Fprintf(osStderr, "Comparison %s canary %s at step %d with %d%% traffic\n", comparison, req.DeploymentID, req.ComparisonAbort.Step, req.ComparisonAbort.TrafficPercent)
	_, _ = fmt.Fprintf(osStderr, "Restore %s to 100%% and verify GET %s\n", req.ExpectedPredecessorDeploymentID, saved.Review.Path)
	printComparisonCanaryHealth(osStderr, saved.Review.Health)
	if !yes && confirmYesNo("Abort this reviewed comparison canary?", "--yes", "the comparison canary abort") != 0 {
		return nil, nil
	}
	out, err := comparisonabort.Apply(ctx, client, app, appID, saved.Review)
	var problem *api.APIError
	if err == nil || errors.As(err, &problem) && problem.Problem.Code == api.CodeReleaseReviewChanged {
		_ = os.Remove(path)
	}
	return out, err
}

func readComparisonAbortReview(path string) (*savedComparisonAbortReview, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved savedComparisonAbortReview
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, err
	}
	if !saved.Review.Valid() || saved.ExpiresAt.IsZero() {
		return nil, errors.New("invalid saved comparison abort review")
	}
	if time.Now().After(saved.ExpiresAt) {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
		return nil, errors.New("comparison abort review expired. Run the command again to review current traffic")
	}
	return &saved, nil
}

func waitForComparisonRestoration(ctx context.Context, client *api.Client, app, appID string, out *comparisonabort.Observation) *comparisonabort.Observation {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return out
		case <-poll.C:
		}
		draft, err := client.GetProductionReplayDraft(ctx, app, out.ComparisonID)
		if err != nil {
			continue
		}
		fresh, err := comparisonabort.Observe(draft, app, appID, out.ComparisonID)
		if err == nil && fresh != nil && fresh.Receipt.AuditID == out.Receipt.AuditID {
			out = fresh
			if out.VerificationStatus != api.PromotionServingPending {
				return out
			}
		}
	}
}

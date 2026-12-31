package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdProjectsEnvironmentPromotionResume finishes a promotion that stopped
// part way (ADR-20261224221500 amendment 1).
func cmdProjectsEnvironmentPromotionResume(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("projects-environments-resume", flag.ContinueOnError)
	to := fs.String("to", "", "target environment")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidProjectSlug(positional[0]) || strings.TrimSpace(positional[1]) == "" || !api.ValidProjectEnvironmentSlug(*to) {
		PrintUsage(os.Stderr, "usage: gregale environment resume <project-slug> <promotion-id> --to <environment>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	status, err := client.GetProjectEnvironmentPromotionStatus(ctx, positional[0], *to, positional[1])
	if err != nil {
		return printErr("Promotion status failed", err)
	}
	// One key per stop: two terminals resuming the same stop share it, and a
	// promotion that stops again later gets a new one.
	digest := sha256.Sum256([]byte("project-environment-promotion-resume\x00" + positional[1] + "\x00" + status.Status + "\x00" + status.UpdatedAt))
	resumed, err := client.ResumeProjectEnvironmentPromotion(api.ContextWithIdempotencyKey(ctx, "project-resume-"+hex.EncodeToString(digest[:])), positional[0], *to, positional[1])
	if err != nil {
		return printErr("Could not resume the promotion", err)
	}
	return renderExecutedPromotion(resumed)
}

const (
	// promotionReviewWaitDefault is how long a promotion waits for a person
	// with --wait-for-approval: long enough for a CI job to be noticed.
	promotionReviewWaitDefault = time.Hour
	promotionReviewReason      = "Requested with gregale environment promote"
)

// promotionReviewPoll is how often the CLI asks for the decision.
var promotionReviewPoll = 5 * time.Second

// approveProjectPromotion returns the approval a protected target needs. A
// signed-in person approves by running the command. An API key, or a member
// who may not approve, asks for a review link with --wait-for-approval and
// waits until a person decides (ADR-1242 amendment 3).
func approveProjectPromotion(ctx context.Context, client *Client, project string, preview api.ProjectEnvironmentPromotionPreviewResponse, key string, wait time.Duration) (string, error) {
	approval, err := client.ApproveProjectEnvironment(api.ContextWithIdempotencyKey(ctx, key+"-approval"), project, preview.ToEnvironment,
		api.CreateProjectEnvironmentApprovalRequest{PromotionToken: preview.PromotionToken})
	if err == nil {
		return approval.ApprovalToken, nil
	}
	var refused *api.APIError
	if !errors.As(err, &refused) || refused.Problem.Status != 403 || preview.SyncConfig {
		return "", err
	}
	if !approvalWaitEnabled {
		if refused.Problem.Hint == "" {
			refused.Problem.Hint = "Run `gregale --wait-for-approval environment promote ...` to get a review link for a person who may approve, and wait for their decision."
		}
		return "", err
	}
	reason := api.SanitizeAgentReason(agentReason)
	if reason == "" {
		reason = promotionReviewReason
	}
	review, err := client.RequestBrowserPromotionApproval(ctx, project, preview.ToEnvironment, api.BrowserPromotionApprovalRequest{
		PromotionToken: preview.PromotionToken, Reason: reason, ExpiresInSeconds: int(wait.Seconds())})
	if err != nil {
		return "", err
	}
	expires, err := time.Parse(time.RFC3339Nano, review.ExpiresAt)
	if err != nil {
		return "", fmt.Errorf("read the review's expiry: %w", err)
	}
	// On stderr, so --json keeps one document on stdout.
	_, _ = fmt.Fprintf(osStderr, "Waiting for a person to approve this promotion into %s until %s. Review: %s\n",
		terminalSafe(preview.ToEnvironment), expires.Local().Format(time.DateTime), terminalSafe(review.ReviewURL))
	return awaitPromotionReview(ctx, client, project, preview.ToEnvironment, review, expires)
}

func awaitPromotionReview(ctx context.Context, client *Client, project, environment string, review api.BrowserPromotionApprovalResponse, expires time.Time) (string, error) {
	ticker := time.NewTicker(promotionReviewPoll)
	defer ticker.Stop()
	exchange := api.BrowserPromotionApprovalExchange{Ticket: review.Ticket, ExchangeCode: review.ExchangeCode}
	var last error
	for time.Now().Before(expires) {
		approval, err := client.ExchangeBrowserPromotionApproval(ctx, project, environment, exchange)
		if err == nil {
			return approval.ApprovalToken, nil
		}
		var answered *api.APIError
		switch {
		case !errors.As(err, &answered):
			last = err // the network; the review stays open
		case answered.Problem.Code == api.CodeBrowserApprovalPending:
			last = nil
		case answered.Problem.Status == 429 || answered.Problem.Status >= 500:
			last = err
		default:
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
	if last != nil {
		return "", fmt.Errorf("the review expired before a decision could be read: %w", last)
	}
	return "", errors.New("nobody approved the promotion before the review expired; nothing changed, run the command again for a new review link")
}

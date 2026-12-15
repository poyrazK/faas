package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"
)

type previewConfigurationRetryKey struct{}

type previewConfigurationRecovery struct {
	state.PRPreviewConfigurationRetry
	branchFallback string
}

func previewConfigurationRetry(ctx context.Context) (previewConfigurationRecovery, bool) {
	retry, ok := ctx.Value(previewConfigurationRetryKey{}).(previewConfigurationRecovery)
	return retry, ok
}

func (s *Service) handlePreviewConfigurationRetry(ctx context.Context, delivery WebhookDelivery) error {
	var retry state.PRPreviewConfigurationRetry
	if err := json.Unmarshal(delivery.Payload, &retry); err != nil {
		return unprocessableWebhook(err)
	}
	ev, err := DecodePullRequest(retry.Event)
	if err != nil || ev.IsFork() || ev.Action == PullRequestActionClosed ||
		ev.PullRequest.HeadSHA != retry.CommitSHA || !api.ValidSourceConfigurationCommit(retry.CommitSHA) ||
		!api.ValidDeploymentResponseCheckID(retry.AccountID) || !api.ValidDeploymentResponseCheckID(retry.RootAppID) ||
		!api.ValidDeploymentResponseCheckID(retry.ParentAppID) || ev.Installation.ID <= 0 {
		return unprocessableWebhook(errors.New("invalid preview configuration retry"))
	}
	if s.PullRequests == nil || s.Reconcile == nil {
		return ErrPullRequestUnavailable
	}
	reader, ok := s.Reconcile.Store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return ErrPullRequestUnavailable
	}
	ctx = githubscope.WithAccount(ctx, retry.AccountID)
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, retry.RootAppID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return err
	}
	if err != nil || env.Set.Closed || env.Set.CommitSHA != retry.CommitSHA || env.Set.PRNumber != ev.Number ||
		len(env.Members) != 1 || env.Members[0].AppID != retry.RootAppID || env.Members[0].DeploymentID != "" ||
		env.Members[0].PreviewState != state.PreviewPrStateOpen || env.Set.Configuration.ParentAppID != retry.ParentAppID ||
		env.Set.Configuration.Report.CommitSHA != retry.CommitSHA || env.Set.InstallationID != ev.Installation.ID ||
		!strings.EqualFold(env.Set.RepoFullName, ev.Repository.FullName) {
		return ErrIgnored
	}
	ctx = context.WithValue(ctx, previewConfigurationRetryKey{}, previewConfigurationRecovery{retry, env.Set.BranchFallback})
	_, err = s.handlePullRequest(ctx, retry.Event)
	return err
}

func previewConfigurationRefusal(err error) (string, string, bool) {
	var grpcErr interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &grpcErr) || grpcErr.GRPCStatus() == nil {
		return "", "", false
	}
	grpcStatus := grpcErr.GRPCStatus()
	for _, detail := range grpcStatus.Details() {
		info, ok := detail.(*errdetails.ErrorInfo)
		if !ok || info.Domain != "gregale.dev" || info.Reason != "PR_PREVIEW_CONFIGURATION" {
			continue
		}
		return info.Metadata["status"], grpcStatus.Message(), true
	}
	return "", "", false
}

func (s *Service) recheckPreviewConfigurationRetry(ctx context.Context, ev PullRequestEvent, target pullRequestTarget, previewAppID string) error {
	retry, ok := previewConfigurationRetry(ctx)
	if !ok {
		return nil
	}
	if retry.RootAppID != previewAppID {
		return ErrIgnored
	}
	current, err := s.currentPullRequestDelivery(ctx, target.install.InstallationID, &ev)
	if err != nil {
		return fmt.Errorf("githubd: recheck preview retry head: %w", err)
	}
	if !current || !s.pullRequestTargetStillCurrent(ctx, ev, target) {
		return ErrIgnored
	}
	return nil
}

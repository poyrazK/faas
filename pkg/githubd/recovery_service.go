package githubd

import (
	"context"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// WebhookRecoveryStore is the operator-facing subset of the durable delivery
// inbox. It deliberately excludes payload access.
type WebhookRecoveryStore interface {
	ListWebhookDeliveries(context.Context, string, int) ([]WebhookDeliveryRecord, error)
	RetryWebhookDelivery(context.Context, string) (bool, error)
}

func (s *RecoveryService) GetCIPullRequest(ctx context.Context, account string, installation int64, repository string, number int64) (githubdgrpc.CIPullRequest, error) {
	service, ok := s.Service.(githubdgrpc.CIPullRequestService)
	if !ok {
		return githubdgrpc.CIPullRequest{}, status.Error(codes.Unimplemented, "githubd: CI pull request lookup is not configured")
	}
	return service.GetCIPullRequest(ctx, account, installation, repository, number)
}

func (s *RecoveryService) GetInstallationRepository(ctx context.Context, accountID string, installationID int64, repoFullName string) (githubdgrpc.InstallationRepository, bool, error) {
	service, ok := s.Service.(githubdgrpc.InstallationRepositoryService)
	if !ok {
		return githubdgrpc.InstallationRepository{}, false, status.Error(codes.Unimplemented, "githubd: installation repository lookup is not configured")
	}
	return service.GetInstallationRepository(ctx, accountID, installationID, repoFullName)
}

func (s *RecoveryService) GetCIChangedFiles(ctx context.Context, account string, installation int64, repository, base, head string) (githubdgrpc.CIChangedFiles, error) {
	service, ok := s.Service.(githubdgrpc.CIChangedFilesService)
	if !ok {
		return githubdgrpc.CIChangedFiles{}, status.Error(codes.Unimplemented, "githubd: CI comparison is not configured")
	}
	return service.GetCIChangedFiles(ctx, account, installation, repository, base, head)
}

// GetPullRequestDiff forwards the optional RPC (ADR-20261027090010 amendment 2).
func (s *RecoveryService) GetPullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	service, ok := s.Service.(githubdgrpc.PullRequestDiffService)
	if !ok {
		return githubdgrpc.PullRequestDiff{}, status.Error(codes.Unimplemented, "githubd: pull request diffs are not configured")
	}
	return service.GetPullRequestDiff(ctx, q)
}

// StreamPublicSourceRef forwards the public-repository stream
// (ADR-20261126164847). The gRPC server finds optional services by type
// assertion, so the decorator must forward each one it should expose.
func (s *RecoveryService) StreamPublicSourceRef(ctx context.Context, repoFullName, ref string, maxArchiveBytes int64) (io.ReadCloser, string, error) {
	service, ok := s.Service.(githubdgrpc.PublicSourceRefService)
	if !ok {
		return nil, "", status.Error(codes.Unimplemented, "githubd: public source-ref streaming is not configured")
	}
	return service.StreamPublicSourceRef(ctx, repoFullName, ref, maxArchiveBytes)
}

// CheckRecoveryStore is the operator-facing subset of the Check Run outbox.
type CheckRecoveryStore interface {
	ListCheckUpdates(context.Context, string, int) ([]CheckUpdateRecord, error)
	RetryCheckUpdate(context.Context, string) (bool, error)
}

// RecoveryService decorates the normal githubd gRPC implementation with
// queue-recovery methods. Embedding preserves every existing RPC, including
// the UnimplementedService behavior when GitHub App credentials are absent.
type RecoveryService struct {
	githubdgrpc.Service
	deliveries WebhookRecoveryStore
	checks     CheckRecoveryStore
}

func NewRecoveryService(base githubdgrpc.Service, deliveries WebhookRecoveryStore, checks CheckRecoveryStore) *RecoveryService {
	if base == nil {
		base = githubdgrpc.UnimplementedService{}
	}
	return &RecoveryService{Service: base, deliveries: deliveries, checks: checks}
}

func (s *RecoveryService) ListInstallableReposContext(ctx context.Context, accountID string, installationID int64) ([]githubdgrpc.Repo, error) {
	if catalog, ok := s.Service.(githubdgrpc.RepositoryCatalogService); ok {
		return catalog.ListInstallableReposContext(ctx, accountID, installationID)
	}
	return s.ListInstallableRepos(accountID, installationID)
}

func (s *RecoveryService) ListRecoveryQueueItems(ctx context.Context, status string, limit int) (githubdgrpc.RecoveryQueueItems, error) {
	deliveries, err := s.deliveries.ListWebhookDeliveries(ctx, status, limit)
	if err != nil {
		return githubdgrpc.RecoveryQueueItems{}, err
	}
	checks, err := s.checks.ListCheckUpdates(ctx, status, limit)
	if err != nil {
		return githubdgrpc.RecoveryQueueItems{}, err
	}
	out := githubdgrpc.RecoveryQueueItems{
		Deliveries:   make([]githubdgrpc.WebhookDeliveryRecord, 0, len(deliveries)),
		CheckUpdates: make([]githubdgrpc.CheckUpdateRecord, 0, len(checks)),
	}
	for _, item := range deliveries {
		out.Deliveries = append(out.Deliveries, githubdgrpc.WebhookDeliveryRecord{
			DeliveryID: item.DeliveryID, EventType: item.EventType, Status: item.Status,
			Attempts: item.Attempts, NextAttempt: item.NextAttempt, LastError: item.LastError,
			ReceivedAt: item.ReceivedAt, ProcessedAt: item.ProcessedAt, UpdatedAt: item.UpdatedAt,
		})
	}
	for _, item := range checks {
		out.CheckUpdates = append(out.CheckUpdates, githubdgrpc.CheckUpdateRecord{
			DeploymentID: item.DeploymentID, Generation: item.Generation, Status: item.Status,
			Attempts: item.Attempts, NextAttempt: item.NextAttempt, LastError: item.LastError,
			ProcessedAt: item.ProcessedAt, UpdatedAt: item.UpdatedAt,
		})
	}
	return out, nil
}

func (s *RecoveryService) RetryWebhookDelivery(ctx context.Context, deliveryID string) (bool, error) {
	return s.deliveries.RetryWebhookDelivery(ctx, deliveryID)
}

func (s *RecoveryService) RetryCheckUpdate(ctx context.Context, deploymentID string) (bool, error) {
	return s.checks.RetryCheckUpdate(ctx, deploymentID)
}

// RetryAppActivity requeues recent dead activity for one account-owned app.
// The underlying stores enforce the tenant join and return counts only.
func (s *RecoveryService) RetryAppActivity(ctx context.Context, accountID, appID string, limit int) (githubdgrpc.AppActivityRetryResult, error) {
	deliveries, ok := s.deliveries.(WebhookActivityRecoveryStore)
	if !ok {
		return githubdgrpc.AppActivityRetryResult{}, fmt.Errorf("githubd: app webhook recovery is not configured")
	}
	checks, ok := s.checks.(CheckActivityRecoveryStore)
	if !ok {
		return githubdgrpc.AppActivityRetryResult{}, fmt.Errorf("githubd: app check recovery is not configured")
	}
	retriedWebhooks, err := deliveries.RetryWebhookDeliveriesForApp(ctx, accountID, appID, limit)
	if err != nil {
		return githubdgrpc.AppActivityRetryResult{}, err
	}
	retriedChecks, err := checks.RetryCheckUpdatesForApp(ctx, accountID, appID, limit)
	if err != nil {
		return githubdgrpc.AppActivityRetryResult{}, err
	}
	return githubdgrpc.AppActivityRetryResult{
		RetriedWebhooks: retriedWebhooks,
		RetriedChecks:   retriedChecks,
	}, nil
}

func (s *RecoveryService) GetAppActivity(ctx context.Context, accountID, appID string, limit int) (githubdgrpc.AppActivity, error) {
	deliveries, ok := s.deliveries.(WebhookActivityStore)
	if !ok {
		return githubdgrpc.AppActivity{}, fmt.Errorf("githubd: app webhook activity is not configured")
	}
	checks, ok := s.checks.(CheckActivityStore)
	if !ok {
		return githubdgrpc.AppActivity{}, fmt.Errorf("githubd: app check activity is not configured")
	}
	webhooks, err := deliveries.ListWebhookDeliveriesForApp(ctx, accountID, appID, limit)
	if err != nil {
		return githubdgrpc.AppActivity{}, err
	}
	checkUpdates, err := checks.ListCheckUpdatesForApp(ctx, accountID, appID, limit)
	if err != nil {
		return githubdgrpc.AppActivity{}, err
	}
	out := githubdgrpc.AppActivity{
		Webhooks: make([]githubdgrpc.WebhookActivity, 0, len(webhooks)),
		Checks:   make([]githubdgrpc.CheckActivity, 0, len(checkUpdates)),
	}
	for _, item := range webhooks {
		out.Webhooks = append(out.Webhooks, githubdgrpc.WebhookActivity{
			EventType: item.EventType, Status: item.Status, CommitSHA: item.CommitSHA,
			ReceivedAt: item.ReceivedAt, ProcessedAt: item.ProcessedAt, UpdatedAt: item.UpdatedAt,
			SkipReason: item.SkipReason,
		})
	}
	for _, item := range checkUpdates {
		out.Checks = append(out.Checks, githubdgrpc.CheckActivity{
			DeploymentID: item.DeploymentID, Status: item.Status, CommitSHA: item.CommitSHA,
			ProcessedAt: item.ProcessedAt, UpdatedAt: item.UpdatedAt,
		})
	}
	return out, nil
}

func (s *RecoveryService) GetInstallationAccess(ctx context.Context, accountID string, installID int64) (githubdgrpc.InstallationAccess, error) {
	service, ok := s.Service.(interface {
		GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error)
	})
	if !ok {
		return githubdgrpc.InstallationAccess{}, status.Error(codes.Unimplemented, "GitHub verification unavailable")
	}
	return service.GetInstallationAccess(ctx, accountID, installID)
}

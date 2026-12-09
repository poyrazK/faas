package githubdgrpc

import (
	"context"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type PostgresMigrationCheckService interface {
	WritePostgresMigrationCheck(context.Context, *githubdpb.WritePostgresMigrationCheckRequest) error
}

func (s *Server) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) (*githubdpb.WritePostgresMigrationCheckResponse, error) {
	service, ok := s.svc.(PostgresMigrationCheckService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: PostgreSQL migration checks are not configured")
	}
	if err := service.WritePostgresMigrationCheck(ctx, req); err != nil {
		return nil, toStatusErr(err)
	}
	return &githubdpb.WritePostgresMigrationCheckResponse{LockRisksSupported: true, LockProbeSupported: true,
		MigrationTrafficSupported: true, TrafficSetupSupported: true, TrafficBudgetSupported: true, TrafficCoverageSupported: true, TrafficWorkloadsSupported: true}, nil
}

func (c *Client) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	resp, err := c.cli.WritePostgresMigrationCheck(ctx, req)
	if err == nil && req.GetAppRootSha256() != "" && !resp.GetLockRisksSupported() {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL lock advisory publication is unavailable")
	}
	if err == nil && req.GetLockProbe() != nil && !resp.GetLockProbeSupported() {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL lock probe publication is unavailable")
	}
	if err == nil && req.GetTraffic() != nil && !resp.GetMigrationTrafficSupported() {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration traffic publication is unavailable")
	}
	if setup := req.GetTrafficSetup(); err == nil && setup != nil && !resp.GetTrafficSetupSupported() &&
		setup.Status != api.PostgresMigrationTrafficSetupChecking && setup.Status != api.PostgresMigrationTrafficSetupUnavailable {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration traffic setup publication is unavailable")
	}
	if budget := req.GetTrafficBudget(); err == nil && budget != nil && !resp.GetTrafficBudgetSupported() &&
		budget.Code != api.PostgresMigrationTrafficBudgetPending {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration traffic budget publication is unavailable")
	}
	if err == nil && req.GetTrafficCoverage() != nil && !resp.GetTrafficCoverageSupported() {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration traffic coverage publication is unavailable")
	}
	if err == nil && len(req.GetTrafficWorkloads()) != 0 && !resp.GetTrafficWorkloadsSupported() {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration workloads publication is unavailable")
	}
	return liftErr(err)
}

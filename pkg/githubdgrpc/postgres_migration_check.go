package githubdgrpc

import (
	"context"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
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
	return &githubdpb.WritePostgresMigrationCheckResponse{}, nil
}

func (c *Client) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	_, err := c.cli.WritePostgresMigrationCheck(ctx, req)
	return liftErr(err)
}

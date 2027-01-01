package apidgrpc

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
)

// GuestSpansClient forwards in-guest trace and log exports from vmmd to
// apid's SpansWriter service (ADR-958, ADR-213 runtime adapter). It is
// separate from SpansWriterClient so the gateway producers' interface and
// fakes are unaffected.
type GuestSpansClient interface {
	IngestGuestSpans(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestSpansResponse, error)
	IngestGuestLogs(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestLogsResponse, error)
	// IngestGuestMetrics forwards in-guest metric exports
	// (ADR-20261108160000 slice B).
	IngestGuestMetrics(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestMetricsResponse, error)
	// IngestGuestIssue forwards one automatically captured issue event
	// (ADR-20261223211542).
	IngestGuestIssue(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestIssueResponse, error)
	Close() error
}

type GuestSpansClientImpl struct {
	conn *grpc.ClientConn
	cli  apidpb.SpansWriterClient
}

var _ GuestSpansClient = (*GuestSpansClientImpl)(nil)

// DialGuestSpans connects lazily; a missing socket surfaces per call.
func DialGuestSpans(ctx context.Context, target string, tlsCfg *tls.Config) (*GuestSpansClientImpl, error) {
	if target == "" {
		return nil, errors.New("apidgrpc: empty apid target for guest spans")
	}
	conn, err := wire.DialContext(ctx, target, tlsCfg)
	if err != nil {
		return nil, fmt.Errorf("apidgrpc: dial apid %q for guest spans: %w", target, err)
	}
	return &GuestSpansClientImpl{conn: conn, cli: apidpb.NewSpansWriterClient(conn)}, nil
}

func (c *GuestSpansClientImpl) IngestGuestSpans(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestSpansResponse, error) {
	return c.cli.IngestGuestSpans(ctx, req)
}

func (c *GuestSpansClientImpl) IngestGuestLogs(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestLogsResponse, error) {
	return c.cli.IngestGuestLogs(ctx, req)
}

func (c *GuestSpansClientImpl) IngestGuestMetrics(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestMetricsResponse, error) {
	return c.cli.IngestGuestMetrics(ctx, req)
}

func (c *GuestSpansClientImpl) IngestGuestIssue(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestIssueResponse, error) {
	return c.cli.IngestGuestIssue(ctx, req)
}

// IngestInstanceResourceMinutes forwards vmmd's per-instance resource
// minutes (ADR-20261121170000). It is not on GuestSpansClient, so that
// interface's fakes are unaffected; vmmd asserts it on the impl.
func (c *GuestSpansClientImpl) IngestInstanceResourceMinutes(ctx context.Context, req *apidpb.IngestInstanceResourceMinutesRequest) (*apidpb.IngestInstanceResourceMinutesResponse, error) {
	return c.cli.IngestInstanceResourceMinutes(ctx, req)
}

func (c *GuestSpansClientImpl) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

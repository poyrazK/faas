// apid-side receiver for automatically captured issue events
// (ADR-20261223211542, over the ADR-958 bridge).
//
// Direction: vmmd → apid IngestGuestIssue on the SpansWriter service, with
// the same host-owned identity as trace, log and metric exports. The frame
// is one JSON api.IssueEvent; recording it is apidserver's (GuestIssueSink),
// through the same normalization, redaction, grouping and plan limits as an
// event the SDK posts.

package receivers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/google/uuid"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// Errors a GuestIssueSink returns for events guest-init must not retry, and
// for the plan's rate limit. Anything else is a transient failure.
var (
	ErrGuestIssueDisabled = errors.New("receivers: automatic issue capture disabled")
	ErrGuestIssueInvalid  = errors.New("receivers: issue event refused")
	ErrGuestIssueLimited  = errors.New("receivers: issue rate limit reached")
)

// GuestIssueIdentity is where vmmd says a captured event came from.
type GuestIssueIdentity struct {
	AccountID, AppID, DeploymentID string
}

// GuestIssueSink records one captured event.
type GuestIssueSink interface {
	RecordGuestIssue(ctx context.Context, from GuestIssueIdentity, event api.IssueEvent) error
}

// WithIssues enables captured issue events through sink.
func (g *GuestSpansIngester) WithIssues(sink GuestIssueSink) *GuestSpansIngester {
	g.issues = sink
	return g
}

func (g *GuestSpansIngester) ingestIssue(ctx context.Context, req *apidpb.IngestGuestSpansRequest) string {
	if g.issues == nil {
		return guestSpansUnavailable
	}
	from := GuestIssueIdentity{AccountID: req.GetAccountId(), AppID: req.GetAppId(), DeploymentID: req.GetDeploymentId()}
	for _, id := range []string{from.AccountID, from.AppID, from.DeploymentID} {
		if _, err := uuid.Parse(id); err != nil {
			return guestSpansInvalid
		}
	}
	if req.GetCodec() != uint32(api.TraceCodecJSON) || len(req.GetPayload()) > api.IssueEventMaxBytes {
		return guestSpansInvalid
	}
	var event api.IssueEvent
	dec := json.NewDecoder(bytes.NewReader(req.GetPayload()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&event); err != nil {
		return guestSpansInvalid
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return guestSpansInvalid
	}
	err := g.issues.RecordGuestIssue(ctx, from, event)
	switch {
	case err == nil:
		return guestSpansAccepted
	case errors.Is(err, ErrGuestIssueDisabled):
		return guestSpansDisabled
	case errors.Is(err, ErrGuestIssueInvalid):
		return guestSpansInvalid
	case errors.Is(err, ErrGuestIssueLimited):
		return guestSpansRateLimited
	}
	g.log.Warn("guest issue: record failed", "app_id", from.AppID, "err", err)
	return guestSpansUnavailable
}

// IngestGuestIssue implements the SpansWriter RPC.
func (r *spansWriterReceiver) IngestGuestIssue(ctx context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestIssueResponse, error) {
	if !r.enabled || r.guest == nil {
		return &apidpb.IngestGuestIssueResponse{Outcome: guestSpansUnavailable}, nil
	}
	refused, err := r.guest.bindToPeerNode(ctx, req)
	if err != nil {
		return nil, status.Errorf(codes.Unauthenticated, "guest issue: %v", err)
	}
	if refused != "" {
		return &apidpb.IngestGuestIssueResponse{Outcome: refused}, nil
	}
	return &apidpb.IngestGuestIssueResponse{Outcome: r.guest.ingestIssue(ctx, req)}, nil
}

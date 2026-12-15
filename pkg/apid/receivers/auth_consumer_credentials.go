package receivers

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/state"
)

// CredentialLinks mints consumer credential page links (ADR-20261206150000):
// consumercreds.Service.
type CredentialLinks interface {
	// Link returns "" when the app declares no credentials or the consumer
	// is not its active customer, and state.ErrNotFound when the app is not
	// the account's.
	Link(ctx context.Context, accountID, appID, consumerID string) (string, time.Time, error)
}

// WithCredentialLinks lets the Auth service mint credential page links.
func WithCredentialLinks(links CredentialLinks) AuthOption {
	return func(r *authReceiver) { r.credentialLinks = links }
}

// ConsumerCredentialsLink returns a consumer's credentials page link for a
// gateway refusing a call that misses a required credential.
func (r *authReceiver) ConsumerCredentialsLink(ctx context.Context, req *apidpb.ConsumerUpgradeLinkRequest) (*apidpb.ConsumerUpgradeLinkResponse, error) {
	if r.credentialLinks == nil {
		return nil, status.Error(codes.Unavailable, "credential links are not configured")
	}
	if req.GetAccountId() == "" || req.GetAppId() == "" || req.GetConsumerId() == "" {
		return nil, status.Error(codes.InvalidArgument, "account_id, app_id and consumer_id are required")
	}
	link, expires, err := r.credentialLinks.Link(ctx, req.GetAccountId(), req.GetAppId(), req.GetConsumerId())
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil, status.Error(codes.NotFound, "no such app")
	case err != nil:
		return nil, status.Error(codes.Unavailable, "could not mint the credentials link")
	}
	resp := &apidpb.ConsumerUpgradeLinkResponse{Url: link}
	if link != "" {
		resp.ExpiresAtUnixMs = expires.UnixMilli()
	}
	return resp, nil
}

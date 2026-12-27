package secretd

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcOpenA2ACredential is ADR-20261218143724 amendment 14.
const rpcOpenA2ACredential = "OpenA2ACredential"

// A2ACredentialStore is the store surface OpenA2ACredential reads.
type A2ACredentialStore interface {
	SecretGroupValueSealed(ctx context.Context, accountID, group, key string) (groupID string, ciphertext []byte, err error)
}

// OpenA2ACredential implements secretdpb.SecretdServer. Only apid's
// a2a-credentials leaf may call it, to send an organization's secret group
// value to an outside A2A agent the organization allows, or to an endpoint its
// agent traces go to (ADR-20261222121500 amendment 4). secretd reads the
// value itself and answers with it; apid keeps it for the one call.
func (s *Server) OpenA2ACredential(ctx context.Context, req *secretdpb.OpenA2ACredentialRequest) (*secretdpb.OpenA2ACredentialResponse, error) {
	refuse := func(reason string, code codes.Code, msg string) (*secretdpb.OpenA2ACredentialResponse, error) {
		s.metrics.refuse(rpcOpenA2ACredential, reason)
		return nil, rpcErr(code, msg)
	}
	name, err := s.peerNode(ctx)
	if err != nil || name != pki.ApidA2ACredentialsClient {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "A2A credentials require apid's a2a-credentials identity")
	}
	store, ok := s.store.(A2ACredentialStore)
	if !ok || len(s.identities) == 0 {
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, "secretd cannot open A2A credentials")
	}
	accountID, group, key, remote := req.GetAccountId(), req.GetGroup(), req.GetKey(), req.GetRemoteId()
	if _, err := uuid.Parse(accountID); err != nil {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs an account id")
	}
	if _, err := uuid.Parse(remote); err != nil {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs the outside agent's allowance id")
	}
	if !secretGroupNameShape.MatchString(group) || api.ValidateEnvKey(key) != nil {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs a group and a key")
	}
	_, ciphertext, err := store.SecretGroupValueSealed(ctx, accountID, group, key)
	if errors.Is(err, ErrUnknownGroupValue) {
		return refuse(ReasonNotAuthorized, codes.NotFound, "the account has no such secret group value")
	}
	if err != nil {
		s.log.Error("secretd: A2A credential lookup", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not read the secret group value")
	}
	inner, binding, err := secretbox.OpenMultiBound(s.identities, ciphertext)
	if err != nil {
		s.log.Warn("secretd: refused A2A credential envelope", "group", logsanitize.Field(group), "err", err)
		return refuse(envelopeReason(err), codes.FailedPrecondition, "secretd refused the value's envelope")
	}
	defer clear(inner)
	if err := binding.Require(accountID); err != nil {
		return refuse(ReasonWrongAccount, codes.FailedPrecondition, "the value is not bound to the account")
	}
	value, ok := inner[key]
	if !ok || len(inner) != 1 {
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, "the envelope does not hold exactly the key")
	}
	if !api.ValidA2ACredentialValue(value) {
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, fmt.Sprintf(
			"an outside agent's credential is 1 to %d bytes of printable ASCII", api.AgentA2ACredentialMaxBytes))
	}
	s.log.Info("secretd: opened A2A credential", "account", accountID, "group", logsanitize.Field(group),
		"key", logsanitize.Field(key), "remote", remote)
	s.metrics.open(rpcOpenA2ACredential, "a2a")
	return &secretdpb.OpenA2ACredentialResponse{Value: []byte(value)}, nil
}

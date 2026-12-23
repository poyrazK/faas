package secretd

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcOpenConsumerCredential is ADR-20261206150000 §3.
const rpcOpenConsumerCredential = "OpenConsumerCredential"

// OpenConsumerCredential implements secretdpb.SecretdServer
// (ADR-20261206150000 §3): the node that runs an instance of app_id asks for
// one consumer's upstream credential, which vmmd adds to the guest request.
// The caller must own the app or hold a grant for it; the consumer must be an
// active consumer of the app; the envelope's authenticated namespace must
// name the row's account, the consumer and the field, so a value copied into
// another consumer's row does not open.
func (s *Server) OpenConsumerCredential(ctx context.Context, req *secretdpb.OpenConsumerCredentialRequest) (*secretdpb.OpenConsumerCredentialResponse, error) {
	appID, consumerID, name := req.GetAppId(), req.GetConsumerId(), req.GetName()
	if appID == "" || consumerID == "" || !api.ValidConsumerCredentialName(name) {
		return nil, rpcErr(codes.InvalidArgument, "secretd needs an app id, a consumer id and a credential name")
	}
	if len(s.consumerIdentities) == 0 {
		return nil, rpcErr(codes.FailedPrecondition, "secretd holds no consumer identity")
	}
	store, ok := s.store.(ConsumerCredentialStore)
	if !ok {
		return nil, rpcErr(codes.FailedPrecondition, "secretd cannot read consumer credentials")
	}
	callerName, nodeID, via, err := s.authorizeByReference(ctx, rpcOpenConsumerCredential, appID)
	if err != nil {
		return nil, err
	}
	accountID, sealed, err := store.ConsumerCredential(ctx, appID, consumerID, name)
	if errors.Is(err, ErrUnknownConsumerCredential) {
		return nil, rpcErr(codes.NotFound, "secretd found no such credential for an active consumer of the app")
	}
	if err != nil {
		s.log.Error("secretd: consumer credential lookup", "app_id", logsanitize.Field(appID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not look up the consumer credential")
	}
	plaintext, err := openConsumerCredential(s.consumerIdentities, sealed, accountID, consumerID, name)
	if err != nil {
		s.log.Warn("secretd: consumer credential does not open", "app_id", logsanitize.Field(appID),
			"consumer_id", logsanitize.Field(consumerID), "name", logsanitize.Field(name), "err", err)
		s.metrics.refuse(rpcOpenConsumerCredential, ReasonEnvelope)
		return nil, rpcErr(codes.FailedPrecondition, "secretd could not open the consumer credential")
	}
	if err := s.store.RecordOpen(ctx, nodeID, appID, via, 1); err != nil {
		clear(plaintext)
		s.log.Error("secretd: record open", "node", logsanitize.Field(callerName), "app_id", logsanitize.Field(appID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not record the open")
	}
	s.metrics.open(rpcOpenConsumerCredential, via)
	return &secretdpb.OpenConsumerCredentialResponse{Value: string(plaintext)}, nil
}

// openConsumerCredential opens sealed and checks it was sealed for exactly
// this account, consumer and field, and is a header-safe value.
func openConsumerCredential(ids []*agekey.Identity, sealed []byte, accountID, consumerID, name string) ([]byte, error) {
	namespace, plaintext, err := secretbox.OpenBytesMulti(ids, sealed)
	if err != nil {
		return nil, err
	}
	if want := api.ConsumerCredentialNamespace(accountID, consumerID, name); namespace != want {
		clear(plaintext)
		return nil, fmt.Errorf("namespace %q, want %q", namespace, want)
	}
	if err := api.ValidateConsumerCredentialValue(api.ConsumerCredentialField{Label: name}, string(plaintext)); err != nil {
		clear(plaintext)
		return nil, errors.New("the opened value is not a valid credential")
	}
	return plaintext, nil
}

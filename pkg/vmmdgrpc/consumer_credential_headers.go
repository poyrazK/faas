package vmmdgrpc

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/net/http/httpguts"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
)

// ConsumerCredentialOpener opens one API consumer's upstream credential for
// an instance this node runs (ADR-20261206150000 §3). cmd/vmmd asks the
// control plane's secretd as this node, naming the instance's app. The edge
// header opener implements it too.
type ConsumerCredentialOpener interface {
	OpenConsumerCredential(ctx context.Context, instance, consumerID, name string) (string, error)
}

// openConsumerCredentialHeader opens one consumer credential reference. The
// header name is always the fixed one for the field, whatever the reference
// says, so a reference cannot overwrite another header. Any failure refuses
// the forward: the app never gets a call that should have carried it.
func (s *Server) openConsumerCredentialHeader(ctx context.Context, instance string, op *vmmdpb.EdgeSecretHeader) (edgeSecretHeader, error) {
	name := op.GetCredentialName()
	if !api.ValidConsumerCredentialName(name) || op.GetSecretId() != "" ||
		!strings.EqualFold(op.GetName(), api.ConsumerCredentialHeaderName(name)) {
		return edgeSecretHeader{}, status.Error(codes.InvalidArgument, "invalid consumer credential reference")
	}
	opener, ok := s.edgeHeaderSecrets.(ConsumerCredentialOpener)
	if !ok {
		return edgeSecretHeader{}, status.Error(codes.FailedPrecondition, "this vmmd does not open consumer credentials")
	}
	value, err := opener.OpenConsumerCredential(ctx, instance, op.GetConsumerId(), name)
	if err == nil && (value == "" || !httpguts.ValidHeaderFieldValue(value)) {
		err = errors.New("the opened value is not a valid header value")
	}
	if err != nil {
		s.log.Warn("vmmd: consumer credential unavailable; refusing the request", "instance", instance,
			"consumer_id", logsanitize.Field(op.GetConsumerId()), "name", logsanitize.Field(name), "err", err)
		return edgeSecretHeader{}, status.Error(codes.Unavailable, "vmmd could not open a consumer credential")
	}
	return edgeSecretHeader{name: api.ConsumerCredentialHeaderName(name), action: "set", value: value}, nil
}

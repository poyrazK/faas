package forwardd

import (
	"errors"
	"slices"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/wire"
)

// Callers are the certificate names forwardd's overlay listener admits
// (connection-survival ADR §6): the gateways, which carry streams to other
// nodes' instances, and schedd, for its qualification smoke test. They are
// the callers vmmd admits for Forward*; gatewayd-internal.faas is the name
// earlier fleets issued.
var Callers = []string{"gatewayd.faas", "gatewayd-internal.faas", "schedd.faas"}

// CallerPolicy refuses an overlay stream whose verified certificate is not
// one of Callers. The handshake verifier admits only those names already;
// this is the handler-layer check the ADR asks for, so a verifier left
// unset cannot open the listener to every leaf the CA signed. It guards the
// overlay server only: the unix listener has its own server, bounded by its
// socket's owner and mode.
func CallerPolicy() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		cn, err := wire.PeerCN(ss.Context())
		switch {
		case errors.Is(err, wire.ErrPeerCNUnavailable):
			return status.Error(codes.PermissionDenied, "forwardd overlay requires a verified client certificate")
		case err != nil:
			return status.Errorf(codes.PermissionDenied, "forwardd caller: %v", err)
		case !slices.Contains(Callers, cn):
			return status.Errorf(codes.PermissionDenied, "forwardd does not serve %q", cn)
		}
		return handler(srv, ss)
	}
}

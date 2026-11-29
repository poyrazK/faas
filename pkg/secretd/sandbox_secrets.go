package secretd

// ADR-20261129120000 §1: a sandbox session's secrets, sealed by apid as one
// runtime envelope bound to the session's account. vmmd, on the node the
// session is placed on, asks for them by session ID after every boot;
// secretd reads the envelope from the session row, answers only that node
// while the session is live, and records the open before any plaintext
// leaves.

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcOpenSandboxSecrets is ADR-20261129120000.
const rpcOpenSandboxSecrets = "OpenSandboxSecrets"

// ErrUnknownSandbox is returned for a session that does not exist.
var ErrUnknownSandbox = errors.New("secretd: no such sandbox session")

// SandboxSecretsTarget is what secretd checks before opening a session's
// secrets.
type SandboxSecretsTarget struct {
	AccountID string
	// NodeID and PlacedNodeID are where the session runs and where schedd
	// placed it (compute_nodes ids as text).
	NodeID       string
	PlacedNodeID string
	State        string
	// Sealed is the envelope; nil for a session without secrets.
	Sealed []byte
}

// SandboxSecretsStore is the optional Store extension OpenSandboxSecrets
// reads.
type SandboxSecretsStore interface {
	// SandboxSecretsTarget returns the session, or ErrUnknownSandbox.
	SandboxSecretsTarget(ctx context.Context, sandboxID string) (SandboxSecretsTarget, error)
	// RecordSandboxSecretOpen appends to sandbox_secret_open_audit.
	RecordSandboxSecretOpen(ctx context.Context, nodeID, sandboxID string, entries int) error
}

// sandboxSecretsLive reports a session state vmmd delivers secrets in.
func sandboxSecretsLive(state string) bool {
	switch state {
	case "starting", "ready", "frozen", "resuming":
		return true
	}
	return false
}

// OpenSandboxSecrets implements secretdpb.SecretdServer.
func (s *Server) OpenSandboxSecrets(ctx context.Context, req *secretdpb.OpenSandboxSecretsRequest) (*secretdpb.OpenSandboxSecretsResponse, error) {
	sandboxID := req.GetSandboxId()
	if sandboxID == "" {
		return nil, rpcErr(codes.InvalidArgument, "secretd needs a sandbox id")
	}
	store, ok := s.store.(SandboxSecretsStore)
	if !ok || len(s.identities) == 0 {
		return nil, rpcErr(codes.FailedPrecondition, "secretd cannot open sandbox secrets")
	}
	name, nodeID, err := s.caller(ctx, rpcOpenSandboxSecrets)
	if err != nil {
		return nil, err
	}
	target, err := store.SandboxSecretsTarget(ctx, sandboxID)
	if errors.Is(err, ErrUnknownSandbox) {
		return nil, rpcErr(codes.NotFound, "secretd found no such sandbox session")
	}
	if err != nil {
		s.log.Error("secretd: sandbox lookup", "sandbox_id", logsanitize.Field(sandboxID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not look up the sandbox session")
	}
	if !sandboxSecretsLive(target.State) || (target.NodeID != nodeID && target.PlacedNodeID != nodeID) {
		s.log.Warn("secretd: refused sandbox secrets", "node", logsanitize.Field(name), "sandbox_id", logsanitize.Field(sandboxID),
			"state", target.State)
		s.metrics.refuse(rpcOpenSandboxSecrets, ReasonNotAuthorized)
		return nil, rpcErr(codes.PermissionDenied, "secretd refused: the session is not live on the caller")
	}
	if len(target.Sealed) == 0 {
		return nil, rpcErr(codes.NotFound, "secretd found no secrets for the sandbox session")
	}
	values, err := s.openSandboxEnvelope(target)
	if err != nil {
		s.log.Warn("secretd: sandbox secrets do not open", "sandbox_id", logsanitize.Field(sandboxID), "err", err)
		s.metrics.refuse(rpcOpenSandboxSecrets, envelopeReason(err))
		return nil, rpcErr(codes.FailedPrecondition, "secretd could not open the sandbox secrets")
	}
	// The record precedes the plaintext.
	if err := store.RecordSandboxSecretOpen(ctx, nodeID, sandboxID, len(values)); err != nil {
		clear(values)
		s.log.Error("secretd: record sandbox open", "node", logsanitize.Field(name), "sandbox_id", logsanitize.Field(sandboxID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not record the open")
	}
	s.metrics.open(rpcOpenSandboxSecrets, "placed")
	return &secretdpb.OpenSandboxSecretsResponse{Values: values}, nil
}

// openSandboxEnvelope opens a session's envelope, which must be bound to
// its account and hold at most SandboxSecretsMax valid names.
func (s *Server) openSandboxEnvelope(target SandboxSecretsTarget) (map[string]string, error) {
	values, binding, err := secretbox.OpenMultiBound(s.identities, target.Sealed)
	if err != nil {
		return nil, err
	}
	if err := binding.Require(target.AccountID); err != nil {
		clear(values)
		if errors.Is(err, secretbox.ErrUnbound) {
			return nil, err
		}
		return nil, errors.Join(errWrongAccount, err)
	}
	if len(values) == 0 || len(values) > api.SandboxSecretsMax {
		clear(values)
		return nil, errors.New("the envelope holds no secrets or too many")
	}
	for key := range values {
		if api.ValidateEnvKey(key) != nil {
			clear(values)
			return nil, errors.New("the envelope holds an invalid name")
		}
	}
	return values, nil
}

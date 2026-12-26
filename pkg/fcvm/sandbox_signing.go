package fcvm

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/webbotauth"
)

// SandboxRequestSigner signs a browser session's requests;
// *webbotauth.Signer implements it.
type SandboxRequestSigner interface {
	Sign(now time.Time, authority string) (webbotauth.Headers, error)
}

// UseSandboxRequestSigner lets browser sessions created with signed_requests
// have their requests signed (ADR-20261226130000). The key stays here: a guest
// gets one signature for one host at a time.
func (m *Manager) UseSandboxRequestSigner(signer SandboxRequestSigner) {
	m.sandboxRequestSigner.Store(&signer)
}

// signSandboxRequest answers one signature request. The session comes from
// the vsock channel and its opt-in from the database, read each time, so
// closing the session or holding its account stops new signatures at once.
func (m *Manager) signSandboxRequest(ctx context.Context, lease Lease, nodeID string, bindings sandboxCLIBindings, authority string) sandboxproto.CLIReply {
	id := lease.sandboxCLI.sessionID
	allowed, err := bindings.SandboxSigningAllowed(ctx, lease.AccountID, id, nodeID, lease.Instance)
	switch {
	case err != nil || !m.ownsSandboxCLILease(lease):
		return sandboxproto.CLIReply{Error: "the sandbox session is unavailable"}
	case !allowed:
		return sandboxproto.CLIReply{Error: "this session does not sign requests: create it with signed_requests"}
	}
	signer := m.sandboxRequestSigner.Load()
	if signer == nil || *signer == nil {
		return sandboxproto.CLIReply{Error: "request signing is not configured on this node"}
	}
	headers, err := (*signer).Sign(time.Now(), authority)
	if err != nil {
		return sandboxproto.CLIReply{Error: "the authority must be a public https host"}
	}
	return sandboxproto.CLIReply{SandboxID: id, SignedRequest: &sandboxproto.CLISignature{Agent: headers.Agent, Input: headers.Input,
		Signature: headers.Signature, ExpiresIn: int64(webbotauth.Lifetime / time.Second)}}
}

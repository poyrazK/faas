package fcvm

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// SandboxIdentitySigner mints a session's OIDC tokens;
// *workloadidentity.Signer implements it.
type SandboxIdentitySigner interface {
	MintSandbox(now time.Time, accountID, sandboxID, identity, audience string) (workloadidentity.Token, error)
}

// UseSandboxIdentitySigner lets sessions created with an identity mint tokens
// (ADR-20261223213000). Without one they are told the node has none.
func (m *Manager) UseSandboxIdentitySigner(signer SandboxIdentitySigner) {
	m.sandboxIdentitySigner.Store(&signer)
}

// mintSandboxIdentity answers one token request. The session comes from the
// vsock channel and its identity from the database, read each time, so
// closing the session or switching identities off stops new tokens at once.
func (m *Manager) mintSandboxIdentity(ctx context.Context, lease Lease, nodeID string, bindings sandboxCLIBindings, audience string) sandboxproto.CLIReply {
	id := lease.sandboxCLI.sessionID
	name, err := bindings.SandboxIdentityBinding(ctx, lease.AccountID, id, nodeID, lease.Instance)
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return sandboxproto.CLIReply{Error: "no identity for this session: it was created without --identity, is closing, or the platform has identities switched off"}
	case err != nil || !m.ownsSandboxCLILease(lease):
		return sandboxproto.CLIReply{Error: "the sandbox session is unavailable"}
	}
	signer := m.sandboxIdentitySigner.Load()
	if signer == nil || *signer == nil {
		return sandboxproto.CLIReply{Error: "identity tokens are not configured on this node"}
	}
	token, err := (*signer).MintSandbox(time.Now(), lease.AccountID, id, name, audience)
	if err != nil {
		return sandboxproto.CLIReply{Error: "the audience is not allowed"}
	}
	if m.log != nil {
		m.log.Info("sandbox identity token minted", "sandbox_id", id, "account_id", lease.AccountID, "identity", name)
	}
	return sandboxproto.CLIReply{SandboxID: id, IdentityToken: &sandboxproto.CLIIdentity{AccessToken: token.AccessToken, ExpiresIn: token.ExpiresIn}}
}

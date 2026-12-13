package firecracker

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"slices"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

var _ managedpostgres.ConsoleLoginIssuer = (*Provider)(nil)

// IssueConsoleLogin turns on a database's console login (ADR-20261204214006
// §4). It is a credential role of the fixed console identity, issued as a
// binding's is, except that the password is random, not derived: every task
// gets a new one, and the new verifier replaces the last one in the VM and
// in pgproxyd.
func (p *Provider) IssueConsoleLogin(ctx context.Context, request managedpostgres.ConsoleLoginRequest) (managedpostgres.CredentialMaterial, error) {
	credential, err := request.Credential()
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	if !slices.Contains(p.Capabilities().CredentialAccess, credential.Access) {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnsupported
	}
	var secret [32]byte
	salt := make([]byte, 16)
	if _, err := rand.Read(secret[:]); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	if _, err := rand.Read(salt); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	return p.issue(ctx, credential, base64.RawURLEncoding.EncodeToString(secret[:]), salt)
}

// DisableConsoleLogin turns a database's console login off as revocation
// does: pgproxyd refuses it first, then the role is NOLOGIN and its sessions
// end. The role stays, so the next task turns the same login on again.
func (p *Provider) DisableConsoleLogin(ctx context.Context, request managedpostgres.ConsoleLoginRequest) error {
	credential, err := request.Credential()
	if err != nil {
		return err
	}
	return p.RevokeCredentials(ctx, credential)
}

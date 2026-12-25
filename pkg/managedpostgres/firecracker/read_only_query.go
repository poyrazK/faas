package firecracker

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/readonlyrole"
)

var _ managedpostgres.ReadOnlyQuerier = (*Provider)(nil)

var errQueryLoginNotReadOnly = fmt.Errorf("%w: a grant to PUBLIC lets the read-only login write, create objects or run a SECURITY DEFINER function; revoke it, then query again", managedpostgres.ErrConflict)

// QueryReadOnly runs one statement as the database's agent query login
// (ADR-20261117215858 §2), a read_only credential with a fixed identity. The
// login must still hold the read-only contract: a customer's grant to PUBLIC
// can give it a write or a SECURITY DEFINER function, which reads as its
// owner. Such a database answers ErrConflict and the statement does not run.
func (p *Provider) QueryReadOnly(ctx context.Context, req managedpostgres.ReadOnlyQueryRequest) (managedpostgres.ReadOnlyQueryResult, error) {
	if err := managedpostgres.ValidateQuerySQL(req.SQL); err != nil {
		return managedpostgres.ReadOnlyQueryResult{}, err
	}
	conn, role, err := p.connectAgentQuery(ctx, req.ProviderResourceID)
	if err != nil {
		return managedpostgres.ReadOnlyQueryResult{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if err := readonlyrole.Verify(ctx, conn, role); err != nil {
		if errors.Is(err, managedpostgres.ErrConflict) {
			return managedpostgres.ReadOnlyQueryResult{}, errQueryLoginNotReadOnly
		}
		return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrUnavailable
	}
	return managedpostgres.RunReadOnlyStatement(ctx, conn, req)
}

// connectAgentQuery connects as the agent query login, waking the database,
// and returns the login's role. Its errors carry no connection details.
func (p *Provider) connectAgentQuery(ctx context.Context, databaseID string) (*pgx.Conn, string, error) {
	material, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{
		ProviderResourceID: databaseID,
		IdentityKey:        managedpostgres.AgentQueryIdentity,
		IdempotencyKey:     "credentials-" + managedpostgres.AgentQueryIdentity,
		Access:             managedpostgres.CredentialReadOnly,
	})
	if err != nil {
		for _, safe := range []error{managedpostgres.ErrInvalid, managedpostgres.ErrUnsupported, managedpostgres.ErrConflict} {
			if errors.Is(err, safe) {
				return nil, "", safe
			}
		}
		return nil, "", managedpostgres.ErrUnavailable
	}
	conn, err := p.connect(ctx, material)
	if err != nil {
		return nil, "", managedpostgres.ErrUnavailable
	}
	return conn, material.Username, nil
}

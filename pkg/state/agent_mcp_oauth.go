// adr: 20261215203446
package state

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentmcp/mcpdb"
	"github.com/onebox-faas/faas/pkg/state/toolpublicationdb"
)

// BeginHostedMCPRenewal authorizes only an inbox-bound, guided connection.
// Share the existing token rotation lease with all other connection users.
func (s *PgStore) BeginHostedMCPRenewal(ctx context.Context, ref mcpdb.BindingParams, name, digest string) (ToolOAuthConnectionClaim, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ToolOAuthConnectionClaim{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b, err := mcpdb.New().Binding(ctx, tx, ref)
	if err != nil || b.BindingSha256 != digest || !slices.Contains(b.Tools, name) {
		return ToolOAuthConnectionClaim{}, ErrNotFound
	}
	q := toolpublicationdb.New()
	row, err := q.LockToolOAuthConnection(ctx, tx, toolpublicationdb.LockToolOAuthConnectionParams{AccountID: mustPgUUID(b.AccountID.String()), ID: mustPgUUID(b.ConnectionID.String())})
	if err != nil {
		return ToolOAuthConnectionClaim{}, mapErr(err)
	}
	c, err := toolOAuthRow(row)
	if err != nil || !c.Record.Intent.Guided || c.Record.BindingSHA256 != digest {
		return ToolOAuthConnectionClaim{}, ErrNotFound
	}
	if err = lockToolOAuthAuthority(ctx, q, tx, c.Record); err != nil {
		return ToolOAuthConnectionClaim{}, err
	}
	out, claimErr := claimToolOAuth(c, time.Now().UTC())
	if out.Connection.Record.ID != "" {
		if err = updateToolOAuth(ctx, q, tx, out.Connection); err != nil {
			return out, mapErr(err)
		}
		if err = tx.Commit(ctx); err != nil {
			return out, err
		}
	}
	return out, claimErr
}

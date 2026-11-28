package state

import (
	"context"
	"time"
)

// OrgKeyPrincipal is a request authenticated by an organization-owned API
// key (ADR-20261129100000). Such a key belongs to the organization: it acts
// with its own role, and keeps working after the member who minted it leaves.
// AccountID is that minter, the account the key's rows still name.
type OrgKeyPrincipal struct {
	KeyID, OrgID, AccountID string
	Role                    OrgRole
	CreatedAt               time.Time
}

type orgKeyPrincipalKey struct{}

// WithOrgKeyPrincipal marks ctx as acting through an organization-owned key.
// Only the auth middleware stamps it, after authenticating the key. A key
// without an organization role leaves ctx unchanged.
func WithOrgKeyPrincipal(ctx context.Context, key APIKey) context.Context {
	if key.OrgRole == "" || key.OrgID == "" || key.AccountID == "" {
		return ctx
	}
	return context.WithValue(ctx, orgKeyPrincipalKey{}, OrgKeyPrincipal{
		KeyID: key.ID, OrgID: key.OrgID, AccountID: key.AccountID, Role: key.OrgRole, CreatedAt: key.CreatedAt,
	})
}

// OrgKeyPrincipalFrom reports the organization-owned key ctx acts through.
func OrgKeyPrincipalFrom(ctx context.Context) (OrgKeyPrincipal, bool) {
	if ctx == nil {
		return OrgKeyPrincipal{}, false
	}
	p, ok := ctx.Value(orgKeyPrincipalKey{}).(OrgKeyPrincipal)
	return p, ok
}

// orgKeyPrincipalFor is the key principal when it acts in orgID as
// accountID: the membership and access checks for that pair answer with the
// key's role instead of the minter's membership.
func orgKeyPrincipalFor(ctx context.Context, orgID, accountID string) (OrgKeyPrincipal, bool) {
	p, ok := OrgKeyPrincipalFrom(ctx)
	if !ok || p.OrgID != orgID || p.AccountID != accountID {
		return OrgKeyPrincipal{}, false
	}
	return p, true
}

// membership is the active membership the key acts with.
func (p OrgKeyPrincipal) membership() OrgMembership {
	return OrgMembership{OrgID: p.OrgID, AccountID: p.AccountID, Role: p.Role, JoinedAt: p.CreatedAt}
}

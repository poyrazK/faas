package state

import (
	"context"
	"time"
)

// OrgKeyPrincipal is a request authenticated by an organization-owned API
// key (ADR-20261129100000). Such a key belongs to the organization: while
// its minter is a member it acts with the narrower of its role and theirs;
// after the minter leaves it keeps working with its own role. AccountID is
// that minter, the account the key's rows still name.
type OrgKeyPrincipal struct {
	KeyID, OrgID, AccountID string
	Role                    OrgRole
	// Chosen: Role was picked at mint and caps the minter's role; otherwise
	// the key follows its live minter.
	Chosen    bool
	CreatedAt time.Time
}

type orgKeyPrincipalKey struct{}

type orgKeyRoleKey struct{}

// WithOrgKeyRole asks the organization key created under ctx to act with
// role instead of its minter's (ADR-20261129100000). Only owners and admins
// mint organization keys, so every member role is at most theirs. It has no
// effect on a personal key.
func WithOrgKeyRole(ctx context.Context, role OrgRole) context.Context {
	if role == "" {
		return ctx
	}
	return context.WithValue(ctx, orgKeyRoleKey{}, role)
}

func orgKeyRoleFrom(ctx context.Context) OrgRole {
	if ctx == nil {
		return ""
	}
	role, _ := ctx.Value(orgKeyRoleKey{}).(OrgRole)
	return role
}

// WithOrgKeyPrincipal marks ctx as acting through an organization-owned key.
// Only the auth middleware stamps it, after authenticating the key. A key
// without an organization role leaves ctx unchanged.
func WithOrgKeyPrincipal(ctx context.Context, key APIKey) context.Context {
	if key.OrgRole == "" || key.OrgID == "" || key.AccountID == "" {
		return ctx
	}
	return context.WithValue(ctx, orgKeyPrincipalKey{}, OrgKeyPrincipal{
		KeyID: key.ID, OrgID: key.OrgID, AccountID: key.AccountID, Role: key.OrgRole, Chosen: key.OrgRoleChosen,
		CreatedAt: key.CreatedAt,
	})
}

// withOrgKeyPrincipal restores a principal saved with work a worker runs after
// the request, so the work stays fenced on the key that confirmed it.
func withOrgKeyPrincipal(ctx context.Context, p OrgKeyPrincipal) context.Context {
	return context.WithValue(ctx, orgKeyPrincipalKey{}, p)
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

// keylessRole is the role the key acts with once its minter is no longer a
// member. A key never acts as an owner without one.
func (p OrgKeyPrincipal) keylessRole() OrgRole {
	return NarrowerOrgRole(p.Role, OrgRoleAdmin)
}

// actingRole is the role the key acts with while its minter is a member with
// role: the minter's, capped by a role chosen at mint.
func (p OrgKeyPrincipal) actingRole(minter OrgRole) OrgRole {
	if p.Chosen {
		return NarrowerOrgRole(p.Role, minter)
	}
	return minter
}

// actingMembership is the membership a request through the key acts with,
// given the minter's membership row (found false when there is none). A
// live minter's membership applies, capped by a chosen role; otherwise the
// key acts on its own.
func (p OrgKeyPrincipal) actingMembership(minter OrgMembership, found bool) OrgMembership {
	if found && minter.RemovedAt == nil {
		minter.Role = p.actingRole(minter.Role)
		return minter
	}
	return OrgMembership{OrgID: p.OrgID, AccountID: p.AccountID, Role: p.keylessRole(), JoinedAt: p.CreatedAt}
}

// NarrowerOrgRole is the role that can do only what both a and b can:
// owner > admin > every other role; developer, viewer and billing differ,
// and two different ones narrow to viewer. An empty role is no constraint.
func NarrowerOrgRole(a, b OrgRole) OrgRole {
	switch {
	case a == "" || a == b:
		return b
	case b == "":
		return a
	case a == OrgRoleOwner:
		return b
	case b == OrgRoleOwner:
		return a
	case a == OrgRoleAdmin:
		return b
	case b == OrgRoleAdmin:
		return a
	default:
		return OrgRoleViewer
	}
}

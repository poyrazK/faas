// adr: 20261127200000

// Package orgseats decides how an organization's member seats answer
// invitations and accepts: a plan with no seats (Free) refuses invitations and
// asks for an upgrade, and an accept on a full paid plan says no seat is free
// without disclosing the organization's headcount to the invitee.
package orgseats

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is the state the seat answers read.
type Store interface {
	OrgByID(ctx context.Context, id string) (state.Org, error)
	OrgInvitationByTokenHash(ctx context.Context, hash []byte) (state.OrgInvitation, error)
}

// HasSeats reports whether org's plan can seat members other than its owner
// and hold pending invitations. Free and unknown plans cannot.
func HasSeats(org state.Org) bool {
	return org.Plan.OrgMembersMax() > 0 && org.Plan.OrgPendingInvitationsMax() > 0
}

// NoSeatsProblem is the 403 an invitation on a plan without seats answers.
func NoSeatsProblem(org state.Org) *api.Problem {
	return api.ErrOrgPlanHasNoSeats(org.Slug, org.Plan)
}

// MemberCapProblem is the 403 an accept answers when the store refused it at
// the member cap. A plan with no seats asks for an upgrade rather than
// reporting "0 of 0"; a full paid plan says every seat is taken. The invitee
// is not a member yet, so neither answer discloses the organization's limit
// or headcount. Lookups are best effort: the refusal stands either way.
func MemberCapProblem(ctx context.Context, store Store, tokenHash []byte) *api.Problem {
	inv, err := store.OrgInvitationByTokenHash(ctx, tokenHash)
	if err != nil {
		return api.ErrOrgSeatsFull()
	}
	org, err := store.OrgByID(ctx, inv.OrgID)
	if err != nil {
		return api.ErrOrgSeatsFull()
	}
	if org.Plan.OrgMembersMax() <= 0 {
		return api.ErrOrgSeatsUnavailable()
	}
	return api.ErrOrgSeatsFull()
}

// InviteStore is the state an invitation's seat checks read.
type InviteStore interface {
	CountActiveOrgMembers(ctx context.Context, orgID string) (int, error)
	CountPendingOrgInvitations(ctx context.Context, orgID string) (int, error)
	ListOrgInvitationsForOrg(ctx context.Context, orgID string) ([]state.OrgInvitation, error)
	AccountByEmail(ctx context.Context, email string) (state.Account, error)
	OrgMemberByAccount(ctx context.Context, orgID, accountID string) (state.OrgMembership, error)
}

// InviteProblem refuses an invitation that could never be accepted
// (ADR-20261128120000): one to an email that is already a member or already
// holds a pending invitation, and one past the seats the members and pending
// invitations already fill. now dates expiry. nil means the invitation may be
// made.
func InviteProblem(ctx context.Context, store InviteStore, org state.Org, email string, now time.Time) *api.Problem {
	if acct, err := store.AccountByEmail(ctx, email); err == nil {
		if mem, err := store.OrgMemberByAccount(ctx, org.ID, acct.ID); err == nil && mem.RemovedAt == nil {
			return api.ErrOrgInviteeAlreadyMember(string(mem.Role))
		}
	}
	invitations, err := store.ListOrgInvitationsForOrg(ctx, org.ID)
	if err != nil {
		return api.ErrCapacity("could not read the organization's invitations; try again")
	}
	for _, inv := range invitations {
		if strings.EqualFold(inv.Email, email) && pending(inv, now) {
			return api.ErrOrgInvitationPending(org.Slug)
		}
	}
	members, err := store.CountActiveOrgMembers(ctx, org.ID)
	if err != nil {
		return api.ErrCapacity("could not count the organization's members; try again")
	}
	pendingCount, err := store.CountPendingOrgInvitations(ctx, org.ID)
	if err != nil {
		return api.ErrCapacity("could not count the organization's invitations; try again")
	}
	if limit := org.Plan.OrgMembersMax(); members+pendingCount >= limit {
		return api.ErrOrgSeatsPromised(org.Slug, limit, members, pendingCount)
	}
	return nil
}

func pending(inv state.OrgInvitation, now time.Time) bool {
	return inv.ConsumedAt == nil && inv.RevokedAt == nil && inv.ExpiresAt.After(now)
}

// DowngradeStore is the state a plan change's seat check reads.
type DowngradeStore interface {
	CountActiveOrgMembers(ctx context.Context, orgID string) (int, error)
	CountPendingOrgInvitations(ctx context.Context, orgID string) (int, error)
}

// DowngradeProblem refuses moving org to target when its members or pending
// invitations would not fit the target plan (ADR-20261128120000). The owner
// always keeps a seat, so a Free organization holds its owner alone. An
// organization already over a cap keeps its members until it changes plan.
func DowngradeProblem(ctx context.Context, store DowngradeStore, org state.Org, target api.Plan) *api.Problem {
	if org.Personal || !target.Valid() {
		return nil
	}
	members, err := store.CountActiveOrgMembers(ctx, org.ID)
	if err != nil {
		return api.ErrCapacity("could not count the organization's members; try again")
	}
	pendingCount, err := store.CountPendingOrgInvitations(ctx, org.ID)
	if err != nil {
		return api.ErrCapacity("could not count the organization's invitations; try again")
	}
	seats := max(target.OrgMembersMax(), 1)
	if members > seats || pendingCount > target.OrgPendingInvitationsMax() {
		return api.ErrOrgPlanTooSmall(org.Slug, target, seats, members, target.OrgPendingInvitationsMax(), pendingCount)
	}
	return nil
}

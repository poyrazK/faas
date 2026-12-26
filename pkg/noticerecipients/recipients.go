// Package noticerecipients decides who gets an email about something a member
// of an organization set up: that member while they belong to it, and its
// owners and admins once they have left. A person who was removed must not
// keep hearing about the organization's work.
package noticerecipients

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what Resolve reads.
type Store interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
	OrgMemberByAccount(ctx context.Context, orgID, accountID string) (state.OrgMembership, error)
	OrgByID(ctx context.Context, id string) (state.Org, error)
	ListOrgMembers(ctx context.Context, orgID string) ([]state.OrgMembership, error)
}

// Resolve returns the accounts to email about accountID's work in orgID, only
// those with a verified address. An empty orgID is work outside any
// organization, which is the account's own.
func Resolve(ctx context.Context, store Store, orgID, accountID string) ([]state.Account, error) {
	member, err := isMember(ctx, store, orgID, accountID)
	if err != nil {
		return nil, err
	}
	ids := []string{accountID}
	if !member {
		members, err := store.ListOrgMembers(ctx, orgID)
		if err != nil {
			return nil, err
		}
		ids = ids[:0]
		for _, m := range members {
			if m.RemovedAt == nil && (m.Role == state.OrgRoleOwner || m.Role == state.OrgRoleAdmin) {
				ids = append(ids, m.AccountID)
			}
		}
	}
	out := make([]state.Account, 0, len(ids))
	for _, id := range ids {
		acct, err := store.AccountByID(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if acct.Email != "" && acct.EmailVerified() {
			out = append(out, acct)
		}
	}
	return out, nil
}

// isMember reports whether the account belongs to the organization. A
// personal organization's owner may have no membership row.
func isMember(ctx context.Context, store Store, orgID, accountID string) (bool, error) {
	if orgID == "" {
		return true, nil
	}
	member, err := store.OrgMemberByAccount(ctx, orgID, accountID)
	if err == nil {
		return member.RemovedAt == nil, nil
	}
	if !errors.Is(err, state.ErrNotFound) {
		return false, err
	}
	org, err := store.OrgByID(ctx, orgID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return org.PersonalOwnerAccountID != nil && *org.PersonalOwnerAccountID == accountID, nil
}

package state

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrOrgAlreadyOwner refuses to add an owner who already is one
// (ADR-20261201201442).
var ErrOrgAlreadyOwner = errors.New("state: the member is already an owner")

// OrgOwnerAddStore promotes an active member to one more owner of a shared
// organization (ADR-20261201201442). Owners are equal; nobody is demoted.
// Errors: ErrNotFound (no such shared org or active member),
// ErrOrgAlreadyOwner, ErrOrgOwnerInactive, *OrgFreeLimitError.
type OrgOwnerAddStore interface {
	AddOrgOwnerWithActivity(ctx context.Context, orgID, accountID string, activity OrgActivity) (OrgMembership, int64, error)
}

var (
	_ OrgOwnerAddStore = (*MemStore)(nil)
	_ OrgOwnerAddStore = (*PgStore)(nil)
)

// otherOrgOwnersLocked counts the organization's active owners other than
// accountID. Demoting, removing or leaving is refused only when it is zero.
func (m *MemStore) otherOrgOwnersLocked(orgID, accountID string) int {
	n := 0
	for _, member := range m.memberships {
		if member.OrgID == orgID && member.AccountID != accountID && member.Role == OrgRoleOwner && member.RemovedAt == nil {
			n++
		}
	}
	return n
}

// lockOrgOwnersTx locks the organization so an owner count read after it
// holds until commit: two owners demoting each other at once cannot leave
// none. Callers take it before any membership row lock, the order a
// transfer uses.
func lockOrgOwnersTx(ctx context.Context, tx pgx.Tx, orgID string) error {
	if _, err := tx.Exec(ctx, `select 1 from orgs where id = $1 for no key update`, orgID); err != nil {
		return fmt.Errorf("state: lock org owners: %w", mapErr(err))
	}
	return nil
}

// requireAnotherOrgOwnerTx refuses with ErrOrgLastOwner when accountID is the
// organization's only active owner. lockOrgOwnersTx must already hold.
func requireAnotherOrgOwnerTx(ctx context.Context, tx pgx.Tx, orgID, accountID string) error {
	var others int
	if err := tx.QueryRow(ctx, `
		select count(*) from org_memberships
		 where org_id = $1 and account_id <> $2 and role = 'owner' and removed_at is null`,
		orgID, accountID).Scan(&others); err != nil {
		return fmt.Errorf("state: count org owners: %w", mapErr(err))
	}
	if others == 0 {
		return ErrOrgLastOwner
	}
	return nil
}

func (m *MemStore) AddOrgOwnerWithActivity(ctx context.Context, orgID, accountID string, activity OrgActivity) (OrgMembership, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return OrgMembership{}, 0, err
	}
	org, ok := m.orgs[orgID]
	if !ok || org.Personal {
		return OrgMembership{}, 0, ErrNotFound
	}
	key := orgAccountKey{OrgID: orgID, AccountID: accountID}
	member, ok := m.memberships[key]
	if !ok || member.RemovedAt != nil {
		return OrgMembership{}, 0, ErrNotFound
	}
	if member.Role == OrgRoleOwner {
		return OrgMembership{}, 0, ErrOrgAlreadyOwner
	}
	if !m.mayOwnOrgLocked(accountID) {
		return OrgMembership{}, 0, ErrOrgOwnerInactive
	}
	if !org.DeletedPending && org.Plan == api.PlanFree {
		if owned := m.ownedFreeSharedOrgsLocked(accountID); owned >= api.FreeOrganizationsOwnedMax {
			return OrgMembership{}, 0, &OrgFreeLimitError{Owned: owned}
		}
	}
	previous := member.Role
	member.Role = OrgRoleOwner
	label := "member"
	if account, ok := m.accounts[accountID]; ok && strings.TrimSpace(account.Email) != "" {
		label = account.Email
	}
	activity, err := withOrgActivityData(activity, map[string]any{"old_role": string(previous), "new_role": string(OrgRoleOwner)})
	if err != nil {
		return OrgMembership{}, 0, err
	}
	activity, err = bindOrgActivityToMembership(activity, member, label)
	if err != nil {
		return OrgMembership{}, 0, err
	}
	m.setOrgMembershipLocked(key, member)
	return member, m.enqueueOrgActivityOutboxLocked(activity), nil
}

func (s *PgStore) AddOrgOwnerWithActivity(ctx context.Context, orgID, accountID string, activity OrgActivity) (OrgMembership, int64, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return OrgMembership{}, 0, fmt.Errorf("state: add org owner tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() //nolint:errcheck // no-op after Commit

	// The same locks, in the same order, as a transfer: the new owner's
	// account (Free organization creation counts against it), then the
	// organization.
	q := sqlc.New()
	if _, err := q.LockSharedOrgCreator(ctx, tx, mustPgUUID(accountID)); err != nil {
		return OrgMembership{}, 0, mapErr(err)
	}
	org, err := q.LockOrgOwnershipTransferTarget(ctx, tx, mustPgUUID(orgID))
	if err != nil {
		return OrgMembership{}, 0, mapErr(err)
	}
	if org.PersonalOrg {
		return OrgMembership{}, 0, ErrNotFound
	}
	member, err := scanOrgMembership(tx.QueryRow(ctx, `
		select org_id, account_id, role, invited_by_account_id, joined_at, removed_at
		  from org_memberships where org_id = $1 and account_id = $2 for update
	`, orgID, accountID))
	if err != nil {
		return OrgMembership{}, 0, err
	}
	if member.RemovedAt != nil {
		return OrgMembership{}, 0, ErrNotFound
	}
	if member.Role == OrgRoleOwner {
		return OrgMembership{}, 0, ErrOrgAlreadyOwner
	}
	if !org.DeletedPending && org.Plan == string(api.PlanFree) {
		owned, err := q.CountOwnedFreeSharedOrgs(ctx, tx, mustPgUUID(accountID))
		if err != nil {
			return OrgMembership{}, 0, mapErr(err)
		}
		if owned >= int64(api.FreeOrganizationsOwnedMax) {
			return OrgMembership{}, 0, &OrgFreeLimitError{Owned: int(owned)}
		}
	}
	previous := member.Role
	// The org_owner_account_active trigger refuses an inactive account;
	// mapErr turns its constraint into ErrOrgOwnerInactive.
	updated, err := scanOrgMembership(tx.QueryRow(ctx, `
		update org_memberships set role = 'owner' where org_id = $1 and account_id = $2
		returning org_id, account_id, role, invited_by_account_id, joined_at, removed_at
	`, orgID, accountID))
	if err != nil {
		return OrgMembership{}, 0, fmt.Errorf("state: add org owner: %w", mapErr(err))
	}
	label, err := orgMemberActivityLabelTx(ctx, tx, accountID)
	if err != nil {
		return OrgMembership{}, 0, err
	}
	activity, err = withOrgActivityData(activity, map[string]any{"old_role": string(previous), "new_role": string(OrgRoleOwner)})
	if err != nil {
		return OrgMembership{}, 0, err
	}
	activity, err = bindOrgActivityToMembership(activity, updated, label)
	if err != nil {
		return OrgMembership{}, 0, err
	}
	outboxID, err := enqueueOrgActivityOutboxTx(ctx, tx, activity)
	if err != nil {
		return OrgMembership{}, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrgMembership{}, 0, fmt.Errorf("state: commit add org owner: %w", err)
	}
	return updated, outboxID, nil
}

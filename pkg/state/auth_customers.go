package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Auth organization link outcomes (ADR-20261209093623 slice 2).
const (
	// AuthCustomerOrgLinked: the organization is a platform tenant whose
	// external reference is the organization's ID.
	AuthCustomerOrgLinked = "linked"
	// AuthCustomerOrgConflict: a tenant the link did not make already has
	// the organization's ID as external reference; it is never adopted.
	AuthCustomerOrgConflict = "conflict"
	// AuthCustomerOrgOverLimit: the account is at its tenant limit.
	AuthCustomerOrgOverLimit = "over_limit"
	// AuthCustomerOrgDeleted: the organization was deleted and its tenant
	// suspended. Deletion is final; the tenant stays for its history.
	AuthCustomerOrgDeleted = "deleted"
)

// AuthCustomerLink records that a Gregale Auth app's organizations become
// the account's platform tenants.
type AuthCustomerLink struct {
	AppID     string
	AccountID string
	CreatedAt time.Time
}

// AuthCustomerOrg is what the link did with one organization.
type AuthCustomerOrg struct {
	AppID            string
	OrgID            string
	PlatformTenantID string
	Slug             string
	Status           string
	UpdatedAt        time.Time
}

// AuthCustomerOrgChange is one auth.organization.* event from a linked app.
type AuthCustomerOrgChange struct {
	AccountID string
	AppID     string
	OrgID     string
	Slug      string
	Deleted   bool
	// TenantLimit is the account's platform tenant limit.
	TenantLimit int
}

// AuthCustomerOrgResult says what applying a change did.
type AuthCustomerOrgResult struct {
	Org AuthCustomerOrg
	// Tenant is the tenant the organization follows, when it has one.
	Tenant PlatformTenant
	// Created and Suspended report a tenant this change created or
	// suspended, so the caller can audit it.
	Created, Suspended bool
}

// AuthCustomerStore keeps Auth organization links. It is separate from
// Store so narrow test doubles do not grow it.
type AuthCustomerStore interface {
	// LinkAuthCustomers links an app the account owns; it reports whether
	// the link is new. ErrNotFound: no such app in the account.
	LinkAuthCustomers(ctx context.Context, accountID, appID string) (AuthCustomerLink, bool, error)
	// UnlinkAuthCustomers removes the link. Tenants and organization
	// records stay, so linking again resumes. It reports whether a link
	// existed.
	UnlinkAuthCustomers(ctx context.Context, accountID, appID string) (bool, error)
	// GetAuthCustomerLink returns ErrNotFound when the app is not linked.
	GetAuthCustomerLink(ctx context.Context, accountID, appID string) (AuthCustomerLink, error)
	// ListAuthCustomerOrgs lists the app's organizations, those that
	// could not link first, and counts every organization by status.
	ListAuthCustomerOrgs(ctx context.Context, accountID, appID string, limit int) ([]AuthCustomerOrg, map[string]int64, error)
	// ApplyAuthCustomerOrg applies one organization change. ErrNotFound:
	// the app is not linked, and the change is ignored. Applying the same
	// change again changes nothing.
	ApplyAuthCustomerOrg(ctx context.Context, change AuthCustomerOrgChange) (AuthCustomerOrgResult, error)
}

var _ AuthCustomerStore = (*PgStore)(nil)

// authOrgSlugRE matches the Auth template's organizations.slug CHECK.
var authOrgSlugRE = lazyregexp.New(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ValidAuthOrgSlug reports whether slug is a Gregale Auth organization slug.
func ValidAuthOrgSlug(slug string) bool { return authOrgSlugRE.MatchString(slug) }

func (s *PgStore) LinkAuthCustomers(ctx context.Context, accountID, appID string) (AuthCustomerLink, bool, error) {
	acct, app := issueUUID(accountID), issueUUID(appID)
	if !acct.Valid || !app.Valid {
		return AuthCustomerLink{}, false, ErrNotFound
	}
	q := sqlc.New()
	n, err := q.AuthCustomerLinkInsert(ctx, s.pool, sqlc.AuthCustomerLinkInsertParams{AppID: app, AccountID: acct})
	if err != nil {
		return AuthCustomerLink{}, false, fmt.Errorf("link auth customers: %w", err)
	}
	link, err := s.GetAuthCustomerLink(ctx, accountID, appID)
	return link, n > 0, err
}

func (s *PgStore) UnlinkAuthCustomers(ctx context.Context, accountID, appID string) (bool, error) {
	acct, app := issueUUID(accountID), issueUUID(appID)
	if !acct.Valid || !app.Valid {
		return false, nil
	}
	n, err := sqlc.New().AuthCustomerLinkDelete(ctx, s.pool, sqlc.AuthCustomerLinkDeleteParams{AppID: app, AccountID: acct})
	if err != nil {
		return false, fmt.Errorf("unlink auth customers: %w", err)
	}
	return n > 0, nil
}

func (s *PgStore) GetAuthCustomerLink(ctx context.Context, accountID, appID string) (AuthCustomerLink, error) {
	acct, app := issueUUID(accountID), issueUUID(appID)
	if !acct.Valid || !app.Valid {
		return AuthCustomerLink{}, ErrNotFound
	}
	row, err := sqlc.New().AuthCustomerLinkGet(ctx, s.pool, sqlc.AuthCustomerLinkGetParams{AppID: app, AccountID: acct})
	if errors.Is(err, pgx.ErrNoRows) {
		return AuthCustomerLink{}, ErrNotFound
	}
	if err != nil {
		return AuthCustomerLink{}, fmt.Errorf("get auth customer link: %w", err)
	}
	return AuthCustomerLink{AppID: issueID(row.AppID), AccountID: issueID(row.AccountID), CreatedAt: row.CreatedAt.Time}, nil
}

func (s *PgStore) ListAuthCustomerOrgs(ctx context.Context, accountID, appID string, limit int) ([]AuthCustomerOrg, map[string]int64, error) {
	acct, app := issueUUID(accountID), issueUUID(appID)
	out, counts := []AuthCustomerOrg{}, map[string]int64{}
	if !acct.Valid || !app.Valid || limit <= 0 {
		return out, counts, nil
	}
	q := sqlc.New()
	rows, err := q.AuthCustomerOrgList(ctx, s.pool, sqlc.AuthCustomerOrgListParams{AppID: app, AccountID: acct,
		RowLimit: int32(min(limit, 1000))}) //nolint:gosec // bounded above
	if err != nil {
		return nil, nil, fmt.Errorf("list auth customer orgs: %w", err)
	}
	for _, r := range rows {
		out = append(out, authCustomerOrgFromRow(r))
	}
	countRows, err := q.AuthCustomerOrgCounts(ctx, s.pool, sqlc.AuthCustomerOrgCountsParams{AppID: app, AccountID: acct})
	if err != nil {
		return nil, nil, fmt.Errorf("count auth customer orgs: %w", err)
	}
	for _, r := range countRows {
		counts[r.Status] = r.Orgs
	}
	return out, counts, nil
}

func (s *PgStore) ApplyAuthCustomerOrg(ctx context.Context, change AuthCustomerOrgChange) (AuthCustomerOrgResult, error) {
	acct, app, org := issueUUID(change.AccountID), issueUUID(change.AppID), issueUUID(change.OrgID)
	if !acct.Valid || !app.Valid || !org.Valid || !ValidAuthOrgSlug(change.Slug) {
		return AuthCustomerOrgResult{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The account lock orders this with every other tenant change, so the
	// tenant count and the external reference lookup stay true until commit.
	if err := lockPlatformTenantAccount(ctx, tx, change.AccountID); err != nil {
		return AuthCustomerOrgResult{}, err
	}
	q := sqlc.New()
	if _, err := q.AuthCustomerLinkLock(ctx, tx, sqlc.AuthCustomerLinkLockParams{AppID: app, AccountID: acct}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthCustomerOrgResult{}, ErrNotFound
		}
		return AuthCustomerOrgResult{}, fmt.Errorf("lock auth customer link: %w", err)
	}
	a := authOrgApply{tx: tx, q: q, change: change, acct: acct, app: app, org: org}
	var res AuthCustomerOrgResult
	if change.Deleted {
		res, err = a.deleted(ctx)
	} else {
		res, err = a.created(ctx)
	}
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AuthCustomerOrgResult{}, err
	}
	return res, nil
}

// authOrgApply applies one change inside ApplyAuthCustomerOrg's transaction.
type authOrgApply struct {
	tx             pgx.Tx
	q              *sqlc.Queries
	change         AuthCustomerOrgChange
	acct, app, org pgtype.UUID
}

func (a authOrgApply) current(ctx context.Context) (AuthCustomerOrg, bool, error) {
	row, err := a.q.AuthCustomerOrgGet(ctx, a.tx, sqlc.AuthCustomerOrgGetParams{AppID: a.app, OrgID: a.org})
	if errors.Is(err, pgx.ErrNoRows) {
		return AuthCustomerOrg{}, false, nil
	}
	if err != nil {
		return AuthCustomerOrg{}, false, fmt.Errorf("get auth customer org: %w", err)
	}
	return authCustomerOrgFromRow(row), true, nil
}

func (a authOrgApply) record(ctx context.Context, tenantID, status string) (AuthCustomerOrg, error) {
	row, err := a.q.AuthCustomerOrgUpsert(ctx, a.tx, sqlc.AuthCustomerOrgUpsertParams{AppID: a.app, OrgID: a.org,
		AccountID: a.acct, PlatformTenantID: issueUUID(tenantID), Slug: a.change.Slug, Status: status})
	if err != nil {
		return AuthCustomerOrg{}, fmt.Errorf("record auth customer org: %w", err)
	}
	return authCustomerOrgFromRow(row), nil
}

// authCustomerTenant reads a platform_tenants row the way scanPlatformTenant
// does: no row is ErrNotFound and an unknown status is an error.
func authCustomerTenant(row sqlc.PlatformTenant, err error) (PlatformTenant, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return PlatformTenant{}, ErrNotFound
	}
	if err != nil {
		return PlatformTenant{}, err
	}
	tenant := PlatformTenant{ID: issueID(row.ID), AccountID: issueID(row.AccountID), ExternalRef: row.ExternalRef, Name: row.Name,
		Status: row.Status, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
	if !validPlatformTenantStatus(tenant.Status) {
		return PlatformTenant{}, fmt.Errorf("platform tenant %s has invalid status %q", tenant.ID, tenant.Status)
	}
	return tenant, nil
}

func (a authOrgApply) tenantByID(ctx context.Context, id string) (PlatformTenant, error) {
	return authCustomerTenant(a.q.AuthCustomerTenantGet(ctx, a.tx, sqlc.AuthCustomerTenantGetParams{
		AccountID: issueUUID(a.change.AccountID), ID: issueUUID(id)}))
}

// created makes a new organization a tenant named after its slug. A linked
// or deleted organization is left as it is, so redelivery and linking again
// change nothing; one that waited (conflict, over_limit) tries again.
func (a authOrgApply) created(ctx context.Context) (AuthCustomerOrgResult, error) {
	cur, found, err := a.current(ctx)
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	if found && (cur.Status == AuthCustomerOrgLinked || cur.Status == AuthCustomerOrgDeleted) {
		tenant, err := a.tenantByID(ctx, cur.PlatformTenantID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return AuthCustomerOrgResult{}, err
		}
		return AuthCustomerOrgResult{Org: cur, Tenant: tenant}, nil
	}
	// A tenant this organization did not make is never adopted: the owner
	// made it for something else, or another Auth app's organization did.
	_, err = authCustomerTenant(a.q.AuthCustomerTenantByRef(ctx, a.tx, sqlc.AuthCustomerTenantByRefParams{
		AccountID: issueUUID(a.change.AccountID), ExternalRef: a.change.OrgID}))
	switch {
	case err == nil:
		org, err := a.record(ctx, "", AuthCustomerOrgConflict)
		return AuthCustomerOrgResult{Org: org}, err
	case !errors.Is(err, ErrNotFound):
		return AuthCustomerOrgResult{}, err
	}
	count, err := a.q.AuthCustomerTenantCount(ctx, a.tx, issueUUID(a.change.AccountID))
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	if count >= int64(a.change.TenantLimit) {
		org, err := a.record(ctx, "", AuthCustomerOrgOverLimit)
		return AuthCustomerOrgResult{Org: org}, err
	}
	tenant, err := authCustomerTenant(a.q.AuthCustomerTenantCreate(ctx, a.tx, sqlc.AuthCustomerTenantCreateParams{
		AccountID: issueUUID(a.change.AccountID), ExternalRef: a.change.OrgID, Name: a.change.Slug}))
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	org, err := a.record(ctx, tenant.ID, AuthCustomerOrgLinked)
	return AuthCustomerOrgResult{Org: org, Tenant: tenant, Created: true}, err
}

// deleted suspends the tenant a linked organization follows. An
// organization that never linked leaves nothing behind.
func (a authOrgApply) deleted(ctx context.Context) (AuthCustomerOrgResult, error) {
	cur, found, err := a.current(ctx)
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	if !found || (cur.Status != AuthCustomerOrgLinked && cur.Status != AuthCustomerOrgDeleted) {
		if found {
			if err := a.q.AuthCustomerOrgDelete(ctx, a.tx, sqlc.AuthCustomerOrgDeleteParams{AppID: a.app, OrgID: a.org}); err != nil {
				return AuthCustomerOrgResult{}, fmt.Errorf("forget auth customer org: %w", err)
			}
		}
		return AuthCustomerOrgResult{Org: AuthCustomerOrg{AppID: a.change.AppID, OrgID: a.change.OrgID, Slug: a.change.Slug, Status: AuthCustomerOrgDeleted}}, nil
	}
	tenant, err := authCustomerTenant(a.q.AuthCustomerTenantSuspend(ctx, a.tx, sqlc.AuthCustomerTenantSuspendParams{
		AccountID: issueUUID(a.change.AccountID), ID: issueUUID(cur.PlatformTenantID)}))
	suspended := err == nil
	if errors.Is(err, ErrNotFound) {
		tenant, err = a.tenantByID(ctx, cur.PlatformTenantID)
		if errors.Is(err, ErrNotFound) {
			err = nil // the owner removed the tenant; nothing to suspend
		}
	}
	if err != nil {
		return AuthCustomerOrgResult{}, err
	}
	org := cur
	if cur.Status != AuthCustomerOrgDeleted {
		if org, err = a.record(ctx, cur.PlatformTenantID, AuthCustomerOrgDeleted); err != nil {
			return AuthCustomerOrgResult{}, err
		}
	}
	return AuthCustomerOrgResult{Org: org, Tenant: tenant, Suspended: suspended}, nil
}

func authCustomerOrgFromRow(r sqlc.AuthCustomerOrg) AuthCustomerOrg {
	return AuthCustomerOrg{AppID: issueID(r.AppID), OrgID: issueID(r.OrgID), PlatformTenantID: issueID(r.PlatformTenantID),
		Slug: r.Slug, Status: r.Status, UpdatedAt: r.UpdatedAt.Time}
}

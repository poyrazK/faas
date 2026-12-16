package state

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// IssueCustomerLinkStore keeps the customers (platform tenants) linked to
// a canonical issue (ADR-20261209093623 slice 4). An issue ID that was
// merged into a group resolves to the group's canonical issue. apid is the
// only writer.
type IssueCustomerLinkStore interface {
	ListIssueCustomerLinks(ctx context.Context, accountID, appID, issueID string) (api.IssueCustomerLinks, error)
	// LinkIssueCustomers links the named tenants, all or none: an unknown
	// tenant is ErrNotFound, and passing the cap is an *IssueLimitError.
	// With affected it then links the verified customers the issue hurt,
	// most events first, as many as fit, and counts the rest as skipped.
	LinkIssueCustomers(ctx context.Context, accountID, appID, issueID, actorID string, tenantIDs []string, affected bool) (api.IssueCustomerLinks, error)
	// UnlinkIssueCustomer reports false when the tenant was not linked.
	UnlinkIssueCustomer(ctx context.Context, accountID, appID, issueID, tenantID string) (bool, error)
}

var _ IssueCustomerLinkStore = (*PgStore)(nil)

// issueCustomerRoot locks the app and resolves the canonical issue.
func issueCustomerRoot(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, accountID, appID, issue string) (sqlc.AppIssue, error) {
	owner, err := q.IssueLockApp(ctx, tx, issueUUID(appID))
	if err != nil {
		return sqlc.AppIssue{}, mapErr(err)
	}
	if issueID(owner.AccountID) != accountID {
		return sqlc.AppIssue{}, ErrNotFound
	}
	return issueCanonicalRow(ctx, q, tx, appID, issue)
}

func (s *PgStore) ListIssueCustomerLinks(ctx context.Context, accountID, appID, issue string) (api.IssueCustomerLinks, error) {
	q := sqlc.New()
	root, err := issueCanonicalRow(ctx, q, s.pool, appID, issue)
	if err != nil {
		return api.IssueCustomerLinks{}, err
	}
	if issueID(root.AccountID) != accountID {
		return api.IssueCustomerLinks{}, ErrNotFound
	}
	return issueCustomerLinks(ctx, q, s.pool, root)
}

func (s *PgStore) LinkIssueCustomers(ctx context.Context, accountID, appID, issue, actorID string, tenantIDs []string, affected bool) (api.IssueCustomerLinks, error) {
	ids := make([]pgtype.UUID, 0, len(tenantIDs))
	for _, id := range tenantIDs {
		u := issueUUID(id)
		if !u.Valid {
			return api.IssueCustomerLinks{}, ErrInvalidArgument
		}
		ids = append(ids, u)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.IssueCustomerLinks{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	root, err := issueCustomerRoot(ctx, q, tx, accountID, appID, issue)
	if err != nil {
		return api.IssueCustomerLinks{}, err
	}
	count, err := q.IssueCustomerLinkCount(ctx, tx, root.ID)
	if err != nil {
		return api.IssueCustomerLinks{}, fmt.Errorf("count issue customer links: %w", err)
	}
	var added, skipped int64
	if len(ids) > 0 {
		known, err := q.IssueCustomerLinkKnownTenants(ctx, tx, sqlc.IssueCustomerLinkKnownTenantsParams{IssueID: root.ID, AccountID: root.AccountID, TenantIds: ids})
		if err != nil {
			return api.IssueCustomerLinks{}, fmt.Errorf("read issue customers: %w", err)
		}
		distinct := map[pgtype.UUID]bool{}
		for _, id := range ids {
			distinct[id] = true
		}
		if len(known) != len(distinct) {
			return api.IssueCustomerLinks{}, ErrNotFound
		}
		fresh := int64(0)
		for _, k := range known {
			if !k.Linked {
				fresh++
			}
		}
		if count+fresh > api.IssueCustomerLinksMax {
			return api.IssueCustomerLinks{}, &IssueLimitError{Resource: "customer_links", Limit: api.IssueCustomerLinksMax, Observed: count + fresh}
		}
		if added, err = issueCustomerInsert(ctx, q, tx, root, actorID, api.IssueCustomerLinkSourceManual, ids); err != nil {
			return api.IssueCustomerLinks{}, err
		}
	}
	if affected {
		rows, err := q.IssueCustomerAffectedTenants(ctx, tx, sqlc.IssueCustomerAffectedTenantsParams{AccountID: root.AccountID, IssueID: root.ID})
		if err != nil {
			return api.IssueCustomerLinks{}, fmt.Errorf("read affected customers: %w", err)
		}
		room := max(api.IssueCustomerLinksMax-count-added, 0)
		take := make([]pgtype.UUID, 0, min(int64(len(rows)), room))
		for _, r := range rows {
			if int64(len(take)) < room {
				take = append(take, r.PlatformTenantID)
			}
		}
		skipped = int64(len(rows) - len(take))
		if len(take) > 0 {
			n, err := issueCustomerInsert(ctx, q, tx, root, actorID, api.IssueCustomerLinkSourceAffected, take)
			if err != nil {
				return api.IssueCustomerLinks{}, err
			}
			added += n
		}
	}
	out, err := issueCustomerLinks(ctx, q, tx, root)
	if err != nil {
		return api.IssueCustomerLinks{}, err
	}
	out.Added, out.Skipped = added, skipped
	return out, tx.Commit(ctx)
}

func issueCustomerInsert(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, root sqlc.AppIssue, actorID, source string, ids []pgtype.UUID) (int64, error) {
	n, err := q.IssueCustomerLinkInsert(ctx, tx, sqlc.IssueCustomerLinkInsertParams{IssueID: root.ID, AppID: root.AppID, Source: source,
		Actor: issueUUID(actorID), AccountID: root.AccountID, TenantIds: ids})
	if err != nil {
		return 0, fmt.Errorf("link issue customers: %w", err)
	}
	return n, nil
}

func (s *PgStore) UnlinkIssueCustomer(ctx context.Context, accountID, appID, issue, tenantID string) (bool, error) {
	tenant := issueUUID(tenantID)
	if !tenant.Valid {
		return false, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	root, err := issueCustomerRoot(ctx, q, tx, accountID, appID, issue)
	if err != nil {
		return false, err
	}
	n, err := q.IssueCustomerLinkDelete(ctx, tx, sqlc.IssueCustomerLinkDeleteParams{IssueID: root.ID, AccountID: root.AccountID, TenantID: tenant})
	if err != nil {
		return false, fmt.Errorf("unlink issue customer: %w", err)
	}
	return n > 0, tx.Commit(ctx)
}

func issueCustomerLinks(ctx context.Context, q *sqlc.Queries, db sqlc.DBTX, root sqlc.AppIssue) (api.IssueCustomerLinks, error) {
	rows, err := q.IssueCustomerLinkList(ctx, db, sqlc.IssueCustomerLinkListParams{IssueID: root.ID, AccountID: root.AccountID})
	if err != nil {
		return api.IssueCustomerLinks{}, fmt.Errorf("list issue customer links: %w", err)
	}
	out := api.IssueCustomerLinks{IssueID: issueID(root.ID), Limit: api.IssueCustomerLinksMax, Customers: make([]api.IssueCustomerLink, 0, len(rows))}
	for _, r := range rows {
		out.Customers = append(out.Customers, api.IssueCustomerLink{CustomerID: issueID(r.PlatformTenantID), ExternalRef: r.ExternalRef,
			Name: r.Name, Status: r.Status, Source: r.Source, LinkedBy: issueID(r.LinkedByAccountID), LinkedAt: r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

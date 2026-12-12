package internalmail

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	q "github.com/onebox-faas/faas/pkg/internalmail/sqlc"
)

// Bounces, delayed-delivery notices and complaints for customer mail arrive
// on the same private report routes as platform mail (ADR-20261209094951
// slice 3). Recipient IDs are globally unique, so a report is recorded in
// the namespace that holds its recipient: suppressions, events and
// reputation then count against that customer only.

// reportService returns the service whose namespace holds recipientID: the
// owning tenant's when tenants are on and a tenant holds it, s otherwise.
func (s *Service) reportService(ctx context.Context, recipientID string) (*Service, error) {
	if s.tenantNamespace != "" || !s.tenantsEnabled() {
		return s, nil
	}
	store, ok := s.Store.(*PGStore)
	id := pgID(recipientID)
	if !ok || !id.Valid {
		return s, nil
	}
	ns, err := store.queries.RecipientTenantNamespace(ctx, store.pool, q.RecipientTenantNamespaceParams{ID: id, Prefix: tenantNamespacePrefix + "%"})
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Tenant(ctx, ns)
}

// recordReport records a report in the namespace that holds its recipient.
func (s *Service) recordReport(ctx context.Context, report Report) error {
	target, err := s.reportService(ctx, report.RecipientID)
	if err != nil {
		return err
	}
	if err := target.Store.Report(ctx, report); err != nil {
		return err
	}
	return target.judgeAfterReport(ctx, report)
}

// judgeAfterReport re-evaluates a tenant's standing after a bounce or
// complaint was recorded in it (ADR-20261209094951 §7). A failed
// evaluation fails the report, whose retry is idempotent and judges again.
func (s *Service) judgeAfterReport(ctx context.Context, report Report) error {
	if s.tenantNamespace == "" || report.Kind != "bounced" && report.Kind != "complained" {
		return nil
	}
	return s.judgeStanding(ctx)
}

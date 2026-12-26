package statementinvoices

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkRefunds reads refunds of recently paid Stripe invoices
// (ADR-20261224090000). It is quiet: a missing connection, a key without
// access to charges or a provider error only delays the next check, because
// the invoice is paid and its owner has nothing to fix.
func (s *Service) checkRefunds(ctx context.Context, exports state.StatementInvoiceExportStore, now time.Time) error {
	refunds, ok := s.Host.Store().(state.StatementInvoiceRefundStore)
	if !ok {
		return nil
	}
	due, err := refunds.ClaimStatementInvoiceRefundChecks(ctx, now, api.StatementInvoiceSyncLease, api.StatementInvoiceSyncBatchSize)
	if err != nil {
		return err
	}
	conns := map[string]*connection{}
	for _, export := range due {
		var refunded *int64
		if s.released(export.AccountID) {
			conn, cached := conns[export.AccountID]
			if !cached {
				conn = s.refundConnection(ctx, exports, export.AccountID)
				conns[export.AccountID] = conn
			}
			if conn != nil && conn.livemode == export.Livemode {
				refunded = s.readRefund(ctx, *conn, export)
			}
		}
		if err := s.recordRefund(ctx, export, refunded, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) refundConnection(ctx context.Context, exports state.StatementInvoiceExportStore, accountID string) *connection {
	stored, err := exports.GetBillingConnection(ctx, accountID, state.BillingProviderStripe)
	if err != nil {
		return nil
	}
	key, ok := s.openKey(accountID, stored)
	if !ok {
		return nil
	}
	return &connection{key: key, livemode: stored.Livemode}
}

// readRefund returns the refunded amount, or nil when it cannot be read or
// the connected Stripe account does not hold this invoice.
func (s *Service) readRefund(ctx context.Context, conn connection, export state.StatementInvoiceExport) *int64 {
	client := s.stripeInvoiceClient()
	invoice, err := client.GetInvoice(ctx, conn.key, export.ProviderInvoiceID)
	if err != nil || invoice.Deleted || invoice.ID != export.ProviderInvoiceID || invoice.Customer != export.Customer {
		return nil
	}
	refunded, err := s.stripeRefunded(ctx, client, conn.key, invoice)
	if err != nil {
		return nil
	}
	return refunded
}

// stripeRefunded is what Stripe refunded of an invoice in ISO minor units,
// or nil when no charge paid it.
func (s *Service) stripeRefunded(ctx context.Context, client *stripeinvoice.Client, key string, invoice stripeinvoice.InvoiceState) (*int64, error) {
	if invoice.ChargeID == "" {
		return nil, nil
	}
	amount, err := client.ChargeRefunded(ctx, key, invoice.ChargeID)
	if err != nil {
		return nil, err
	}
	unit, iso := stripeMinorUnit(invoice.Currency)
	refunded := unit.ToISOMinor(amount, iso)
	return &refunded, nil
}

func (s *Service) recordRefund(ctx context.Context, export state.StatementInvoiceExport, refunded *int64, now time.Time) error {
	refunds, ok := s.Host.Store().(state.StatementInvoiceRefundStore)
	if !ok {
		return nil
	}
	next := now.Add(api.StatementInvoiceRefundCheckInterval)
	if export.PaidAt != nil && now.Sub(*export.PaidAt) > api.StatementInvoiceRefundDailyFor {
		next = now.Add(api.StatementInvoiceRefundLateInterval)
	}
	prev, err := refunds.RecordStatementInvoiceRefund(ctx, export.ID, refunded, next)
	if err != nil {
		return fmt.Errorf("record statement invoice refund: %w", err)
	}
	if refunded != nil && *refunded != prev {
		s.Host.Audit(ctx, "statement_invoice.refunded", export.AccountID, map[string]any{"export_id": export.ID,
			"statement_id": export.StatementID, "source_kind": export.SourceKind, "invoice_id": export.ProviderInvoiceID,
			"currency": export.Currency, "refunded_minor": *refunded, "previous_refunded_minor": prev})
	}
	return nil
}

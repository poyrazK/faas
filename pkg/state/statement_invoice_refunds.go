package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// StatementInvoiceRefundStore follows refunds of paid Stripe invoices
// (ADR-20261224090000). It is apart from the payment sync: a paid invoice is
// final there, and a refund never changes its payment status.
type StatementInvoiceRefundStore interface {
	// ClaimStatementInvoiceRefundChecks returns invoices paid within
	// api.StatementInvoiceRefundWindow that are due for a refund check and
	// not fully refunded, pushing each one's next check to now+lease.
	ClaimStatementInvoiceRefundChecks(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]StatementInvoiceExport, error)
	// RecordStatementInvoiceRefund stores the refunded amount, or keeps the
	// stored one when it is nil, and schedules the next check. It returns
	// the amount stored before, zero when there was none.
	RecordStatementInvoiceRefund(ctx context.Context, exportID string, refundedMinor *int64, next time.Time) (int64, error)
}

var (
	_ StatementInvoiceRefundStore = (*MemStore)(nil)
	_ StatementInvoiceRefundStore = (*PgStore)(nil)
)

// refundCheckDueAt is when a paid invoice's refund is next read, or false
// when it no longer is.
func refundCheckDueAt(e StatementInvoiceExport, now time.Time) (time.Time, bool) {
	if e.Provider != BillingProviderStripe || e.PaymentStatus != InvoicePaymentPaid || e.PaidAt == nil || e.AmountPaidMinor == nil ||
		*e.AmountPaidMinor <= 0 || !e.PaidAt.After(now.Add(-api.StatementInvoiceRefundWindow)) ||
		(e.AmountRefundedMinor != nil && *e.AmountRefundedMinor >= *e.AmountPaidMinor) {
		return time.Time{}, false
	}
	if e.NextRefundCheckAt != nil {
		return *e.NextRefundCheckAt, true
	}
	return e.PaidAt.Add(api.StatementInvoiceRefundCheckInterval), true
}

func (m *MemStore) ClaimStatementInvoiceRefundChecks(_ context.Context, now time.Time, lease time.Duration, limit int) ([]StatementInvoiceExport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []StatementInvoiceExport{}
	for _, e := range m.statementInvoiceExports {
		if due, ok := refundCheckDueAt(e, now); ok && !due.After(now) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PaidAt.Before(*out[j].PaidAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	next := now.Add(lease).UTC()
	for i := range out {
		out[i].NextRefundCheckAt = &next
		m.statementInvoiceExports[out[i].ID] = out[i]
	}
	return out, nil
}

func (m *MemStore) RecordStatementInvoiceRefund(_ context.Context, exportID string, refundedMinor *int64, next time.Time) (int64, error) {
	if refundedMinor != nil && *refundedMinor < 0 {
		return 0, fmt.Errorf("%w: negative refund", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.statementInvoiceExports[exportID]
	if !ok {
		return 0, ErrNotFound
	}
	var prev int64
	if e.AmountRefundedMinor != nil {
		prev = *e.AmountRefundedMinor
	}
	if refundedMinor != nil {
		amount := *refundedMinor
		e.AmountRefundedMinor = &amount
	}
	at := next.UTC()
	e.NextRefundCheckAt = &at
	m.statementInvoiceExports[exportID] = e
	return prev, nil
}

func (s *PgStore) ClaimStatementInvoiceRefundChecks(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]StatementInvoiceExport, error) {
	out, err := s.queryStatementInvoiceExports(ctx, `update usage_statement_invoice_exports
		   set next_refund_check_at = $2
		 where id in (select id from usage_statement_invoice_exports
		               where provider = 'stripe' and payment_status = 'paid' and amount_paid_minor > 0
		                 and paid_at > $3 and coalesce(amount_refunded_minor, 0) < amount_paid_minor
		                 and (next_refund_check_at <= $1 or (next_refund_check_at is null and paid_at <= $4))
		               order by paid_at limit $5 for update skip locked)
		returning `+statementInvoiceExportCols, now, now.Add(lease), now.Add(-api.StatementInvoiceRefundWindow),
		now.Add(-api.StatementInvoiceRefundCheckInterval), limit)
	if err != nil {
		return nil, fmt.Errorf("claim statement invoice refund checks: %w", err)
	}
	return out, nil
}

func (s *PgStore) RecordStatementInvoiceRefund(ctx context.Context, exportID string, refundedMinor *int64, next time.Time) (int64, error) {
	if refundedMinor != nil && *refundedMinor < 0 {
		return 0, fmt.Errorf("%w: negative refund", ErrInvalidArgument)
	}
	var prev int64
	err := s.pool.QueryRow(ctx, `with prev as (
			select id, coalesce(amount_refunded_minor, 0) as refunded
			  from usage_statement_invoice_exports where id = $1::uuid for update)
		update usage_statement_invoice_exports e
		   set amount_refunded_minor = coalesce($2::bigint, e.amount_refunded_minor), next_refund_check_at = $3
		  from prev
		 where e.id = prev.id
		returning prev.refunded`, exportID, refundedMinor, next).Scan(&prev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("record statement invoice refund: %w", err)
	}
	return prev, nil
}

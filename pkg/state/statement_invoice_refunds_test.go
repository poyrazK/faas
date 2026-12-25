//go:build !no_pg

package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type invoiceRefundStore interface {
	state.StatementInvoiceExportStore
	state.StatementInvoicePaymentStore
	state.StatementInvoiceRefundStore
}

func TestMemStatementInvoiceRefunds(t *testing.T) {
	checkStatementInvoiceRefunds(t, t.Context(), state.NewMemStore(), uuid.NewString())
}

func TestPgStatementInvoiceRefunds(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, _ := seedConsumerKeyAccountApp(t, ctx, store)
	checkStatementInvoiceRefunds(t, ctx, store, accountID)
}

// adr: 20261224090000 — a paid Stripe invoice is claimed for refund checks a
// day after payment until it is fully refunded or the window ends; a failed
// read keeps the last amount and the payment is never touched.
func checkStatementInvoiceRefunds(t *testing.T, ctx context.Context, store invoiceRefundStore, accountID string) {
	t.Helper()
	paidAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	invoice := func(provider, customer, id, status string) string {
		t.Helper()
		e, _, err := store.BeginStatementInvoiceExport(ctx, state.StatementInvoiceExport{AccountID: accountID,
			SourceKind: state.StatementSourceAppConsumer, StatementID: uuid.NewString(), Provider: provider,
			Customer: customer, Currency: "EUR", AmountMinor: 375})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetStatementInvoiceExportInvoice(ctx, accountID, e.ID, id); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CompleteStatementInvoiceExport(ctx, accountID, e.ID); err != nil {
			t.Fatal(err)
		}
		payment := state.StatementInvoicePayment{Status: status, AmountRemainingMinor: 375}
		if status == state.InvoicePaymentPaid {
			payment = state.StatementInvoicePayment{Status: status, AmountPaidMinor: 375, PaidAt: &paidAt}
		}
		if _, err := store.RecordStatementInvoicePayment(ctx, e.ID, payment, paidAt, nil); err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	paid := invoice(state.BillingProviderStripe, "cus_Paid", "in_paid", state.InvoicePaymentPaid)
	invoice(state.BillingProviderStripe, "cus_Open", "in_open", state.InvoicePaymentOpen)
	invoice(state.BillingProviderPaddle, "ctm_paid", "txn_paid", state.InvoicePaymentPaid)

	claim := func(at time.Time, want int) []state.StatementInvoiceExport {
		t.Helper()
		got, err := store.ClaimStatementInvoiceRefundChecks(ctx, at, 5*time.Minute, 10)
		if err != nil || len(got) != want || (want == 1 && got[0].ID != paid) {
			t.Fatalf("claim at %s = %+v, %v; want %d", at, got, err, want)
		}
		return got
	}
	first := paidAt.Add(api.StatementInvoiceRefundCheckInterval)
	claim(first.Add(-time.Minute), 0)
	if got := claim(first, 1)[0]; got.AmountRefundedMinor != nil {
		t.Fatalf("refund before a read = %d, want unknown", *got.AmountRefundedMinor)
	}
	claim(first, 0) // leased

	record := func(amount *int64, next time.Time, want int64) {
		t.Helper()
		if prev, err := store.RecordStatementInvoiceRefund(ctx, paid, amount, next); err != nil || prev != want {
			t.Fatalf("record refund: previous %d, %v; want %d", prev, err, want)
		}
	}
	partial, full := int64(100), int64(375)
	second := first.Add(24 * time.Hour)
	record(&partial, second, 0)
	claim(second, 1)
	record(nil, second.Add(24*time.Hour), partial) // a failed read
	got := claim(second.Add(24*time.Hour), 1)[0]
	if got.AmountRefundedMinor == nil || *got.AmountRefundedMinor != partial || got.PaymentStatus != state.InvoicePaymentPaid ||
		got.AmountPaidMinor == nil || *got.AmountPaidMinor != full {
		t.Fatalf("invoice after a failed read = %+v, want paid with 100 refunded", got)
	}
	claim(paidAt.Add(api.StatementInvoiceRefundWindow), 0) // too old
	record(&full, second, partial)
	claim(second.Add(48*time.Hour), 0) // nothing left to refund
	if _, err := store.RecordStatementInvoiceRefund(ctx, uuid.NewString(), &full, second); err == nil {
		t.Fatal("recorded a refund on an unknown export")
	}
}

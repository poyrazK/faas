package billing_test

// adr: 20261222164500 — agent runs bill as units × price, one line per offer
// revision, in USD only, and reach the invoice as one item per price.

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentStatementLines(t *testing.T) {
	at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	agent := uuid.NewString()
	runs := []state.PlatformTenantAgentRuns{
		{AgentID: agent, OfferRevision: 1, PriceMillicents: 50_000, Runs: 3, WindowStart: at, WindowEnd: at.Add(time.Hour)},
		{AgentID: agent, OfferRevision: 2, PriceMillicents: 50_000, Runs: 1, WindowStart: at, WindowEnd: at.Add(time.Hour)},
		{AgentID: agent, OfferRevision: 3, PriceMillicents: 70_000, Runs: 2, WindowStart: at, WindowEnd: at.Add(time.Hour)},
	}
	in := state.PlatformTenantStatementInput{}
	if err := billing.AddTenantAgentStatementLines(&in, runs); err != nil {
		t.Fatal(err)
	}
	if in.Currency != "USD" || in.BillableUnits != 6 || in.AmountMillicents != 340_000 || len(in.Lines) != 3 ||
		in.Lines[0].AgentID != agent || in.Lines[0].AmountMillicents != 150_000 || in.Lines[2].AgentOfferRevision != 3 {
		t.Fatalf("statement input = %+v", in)
	}
	invoice, err := billing.TenantStatementInvoice(state.PlatformTenantStatement{ID: uuid.NewString(), Status: state.APIConsumerUsageStatementFinalized,
		Currency: in.Currency, BillableUnits: in.BillableUnits, AmountMillicents: in.AmountMillicents, Lines: in.Lines})
	if err != nil || len(invoice.Lines) != 2 {
		t.Fatalf("invoice = %+v, %v", invoice, err)
	}
	var total int64
	for _, line := range invoice.Lines {
		total += line.AmountMillicents
		if line.Label != "agent runs" {
			t.Errorf("invoice line label = %q", line.Label)
		}
	}
	if total != 340_000 {
		t.Fatalf("invoice total = %d", total)
	}

	euro := state.PlatformTenantStatementInput{Currency: "EUR"}
	if err := billing.AddTenantAgentStatementLines(&euro, runs); !errors.Is(err, billing.ErrMixedTenantCurrency) {
		t.Fatalf("agent runs on a EUR statement: %v", err)
	}
	if err := billing.AddTenantAgentStatementLines(&euro, nil); err != nil || euro.Currency != "EUR" {
		t.Fatalf("no agent runs changed the statement: %+v, %v", euro, err)
	}
	full := state.PlatformTenantStatementInput{AmountMillicents: math.MaxInt64}
	if err := billing.AddTenantAgentStatementLines(&full, runs); err == nil {
		t.Fatal("overflowing total accepted")
	}
}

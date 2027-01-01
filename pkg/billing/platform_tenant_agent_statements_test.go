package billing_test

// adr: 20261222164500 — agent runs bill as units × price, one line per offer
// revision, in USD only, and reach the invoice as one item per price.

import (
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
		{AgentID: agent, OfferRevision: 1, PriceMillicents: 50_000, Runs: 3, AmountMillicents: 150_000, WindowStart: at, WindowEnd: at.Add(time.Hour)},
		{AgentID: agent, OfferRevision: 2, PriceMillicents: 50_000, Runs: 1, AmountMillicents: 50_000, WindowStart: at, WindowEnd: at.Add(time.Hour)},
		{AgentID: agent, OfferRevision: 3, PriceMillicents: 70_000, Runs: 2, AmountMillicents: 140_000, WindowStart: at, WindowEnd: at.Add(time.Hour)},
		// Two usage-priced revisions share one invoice item.
		{AgentID: agent, OfferRevision: 4, Runs: 5, AmountMillicents: 1_111, WindowStart: at, WindowEnd: at.Add(time.Hour)},
		{AgentID: agent, OfferRevision: 5, Runs: 2, AmountMillicents: 2_222, WindowStart: at, WindowEnd: at.Add(time.Hour)},
	}
	in := state.PlatformTenantStatementInput{}
	if err := billing.AddTenantAgentStatementLines(&in, runs); err != nil {
		t.Fatal(err)
	}
	if in.Currency != "USD" || in.BillableUnits != 13 || in.AmountMillicents != 343_333 || len(in.Lines) != 5 ||
		in.Lines[0].AgentID != agent || in.Lines[0].AmountMillicents != 150_000 || in.Lines[2].AgentOfferRevision != 3 {
		t.Fatalf("statement input = %+v", in)
	}
	invoice, err := billing.TenantStatementInvoice(state.PlatformTenantStatement{ID: uuid.NewString(), Status: state.APIConsumerUsageStatementFinalized,
		Currency: in.Currency, BillableUnits: in.BillableUnits, AmountMillicents: in.AmountMillicents, Lines: in.Lines})
	if err != nil || len(invoice.Lines) != 3 {
		t.Fatalf("invoice = %+v, %v", invoice, err)
	}
	var total int64
	for _, line := range invoice.Lines {
		total += line.AmountMillicents
		if line.Label == billing.AgentUsageRunsLabel {
			if line.Units != 7 || line.AmountMillicents != 3_333 || line.PriceMillicentsPerUnit != 0 {
				t.Errorf("usage-priced item = %+v", line)
			}
			continue
		}
		if line.Label != "agent runs" {
			t.Errorf("invoice line label = %q", line.Label)
		}
	}
	if total != 343_333 {
		t.Fatalf("invoice total = %d", total)
	}

	euro := state.PlatformTenantStatementInput{Currency: "EUR"}
	for _, delta := range [][]state.PlatformTenantAgentRuns{runs, nil} {
		if err := billing.AddTenantAgentStatementLines(&euro, delta); err != nil || euro.Currency != "EUR" || len(euro.Lines) != 0 || euro.AmountMillicents != 0 {
			t.Fatalf("a EUR statement with %d agent lines to bill = %+v, %v", len(delta), euro, err)
		}
	}
	for _, tt := range []struct {
		name  string
		lines []state.PlatformTenantStatementLine
		fees  []state.APIConsumerStatementFee
		want  string
	}{
		{"agent runs only", in.Lines, nil, ""},
		{"unpriced usage", append([]state.PlatformTenantStatementLine{{AppID: "app"}}, in.Lines...), nil, ""},
		{"priced usage", append([]state.PlatformTenantStatementLine{{AppID: "app", Currency: "USD"}}, in.Lines...), nil, "USD"},
		{"a fee", in.Lines, make([]state.APIConsumerStatementFee, 1), "USD"},
	} {
		if got := billing.TenantUsageCurrency("USD", tt.lines, tt.fees); got != tt.want {
			t.Errorf("%s: usage currency = %q, want %q", tt.name, got, tt.want)
		}
	}
	full := state.PlatformTenantStatementInput{AmountMillicents: math.MaxInt64}
	if err := billing.AddTenantAgentStatementLines(&full, runs); err == nil {
		t.Fatal("overflowing total accepted")
	}
}

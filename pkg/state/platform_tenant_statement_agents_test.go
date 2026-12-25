package state

// adr: 20261222164500 — a statement's agent lines are checked on their own:
// units × price of one offer revision, in USD, inside the period.

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestValidateAgentStatementLines(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	valid := func() PlatformTenantStatementInput {
		return PlatformTenantStatementInput{AccountID: uuid.NewString(), TenantID: uuid.NewString(), PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0),
			AsOf: start.AddDate(0, 1, 0), Revision: 1, Currency: "USD", BillableUnits: 3, AmountMillicents: 1500,
			Lines: []PlatformTenantStatementLine{{AgentID: uuid.NewString(), AgentOfferRevision: 1, WindowStart: start, WindowEnd: start.Add(time.Hour),
				BillableUnits: 3, Currency: "USD", PriceMillicentsPerUnit: 500, AmountMillicents: 1500}}}
	}
	if err := validatePlatformTenantStatementInput(valid()); err != nil {
		t.Fatalf("agent-only statement: %v", err)
	}
	// Usage-priced runs carry no unit price, only their total.
	usage := valid()
	usage.Lines[0].PriceMillicentsPerUnit = 0
	usage.Lines[0].AmountMillicents, usage.AmountMillicents = 1234, 1234
	if err := validatePlatformTenantStatementInput(usage); err != nil {
		t.Fatalf("usage-priced runs: %v", err)
	}
	for name, change := range map[string]func(*PlatformTenantStatementInput){
		"wrong amount": func(in *PlatformTenantStatementInput) {
			in.Lines[0].AmountMillicents = 1400
			in.AmountMillicents = 1400
		},
		"wrong total": func(in *PlatformTenantStatementInput) { in.AmountMillicents = 1600 },
		"wrong units": func(in *PlatformTenantStatementInput) { in.BillableUnits = 4 },
		"free line": func(in *PlatformTenantStatementInput) {
			in.Lines[0].PriceMillicentsPerUnit = 0
			in.Lines[0].AmountMillicents = 0
			in.AmountMillicents = 0
		},
		"other currency":   func(in *PlatformTenantStatementInput) { in.Currency = "EUR"; in.Lines[0].Currency = "EUR" },
		"no revision":      func(in *PlatformTenantStatementInput) { in.Lines[0].AgentOfferRevision = 0 },
		"names an app":     func(in *PlatformTenantStatementInput) { in.Lines[0].AppID = uuid.NewString() },
		"names a card":     func(in *PlatformTenantStatementInput) { in.Lines[0].PlatformTenantRateCardID = uuid.NewString() },
		"after the period": func(in *PlatformTenantStatementInput) { in.Lines[0].WindowEnd = in.PeriodEnd.Add(time.Minute) },
		"billed twice": func(in *PlatformTenantStatementInput) {
			in.Lines = append(in.Lines, in.Lines[0])
			in.BillableUnits, in.AmountMillicents = 6, 3000
		},
	} {
		in := valid()
		change(&in)
		if err := validatePlatformTenantStatementInput(in); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: %v, want ErrInvalidArgument", name, err)
		}
	}
}

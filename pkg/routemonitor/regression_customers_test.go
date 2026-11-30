package routemonitor

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRegressionCustomersVerifyOnlyTheOpeningCohort(t *testing.T) {
	sample := func(requests, over int64) api.RouteRegressionCustomerSample {
		return api.RouteRegressionCustomerSample{Requests: requests, BreachMin: over, BreachMax: over}
	}
	coverage := api.RouteRegressionIdentityCoverage{Requests: 350, AttributedRequests: 300}
	baseline := map[string]api.RouteRegressionCustomerSample{
		"blue": sample(100, 0), "green": sample(100, 0), "gray": sample(100, 0), "": sample(50, 0),
	}
	current := map[string]api.RouteRegressionCustomerSample{
		"blue": sample(100, 25), "green": sample(100, 0), "gray": sample(100, 20), "": sample(50, 50),
	}
	impact := RegressionCustomerImpact("tenant", baseline, current, coverage, coverage)
	if impact.ComparableCustomers != 3 || impact.AffectedCustomers != 2 || impact.Affected.AttributedRequests != 300 ||
		len(impact.Customers) != 2 || impact.Customers[0].CustomerID != "blue" || impact.Customers[1].CustomerID != "gray" {
		t.Fatalf("unexpected opening cohort: %+v", impact)
	}
	VerifyRegressionCustomers(impact, map[string]api.RouteRegressionCustomerSample{
		"blue": sample(100, 0), "green": sample(100, 100), "gray": sample(9, 0),
	}, &coverage, nil, "")
	if got := impact.Recovery; got.Recovered != 1 || got.StillAffected != 0 || got.Unverified != 1 ||
		impact.Customers[0].RollbackStatus != "recovered" || impact.Customers[1].RollbackStatus != "unverified" {
		t.Fatalf("rollback did not preserve the opening cohort: %+v", impact)
	}
}

func TestRegressionCustomersCountBeyondDetailCap(t *testing.T) {
	before := make(map[string]api.RouteRegressionCustomerSample)
	after := make(map[string]api.RouteRegressionCustomerSample)
	for i := 0; i <= RegressionCustomerDetailsLimit; i++ {
		id := fmt.Sprintf("consumer-%03d", i)
		before[id] = api.RouteRegressionCustomerSample{Requests: 100}
		after[id] = api.RouteRegressionCustomerSample{Requests: 100, BreachMin: 20, BreachMax: 20}
	}
	total := int64(len(before) * 100)
	coverage := api.RouteRegressionIdentityCoverage{Requests: total, AttributedRequests: total}
	impact := RegressionCustomerImpact("consumer", before, after, coverage, coverage)
	if !impact.DetailsTruncated || len(impact.Customers) != RegressionCustomerDetailsLimit || impact.AffectedCustomers != len(before) {
		t.Fatalf("detail cap changed the affected count: %+v", impact)
	}
	VerifyRegressionCustomers(impact, after, &coverage, nil, "")
	if impact.Recovery.StillAffected != RegressionCustomerDetailsLimit || impact.Recovery.Unverified != 1 {
		t.Fatalf("uncaptured customer was verified: %+v", impact.Recovery)
	}
}

func TestRegressionCustomersCanVerifyInLaterWindow(t *testing.T) {
	first := time.Date(2026, 11, 29, 8, 15, 0, 0, time.UTC)
	second := first.Add(RegressionWindow)
	coverage := api.RouteRegressionIdentityCoverage{Requests: 200, AttributedRequests: 200}
	baseline := map[string]api.RouteRegressionCustomerSample{"quiet": {Requests: 100}, "busy": {Requests: 100}}
	affected := map[string]api.RouteRegressionCustomerSample{
		"quiet": {Requests: 100, BreachMin: 20, BreachMax: 20},
		"busy":  {Requests: 100, BreachMin: 40, BreachMax: 40},
	}
	impact := RegressionCustomerImpact("tenant", baseline, affected, coverage, coverage)
	VerifyRegressionCustomers(impact, map[string]api.RouteRegressionCustomerSample{
		"quiet": {Requests: 42}, "busy": {Requests: 100},
	}, &coverage, &first, "")
	if !RegressionCustomersPending(impact) || impact.Recovery.Recovered != 1 || impact.Recovery.Unverified != 1 {
		t.Fatalf("missing quiet tenant should leave verification active: %+v", impact)
	}
	VerifyRegressionCustomers(impact, map[string]api.RouteRegressionCustomerSample{
		"quiet": {Requests: 118}, "busy": {Requests: 150, BreachMin: 60, BreachMax: 60},
	}, &coverage, &second, "")
	busy, quiet := impact.Customers[0], impact.Customers[1]
	if RegressionCustomersPending(impact) || impact.Recovery.Recovered != 2 || impact.Recovery.Unverified != 0 ||
		busy.RollbackUntil == nil || !busy.RollbackUntil.Equal(first) || busy.Rollback.Requests != 100 ||
		quiet.RollbackUntil == nil || !quiet.RollbackUntil.Equal(second) || quiet.Rollback.Requests != 118 {
		t.Fatalf("later evidence should verify the quiet tenant and keep the busy tenant's verdict: %+v", impact)
	}
}

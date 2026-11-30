package routemonitor

import (
	"cmp"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const RegressionCustomerDetailsLimit = 25

func RegressionCustomerImpact(
	groupBy string,
	baseline, affected map[string]api.RouteRegressionCustomerSample,
	baselineCoverage, affectedCoverage api.RouteRegressionIdentityCoverage,
) *api.RouteRegressionCustomerImpact {
	result := &api.RouteRegressionCustomerImpact{RouteRegressionCustomerSummary: api.RouteRegressionCustomerSummary{
		GroupBy: groupBy, Status: "available", Baseline: &baselineCoverage, Affected: &affectedCoverage,
	}}
	type finding struct {
		customer api.RouteRegressionCustomer
		impact   float64
	}
	var findings []finding
	for customerID, after := range affected {
		if customerID == "" {
			continue
		}
		before := baseline[customerID]
		impact, outcome := CompareRegressionWindows(customersAsWindow(before), customersAsWindow(after))
		if outcome == "insufficient_requests" {
			continue
		}
		result.ComparableCustomers++
		if outcome == "still_regressed" {
			findings = append(findings, finding{api.RouteRegressionCustomer{
				CustomerID: customerID, Baseline: before, Affected: after,
			}, impact.ExcessMin})
		}
	}
	result.AffectedCustomers = len(findings)
	result.DetailsTruncated = len(findings) > RegressionCustomerDetailsLimit
	slices.SortFunc(findings, func(a, b finding) int {
		return cmp.Or(cmp.Compare(b.impact, a.impact), cmp.Compare(a.customer.CustomerID, b.customer.CustomerID))
	})
	for _, row := range findings[:min(len(findings), RegressionCustomerDetailsLimit)] {
		result.Customers = append(result.Customers, row.customer)
	}
	return result
}

// VerifyRegressionCustomers keeps the opening cohort fixed. Missing,
// uncertain, and unretained identities remain unverified.
func VerifyRegressionCustomers(
	impact *api.RouteRegressionCustomerImpact, after map[string]api.RouteRegressionCustomerSample,
	coverage *api.RouteRegressionIdentityCoverage, until *time.Time, reason string,
) {
	result := api.RouteRegressionCustomerRecovery{Unverified: impact.AffectedCustomers, Coverage: coverage, Reason: reason}
	for i := range impact.Customers {
		customer := &impact.Customers[i]
		if customer.RollbackStatus == "" || customer.RollbackStatus == "unverified" {
			customer.RollbackStatus = "unverified"
			if sample, known := after[customer.CustomerID]; known {
				customer.Rollback = &sample
				customer.RollbackUntil = until
				_, outcome := CompareRegressionWindows(customersAsWindow(customer.Baseline), customersAsWindow(sample))
				switch outcome {
				case "recovered":
					customer.RollbackStatus = "recovered"
				case "still_regressed":
					customer.RollbackStatus = "still_affected"
				}
			}
		}
		switch customer.RollbackStatus {
		case "recovered":
			result.Recovered++
			result.Unverified--
		case "still_affected":
			result.StillAffected++
			result.Unverified--
		}
	}
	if coverage == nil && impact.Recovery != nil {
		result.Coverage = impact.Recovery.Coverage
	}
	impact.Recovery = &result
}

func RegressionCustomersPending(impact *api.RouteRegressionCustomerImpact) bool {
	if impact == nil || impact.Status != "available" || impact.Recovery != nil && impact.Recovery.Reason != "" {
		return false
	}
	return slices.ContainsFunc(impact.Customers, func(customer api.RouteRegressionCustomer) bool {
		return customer.RollbackStatus == "" || customer.RollbackStatus == "unverified"
	})
}

func customersAsWindow(sample api.RouteRegressionCustomerSample) api.RouteMonitorRegressionWindow {
	return api.RouteMonitorRegressionWindow{Requests: sample.Requests, BreachMin: sample.BreachMin, BreachMax: sample.BreachMax}
}

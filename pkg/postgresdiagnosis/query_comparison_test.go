package postgresdiagnosis

import (
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func queryComparisonReports() (api.ManagedPostgresQueryInsights, api.ManagedPostgresQueryInsights) {
	const database = "00000000-0000-4000-8000-000000000001"
	start := time.Date(2026, time.November, 26, 10, 0, 0, 0, time.UTC)
	middle, end := start.Add(10*time.Minute), start.Add(30*time.Minute)
	boot := start.Add(-time.Hour)
	return api.ManagedPostgresQueryInsights{
			DatabaseID: database, Enabled: true, Since: start, ObservedThrough: &middle, ObservedSeconds: 600,
			Queries: []api.ManagedPostgresQueryInsight{
				{QueryID: "1", BootAt: boot, Calls: 100, TotalExecutionMS: 1000},
				{QueryID: "2", BootAt: boot, Calls: 100, TotalExecutionMS: 1000},
				{QueryID: "3", BootAt: boot, Calls: 5, TotalExecutionMS: 50},
				{QueryID: "4", BootAt: boot, Calls: 100, TotalExecutionMS: 1000},
			},
		}, api.ManagedPostgresQueryInsights{
			DatabaseID: database, Enabled: true, Since: middle, ObservedThrough: &end, ObservedSeconds: 1080,
			Queries: []api.ManagedPostgresQueryInsight{
				{QueryID: "1", BootAt: boot, Calls: 180, TotalExecutionMS: 3600},
				{QueryID: "2", BootAt: boot, Calls: 270, TotalExecutionMS: 2700},
				{QueryID: "3", BootAt: boot, Calls: 9, TotalExecutionMS: 90},
				{QueryID: "5", BootAt: boot, Calls: 180, TotalExecutionMS: 1800},
			},
		}
}

func TestCompareQueryInsightsUsesObservedTimeAndMatchingRanks(t *testing.T) {
	before, after := queryComparisonReports()
	report, err := CompareQueryInsights(before, after)
	if err != nil || report.Verdict != "compared" || report.After.CoveragePercent != 90 || len(report.Queries) != 5 {
		t.Fatalf("comparison = %+v, %v", report, err)
	}
	if row := report.Queries[0]; row.QueryID != "1" || row.Verdict != "slower" ||
		row.Before.CallsPerMinute != 10 || row.After.CallsPerMinute != 10 ||
		row.Before.MeanExecutionMS != 10 || row.After.MeanExecutionMS != 20 ||
		row.Before.ExecutionMSPerMinute != 100 || row.After.ExecutionMSPerMinute != 200 {
		t.Fatalf("latency comparison = %+v", row)
	}
	if row := report.Queries[1]; row.QueryID != "2" || row.Verdict != "more_traffic" ||
		row.After.CallsPerMinute != 15 || row.After.MeanExecutionMS != 10 {
		t.Fatalf("traffic comparison = %+v", row)
	}
	wantCodes := []string{"low_call_count", "not_ranked_after", "not_ranked_before"}
	for i, row := range report.Queries[2:] {
		if row.Verdict != "insufficient_evidence" || row.Code != wantCodes[i] {
			t.Fatalf("unexpected row with limited evidence: %+v", row)
		}
	}
	if report.Queries[3].After != nil || report.Queries[4].Before != nil {
		t.Fatal("missing rank appeared as a measured zero")
	}
}

func TestCompareQueryInsightsRejectsIncomparableWindows(t *testing.T) {
	for _, tc := range []struct {
		code   string
		change func(*api.ManagedPostgresQueryInsights)
	}{
		{"different_databases", func(r *api.ManagedPostgresQueryInsights) { r.DatabaseID = "00000000-0000-4000-8000-000000000002" }},
		{"collection_disabled", func(r *api.ManagedPostgresQueryInsights) { r.Enabled = false }},
		{"no_observations", func(r *api.ManagedPostgresQueryInsights) {
			r.ObservedSeconds, r.ObservedThrough, r.Queries = 0, nil, []api.ManagedPostgresQueryInsight{}
		}},
		{"overlapping_or_reversed_windows", func(r *api.ManagedPostgresQueryInsights) { r.Since = r.Since.Add(-time.Minute) }},
		{"low_coverage", func(r *api.ManagedPostgresQueryInsights) { r.ObservedSeconds = 900 }},
		{"mixed_database_boots", func(r *api.ManagedPostgresQueryInsights) { r.Queries[0].BootAt = r.Since }},
		{"different_database_boots", func(r *api.ManagedPostgresQueryInsights) {
			for i := range r.Queries {
				r.Queries[i].BootAt = r.Since
			}
		}},
		{"no_comparable_queries", func(r *api.ManagedPostgresQueryInsights) { r.Queries = slices.Clone(r.Queries[2:]) }},
	} {
		t.Run(tc.code, func(t *testing.T) {
			before, after := queryComparisonReports()
			tc.change(&after)
			report, err := CompareQueryInsights(before, after)
			if err != nil || report.Verdict != "insufficient_evidence" || report.Code != tc.code || report.NextStep == "" {
				t.Fatalf("comparison = %+v, %v", report, err)
			}
		})
	}
	before, after := queryComparisonReports()
	after.Queries = append(after.Queries, after.Queries[0])
	if _, err := CompareQueryInsights(before, after); err == nil {
		t.Fatal("duplicate rank accepted")
	}
}

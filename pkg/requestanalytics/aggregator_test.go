package requestanalytics_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/requestanalytics"
)

// A collapsed gateway row's LatencyMS is its bucket's upper bound. Request
// time and max latency come from the exact sum and maximum the row carries,
// so a fast app's mean is not read one bucket high (prod 2026-11-30:
// currencyservice 4.3 ms mean in Prometheus, 10.3 ms in analytics).
func TestAggregatorCountsExactLatencyOfCollapsedRows(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 30, 0, time.UTC)
	base := requestanalytics.Row{
		AccountID: uuid.New(), AppID: uuid.New(), DeploymentID: uuid.New(), ReceivedAt: at,
		Route: "GET /rates", Method: "GET", Status: 200, LatencyMS: 10, Count: 3,
	}
	for _, tc := range []struct {
		name              string
		exact             bool
		sum               int64
		most              int
		wantTime, wantMax int64
	}{
		{name: "exact", exact: true, sum: 12, most: 6, wantTime: 12, wantMax: 6},
		{name: "older gateway", wantTime: 30, wantMax: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agg := requestanalytics.NewAggregator(0)
			row := base
			row.LatencySumMS, row.LatencyMaxMS, row.LatencyExact = tc.sum, tc.most, tc.exact
			if got := agg.Add(row); got != requestanalytics.Added {
				t.Fatalf("Add = %v", got)
			}
			rows := agg.Take(requestanalytics.Minute(at)+60, true)
			if len(rows) == 0 {
				t.Fatal("no rollup rows")
			}
			for _, r := range rows {
				if r.Requests != 3 || r.RequestTimeMS != tc.wantTime || int64(r.LatencyMaxMS) != tc.wantMax || r.LatencyHist[0] != 3 {
					t.Fatalf("%s row: requests %d, time %d, max %d, hist[0] %d; want 3, %d, %d, 3",
						r.DimensionKind, r.Requests, r.RequestTimeMS, r.LatencyMaxMS, r.LatencyHist[0], tc.wantTime, tc.wantMax)
				}
			}
		})
	}
}

package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// showRequestAnalyticsSeries prints `gregale metric requests --series`: the
// app's recorded requests over time. It asks for 5-minute buckets; the server
// answers those for up to six recent hours and hourly buckets otherwise.
func showRequestAnalyticsSeries(client *api.Client, slug string, opts api.AppRequestAnalyticsTimeseriesOptions) int {
	response, err := client.GetAppRequestAnalyticsTimeseries(context.Background(), slug, opts)
	if err != nil {
		return printErr("Could not fetch analytics", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(response))
	}
	renderRequestAnalyticsSeries(osStdout, response)
	return 0
}

func renderRequestAnalyticsSeries(w io.Writer, response api.RequestAnalyticsTimeseriesResponse) {
	_, _ = fmt.Fprintf(w, "App:        %s\n", response.Slug)
	_, _ = fmt.Fprintf(w, "Window:     %s (%s to %s)\n", response.Since, analyticsWindowTime(response.From), analyticsWindowTime(response.Until))
	_, _ = fmt.Fprintf(w, "Bucket:     %s (UTC)\n", response.Bucket)
	renderAnalyticsTelemetry(w, response.TelemetryComplete, response.TelemetryGaps)
	if response.Status != "" {
		_, _ = fmt.Fprintf(w, "Status:     %s only\n", response.Status)
	}
	renderAnalyticsValueFilter(w, response.Country, response.ConsumerID, response.UnlistedRequests)
	var requests, errorRequests, peak int64
	for _, p := range response.Points {
		requests += p.Requests
		errorRequests += p.ErrorRequests
		peak = max(peak, p.Requests)
	}
	_, _ = fmt.Fprintf(w, "Requests:   %d (recorded request log)\n", requests)
	_, _ = fmt.Fprintf(w, "Errors:     %d (4xx+5xx)\n", errorRequests)
	if requests > 0 {
		_, _ = fmt.Fprintf(w, "Trend:      %s\n", analyticsSeriesTrend(response.Points, peak))
		_, _ = fmt.Fprintln(w, "\nStart\tRequests\tErrors (4xx+5xx)\tp50\tp95\tp99")
		for _, p := range response.Points {
			start := analyticsSeriesTime(p.Start)
			// An empty bucket has no latency; 0ms would read as fast.
			if p.Requests == 0 {
				_, _ = fmt.Fprintf(w, "%s\t0\t0\t-\t-\t-\n", start)
				continue
			}
			_, _ = fmt.Fprintf(w, "%s\t%d\t%d (%.2f%%)\t%dms\t%dms\t%dms\n",
				start, p.Requests, p.ErrorRequests, p.ErrorRatePct, p.P50MS, p.P95MS, p.P99MS)
		}
	}
	if response.WindowClamped {
		_, _ = fmt.Fprintln(w, analyticsClampNote)
	}
}

// analyticsSeriesTrend draws one bar per bucket, scaled from zero to the
// busiest bucket. Any traffic at all is at least the second bar, so a quiet
// bucket never looks like an empty one.
func analyticsSeriesTrend(points []api.RequestAnalyticsTimeseriesPoint, peak int64) string {
	var out strings.Builder
	top := int64(len(sparkRunes) - 1)
	for _, p := range points {
		level := int64(0)
		if p.Requests > 0 && peak > 0 {
			level = max(1, int64(float64(p.Requests)/float64(peak)*float64(top)))
		}
		out.WriteRune(sparkRunes[min(level, top)])
	}
	return out.String()
}

// analyticsSeriesTime prints a bucket start to the minute in UTC.
func analyticsSeriesTime(v string) string {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return v
	}
	return t.UTC().Format("2006-01-02 15:04")
}

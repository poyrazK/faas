package debugger

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestReleaseTraceBreakdownCountsDistinctCompletePathsAndExamples(t *testing.T) {
	postgres := releaseTraceFixture(t, "db-example", 1, map[string]string{"db.system": "postgresql"})
	http := releaseTraceFixture(t, "http-example", 2, map[string]string{
		"http.request.method": "GET", "url.full": "https://secret.example/hidden",
	})
	sameTraceHTTP := releaseTraceFixture(t, "same-trace-http", 1, map[string]string{
		"http.request.method": "GET", "url.full": "https://secret.example/hidden",
	})
	duplicate := postgres
	duplicate.RequestID = "duplicate"
	inferred := http
	inferred.TraceInferred = true
	mismatched := releaseTraceFixture(t, "mismatched", 3, nil)
	mismatched.TraceID = fmt.Sprintf("%032x", 4)
	out := ReleaseTraceBreakdown("/checkout", 1_000, ReleaseTraceSamples{
		RetainedSlowRequests: 35,
		Rows:                 []ReleaseTraceSample{postgres, duplicate, sameTraceHTTP, inferred, mismatched, {RequestID: "missing"}},
	}, ReleaseTraceSamples{
		RetainedSlowRequests: 14,
		Rows:                 []ReleaseTraceSample{http},
	})
	if out.Baseline.RetainedSlowRequests != 35 || out.Baseline.InspectedRequests != 6 ||
		out.Baseline.UsableTraces != 1 || out.Target.UsableTraces != 1 {
		t.Fatalf("unexpected coverage: %+v", out)
	}
	if len(out.Patterns) != 2 || out.Patterns[0].Kind != "postgresql" ||
		out.Patterns[0].Baseline.Traces != 1 || out.Patterns[0].Baseline.ExampleRequestID != postgres.RequestID ||
		out.Patterns[0].Target.Traces != 0 || out.Patterns[1].Kind != "outbound_http" ||
		out.Patterns[1].Baseline.Traces != 1 || out.Patterns[1].Baseline.ExampleRequestID != sameTraceHTTP.RequestID ||
		out.Patterns[1].Target.Traces != 1 || out.Patterns[1].Target.ExampleRequestID != http.RequestID {
		t.Fatalf("unexpected patterns: %+v", out.Patterns)
	}
}

func TestReleaseTraceBreakdownCapsBeforeReadingLookahead(t *testing.T) {
	rows := make([]ReleaseTraceSample, 0, ReleaseTraceSampleLimit+1)
	for i := 0; i <= ReleaseTraceSampleLimit; i++ {
		rows = append(rows, releaseTraceFixture(t, fmt.Sprintf("request-%d", i), i+1, map[string]string{"db.system": "mysql"}))
	}
	out := ReleaseTraceBreakdown("/checkout", 1_000, ReleaseTraceSamples{RetainedSlowRequests: 30, Rows: rows}, ReleaseTraceSamples{})
	if !out.Baseline.SampleTruncated || out.Baseline.InspectedRequests != ReleaseTraceSampleLimit ||
		out.Baseline.UsableTraces != ReleaseTraceSampleLimit || len(out.Patterns) != 1 ||
		out.Patterns[0].Baseline.Traces != ReleaseTraceSampleLimit {
		t.Fatalf("sample cap not preserved: %+v", out)
	}
}

func releaseTraceFixture(t *testing.T, request string, number int, attrs map[string]string) ReleaseTraceSample {
	t.Helper()
	trace := fmt.Sprintf("%032x", number)
	start := uint64(time.Date(2026, 11, 21, 10, 1, 5, 0, time.UTC).UnixNano())
	spans := []StoredSpan{
		{TraceID: trace, SpanID: request + "-root", Kind: "SERVER", StartTimeUnixNano: start, EndTimeUnixNano: start + uint64(1500*time.Millisecond)},
		{TraceID: trace, SpanID: request + "-child", ParentSpanID: request + "-root", Kind: "CLIENT", StartTimeUnixNano: start + uint64(10*time.Millisecond),
			EndTimeUnixNano: start + uint64(time.Second), Attributes: attrs},
	}
	raw, err := json.Marshal(spans)
	if err != nil {
		t.Fatal(err)
	}
	return ReleaseTraceSample{RequestID: request, TraceID: trace, Spans: raw}
}

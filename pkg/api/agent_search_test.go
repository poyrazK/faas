package api

// adr: 20261222121500

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// What a client writes, the server reads back.
func TestAgentSearchRoundTrip(t *testing.T) {
	yes, half := true, 0.5
	want := AgentSearch{Tool: "web_fetch", Model: "gpt-5-mini", MinCostMillicents: 50_000, MinDuration: 90 * time.Second, Since: time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC),
		Until: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Looped: &yes, Score: "solved", ScoreBelow: &half, Text: "100% & more"}
	q := url.Values{}
	want.Query(q)
	if got, prob := ParseAgentSearch(q); prob != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %+v\nwant %+v", got, prob, want)
	}
	if got, prob := ParseAgentSearch(url.Values{}); prob != nil || !got.IsZero() {
		t.Errorf("an empty query: %+v, %+v", got, prob)
	}
}

func TestAgentSearchRefuses(t *testing.T) {
	for _, raw := range []string{"q=ab", "q=", "q=" + strings.Repeat("a", AgentTraceSearchMaxLen+1), "tool=%00", "model=%ff", "min_cost_millicents=-1", "min_cost_millicents=1.5",
		"min_duration_ms=9223372036854775807", "since=yesterday", "until=2026-12-31", "looped=maybe", "score_below=1.1", "score_below=NaN", "score=solved", "score=Not+One&score_below=0.5"} {
		q, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got, prob := ParseAgentSearch(q); prob == nil || prob.Status != 400 {
			t.Errorf("%s: %+v, %+v", raw, got, prob)
		}
	}
}

package apidserver_test

import (
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestParseRequestAnalyticsValueFilter(t *testing.T) {
	const id = "0190a1b2-0000-7000-8000-000000000001"
	for _, tc := range []struct {
		query, kind, value string
		bad                bool
	}{
		{query: ""},
		{query: "group_by=route&status=5xx"},
		{query: "country=us", kind: "country", value: "US"},
		{query: "country=US&group_by=country", kind: "country", value: "US"},
		{query: "consumer_id=" + id, kind: "consumer_id", value: id},
		{query: "country=US&group_by=route", bad: true},
		{query: "country=US&group_by=consumer_id", bad: true},
		{query: "country=US&status=5xx", bad: true},
		{query: "country=US&route=/a&method=GET", bad: true},
		{query: "country=US&consumer_id=" + id, bad: true},
		{query: "consumer_id=acme", bad: true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			got, err := apidserver.ParseRequestAnalyticsValueFilter(httptest.NewRequest("GET", "/?"+tc.query, nil))
			if (err != nil) != tc.bad || got.Kind != tc.kind || got.Value != tc.value {
				t.Fatalf("filter = %+v, %v; want %s=%s, error %v", got, err, tc.kind, tc.value, tc.bad)
			}
		})
	}
}

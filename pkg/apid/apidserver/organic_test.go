package apidserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestOrganicCounters(t *testing.T) {
	count := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_organic_total", Help: "Test events."}, []string{"stage", "engine", "landing"})
	initOrganicCounters(count)
	if n := testutil.CollectAndCount(count); n != 192 {
		t.Fatalf("initial series = %d", n)
	}
	const valid = `{"stage":"organic_landing","engine":"google","landing":"docker_hosting"}`
	const origin = "https://gregale.dev"
	for _, tc := range []struct {
		origin, body string
		want         int
	}{
		{origin, valid, 204},
		{"", valid, 403},
		{"https://example.org", valid, 403},
		{origin, strings.Replace(valid, "google", "invalid", 1), 400},
		{origin, strings.Replace(valid, "docker_hosting", "/private", 1), 400},
		{origin, strings.Replace(valid, "organic_landing", "unknown", 1), 400},
		{origin, valid + valid, 400},
		{origin, valid + strings.Repeat(" ", 256), 400},
		{origin, strings.Replace(valid, "{", `{"email":"private",`, 1), 400},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/analytics/organic", strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		recordOrganic(w, r, count)
		if w.Code != tc.want {
			t.Errorf("got %d, want %d for %s", w.Code, tc.want, tc.body)
		}
	}
	if got := testutil.ToFloat64(count.WithLabelValues("organic_landing", "google", "docker_hosting")); got != 1 {
		t.Errorf("landing count = %v", got)
	}
	if n := testutil.CollectAndCount(count); n != 192 {
		t.Fatalf("unexpected series count = %d", n)
	}
}

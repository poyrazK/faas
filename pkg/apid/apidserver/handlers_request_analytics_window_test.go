package apidserver_test

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestNullableAnalyticsInt(t *testing.T) {
	if got := apidserver.NullableAnalyticsInt(pgtype.Int4{}); got != nil {
		t.Fatalf("missing evidence = %v, want nil", *got)
	}
	got := apidserver.NullableAnalyticsInt(pgtype.Int4{Int32: 212, Valid: true})
	if got == nil || *got != 212 {
		t.Fatalf("present evidence = %v, want 212", got)
	}
}

func TestParseRequestAnalyticsWindow(t *testing.T) {
	now := time.Date(2026, 9, 5, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		query     string
		retention time.Duration
		wantFrom  time.Time
		wantUntil time.Time
		wantSince string
		wantClamp bool
		wantErr   bool
	}{
		{
			name:      "default duration",
			retention: 7 * 24 * time.Hour,
			wantFrom:  now.Add(-24 * time.Hour),
			wantUntil: now,
			wantSince: "24h",
		},
		{
			name:      "duration is retention clamped",
			query:     "?since=7d",
			retention: 3 * 24 * time.Hour,
			wantFrom:  now.Add(-3 * 24 * time.Hour),
			wantUntil: now,
			wantSince: "3d",
			wantClamp: true,
		},
		{
			name:      "absolute bounded range",
			query:     "?since=2026-09-01T00:00:00Z&until=2026-09-03T00:00:00Z",
			retention: 7 * 24 * time.Hour,
			wantFrom:  time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			wantUntil: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC),
			wantSince: "2d",
		},
		{
			// Retention runs back from now, not from until: rows before
			// now-3d are gone even though the window is only two days long.
			name:      "historical range is clamped to retention from now",
			query:     "?since=2026-09-01T00:00:00Z&until=2026-09-03T00:00:00Z",
			retention: 3 * 24 * time.Hour,
			wantFrom:  time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
			wantUntil: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC),
			wantSince: "12h0m0s",
			wantClamp: true,
		},
		{
			name:      "until older than retention",
			query:     "?since=2026-08-30T00:00:00Z&until=2026-09-01T00:00:00Z",
			retention: 3 * 24 * time.Hour,
			wantErr:   true,
		},
		{
			name:      "invalid since",
			query:     "?since=not-a-window",
			retention: 7 * 24 * time.Hour,
			wantErr:   true,
		},
		{
			name:      "future until",
			query:     "?until=2026-09-06T00:00:00Z",
			retention: 7 * 24 * time.Hour,
			wantErr:   true,
		},
		{
			name:      "since after until",
			query:     "?since=2026-09-04T00:00:00Z&until=2026-09-03T00:00:00Z",
			retention: 7 * 24 * time.Hour,
			wantErr:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/v1/apps/demo/analytics"+tt.query, nil)
			got, err := apidserver.ParseRequestAnalyticsWindow(r, now, tt.retention)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parse window: %v", err)
			}
			if !got.From.Equal(tt.wantFrom) || !got.Until.Equal(tt.wantUntil) {
				t.Fatalf("window = [%s, %s), want [%s, %s)", got.From, got.Until, tt.wantFrom, tt.wantUntil)
			}
			if got.Since != tt.wantUntil.Sub(tt.wantFrom) {
				t.Fatalf("since duration = %s, want %s", got.Since, tt.wantUntil.Sub(tt.wantFrom))
			}
			if gotSince := apidserver.EchoDebugSince(got.RequestedSince, got.Since); gotSince != tt.wantSince {
				t.Fatalf("since echo = %q, want %q", gotSince, tt.wantSince)
			}
			if got.WindowClamped != tt.wantClamp {
				t.Fatalf("window_clamped = %t, want %t", got.WindowClamped, tt.wantClamp)
			}
		})
	}
}

func TestParseRequestAnalyticsRouteFilter(t *testing.T) {
	tests := []struct {
		name       string
		route      string
		method     string
		wantRoute  string
		wantMethod string
		wantErr    bool
	}{
		{name: "app wide", wantRoute: "", wantMethod: ""},
		{name: "exact pair", route: "GET /users/{id}", method: "get", wantRoute: "GET /users/{id}", wantMethod: "GET"},
		{name: "missing method", route: "/users", wantErr: true},
		{name: "missing route", method: "GET", wantErr: true},
		{name: "unsupported method", route: "/users", method: "TRACE", wantErr: true},
		{name: "route too long", route: strings.Repeat("x", apidserver.RequestAnalyticsRouteMaxLength+1), method: "GET", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotRoute, gotMethod, err := apidserver.ParseRequestAnalyticsRouteFilter(tt.route, tt.method)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parse route filter: %v", err)
			}
			if gotRoute != tt.wantRoute || gotMethod != tt.wantMethod {
				t.Fatalf("filter = (%q, %q), want (%q, %q)", gotRoute, gotMethod, tt.wantRoute, tt.wantMethod)
			}
		})
	}
}

func TestParseRequestAnalyticsGroupBy(t *testing.T) {
	for _, value := range []string{"route", "country", "referrer_host", "ua_family", "status", "status_class", "consumer_id"} {
		got, err := apidserver.ParseRequestAnalyticsGroupBy(value, "")
		if err != nil || got != value {
			t.Fatalf("group_by %q = %q, %v", value, got, err)
		}
	}
	if got, err := apidserver.ParseRequestAnalyticsGroupBy("", "route"); err != nil || got != "route" {
		t.Fatalf("default group_by = %q, %v", got, err)
	}
	if _, err := apidserver.ParseRequestAnalyticsGroupBy("ip", ""); err == nil {
		t.Fatal("unsupported group_by accepted")
	}
}

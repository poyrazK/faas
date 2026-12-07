package api

import (
	"testing"
	"time"
)

// A key create may shorten a key's lifetime, never lengthen it (prod hunt
// 2026-12-05: a throwaway test key lived a year).
func TestRequestedAPIKeyExpiry(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		scopes  []string
		in      int64
		want    time.Time
		wantErr bool
	}{
		{"default", nil, 0, *NewAPIKeyExpiry(nil, now), false},
		{"two hours", nil, 7200, now.Add(2 * time.Hour), false},
		{"too short", nil, 30, time.Time{}, true},
		{"negative", nil, -5, time.Time{}, true},
		{"overflowing", nil, 9223372037, time.Time{}, true},
		{"past default", nil, int64((DefaultAPIKeyLifetimeDays + 1) * 24 * 3600), time.Time{}, true},
		{"agent past its default", []string{ScopeAgent}, int64(AgentKeyLifetime/time.Second) + 1, time.Time{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RequestedAPIKeyExpiry(tc.scopes, tc.in, now)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("RequestedAPIKeyExpiry(%d) = %v, want an error", tc.in, got)
				}
				return
			}
			if err != nil || got == nil || !got.Equal(tc.want) {
				t.Fatalf("RequestedAPIKeyExpiry(%d) = %v, %v; want %v", tc.in, got, err, tc.want)
			}
		})
	}
}

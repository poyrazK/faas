package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261117084505 — a breakdown property:KEY/N groups values by their
// first N path segments.
func TestAnalyticsValueGroup(t *testing.T) {
	for _, tc := range []struct {
		value string
		depth int
		want  string
	}{
		{"/articles/first", 0, "/articles/first"},
		{"/articles/first", 1, "/articles/*"},
		{"/articles/2026/first", 1, "/articles/*"},
		{"/articles/2026/first", 2, "/articles/2026/*"},
		{"/articles/2026/first", 3, "/articles/2026/first"},
		{"/articles", 1, "/articles"},
		{"/articles/", 1, "/articles"},
		{"/", 1, "/"},
		{"", 1, ""},
		{"(none)", 1, "(none)"},
		{"docs/cli", 1, "docs/*"},
	} {
		if got := state.AnalyticsValueGroup(tc.value, tc.depth); got != tc.want {
			t.Errorf("AnalyticsValueGroup(%q, %d) = %q, want %q", tc.value, tc.depth, got, tc.want)
		}
	}
}

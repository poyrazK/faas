package analyticsrollup_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
)

func TestParseStatusFilter(t *testing.T) {
	cases := []struct {
		raw      string
		min, max int32
		label    string
		wantErr  bool
	}{
		{raw: ""},
		{raw: "404", min: 404, max: 404, label: "404"},
		{raw: "100", min: 100, max: 100, label: "100"},
		{raw: "599", min: 599, max: 599, label: "599"},
		{raw: "5xx", min: 500, max: 599, label: "5xx"},
		{raw: "4XX", min: 400, max: 499, label: "4xx"},
		{raw: "1xx", min: 100, max: 199, label: "1xx"},
		{raw: "0xx", wantErr: true},
		{raw: "6xx", wantErr: true},
		{raw: "099", wantErr: true},
		{raw: "600", wantErr: true},
		{raw: "50x", wantErr: true},
		{raw: "5xxx", wantErr: true},
		{raw: "+50", wantErr: true},
		{raw: "error", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := analyticsrollup.ParseStatusFilter(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got.Min != tc.min || got.Max != tc.max || got.Label != tc.label {
				t.Fatalf("filter = %+v, want %d-%d %q", got, tc.min, tc.max, tc.label)
			}
			if got.Active() != (tc.max != 0) {
				t.Fatalf("Active = %v", got.Active())
			}
		})
	}
}

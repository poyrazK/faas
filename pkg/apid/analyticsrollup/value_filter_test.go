package analyticsrollup_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
)

func TestParseValueFilter(t *testing.T) {
	const id = "0190a1b2-0000-7000-8000-00000000000a"
	for _, tc := range []struct {
		name, country, consumer string
		want                    analyticsrollup.ValueFilter
		bad                     bool
	}{
		{name: "none"},
		{name: "country", country: "de", want: analyticsrollup.ValueFilter{Kind: "country", Value: "DE"}},
		{name: "no country", country: "__unknown__", want: analyticsrollup.ValueFilter{Kind: "country", Value: "__unknown__"}},
		{name: "consumer", consumer: "0190A1B2-0000-7000-8000-00000000000A", want: analyticsrollup.ValueFilter{Kind: "consumer_id", Value: id}},
		{name: "anonymous", consumer: "__anonymous__", want: analyticsrollup.ValueFilter{Kind: "consumer_id", Value: "__anonymous__"}},
		{name: "both", country: "DE", consumer: id, bad: true},
		{name: "long country", country: "DEU", bad: true},
		{name: "digit country", country: "D1", bad: true},
		{name: "folded country", country: "__other__", bad: true},
		{name: "folded consumer", consumer: "__other__", bad: true},
		{name: "consumer name", consumer: "acme", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := analyticsrollup.ParseValueFilter(tc.country, tc.consumer)
			if (err != nil) != tc.bad || got != tc.want {
				t.Fatalf("filter = %+v, %v; want %+v, error %v", got, err, tc.want, tc.bad)
			}
			if got.Country() != "" && got.ConsumerID() != "" {
				t.Fatalf("filter %+v names two dimensions", got)
			}
		})
	}
}

package fcvm

import (
	"slices"
	"testing"
)

func TestSwappedRuns(t *testing.T) {
	const page, base = 4096, 0x7f0000000000
	const s, o = true, false
	for _, tc := range []struct {
		name    string
		entries []bool
		gap     int
		max     uint64
		want    []memRange
	}{
		{"nothing swapped", []bool{o, o, o}, 2, 1 << 20, nil},
		{"one run", []bool{o, s, s, s, o}, 0, 1 << 20, []memRange{{base + page, base + 4*page}}},
		{"a small gap is joined", []bool{s, o, o, s}, 2, 1 << 20, []memRange{{base, base + 4*page}}},
		{"a larger gap splits", []bool{s, o, o, o, s}, 2, 1 << 20, []memRange{{base, base + page}, {base + 4*page, base + 5*page}}},
		{"a long run is cut at the maximum", []bool{s, s, s, s, s}, 0, 2 * page, []memRange{{base, base + 2*page}, {base + 2*page, base + 4*page}, {base + 4*page, base + 5*page}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := swappedRuns(tc.entries, base, page, tc.gap, tc.max); !slices.Equal(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

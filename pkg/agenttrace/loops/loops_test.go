// adr: 20261228150000
package loops_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttrace/loops"
)

func TestLongest(t *testing.T) {
	same := func(a, b rune) bool { return a == b }
	for calls, want := range map[string]loops.Loop{
		"":                 {},
		"aaaa":             {},
		"aaaaa":            {Last: 4, Repeats: 5, Calls: 1},
		"xaaaaaay":         {Last: 6, Repeats: 6, Calls: 1},
		"abababababz":      {Last: 9, Repeats: 5, Calls: 2},
		"abcabcabcabcabc":  {Last: 14, Repeats: 5, Calls: 3},
		"abcdabcdabcdabcd": {},
		"aaaaabbbbbbb":     {Last: 11, Repeats: 7, Calls: 1},
		"abacadaeafag":     {},
	} {
		got, found := loops.Longest([]rune(calls), 3, 5, same)
		if got != want || found != (want != loops.Loop{}) {
			t.Errorf("%q: %+v, %v; want %+v", calls, got, found, want)
		}
	}
}

func TestWithoutTimes(t *testing.T) {
	for in, want := range map[string]string{
		"ok in 30ms at 2027-01-02 12:30:11.5": "ok in 0 at 0 0",
		"took 1.5 seconds":                    "took 0",
		"page 3 of 12 items":                  "page 3 of 12 items",
	} {
		if got := loops.WithoutTimes(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

package promql

import "fmt"

// counterIncreaseLookback is how far before a window CounterIncrease looks
// for a series' samples to decide it is not new. It outlasts a scrape gap
// or a Prometheus restart: with only 5 minutes, a long-lived counter that
// missed those scrapes was counted at its lifetime value.
const counterIncreaseLookback = "1h"

// CounterIncrease is the increase of the counter series over window (a
// PromQL duration such as "1h" or "3600s"), per series, counting what a
// series born inside the window recorded in its first scrape. increase()
// alone starts from that first sample: a counter whose first event made it
// 1 and that never moved again shows 0, so a rule's single match, or the
// first of a burst, went missing from every count (WAF emergency review
// 2026-12-08, F5). A series with no sample in the hour before the window
// counts its highest value; older series keep the reset-aware increase.
//
// Known error: a series born inside the window whose process restarts
// inside it too counts only its larger run; one that had no sample for
// over an hour before the window (a long Prometheus outage) counts its
// lifetime value; and one whose process restarted just before the window
// (a sample in the hour before it, then a fresh counter) loses its first
// in-window scrape as increase() does.
func CounterIncrease(series, window string) string {
	return fmt.Sprintf(`((max_over_time(%[1]s[%[2]s]) unless count_over_time(%[1]s[%[3]s] offset %[2]s)) or increase(%[1]s[%[2]s]))`,
		series, window, counterIncreaseLookback)
}

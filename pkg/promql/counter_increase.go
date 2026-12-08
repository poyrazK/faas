package promql

import "fmt"

// CounterIncrease is the increase of the counter series over window (a
// PromQL duration such as "1h" or "3600s"), per series, counting what a
// series born inside the window recorded in its first scrape. increase()
// alone starts from that first sample: a counter whose first event made it
// 1 and that never moved again shows 0, so a rule's single match, or the
// first of a burst, went missing from every count (WAF emergency review
// 2026-12-08, F5). A series with no sample before the window counts its
// highest value; older series keep the reset-aware increase. The same
// shape as the response cache cutover report.
func CounterIncrease(series, window string) string {
	return fmt.Sprintf(`((max_over_time(%[1]s[%[2]s]) unless count_over_time(%[1]s[5m] offset %[2]s)) or increase(%[1]s[%[2]s]))`, series, window)
}

// Package loops finds repeated cycles in a list of tool calls: an agent that
// makes the same calls and gets the same results over and over makes no
// progress (ADR-20261222121500 amendment 5, ADR-20261228150000 amendment 1).
package loops

import "regexp"

// times are the times and durations in a result.
var times = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{1,2}:\d{2}(:\d{2})?(\.\d+)?|\d+(\.\d+)?\s?(ns|µs|us|ms|s|sec|secs|seconds|m|min|mins|minutes)\b`)

// WithoutTimes is a result without its times and durations, which differ each
// time the same command runs.
func WithoutTimes(result string) string { return times.ReplaceAllString(result, "0") }

// Loop is a cycle of Calls calls made Repeats times in a row. Last is the
// index of its last call.
type Loop struct{ Last, Repeats, Calls int }

// AtEnd finds the shortest cycle, of at most maxCalls calls, that calls end
// in and that repeats at least minRepeats times. sameCall is asked before
// same, which also compares the results.
func AtEnd[T any](calls []T, maxCalls, minRepeats int, sameCall, same func(a, b T) bool) (Loop, bool) {
	for size := 1; size <= maxCalls; size++ {
		if length(calls, size, sameCall)/size < minRepeats {
			continue
		}
		if repeats := length(calls, size, same) / size; repeats >= minRepeats {
			return Loop{Last: len(calls) - 1, Repeats: repeats, Calls: size}, true
		}
	}
	return Loop{}, false
}

// length counts the calls at the end that repeat every size calls.
func length[T any](calls []T, size int, same func(a, b T) bool) int {
	n := min(size, len(calls))
	for i := len(calls) - 1; i-size >= 0 && same(calls[i], calls[i-size]); i-- {
		n++
	}
	return n
}

// Longest finds the cycle that repeats most often anywhere in calls, the
// shortest of them when several do.
func Longest[T any](calls []T, maxCalls, minRepeats int, same func(a, b T) bool) (Loop, bool) {
	var best Loop
	for size := 1; size <= maxCalls; size++ {
		n := size
		for i := size; i < len(calls); i++ {
			if !same(calls[i], calls[i-size]) {
				n = size
				continue
			}
			n++
			if repeats := n / size; repeats >= minRepeats && repeats > best.Repeats {
				best = Loop{Last: i, Repeats: repeats, Calls: size}
			}
		}
	}
	return best, best.Repeats > 0
}

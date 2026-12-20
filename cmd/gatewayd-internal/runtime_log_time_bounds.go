package main

import (
	"net/url"
	"time"
)

// Runtime log bounds filter outgoing frames. Archive reads still scan the
// selected UTC day and live reads still drain interleaved replicas.
type runtimeLogTimeBounds struct{ since, until time.Time }

func parseRuntimeLogTimeBounds(q url.Values) (runtimeLogTimeBounds, bool) {
	var b runtimeLogTimeBounds
	for name, dest := range map[string]*time.Time{"since": &b.since, "until": &b.until} {
		if values, exists := q[name]; exists {
			if len(values) != 1 {
				return runtimeLogTimeBounds{}, false
			}
			t, err := time.Parse(time.RFC3339Nano, values[0])
			if err != nil || t.IsZero() {
				return runtimeLogTimeBounds{}, false
			}
			*dest = t
		}
	}
	return b, b.since.IsZero() || b.until.IsZero() || b.since.Before(b.until)
}

func (b runtimeLogTimeBounds) includes(at time.Time) bool {
	return (b.since.IsZero() || !at.Before(b.since)) && (b.until.IsZero() || at.Before(b.until))
}

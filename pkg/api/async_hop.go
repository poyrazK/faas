package api

import (
	"encoding/json"
	"strconv"
	"strings"
)

// AsyncHopHeader carries how many async enqueues led to a delivery
// (ADR-20261201020000). The platform stamps it on async deliveries and the
// public gateway drops a caller's copy; an app forwards the header of the
// delivery it is handling when it enqueues more work.
const AsyncHopHeader = "X-Gregale-Async-Hop"

// AsyncLoopDetectedError (not an API problem code) starts the last error of an invocation schedd
// dead-lettered because its hop count passed AsyncHopLimit.
const AsyncLoopDetectedError = "async_loop_detected"

// ParseAsyncHop reads an X-Gregale-Async-Hop value: 0 when it is absent or not
// a positive integer, and at most AsyncHopLimit+1 so a forged huge value
// cannot overflow.
func ParseAsyncHop(value string) int {
	value = strings.TrimSpace(value)
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0
	}
	value = strings.TrimLeft(value, "0")
	if value == "" {
		return 0
	}
	if len(value) > 6 {
		return AsyncHopLimit + 1
	}
	hop, _ := strconv.Atoi(value)
	return min(hop, AsyncHopLimit+1)
}

// NextAsyncHop is the hop of work enqueued by a request that forwarded
// incoming as its X-Gregale-Async-Hop: one more, and 1 when the request was
// not made from a delivery.
func NextAsyncHop(incoming string) int {
	return min(ParseAsyncHop(incoming)+1, AsyncHopLimit+1)
}

// AsyncHopFromHeaders reads the hop an invocation's stored JSON headers carry,
// matching the header name case-insensitively; 0 when it has none.
func AsyncHopFromHeaders(headers json.RawMessage) int {
	if len(headers) == 0 {
		return 0
	}
	var values map[string]string
	if json.Unmarshal(headers, &values) != nil {
		return 0
	}
	for name, value := range values {
		if strings.EqualFold(name, AsyncHopHeader) {
			return ParseAsyncHop(value)
		}
	}
	return 0
}

// WithAsyncHop returns headers (a JSON object of strings) with
// X-Gregale-Async-Hop set to hop, replacing any copy in another case.
func WithAsyncHop(headers json.RawMessage, hop int) (json.RawMessage, error) {
	values := map[string]string{}
	if len(headers) > 0 && string(headers) != "null" {
		if err := json.Unmarshal(headers, &values); err != nil {
			return nil, err
		}
	}
	for name := range values {
		if strings.EqualFold(name, AsyncHopHeader) {
			delete(values, name)
		}
	}
	values[AsyncHopHeader] = strconv.Itoa(hop)
	return json.Marshal(values)
}

package instancebridge

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// traceparentPattern is the W3C trace-context version 00 header with a
// non-zero trace id and parent id.
var traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}$`)

// RequestTrace is what is kept of an HTTP request while it is in flight
// (ADR-1138, ADR-20261102082606): its single valid W3C traceparent, and
// when its single X-Faas-Deadline-Ms budget, counted from now, runs out.
// Either may be empty. Only the gateway sets the deadline header: it drops
// a customer-supplied x-faas-* header before forwarding.
func RequestTrace(headers [][2]string, now time.Time) (traceparent string, deadline time.Time) {
	tp, tpCount, ms, msCount := "", 0, "", 0
	for _, h := range headers {
		switch {
		case strings.EqualFold(h[0], "traceparent"):
			tp = strings.TrimSpace(h[1])
			tpCount++
		case strings.EqualFold(h[0], api.DeadlineHeader):
			ms = strings.TrimSpace(h[1])
			msCount++
		}
	}
	if match := traceparentPattern.FindStringSubmatch(tp); tpCount == 1 && match != nil &&
		match[1] != strings.Repeat("0", 32) && match[2] != strings.Repeat("0", 16) {
		traceparent = tp
	}
	if n, err := strconv.ParseInt(ms, 10, 64); msCount == 1 && err == nil && n > 0 && n <= api.RequestBudgetPlanMax.Milliseconds() {
		deadline = now.Add(time.Duration(n) * time.Millisecond)
	}
	return traceparent, deadline
}

// InvocationMetadata is what an invoke extension hook receives about a
// request (ADR-20261025150000): its invocation id, source and traceparent,
// method and URI, each truncated to InvocationMetadataMaxBytes. The values
// are attacker-influenced, so the cut is safetext.Truncate: a byte slice
// would hand consumers invalid UTF-8 when a long header carried multi-byte
// text. A request
// with neither an invocation id nor a source is not an invocation: nil.
// headers lists the request's headers in order as name, value pairs.
func InvocationMetadata(method, uri string, headers [][2]string) map[string]string {
	metadata := make(map[string]string, 5)
	for _, h := range headers {
		value := safetext.Truncate(h[1], InvocationMetadataMaxBytes)
		if value == "" {
			continue
		}
		switch strings.ToLower(h[0]) {
		case "x-faas-invocation-id":
			metadata["invocation_id"] = value
		case "x-faas-invocation-source":
			metadata["source"] = value
		case "traceparent":
			metadata["traceparent"] = value
		}
	}
	_, id := metadata["invocation_id"]
	_, source := metadata["source"]
	if !id && !source {
		return nil
	}
	if method = safetext.Truncate(method, InvocationMetadataMaxBytes); method != "" {
		metadata["method"] = method
	}
	if uri = safetext.Truncate(uri, InvocationMetadataMaxBytes); uri != "" {
		metadata["uri"] = uri
	}
	return metadata
}

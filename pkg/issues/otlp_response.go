package issues

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

// OTLPBinaryContentType is the OTLP/HTTP protobuf media type, the default
// encoding of every OpenTelemetry SDK exporter.
const OTLPBinaryContentType = "application/x-protobuf"

// IsOTLPBinary reports whether a request Content-Type carries protobuf.
func IsOTLPBinary(contentType string) bool {
	media, _, _ := strings.Cut(contentType, ";")
	media = strings.ToLower(strings.TrimSpace(media))
	return media == OTLPBinaryContentType || media == "application/protobuf"
}

// OTLPRejections summarizes why records were rejected so partialSuccess
// tells the operator what to fix instead of a generic sentence.
type OTLPRejections struct {
	count   int
	reasons map[string]int
}

// Add records one rejected log record or span.
func (r *OTLPRejections) Add(reason error) {
	if r.reasons == nil {
		r.reasons = map[string]int{}
	}
	r.count++
	text := "rejected"
	if reason != nil {
		text = reason.Error()
	}
	r.reasons[text]++
}

// AddCount records n rejections whose individual reasons are unknown.
func (r *OTLPRejections) AddCount(n int, reason string) {
	for range n {
		r.Add(fmt.Errorf("%s", reason))
	}
}

// Count is the number of rejected records.
func (r *OTLPRejections) Count() int { return r.count }

// Message lists the distinct reasons, most frequent first, bounded.
func (r *OTLPRejections) Message() string {
	type reason struct {
		text string
		n    int
	}
	all := make([]reason, 0, len(r.reasons))
	for text, n := range r.reasons {
		all = append(all, reason{text, n})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].n != all[j].n {
			return all[i].n > all[j].n
		}
		return all[i].text < all[j].text
	})
	parts := make([]string, 0, 3)
	for i, reason := range all {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("and %d more reasons", len(all)-3))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%d)", reason.text, reason.n))
	}
	msg := fmt.Sprintf("%d exception records rejected: %s", r.count, strings.Join(parts, "; "))
	// Cut on a rune boundary: proto3 strings must be valid UTF-8, or the
	// binary response fails to encode after the events were stored.
	if len(msg) > 1024 {
		cut := 1024
		for cut > 0 && !utf8.RuneStart(msg[cut]) {
			cut--
		}
		msg = msg[:cut]
	}
	return msg
}

// OTLPExportResponse encodes the OTLP export response in the request's
// encoding. With no rejections it is the empty response message.
func OTLPExportResponse(signal string, binary bool, rejected *OTLPRejections) ([]byte, string, error) {
	var message proto.Message
	switch signal {
	case "traces":
		out := &tracecollector.ExportTraceServiceResponse{}
		if rejected != nil && rejected.Count() > 0 {
			out.PartialSuccess = &tracecollector.ExportTracePartialSuccess{RejectedSpans: int64(rejected.Count()), ErrorMessage: rejected.Message()}
		}
		message = out
	default:
		out := &logscollector.ExportLogsServiceResponse{}
		if rejected != nil && rejected.Count() > 0 {
			out.PartialSuccess = &logscollector.ExportLogsPartialSuccess{RejectedLogRecords: int64(rejected.Count()), ErrorMessage: rejected.Message()}
		}
		message = out
	}
	if binary {
		body, err := proto.Marshal(message)
		return body, OTLPBinaryContentType, err
	}
	// encoding/json rather than protojson: protojson randomizes whitespace,
	// and OTLP JSON encodes int64 counts as strings.
	out := map[string]any{}
	if rejected != nil && rejected.Count() > 0 {
		field := "rejectedLogRecords"
		if signal == "traces" {
			field = "rejectedSpans"
		}
		out["partialSuccess"] = map[string]string{field: strconv.Itoa(rejected.Count()), "errorMessage": rejected.Message()}
	}
	body, err := json.Marshal(out)
	return body, "application/json", err
}

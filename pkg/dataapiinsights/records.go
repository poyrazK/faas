// Package dataapiinsights ranks a Data API's query shapes by the time they
// spend and turns slow ones into index advice against the live indexes
// (ADR-20261130200000). The CLI (`gregale data-api insights`) and the MCP
// tool gregale_get_data_insights share it.
//
// Its input is the runtime's request log: each data_api_request line with a
// query shape (on by default for new Data APIs) names the operation, the
// filtered and ordered columns and their operators, never values. Records
// whose shape does not hash to its id are dropped, so a forged log line
// cannot inject names into advice.
package dataapiinsights

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Filter is one filtered column and its PostgREST operator (eq, not.eq, …).
type Filter struct {
	Column   string `json:"column"`
	Operator string `json:"operator"`
}

// Order is one ORDER BY column.
type Order struct {
	Column     string `json:"column"`
	Ascending  bool   `json:"ascending"`
	NullsFirst bool   `json:"nulls_first"`
}

// Shape is the runtime's redacted query structure; the field order is the
// runtime's, because the shape id hashes its JSON.
type Shape struct {
	Projection []string `json:"projection"`
	Filters    []Filter `json:"filters"`
	Order      []Order  `json:"order"`
	Complex    bool     `json:"complex"`
	Limit      bool     `json:"limit"`
	Offset     bool     `json:"offset"`
	Count      string   `json:"count"`
}

// Record is one shaped data request.
type Record struct {
	Time          time.Time
	RequestID     string
	Method        string
	Operation     string // schema.relation or schema.function
	Kind          string // relation or rpc
	ShapeID       string
	Shape         Shape
	DurationMS    float64
	TransactionMS *float64 // the database transaction (pool + SQL), when observed
	Failed        bool
}

var (
	name      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	hash      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	uuid      = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	operators = []string{"eq", "neq", "gt", "gte", "lt", "lte", "like", "ilike", "in", "is", "cs", "cd", "ov", "sl", "sr", "nxl", "nxr", "adj", "fts", "plfts", "phfts", "wfts", "unknown"}
)

type line struct {
	Event           string          `json:"event"`
	Line            *string         `json:"line"`
	Time            string          `json:"time"`
	RequestID       string          `json:"request_id"`
	Method          string          `json:"method"`
	Route           string          `json:"route"`
	Status          *int            `json:"status"`
	Outcome         string          `json:"outcome"`
	DurationMS      *float64        `json:"duration_ms"`
	Operation       string          `json:"operation"`
	Kind            string          `json:"operation_kind"`
	ShapeID         string          `json:"query_shape_id"`
	Shape           *Shape          `json:"query_shape"`
	DatabaseTimings json.RawMessage `json:"database_timings"`
}

// ParseLine reads one log line, raw or wrapped in a log envelope ({"line":
// "..."}). It reports false for anything but a valid shaped data request;
// unshaped is true for a valid data request without a shape.
func ParseLine(content string) (record Record, ok, unshaped bool) {
	var l line
	if json.Unmarshal([]byte(content), &l) != nil {
		return record, false, false
	}
	if l.Event != "data_api_request" && l.Line != nil {
		inner := *l.Line
		l = line{}
		if json.Unmarshal([]byte(inner), &l) != nil {
			return record, false, false
		}
	}
	if l.Event != "data_api_request" || (l.Route != "rest" && l.Route != "rpc") || l.DurationMS == nil || *l.DurationMS < 0 {
		return record, false, false
	}
	at, err := time.Parse(time.RFC3339Nano, l.Time)
	if err != nil || !uuid.MatchString(strings.ToLower(l.RequestID)) {
		return record, false, false
	}
	if l.Shape == nil {
		return record, false, true
	}
	if !validShape(l) {
		return record, false, false
	}
	record = Record{Time: at.UTC(), RequestID: strings.ToLower(l.RequestID), Method: l.Method, Operation: l.Operation, Kind: l.Kind, ShapeID: l.ShapeID, Shape: *l.Shape,
		DurationMS: *l.DurationMS, Failed: l.Outcome == "aborted" || (l.Status != nil && *l.Status >= 400)}
	record.TransactionMS = transaction(l.DatabaseTimings)
	return record, true, false
}

func validShape(l line) bool {
	s := l.Shape
	parts := strings.Split(l.Operation, ".")
	if len(parts) != 2 || !name.MatchString(parts[0]) || !name.MatchString(parts[1]) || !hash.MatchString(l.ShapeID) ||
		(l.Kind != "relation" && l.Kind != "rpc") || (l.Kind == "rpc") != (l.Route == "rpc") || len(s.Projection) > 64 || len(s.Filters) > 64 || len(s.Order) > 16 {
		return false
	}
	for _, f := range s.Filters {
		if !name.MatchString(f.Column) || !slices.Contains(operators, strings.TrimPrefix(f.Operator, "not.")) {
			return false
		}
	}
	for _, o := range s.Order {
		if !name.MatchString(o.Column) {
			return false
		}
	}
	raw, err := json.Marshal([]any{l.Method, l.Operation, l.Kind, s})
	sum := sha256.Sum256(raw)
	return err == nil && hex.EncodeToString(sum[:]) == l.ShapeID
}

func transaction(raw json.RawMessage) *float64 {
	var timings struct {
		State  string `json:"state"`
		Phases map[string]struct {
			DurationMS *float64 `json:"duration_ms"`
			Complete   bool     `json:"complete"`
		} `json:"phases"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &timings) != nil || timings.State != "observed" {
		return nil
	}
	phase, ok := timings.Phases["transaction"]
	if !ok || !phase.Complete || phase.DurationMS == nil || *phase.DurationMS < 0 {
		return nil
	}
	return phase.DurationMS
}

// Read feeds every line of a log stream to observe: server-sent events
// from the log API when sse, otherwise one record per line. It stops at the
// stream's end frame, the byte bound, or when observe returns false, and
// reports why a read was incomplete ("" when it was whole).
func Read(ctx context.Context, input io.Reader, sse bool, observe func(content string) bool) (partial string) {
	bounded := &io.LimitedReader{R: input, N: api.DataAPIDiagnosticsMaxBytes + 1}
	scanner := bufio.NewScanner(bounded)
	scanner.Buffer(make([]byte, 4096), api.LogRingBufferBytes)
	event, ended := "", false
	var data strings.Builder
	flush := func() bool {
		switch event {
		case "log", "":
			if data.Len() > 0 && !observe(data.String()) {
				partial = "record_limit"
				return false
			}
		case "gap":
			partial = "log_gap"
		case "end":
			ended = true
			return false
		default:
			partial = "stream_unavailable"
			return false
		}
		event = ""
		data.Reset()
		return true
	}
	for scanner.Scan() {
		if ctx.Err() != nil {
			return "timeout"
		}
		text := scanner.Text()
		if !sse {
			if strings.TrimSpace(text) != "" && !observe(text) {
				return "record_limit"
			}
			continue
		}
		if text == "" {
			if !flush() {
				return partial
			}
			continue
		}
		field, value, found := strings.Cut(text, ":")
		if !found || strings.HasPrefix(text, ":") {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
		}
	}
	switch {
	case ctx.Err() != nil:
		return "timeout"
	case bounded.N == 0:
		return "byte_limit"
	case scanner.Err() != nil:
		return "read_error"
	case sse && (event != "" || data.Len() > 0) && !flush():
		return partial
	case sse && !ended && partial == "":
		return "missing_end"
	}
	return partial
}

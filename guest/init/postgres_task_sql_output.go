package main

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"strconv"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// taskSQLMarkerReserve is held back from the output limit so the final
	// truncation marker line always fits.
	taskSQLMarkerReserve = 64
	// taskSQLMinHeaderReserve is the least of the limit that rows never use,
	// so command tags and column lists still print after rows stop.
	taskSQLMinHeaderReserve = 4 << 10
)

// taskSQLOutput writes a database task's results (ADR-20261204214006) as JSON
// lines in the shape of api.PostgresTaskSQLResult, and never more than its
// byte limit in all:
//   - each result keeps at most maxRows rows;
//   - rows stop for good once one would eat into the share of the limit kept
//     for headers (a sixteenth, at least taskSQLMinHeaderReserve): no later
//     row is kept, in this result or any after it, and each such result is
//     marked truncated, but its command tag and columns still print;
//   - once a whole line would pass the limit, a last marker line (empty
//     command, truncated) prints and nothing after it does.
type taskSQLOutput struct {
	w             io.Writer
	maxRows       int
	left          int
	headerReserve int
	rowsDone      bool
	stopped       bool
	line          *taskSQLLine
}

// taskSQLLine encodes like api.PostgresTaskSQLResult, with each row already
// encoded so the limit counts exactly what is printed.
type taskSQLLine struct {
	Command   string                      `json:"command"`
	Columns   []api.PostgresTaskSQLColumn `json:"columns"`
	Rows      []json.RawMessage           `json:"rows"`
	Truncated bool                        `json:"truncated"`
	NonUTF8   bool                        `json:"non_utf8,omitempty"`
	rowBytes  int
}

func newTaskSQLOutput(w io.Writer, maxRows, limit int) *taskSQLOutput {
	left := max(0, limit-taskSQLMarkerReserve)
	return &taskSQLOutput{w: w, maxRows: maxRows, left: left, headerReserve: min(left, max(left/16, taskSQLMinHeaderReserve))}
}

// begin starts a result with its columns; a result without rows (CREATE
// TABLE, INSERT without RETURNING) has none.
func (o *taskSQLOutput) begin(fields []pgconn.FieldDescription) {
	columns := make([]api.PostgresTaskSQLColumn, len(fields))
	for i, field := range fields {
		columns[i] = api.PostgresTaskSQLColumn{Name: field.Name, TypeOID: field.DataTypeOID}
	}
	o.line = &taskSQLLine{Columns: columns, Rows: []json.RawMessage{}}
}

// truncated reports whether the current result has dropped a row, so the
// rest of it will not print.
func (o *taskSQLOutput) truncated() bool {
	return o.line != nil && o.line.Truncated
}

// row keeps one row unless a cap stops it. values may be the reader's reused
// buffer: encoding copies it. A value that is not valid UTF-8 prints as \x
// and its bytes in hex, and marks the result non_utf8, because JSON would
// otherwise replace those bytes without a trace.
func (o *taskSQLOutput) row(values [][]byte) {
	line := o.line
	if line == nil || line.Truncated {
		return
	}
	if o.rowsDone || len(line.Rows) == o.maxRows {
		line.Truncated = true
		return
	}
	cells := make([]*string, len(values))
	nonUTF8 := false
	for i, value := range values {
		if value == nil {
			continue
		}
		text := string(value)
		if !utf8.Valid(value) {
			text, nonUTF8 = `\x`+hex.EncodeToString(value), true
		}
		cells[i] = &text
	}
	encoded, err := json.Marshal(cells)
	if err != nil || line.rowBytes+len(encoded)+1 > o.left-o.headerReserve {
		line.Truncated = true
		o.rowsDone = true
		return
	}
	line.rowBytes += len(encoded) + 1
	line.Rows = append(line.Rows, encoded)
	line.NonUTF8 = line.NonUTF8 || nonUTF8
}

// end prints the result under its command tag, or the truncation marker if
// the line would pass the limit. A write error is ignored, as for any task
// output: the client that stopped reading sees no more lines.
func (o *taskSQLOutput) end(tag string) {
	line := o.line
	o.line = nil
	if line == nil || o.stopped {
		return
	}
	line.Command = tag
	encoded, err := json.Marshal(line)
	if err != nil {
		return
	}
	if len(encoded)+1 > o.left {
		o.stopped = true
		marker, _ := json.Marshal(taskSQLLine{Columns: []api.PostgresTaskSQLColumn{}, Rows: []json.RawMessage{}, Truncated: true})
		_, _ = o.w.Write(append(marker, '\n'))
		return
	}
	o.left -= len(encoded) + 1
	_, _ = o.w.Write(append(encoded, '\n'))
}

// taskSQLNotices prints the server's notices (RAISE NOTICE, warnings) to
// stderr up to a byte limit, then one line saying the rest were dropped, so a
// script that raises in a loop cannot flood the task's output.
type taskSQLNotices struct {
	w       io.Writer
	limit   int
	left    int
	dropped bool
}

func newTaskSQLNotices(w io.Writer, limit int) *taskSQLNotices {
	return &taskSQLNotices{w: w, limit: limit, left: limit}
}

func (n *taskSQLNotices) notice(severity, message string) {
	if n.dropped {
		return
	}
	line := severity + ": " + message + "\n"
	if len(line) > n.left {
		n.dropped = true
		_, _ = io.WriteString(n.w, "further notices dropped: they passed the "+strconv.Itoa(n.limit)+"-byte limit\n")
		return
	}
	n.left -= len(line)
	_, _ = io.WriteString(n.w, line)
}

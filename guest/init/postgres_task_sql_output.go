package main

import (
	"encoding/json"
	"io"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

// taskSQLOutput writes a database task's results (ADR-20261204214006) as JSON
// lines in the shape of api.PostgresTaskSQLResult. Each result keeps at most
// maxRows rows, and the lines together hold at most budget bytes: once a row
// does not fit, no later row is kept, in this result or any after it, and
// each such result is marked truncated. Command tags and columns always
// print, so the caller still sees every statement that ran.
type taskSQLOutput struct {
	w       io.Writer
	maxRows int
	budget  int
	line    *taskSQLLine
}

// taskSQLLine encodes like api.PostgresTaskSQLResult, with each row already
// encoded so the byte budget counts exactly what is printed.
type taskSQLLine struct {
	Command   string                      `json:"command"`
	Columns   []api.PostgresTaskSQLColumn `json:"columns"`
	Rows      []json.RawMessage           `json:"rows"`
	Truncated bool                        `json:"truncated"`
	rowBytes  int
}

func newTaskSQLOutput(w io.Writer, maxRows, budget int) *taskSQLOutput {
	return &taskSQLOutput{w: w, maxRows: maxRows, budget: budget}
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

// row keeps one row unless a cap stops it. values may be the reader's reused
// buffer: encoding copies it.
func (o *taskSQLOutput) row(values [][]byte) {
	line := o.line
	if line == nil || line.Truncated {
		return
	}
	if len(line.Rows) == o.maxRows {
		line.Truncated = true
		return
	}
	cells := make([]*string, len(values))
	for i, value := range values {
		if value != nil {
			text := string(value)
			cells[i] = &text
		}
	}
	encoded, err := json.Marshal(cells)
	if err != nil || len(encoded)+1 > o.budget {
		line.Truncated = true
		o.budget = 0
		return
	}
	o.budget -= len(encoded) + 1
	line.rowBytes += len(encoded) + 1
	line.Rows = append(line.Rows, encoded)
}

// end prints the result under its command tag. A write error is ignored, as
// for any task output: the client that stopped reading sees no more lines.
func (o *taskSQLOutput) end(tag string) {
	line := o.line
	o.line = nil
	if line == nil {
		return
	}
	line.Command = tag
	encoded, err := json.Marshal(line)
	if err != nil {
		return
	}
	o.budget = max(0, o.budget-(len(encoded)+1-line.rowBytes))
	_, _ = o.w.Write(append(encoded, '\n'))
}

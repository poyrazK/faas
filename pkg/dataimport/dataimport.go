// Package dataimport reads CSV, JSON and NDJSON files for `gregale data-api
// import` (ADR-20261208120000) and turns their rows into batches: CSV text
// for PostgreSQL COPY on the owner path, or JSON arrays for the Data API on
// the RLS path. It has no network or database code, so it is tested alone.
package dataimport

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Format is a supported input format.
type Format string

const (
	CSV    Format = "csv"
	JSON   Format = "json"
	NDJSON Format = "ndjson"
)

// ParseFormat accepts a --format value; "" picks the format from the file's
// extension.
func ParseFormat(value, path string) (Format, error) {
	if value == "" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".csv":
			return CSV, nil
		case ".json":
			return JSON, nil
		case ".ndjson", ".jsonl":
			return NDJSON, nil
		}
		return "", fmt.Errorf("cannot tell the format of %s; pass --format csv, json or ndjson", path)
	}
	switch f := Format(strings.ToLower(value)); f {
	case CSV, JSON, NDJSON:
		return f, nil
	}
	return "", fmt.Errorf("--format must be csv, json or ndjson, not %q", value)
}

// Record is one input row. Line is where it starts in the file (CSV and
// NDJSON) or its 1-based position in the array (JSON). Values holds one
// entry per column: nil is SQL NULL, a string is text as written, and other
// JSON values keep their JSON type.
type Record struct {
	Line int
	// EndLine is where a CSV record that spans lines (a quoted newline)
	// ends; zero when it ends on Line.
	EndLine int
	Values  map[string]any
}

// RowError is a row the reader could not parse.
type RowError struct {
	Line int
	Err  error
}

func (e *RowError) Error() string { return fmt.Sprintf("line %d: %v", e.Line, e.Err) }
func (e *RowError) Unwrap() error { return e.Err }

// Reader yields records in file order.
type Reader interface {
	// Columns are the CSV header, or every key the JSON rows use, in the
	// order first seen. They are known before the first Next for CSV and
	// after Scan for JSON and NDJSON.
	Columns() []string
	// Next returns io.EOF after the last record.
	Next() (Record, error)
}

// NewReader reads r in format f. For JSON and NDJSON the caller runs Scan
// over the same file first to learn the columns, then passes them here.
func NewReader(r io.Reader, f Format, columns []string) (Reader, error) {
	switch f {
	case CSV:
		return newCSVReader(r)
	case JSON:
		return newJSONReader(r, columns)
	case NDJSON:
		return &ndjsonReader{scanner: newLineScanner(r), columns: columns}, nil
	}
	return nil, fmt.Errorf("unsupported format %q", f)
}

// Scan reads every JSON or NDJSON row once and returns the keys they use in
// first-seen order, and the number of rows. Keys a row leaves out are NULL in
// that row.
func Scan(r io.Reader, f Format) ([]string, int, error) {
	reader, err := NewReader(r, f, nil)
	if err != nil {
		return nil, 0, err
	}
	collector, ok := reader.(keyCollector)
	if !ok {
		return reader.Columns(), 0, nil
	}
	rows := 0
	for {
		_, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return collector.seenKeys(), rows, nil
		}
		if err != nil {
			return nil, rows, err
		}
		rows++
	}
}

type keyCollector interface{ seenKeys() []string }

type keys struct {
	order []string
	seen  map[string]bool
}

func (k *keys) add(object map[string]any) {
	if k.seen == nil {
		k.seen = map[string]bool{}
	}
	// A JSON object's own key order is not kept, so each row's new keys
	// are added sorted, which keeps the column order the same on every run.
	var added []string
	for name := range object {
		if !k.seen[name] {
			k.seen[name] = true
			added = append(added, name)
		}
	}
	sort.Strings(added)
	k.order = append(k.order, added...)
}

func (k *keys) seenKeys() []string { return k.order }

type csvReader struct {
	reader  *csv.Reader
	columns []string
	// raw holds the input from offset base on. encoding/csv returns "" for
	// both `,,` and `,"",`, so an empty field is looked up in the record's
	// own bytes: a quote where it starts makes it an empty string.
	raw         *bytes.Buffer
	base, start int64
	startLine   int
}

func newCSVReader(r io.Reader) (*csvReader, error) {
	raw := &bytes.Buffer{}
	reader := csv.NewReader(io.TeeReader(r, raw))
	reader.ReuseRecord = false
	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("the CSV file is empty; its first line must name the columns")
	}
	if err != nil {
		return nil, &RowError{Line: 1, Err: err}
	}
	seen := map[string]bool{}
	for i, name := range header {
		name = strings.TrimSpace(strings.TrimPrefix(name, "\xef\xbb\xbf"))
		if name == "" || seen[name] {
			return nil, &RowError{Line: 1, Err: fmt.Errorf("column %d of the header is empty or repeated", i+1)}
		}
		seen[name] = true
		header[i] = name
	}
	reader.FieldsPerRecord = len(header)
	c := &csvReader{reader: reader, columns: header, raw: raw, startLine: 1}
	c.advance()
	return c, nil
}

func (c *csvReader) Columns() []string { return c.columns }

// An empty CSV field is NULL, as in PostgreSQL's CSV COPY; a quoted empty
// field ("") is an empty string.
func (c *csvReader) Next() (Record, error) {
	fields, err := c.reader.Read()
	if errors.Is(err, io.EOF) {
		return Record{}, io.EOF
	}
	record := c.recordBytes()
	defer c.advance()
	if err != nil {
		var parseErr *csv.ParseError
		if errors.As(err, &parseErr) {
			return Record{}, &RowError{Line: parseErr.StartLine, Err: parseErr.Err}
		}
		return Record{}, err
	}
	line, _ := c.reader.FieldPos(0)
	values := make(map[string]any, len(fields))
	for i, field := range fields {
		if field == "" {
			values[c.columns[i]] = nil
			if c.quoted(record, i) {
				values[c.columns[i]] = ""
			}
		} else {
			values[c.columns[i]] = field
		}
	}
	end := 0
	if last := len(fields) - 1; last >= 0 {
		if at, _ := c.reader.FieldPos(last); at+strings.Count(fields[last], "\n") > line {
			end = at + strings.Count(fields[last], "\n")
		}
	}
	return Record{Line: line, EndLine: end, Values: values}, nil
}

// recordBytes is the input the last Read consumed: from where the record
// (with any blank lines before it) starts to where it ends.
func (c *csvReader) recordBytes() []byte {
	end := c.reader.InputOffset()
	all := c.raw.Bytes()
	return all[c.start-c.base : end-c.base]
}

// advance moves past the last record, dropping input no record needs.
func (c *csvReader) advance() {
	end := c.reader.InputOffset()
	c.startLine += bytes.Count(c.raw.Bytes()[c.start-c.base:end-c.base], []byte("\n"))
	c.raw.Next(int(end - c.base))
	c.base, c.start = end, end
}

// quoted reports whether field i of the record just read starts with a
// quote, using its line and column (FieldPos) within the record's bytes.
func (c *csvReader) quoted(record []byte, i int) bool {
	line, column := c.reader.FieldPos(i)
	at := 0
	for n := c.startLine; n < line; n++ {
		next := bytes.IndexByte(record[at:], '\n')
		if next < 0 {
			return false
		}
		at += next + 1
	}
	at += column - 1
	return at >= 0 && at < len(record) && record[at] == '"'
}

type jsonReader struct {
	decoder *json.Decoder
	columns []string
	keys    keys
	index   int
	done    bool
}

func newJSONReader(r io.Reader, columns []string) (*jsonReader, error) {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("the JSON file must hold an array of objects: %w", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '[' {
		return nil, errors.New("the JSON file must hold an array of objects")
	}
	return &jsonReader{decoder: decoder, columns: columns}, nil
}

func (j *jsonReader) Columns() []string  { return j.columns }
func (j *jsonReader) seenKeys() []string { return j.keys.seenKeys() }

func (j *jsonReader) Next() (Record, error) {
	if j.done || !j.decoder.More() {
		j.done = true
		return Record{}, io.EOF
	}
	j.index++
	var object map[string]any
	if err := j.decoder.Decode(&object); err != nil || object == nil {
		if err == nil {
			err = errors.New("not an object")
		}
		j.done = true
		return Record{}, &RowError{Line: j.index, Err: err}
	}
	j.keys.add(object)
	return Record{Line: j.index, Values: object}, nil
}

type ndjsonReader struct {
	scanner *lineScanner
	columns []string
	keys    keys
}

func (n *ndjsonReader) Columns() []string  { return n.columns }
func (n *ndjsonReader) seenKeys() []string { return n.keys.seenKeys() }

func (n *ndjsonReader) Next() (Record, error) {
	for {
		line, text, err := n.scanner.next()
		if err != nil {
			return Record{}, err
		}
		if len(bytes.TrimSpace(text)) == 0 {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(text))
		decoder.UseNumber()
		var object map[string]any
		if err := decoder.Decode(&object); err != nil || object == nil {
			if err == nil {
				err = errors.New("not an object")
			}
			return Record{}, &RowError{Line: line, Err: err}
		}
		n.keys.add(object)
		return Record{Line: line, Values: object}, nil
	}
}

// MaxLineBytes bounds one NDJSON line.
const MaxLineBytes = api.DataAPIImportMaxLineBytes

type lineScanner struct {
	scanner *bufio.Scanner
	line    int
}

func newLineScanner(r io.Reader) *lineScanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), MaxLineBytes)
	return &lineScanner{scanner: scanner}
}

func (l *lineScanner) next() (int, []byte, error) {
	if !l.scanner.Scan() {
		if err := l.scanner.Err(); err != nil {
			return 0, nil, &RowError{Line: l.line + 1, Err: err}
		}
		return 0, nil, io.EOF
	}
	l.line++
	return l.line, l.scanner.Bytes(), nil
}

// CSVValue renders one value as a PostgreSQL CSV COPY field. NULL is an
// unquoted empty field; everything else is quoted, so an empty string stays
// an empty string. Objects and arrays become their JSON text, for json and
// jsonb columns.
func CSVValue(value any) (string, bool, error) {
	switch v := value.(type) {
	case nil:
		return "", false, nil
	case string:
		return v, true, nil
	case json.Number:
		return v.String(), true, nil
	case bool:
		return strconv.FormatBool(v), true, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true, nil
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return "", false, err
		}
		return string(encoded), true, nil
	}
}

// AppendCSVRow appends one COPY row in columns' order. A key the record
// does not have is NULL.
func AppendCSVRow(buf []byte, columns []string, record Record) ([]byte, error) {
	for i, column := range columns {
		if i > 0 {
			buf = append(buf, ',')
		}
		text, quoted, err := CSVValue(record.Values[column])
		if err != nil {
			return buf, &RowError{Line: record.Line, Err: fmt.Errorf("column %s: %w", column, err)}
		}
		if quoted {
			buf = append(buf, '"')
			buf = append(buf, strings.ReplaceAll(text, `"`, `""`)...)
			buf = append(buf, '"')
		}
	}
	return append(buf, '\n'), nil
}

// UnknownColumns lists input columns the table does not have.
func UnknownColumns(input, table []string) []string {
	known := map[string]bool{}
	for _, name := range table {
		known[name] = true
	}
	var unknown []string
	for _, name := range input {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	return unknown
}

// Batch is a run of records that commits, or fails, together.
type Batch struct {
	Records []Record
	Bytes   int
}

// FirstLine and LastLine name the batch's records in the file.
func (b Batch) FirstLine() int { return b.Records[0].Line }
func (b Batch) LastLine() int {
	last := b.Records[len(b.Records)-1]
	return max(last.Line, last.EndLine)
}

// Batches groups records into batches of at most maxRows records and about
// maxBytes of encoded size (a single larger record is a batch of its own).
// size returns a record's encoded size. Records at or before skipThrough are
// skipped (resume). Each batch is passed to yield; an error from yield or
// the reader stops the run.
func Batches(reader Reader, maxRows, maxBytes, skipThrough int, size func(Record) (int, error), yield func(Batch) error) error {
	var batch Batch
	flush := func() error {
		if len(batch.Records) == 0 {
			return nil
		}
		err := yield(batch)
		batch = Batch{}
		return err
	}
	for {
		record, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return flush()
		}
		if err != nil {
			return err
		}
		if record.Line <= skipThrough {
			continue
		}
		n, err := size(record)
		if err != nil {
			return err
		}
		if len(batch.Records) > 0 && (len(batch.Records) >= maxRows || batch.Bytes+n > maxBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		batch.Records = append(batch.Records, record)
		batch.Bytes += n
	}
}

// CopyErrorRow finds the batch-relative row PostgreSQL names in a COPY
// error's context ("COPY notes, line 3, column body: ..."), 1-based, or 0.
func CopyErrorRow(where string) int {
	const marker = ", line "
	at := strings.Index(where, marker)
	if !strings.HasPrefix(where, "COPY ") || at < 0 {
		return 0
	}
	rest := where[at+len(marker):]
	end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
	if end < 0 {
		end = len(rest)
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 0
	}
	return n
}

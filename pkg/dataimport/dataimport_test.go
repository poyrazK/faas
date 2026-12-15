package dataimport_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/dataimport"
)

func TestParseFormat(t *testing.T) {
	cases := []struct{ value, path, want, err string }{
		{"", "rows.csv", "csv", ""},
		{"", "rows.JSON", "json", ""},
		{"", "rows.jsonl", "ndjson", ""},
		{"", "rows.ndjson", "ndjson", ""},
		{"NDJSON", "rows.txt", "ndjson", ""},
		{"", "rows.txt", "", "--format"},
		{"xml", "rows.csv", "", "csv, json or ndjson"},
	}
	for _, tc := range cases {
		got, err := dataimport.ParseFormat(tc.value, tc.path)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q %q: err = %v, want %q", tc.value, tc.path, err, tc.err)
			}
			continue
		}
		if err != nil || string(got) != tc.want {
			t.Errorf("%q %q = %q, %v; want %q", tc.value, tc.path, got, err, tc.want)
		}
	}
}

func readAll(t *testing.T, input string, format dataimport.Format) ([]string, []dataimport.Record, error) {
	t.Helper()
	var columns []string
	if format != dataimport.CSV {
		var err error
		if columns, _, err = dataimport.Scan(strings.NewReader(input), format); err != nil {
			return nil, nil, err
		}
	}
	reader, err := dataimport.NewReader(strings.NewReader(input), format, columns)
	if err != nil {
		return nil, nil, err
	}
	var records []dataimport.Record
	for {
		record, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return reader.Columns(), records, nil
		}
		if err != nil {
			return reader.Columns(), records, err
		}
		records = append(records, record)
	}
}

func TestReadersKeepLinesNullsAndTypes(t *testing.T) {
	columns, records, err := readAll(t, "\xef\xbb\xbfid,body,note\n1,\"hello, world\",\n2,\"multi\nline\",\"\"\n", dataimport.CSV)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(columns, []string{"id", "body", "note"}) {
		t.Fatalf("columns = %v", columns)
	}
	if records[0].Line != 2 || records[1].Line != 3 || records[0].Values["note"] != nil || records[1].Values["note"] != "" || records[1].Values["body"] != "multi\nline" {
		t.Fatalf("csv records = %+v", records)
	}

	columns, records, err = readAll(t, `[{"id": 1, "tags": ["a"]}, {"id": 2, "body": null, "extra": true}]`, dataimport.JSON)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(columns, []string{"id", "tags", "body", "extra"}) || records[1].Line != 2 {
		t.Fatalf("json columns = %v records = %+v", columns, records)
	}

	columns, records, err = readAll(t, "{\"id\":1}\n\n{\"id\":2,\"body\":\"x\"}\n", dataimport.NDJSON)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(columns, []string{"id", "body"}) || records[1].Line != 3 {
		t.Fatalf("ndjson columns = %v records = %+v", columns, records)
	}
}

func TestReadersReportTheFailingLine(t *testing.T) {
	cases := []struct {
		name, input string
		format      dataimport.Format
		line        int
	}{
		{"csv field count", "a,b\n1,2\n3\n", dataimport.CSV, 3},
		{"csv bare quote", "a\n1\nx\"y\n", dataimport.CSV, 3},
		{"ndjson syntax", "{\"a\":1}\n{\"a\":\n", dataimport.NDJSON, 2},
		{"ndjson not an object", "{\"a\":1}\n[1]\n", dataimport.NDJSON, 2},
		{"json not an object", `[{"a":1}, 7]`, dataimport.JSON, 2},
	}
	for _, tc := range cases {
		_, _, err := readAll(t, tc.input, tc.format)
		var rowErr *dataimport.RowError
		if !errors.As(err, &rowErr) || rowErr.Line != tc.line {
			t.Errorf("%s: err = %v, want line %d", tc.name, err, tc.line)
		}
	}
	for _, bad := range []string{"", "a,a\n1,2\n", "a,\n1,2\n"} {
		if _, _, err := readAll(t, bad, dataimport.CSV); err == nil {
			t.Errorf("csv header %q accepted", bad)
		}
	}
	if _, _, err := readAll(t, `{"a":1}`, dataimport.JSON); err == nil {
		t.Error("a JSON object instead of an array was accepted")
	}
}

func TestAppendCSVRowQuotesValuesAndLeavesNullBare(t *testing.T) {
	_, records, err := readAll(t, `[{"a": "say \"hi\"", "b": null, "c": 1.50, "d": true, "e": {"k": [1]}, "f": ""}]`, dataimport.JSON)
	if err != nil {
		t.Fatal(err)
	}
	got, err := dataimport.AppendCSVRow(nil, []string{"a", "b", "c", "d", "e", "f", "missing"}, records[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `"say ""hi""",,"1.50","true","{""k"":[1]}","",` + "\n"; string(got) != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
}

func TestBatchesSplitByRowsAndBytesAndSkipForResume(t *testing.T) {
	input := "n\n1\n2\n3\n4\n5\n"
	reader, _ := dataimport.NewReader(strings.NewReader(input), dataimport.CSV, nil)
	var got [][2]int
	err := dataimport.Batches(reader, 2, 1000, 3, func(dataimport.Record) (int, error) { return 10, nil }, func(b dataimport.Batch) error {
		got = append(got, [2]int{b.FirstLine(), b.LastLine()})
		return nil
	})
	if err != nil || !reflect.DeepEqual(got, [][2]int{{4, 5}, {6, 6}}) {
		t.Fatalf("batches = %v, %v (lines 2–3 were committed before)", got, err)
	}
	reader, _ = dataimport.NewReader(strings.NewReader(input), dataimport.CSV, nil)
	got = nil
	_ = dataimport.Batches(reader, 100, 25, 0, func(dataimport.Record) (int, error) { return 10, nil }, func(b dataimport.Batch) error {
		got = append(got, [2]int{b.FirstLine(), b.LastLine()})
		return nil
	})
	if !reflect.DeepEqual(got, [][2]int{{2, 3}, {4, 5}, {6, 6}}) {
		t.Fatalf("byte batches = %v", got)
	}
	reader, _ = dataimport.NewReader(strings.NewReader(input), dataimport.CSV, nil)
	stop := errors.New("stop")
	if err := dataimport.Batches(reader, 1, 1000, 0, func(dataimport.Record) (int, error) { return 1, nil }, func(dataimport.Batch) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("yield error = %v", err)
	}
}

func TestCopyErrorRow(t *testing.T) {
	cases := map[string]int{
		`COPY notes, line 3, column rank: "x"`: 3,
		"COPY notes, line 12":                  12,
		"SQL statement":                        0,
		"COPY notes":                           0,
	}
	for where, want := range cases {
		if got := dataimport.CopyErrorRow(where); got != want {
			t.Errorf("%q = %d, want %d", where, got, want)
		}
	}
}

func TestUnknownColumns(t *testing.T) {
	if got := dataimport.UnknownColumns([]string{"id", "body", "nope"}, []string{"id", "body"}); !reflect.DeepEqual(got, []string{"nope"}) {
		t.Fatalf("unknown = %v", got)
	}
}

func TestProgressRefusesAChangedFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rows.csv")
	if err := os.WriteFile(file, []byte("a\n1\n2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := dataimport.LoadProgress(file, "api.notes", openFile); err != nil || p.CommittedLine != 0 {
		t.Fatalf("no progress = %+v, %v", p, err)
	}
	f, err := openFile(file)
	if err != nil {
		t.Fatal(err)
	}
	h := dataimport.NewPrefixHasher(f)
	sum, err := h.Through(2)
	_ = h.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := dataimport.SaveProgress(dataimport.Progress{Target: "api.notes", File: file, PrefixSHA256: sum, CommittedLine: 2, CommittedRows: 1}); err != nil {
		t.Fatal(err)
	}
	if p, err := dataimport.LoadProgress(file, "api.notes", openFile); err != nil || p.CommittedLine != 2 {
		t.Fatalf("progress = %+v, %v", p, err)
	}
	if p, _ := dataimport.LoadProgress(file, "api.other", openFile); p.CommittedLine != 0 {
		t.Fatalf("another table must not share progress: %+v", p)
	}
	// Fixing a line after the committed ones (and growing the file) is fine.
	if err := os.WriteFile(file, []byte("a\n1\n2 fixed\n3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := dataimport.LoadProgress(file, "api.notes", openFile); err != nil || p.CommittedLine != 2 {
		t.Fatalf("after a fix past the committed lines: %+v, %v", p, err)
	}
	if err := os.WriteFile(file, []byte("a\n9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dataimport.LoadProgress(file, "api.notes", openFile); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed file: %v", err)
	}
	if err := dataimport.ClearProgress(file, "api.notes"); err != nil {
		t.Fatal(err)
	}
	if err := dataimport.ClearProgress(file, "api.notes"); err != nil {
		t.Fatal(err)
	}
}

// A CSV record with a quoted newline ends lines after it starts; resume
// progress must cover all of it, so an edit to its later lines is caught.
func TestCSVRecordEndLine(t *testing.T) {
	reader, err := dataimport.NewReader(strings.NewReader("a,b\n1,\"x\ny\nz\"\n2,w\n"), dataimport.CSV, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := reader.Next()
	if err != nil {
		t.Fatal(err)
	}
	second, err := reader.Next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Line != 2 || first.EndLine != 4 || second.Line != 5 || second.EndLine != 0 {
		t.Fatalf("lines: first %d-%d, second %d-%d", first.Line, first.EndLine, second.Line, second.EndLine)
	}
	if got := (dataimport.Batch{Records: []dataimport.Record{first}}).LastLine(); got != 4 {
		t.Fatalf("LastLine = %d, want 4", got)
	}
}

// A quoted empty field ("") is an empty string and an empty field is NULL,
// as in PostgreSQL CSV COPY, also after blank lines and multi-line fields.
func TestCSVQuotedEmptyIsEmptyString(t *testing.T) {
	input := "id,bio,note\n1,\"\",\n\n2,,\"\"\n3,\"a\nb\",\"\"\n"
	reader, err := dataimport.NewReader(strings.NewReader(input), dataimport.CSV, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"id": "1", "bio": "", "note": nil},
		{"id": "2", "bio": nil, "note": ""},
		{"id": "3", "bio": "a\nb", "note": ""},
	}
	for i, w := range want {
		got, err := reader.Next()
		if err != nil {
			t.Fatalf("row %d: %v", i+1, err)
		}
		if !reflect.DeepEqual(got.Values, w) {
			t.Errorf("row %d = %#v, want %#v", i+1, got.Values, w)
		}
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("after the rows: %v", err)
	}
}

// openFile opens fixtures the tests write under t.TempDir.
func openFile(path string) (io.ReadCloser, error) {
	return os.Open(path) //nolint:forbidigo // test fixture under t.TempDir, not a customer path
}

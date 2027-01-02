// adr: 20270101182500 — reading event history of other analytics tools.
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Import file formats.
const (
	insightImportPostHog  = "posthog"
	insightImportMixpanel = "mixpanel"
	insightImportGregale  = "gregale"
	insightImportCSV      = "csv"
)

// insightImportRecord is one event as its file has it. key identifies the
// event in its tool, so an event exported twice counts once; 0 is none.
type insightImportRecord struct {
	event, subject, customerID, customerRef string
	at                                      time.Time
	value                                   any
	props                                   map[string]any
	key                                     uint64
	// anonymous is the identifier subject had before this sign-in.
	anonymous string
	badTime   bool
}

// insightImportFile reads one file's records. Close checks nothing: the
// digest is complete once next returned io.EOF.
type insightImportFile struct {
	format string
	file   *os.File
	raw    io.Reader
	digest hash.Hash
	next   func() (insightImportRecord, error)
	record int
}

// openInsightImportFile opens path, plain or gzipped. An empty format is
// detected from the first record.
func openInsightImportFile(path, format string, zone *time.Location) (*insightImportFile, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	f := &insightImportFile{file: file, digest: sha256.New(), format: format}
	f.raw = io.TeeReader(file, f.digest)
	if err := f.open(zone); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	read := f.next
	f.next = func() (insightImportRecord, error) {
		rec, err := read()
		if errors.Is(err, io.EOF) {
			// The decompressor and the decoders may stop before the file's end.
			if _, err := io.Copy(io.Discard, f.raw); err != nil {
				return rec, fmt.Errorf("%s: %w", path, err)
			}
			return rec, io.EOF
		}
		f.record++
		if err != nil {
			return rec, fmt.Errorf("%s, record %d: %w", path, f.record, err)
		}
		return rec, nil
	}
	return f, nil
}

func (f *insightImportFile) open(zone *time.Location) error {
	in := bufio.NewReaderSize(f.raw, 1<<16)
	if magic, _ := in.Peek(2); bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		gz, err := gzip.NewReader(in)
		if err != nil {
			return err
		}
		in = bufio.NewReaderSize(gz, 1<<16)
	}
	if bom, _ := in.Peek(3); bytes.Equal(bom, []byte("\xef\xbb\xbf")) {
		_, _ = in.Discard(3)
	}
	first, err := firstInsightImportByte(in)
	if err != nil {
		return err
	}
	if first != '{' && first != '[' {
		if f.format != "" && f.format != insightImportCSV {
			return fmt.Errorf("this is not %s JSON; each line must be one event", f.format)
		}
		f.format = insightImportCSV
		return f.openCSV(in, zone)
	}
	if f.format == insightImportCSV {
		return errors.New("this is JSON, not CSV")
	}
	return f.openJSON(in, first == '[', zone)
}

func firstInsightImportByte(in *bufio.Reader) (byte, error) {
	for {
		b, err := in.ReadByte()
		if errors.Is(err, io.EOF) {
			return 0, errors.New("the file is empty")
		}
		if err != nil {
			return 0, err
		}
		if b != ' ' && b != '\n' && b != '\r' && b != '\t' {
			return b, in.UnreadByte()
		}
	}
}

// openJSON reads one JSON object per line, or one array of them.
func (f *insightImportFile) openJSON(in io.Reader, array bool, zone *time.Location) error {
	dec := json.NewDecoder(in)
	dec.UseNumber()
	if array {
		if _, err := dec.Token(); err != nil {
			return err
		}
	}
	read := func() (map[string]any, error) {
		if array && !dec.More() {
			// A cut-off array has no end: that is an error, not the end.
			if _, err := dec.Token(); err != nil {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, io.EOF
		}
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			return nil, err
		}
		return obj, nil
	}
	first, err := read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("the file has no events")
		}
		return err
	}
	if f.format == "" {
		if f.format = detectInsightImportJSON(first); f.format == "" {
			return errors.New("this is not a PostHog, Mixpanel or Gregale export; name the format with --format if it is one")
		}
	}
	pending := first
	f.next = func() (insightImportRecord, error) {
		obj := pending
		if pending = nil; obj == nil {
			if obj, err = read(); err != nil {
				return insightImportRecord{}, err
			}
		}
		return insightImportJSONRecord(f.format, obj, zone), nil
	}
	return nil
}

func detectInsightImportJSON(obj map[string]any) string {
	props := insightImportProps(obj["properties"])
	switch {
	case obj["event"] != nil && props["time"] != nil && obj["timestamp"] == nil:
		return insightImportMixpanel
	case obj["event"] != nil && obj["timestamp"] != nil:
		return insightImportPostHog
	case obj["name"] != nil && obj["at"] != nil:
		return insightImportGregale
	}
	return ""
}

// insightImportProps: PostHog writes properties as an object or as JSON in a
// string, by export kind.
func insightImportProps(v any) map[string]any {
	switch v := v.(type) {
	case map[string]any:
		return v
	case string:
		dec := json.NewDecoder(strings.NewReader(v))
		dec.UseNumber()
		var out map[string]any
		if dec.Decode(&out) == nil {
			return out
		}
	}
	return nil
}

func insightImportJSONRecord(format string, obj map[string]any, zone *time.Location) insightImportRecord {
	rec := insightImportRecord{props: insightImportProps(obj["properties"])}
	var when any
	var key string
	switch format {
	case insightImportMixpanel:
		rec.event, rec.subject = insightImportText(obj["event"]), insightImportText(rec.props["distinct_id"])
		when = rec.props["time"]
		if id := insightImportText(rec.props["$insert_id"]); id != "" {
			key = strings.Join([]string{rec.event, rec.subject, insightImportText(when), id}, "\x00")
		}
	case insightImportPostHog:
		rec.event, rec.subject = insightImportText(obj["event"]), insightImportText(obj["distinct_id"])
		when, key = obj["timestamp"], insightImportText(obj["uuid"])
		if rec.event == "$identify" {
			rec.anonymous = insightImportText(rec.props["$anon_distinct_id"])
		}
	default:
		rec.event, rec.subject = insightImportText(obj["name"]), insightImportText(obj["subject"])
		rec.customerID, rec.customerRef = insightImportText(obj["customer_id"]), insightImportText(obj["customer_ref"])
		when, rec.value = obj["at"], obj["value"]
	}
	at, ok := insightImportTime(when, zone, format == insightImportMixpanel)
	rec.at, rec.badTime, rec.key = at, !ok, insightImportKey(key)
	return rec
}

func insightImportKey(s string) uint64 {
	if s == "" {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64() | 1
}

// insightImportCSVColumns are the accepted names of the columns that are not
// properties.
var insightImportCSVColumns = map[string][]string{
	"event":        {"event", "name", "event_name"},
	"time":         {"timestamp", "time", "at"},
	"subject":      {"distinct_id", "subject", "user_id"},
	"customer_id":  {"customer_id"},
	"customer_ref": {"customer_ref"},
	"value":        {"value"},
	"id":           {"uuid", "$insert_id", "insert_id"},
}

func (f *insightImportFile) openCSV(in io.Reader, zone *time.Location) error {
	rows := csv.NewReader(in)
	header, err := rows.Read()
	if err != nil {
		return err
	}
	used, at := map[int]bool{}, map[string]int{}
	for role, names := range insightImportCSVColumns {
		at[role] = -1
		for _, name := range names {
			for i, column := range header {
				if at[role] < 0 && strings.EqualFold(strings.TrimSpace(column), name) {
					at[role], used[i] = i, true
				}
			}
		}
	}
	if at["event"] < 0 || at["time"] < 0 {
		return errors.New("a CSV file needs a header with an event and a timestamp column")
	}
	f.next = func() (insightImportRecord, error) {
		row, err := rows.Read()
		if err != nil {
			return insightImportRecord{}, err
		}
		cell := func(role string) string {
			if at[role] < 0 {
				return ""
			}
			return row[at[role]]
		}
		rec := insightImportRecord{event: cell("event"), subject: cell("subject"), customerID: cell("customer_id"), customerRef: cell("customer_ref"),
			value: cell("value"), props: map[string]any{}, key: insightImportKey(cell("id"))}
		for i, v := range row {
			if !used[i] {
				rec.props[header[i]] = v
			}
		}
		var ok bool
		rec.at, ok = insightImportTime(cell("time"), zone, false)
		rec.badTime = !ok
		return rec, nil
	}
	return nil
}

// insightImportText is a scalar as text; objects, arrays and null are none.
func insightImportText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

var insightImportTimeLayouts = []string{
	time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999 MST",
}

var insightImportLocalLayouts = []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02"}

// insightImportTime reads an ISO 8601 time, or Unix seconds or milliseconds.
// zone is the clock of times that do not name one. Unix times are UTC, except
// with localUnix: Mixpanel projects created before 2023 export Unix seconds of
// the project's local clock.
func insightImportTime(v any, zone *time.Location, localUnix bool) (time.Time, bool) {
	raw := strings.TrimSpace(insightImportText(v))
	if n, err := strconv.ParseFloat(raw, 64); err == nil && n > 0 && n < 1e14 {
		if n >= 1e11 {
			n /= 1000
		}
		t := time.UnixMilli(int64(n * 1000)).UTC()
		if localUnix && zone != time.UTC {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), zone).UTC()
		}
		return t, true
	}
	for _, layout := range insightImportTimeLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	for _, layout := range insightImportLocalLayouts {
		if t, err := time.ParseInLocation(layout, raw, zone); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

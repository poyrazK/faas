// adr: 20261231180000 — broker records of any kind are stored and delivered
// unchanged, with their key.

package sched

import (
	"encoding/json"
	"errors"
	"maps"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestStoreTriggerRecordKeepsAnyPayload(t *testing.T) {
	jsonbRefuses := func(payload []byte) error {
		if string(payload) == `{"a":"\u0000"}` {
			return &pgconn.PgError{Code: "22P05"}
		}
		return nil
	}
	for name, tc := range map[string]struct {
		payload string
		encoded bool
	}{
		"json":              {payload: `{"n":1}`},
		"a json string":     {payload: `"cGxhaW4="`},
		"text":              {payload: "plain text", encoded: true},
		"empty":             {payload: "", encoded: true},
		"binary":            {payload: "\xff\x00", encoded: true},
		"json jsonb cannot": {payload: `{"a":"\u0000"}`, encoded: true},
	} {
		t.Run(name, func(t *testing.T) {
			rec := SourceRecord{Payload: []byte(tc.payload), Metadata: map[string]any{"offset": 7}}
			var payload, metadata []byte
			err := storeTriggerRecord(rec, func(p, _, m []byte) error {
				if !json.Valid(p) || !json.Valid(m) {
					t.Fatalf("stored payload %q metadata %q, which jsonb refuses", p, m)
				}
				payload, metadata = p, m
				return jsonbRefuses(p)
			})
			if err != nil {
				t.Fatal(err)
			}
			var meta map[string]any
			if err := json.Unmarshal(metadata, &meta); err != nil {
				t.Fatal(err)
			}
			if _, encoded := meta[payloadEncodingKey]; encoded != tc.encoded {
				t.Fatalf("metadata = %s, want encoded %t", metadata, tc.encoded)
			}
			got, err := decodeStoredPayload(payload, meta)
			if err != nil || string(got) != tc.payload {
				t.Fatalf("read back %q, %v; want %q", got, err, tc.payload)
			}
			if len(meta) != 1 || len(rec.Metadata) != 1 {
				t.Fatalf("metadata after reading = %v, record's = %v; want only the offset", meta, rec.Metadata)
			}
		})
	}
}

func TestStoreTriggerRecordReportsOtherErrors(t *testing.T) {
	down, calls := errors.New("connection refused"), 0
	err := storeTriggerRecord(SourceRecord{Payload: []byte(`{}`)}, func(_, _, _ []byte) error { calls++; return down })
	if !errors.Is(err, down) || calls != 1 {
		t.Fatalf("err = %v after %d inserts, want the first error", err, calls)
	}
}

func TestStoredHeadersReplaceNUL(t *testing.T) {
	headers := map[string]string{"a": "x\x00y", "b": "z"}
	if got := string(storedHeaders(headers)); got != "{\"a\":\"x\uFFFDy\",\"b\":\"z\"}" {
		t.Fatalf("stored headers = %s", got)
	}
	if headers["a"] != "x\x00y" {
		t.Fatal("the record's own headers changed")
	}
}

func TestRecordDeliveryHeaders(t *testing.T) {
	for name, tc := range map[string]struct {
		key  []byte
		want map[string]string
	}{
		"text key":         {key: []byte("order-1"), want: map[string]string{"X-Gregale-Record-Key": "order-1"}},
		"unicode key":      {key: []byte("é"), want: map[string]string{"X-Gregale-Record-Key-Base64": "w6k="}},
		"key with spaces":  {key: []byte(" a "), want: map[string]string{"X-Gregale-Record-Key-Base64": "IGEg"}},
		"binary key":       {key: []byte{0, 0xff}, want: map[string]string{"X-Gregale-Record-Key-Base64": "AP8="}},
		"empty key":        {key: []byte{}, want: map[string]string{"X-Gregale-Record-Key-Base64": ""}},
		"record without a": {want: map[string]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := SourceRecord{Headers: map[string]string{"x-tenant": "acme", "not a header": "v", "x-bad": "a\nb"}, Metadata: map[string]any{}}
			if tc.key != nil {
				setRecordKey(rec.Metadata, tc.key)
			}
			tc.want["x-tenant"] = "acme"
			if got := recordDeliveryHeaders(rec); !maps.Equal(got, tc.want) {
				t.Fatalf("headers = %v, want %v", got, tc.want)
			}
		})
	}
}

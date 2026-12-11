package mcpmanagement

import (
	"encoding/json"
	"net/url"
	"testing"
)

// A read-only function takes scalars and JSON objects (a history function's
// row_key, passed to its jsonb parameter); arrays need the write function.
func TestDataFunctionQuery(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		want       url.Values
		fails      bool
	}{
		{name: "scalars", args: `{"q":"milk","limit":5,"done":true}`, want: url.Values{"q": {"milk"}, "limit": {"5"}, "done": {"true"}}},
		{name: "object as JSON text", args: `{"row_key":{"id":"old-1"}}`, want: url.Values{"row_key": {`{"id":"old-1"}`}}},
		{name: "big integers keep their digits", args: `{"n":12345678901234567890,"row_key":{"id":9007199254740993, "f":1.5}}`, want: url.Values{"n": {"12345678901234567890"}, "row_key": {`{"id":9007199254740993,"f":1.5}`}}},
		{name: "null is left out", args: `{"q":null}`, want: url.Values{}},
		{name: "array refused", args: `{"ids":[1,2]}`, fails: true},
		{name: "not an object", args: `[1]`, fails: true},
		{name: "null arguments are none", args: `null`, want: url.Values{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, err := dataFunctionQuery(json.RawMessage(tc.args))
			if tc.fails {
				if err == nil {
					t.Fatalf("got %q, want an error", query)
				}
				return
			}
			got, perr := url.ParseQuery(query)
			if err != nil || perr != nil || got.Encode() != tc.want.Encode() {
				t.Fatalf("got %q %v, want %q", query, err, tc.want.Encode())
			}
		})
	}
}

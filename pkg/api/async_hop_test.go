package api

import (
	"encoding/json"
	"testing"
)

func TestParseAsyncHop(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0}, {"0", 0}, {"-3", 0}, {"abc", 0}, {"1.5", 0},
		{"1", 1}, {" 7 ", 7}, {"007", 7}, {"16", 16},
		{"17", AsyncHopLimit + 1}, {"999999", AsyncHopLimit + 1}, {"99999999999999999999", AsyncHopLimit + 1},
	}
	for _, c := range cases {
		if got := ParseAsyncHop(c.in); got != c.want {
			t.Errorf("ParseAsyncHop(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestNextAsyncHop(t *testing.T) {
	for in, want := range map[string]int{"": 1, "x": 1, "1": 2, "15": 16, "16": 17, "40": 17} {
		if got := NextAsyncHop(in); got != want {
			t.Errorf("NextAsyncHop(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestWithAsyncHopReplacesAnyCase(t *testing.T) {
	stamped, err := WithAsyncHop(json.RawMessage(`{"x-gregale-async-hop":"3","X-Other":"a"}`), 4)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]string
	if err := json.Unmarshal(stamped, &values); err != nil {
		t.Fatal(err)
	}
	if len(values) != 2 || values[AsyncHopHeader] != "4" || values["X-Other"] != "a" {
		t.Fatalf("stamped = %v", values)
	}
	if got := AsyncHopFromHeaders(stamped); got != 4 {
		t.Fatalf("AsyncHopFromHeaders = %d, want 4", got)
	}
	if got := AsyncHopFromHeaders(json.RawMessage(`{"x-gregale-async-hop":"12"}`)); got != 12 {
		t.Fatalf("lower-case header hop = %d, want 12", got)
	}
	if stamped, err := WithAsyncHop(nil, 1); err != nil || AsyncHopFromHeaders(stamped) != 1 {
		t.Fatalf("WithAsyncHop(nil) = %s, %v", stamped, err)
	}
}

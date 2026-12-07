package gateway

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// onlyReader hides a body's other methods, so the request's length is
// unknown to the reader under test when asked.
type onlyReader struct{ io.Reader }

// adr: 20261202210153 amendment 7 — the in-path body is read once per
// request and further only when a check asks for more: kind=waf rules
// get their first EdgeWAFMaxInlineBodyBytes, the emergency check up to
// EdgeWAFEmergencyMaxBodyBytes, and the app always receives the body whole.
func TestWAFInlineBodyReadLimits(t *testing.T) {
	small, big := api.EdgeWAFMaxInlineBodyBytes, api.EdgeWAFEmergencyMaxBodyBytes
	for _, tc := range []struct {
		name          string
		size          int
		unknownLength bool
		limits        []int
	}{
		{"short body", 100, false, []int{small, big}},
		{"small then big", 10 << 10, false, []int{small, big}},
		{"big then small", 10 << 10, false, []int{big, small}},
		{"unknown length, small then big", 3 << 10, true, []int{small, big}},
		{"past the big bound", big + 5000, false, []int{small, big}},
		{"past the big bound, unknown length", big + 5000, true, []int{big, small}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Repeat("abcdefghij", tc.size/10+1)[:tc.size]
			r := httptest.NewRequest("POST", "/", strings.NewReader(body))
			if tc.unknownLength {
				r.Body, r.ContentLength = io.NopCloser(onlyReader{strings.NewReader(body)}), -1
			}
			var b wafInlineBody
			for _, limit := range tc.limits {
				got, truncated := b.read(newDeadlineRecorder(), r, App{ID: "app-1"}, limit)
				want := body[:min(len(body), limit)]
				if string(got) != want || truncated != (len(body) > limit) {
					t.Fatalf("read(%d) = %d bytes truncated %v, want %d bytes truncated %v", limit, len(got), truncated, len(want), len(body) > limit)
				}
			}
			if len(b.buf) > big+1 {
				t.Errorf("held %d bytes, more than the largest limit", len(b.buf))
			}
			rest, err := io.ReadAll(r.Body)
			if err != nil || string(rest) != body {
				t.Fatalf("the app got %d bytes (err %v), want the %d-byte body unchanged", len(rest), err, len(body))
			}
		})
	}
}

// adr: 20261202210153 amendment 7 — a read that fails while extending the
// prefix returns nothing and puts the error back after the bytes read, for
// admission to answer.
func TestWAFInlineBodyReadErrorOnExtend(t *testing.T) {
	head := bytes.Repeat([]byte("x"), 4<<10)
	failure := errors.New("connection reset")
	r := httptest.NewRequest("POST", "/", nil)
	r.Body, r.ContentLength = io.NopCloser(io.MultiReader(bytes.NewReader(head), wafErrReader{failure})), 20<<10
	var b wafInlineBody
	if got, _ := b.read(newDeadlineRecorder(), r, App{ID: "app-1"}, api.EdgeWAFMaxInlineBodyBytes); len(got) != api.EdgeWAFMaxInlineBodyBytes {
		t.Fatalf("first read = %d bytes, want %d", len(got), api.EdgeWAFMaxInlineBodyBytes)
	}
	if got, _ := b.read(newDeadlineRecorder(), r, App{ID: "app-1"}, api.EdgeWAFEmergencyMaxBodyBytes); got != nil {
		t.Fatalf("read past a failure = %d bytes, want none", len(got))
	}
	rest, err := io.ReadAll(r.Body)
	if !errors.Is(err, failure) || !bytes.Equal(rest, head) {
		t.Fatalf("the app got %d bytes and %v, want the %d bytes read and the error", len(rest), err, len(head))
	}
}

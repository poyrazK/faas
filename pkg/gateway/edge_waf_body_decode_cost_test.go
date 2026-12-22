package gateway

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/onebox-faas/faas/pkg/api"
)

func brotliWindow(t testing.TB, p []byte, lgwin int) []byte {
	t.Helper()
	var b bytes.Buffer
	w := brotli.NewWriterOptions(&b, brotli.WriterOptions{Quality: 5, LGWin: lgwin})
	if _, err := w.Write(p); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// adr: 20261202210153 amendment 10 — the window a stream declares is read
// from its header, for every window the format allows.
func TestBrotliWindowBits(t *testing.T) {
	for lgwin := 10; lgwin <= 24; lgwin++ {
		got, ok := brotliWindowBits(brotliWindow(t, []byte("x"), lgwin))
		if !ok || got != lgwin {
			t.Errorf("lgwin %d: bits = %d, %v", lgwin, got, ok)
		}
	}
	// 0b0010001: WBITS marker 1, n = 0, m = 1 is the large-window extension.
	for name, h := range map[string][]byte{"empty": nil, "large window": {0x11}} {
		if bits, ok := brotliWindowBits(h); ok {
			t.Errorf("%s: bits = %d, want not ok", name, bits)
		}
	}
}

// adr: 20261202210153 amendment 10 — a stream declaring a window past the
// bound is not decoded: decoding it
// would fill the window before yielding output. It is scored as sent. A
// window at the bound still decodes.
func TestDecodeWAFBrotliWindowBound(t *testing.T) {
	payload := []byte(`{"q":"${jndi:ldap://x/a}"}`)
	big := brotliWindow(t, payload, api.EdgeWAFBodyBrotliMaxWindowBits+1)
	if _, err := decodeWAFBrotli(wafBrotliDecodes, big, 1024); !errors.Is(err, errWAFDecodeWindow) {
		t.Fatalf("window %d: err = %v, want errWAFDecodeWindow", api.EdgeWAFBodyBrotliMaxWindowBits+1, err)
	}
	body, truncated, changed := decodeWAFBodyParts(big, false, "br", "application/json", 1024)
	if changed || truncated || !bytes.Equal(body, big) {
		t.Fatalf("over the bound: body %q, truncated %v, changed %v; want the bytes as sent", body, truncated, changed)
	}
	ok := brotliWindow(t, payload, api.EdgeWAFBodyBrotliMaxWindowBits)
	if body, _, changed := decodeWAFBodyParts(ok, false, "br", "application/json", 1024); !changed || !bytes.Equal(body, payload) {
		t.Fatalf("at the bound: body %q, changed %v", body, changed)
	}
	// The bomb the bound is for: a few bytes that fill a 16 MiB window.
	bomb := brotliWindow(t, make([]byte, 16<<20), 24)
	start := time.Now()
	decodeWAFBodyParts(bomb, false, "br", "application/json", api.EdgeWAFEmergencyMaxBodyBytes)
	if took := time.Since(start); took > 5*time.Millisecond {
		t.Errorf("a %d-byte 16 MiB-window stream took %v to refuse", len(bomb), took)
	}
}

// adr: 20261202210153 amendment 10 — the decode is charged to the budget of
// the check that asked for it, and a check whose budget is spent scores the
// body as sent.
func TestWAFInlineBodyDecodeBudget(t *testing.T) {
	sent := gzipBytes(t, `{"q":"`+strings.Repeat("a", 1024)+`"}`)
	newReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://app.example.test/api", bytes.NewReader(sent))
		r.Header.Set("Content-Encoding", "gzip")
		return r
	}

	var charged []time.Duration
	admitted := func() (bool, func(time.Duration)) {
		return true, func(d time.Duration) { charged = append(charged, d) }
	}
	var b wafInlineBody
	v := b.inspect(newDeadlineRecorder(), newReq(), App{ID: "app-1"}, api.EdgeWAFMaxInlineBodyBytes, admitted)
	if bytes.Equal(v.Body, sent) || len(v.Sent) == 0 {
		t.Fatalf("admitted: body not decoded (%d bytes, sent %d)", len(v.Body), len(v.Sent))
	}
	if len(charged) != 1 || charged[0] <= 0 {
		t.Fatalf("charged = %v, want one positive charge", charged)
	}

	refused := func() (bool, func(time.Duration)) { return false, nil }
	var spent wafInlineBody
	v = spent.inspect(newDeadlineRecorder(), newReq(), App{ID: "app-1"}, api.EdgeWAFMaxInlineBodyBytes, refused)
	if !bytes.Equal(v.Body, sent) || v.Sent != nil {
		t.Fatalf("budget spent: body %d bytes, sent %v; want the bytes as sent, undecoded", len(v.Body), v.Sent != nil)
	}
}

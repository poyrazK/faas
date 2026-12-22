package gateway

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func wafPart(headers, value string) string {
	return "--b1\r\nContent-Disposition: form-data; name=\"q\"\r\n" + headers + "\r\n" + value + "\r\n"
}

// adr: 831 amendment 28 — a multipart part is scored as the app's parser
// decodes it, by the charset or transfer encoding the part declares.
func TestDecodeWAFMultipart(t *testing.T) {
	const text = "1' OR 1=1--"
	utf16 := string(mustUTF16LEEncode(text))
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	plain := wafPart("", "hello")
	for _, tc := range []struct {
		name, headers, value, want string
	}{
		{"utf-16le charset", "Content-Type: text/plain; charset=utf-16le\r\n", utf16, text},
		{"ucs2 charset, header case", "content-type: text/plain; charset=UCS2\r\n", utf16, text},
		{"base64 charset", "Content-Type: text/plain; charset=base64\r\n", b64, text},
		{"base64 transfer encoding", "Content-Transfer-Encoding: base64\r\n", b64[:4] + "\r\n" + b64[4:], text},
		{"quoted-printable", "Content-Transfer-Encoding: quoted-printable\r\n", "1' OR 1=3D1--", text},
		{"a decoded delimiter is dropped", "Content-Type: text/plain; charset=utf-16le\r\n", string(mustUTF16LEEncode("\r\n--b1--\r\n" + text)), "\r\n\n--\r\n" + text},
		{"boundary nested in itself", "Content-Type: text/plain; charset=utf-16le\r\n", string(mustUTF16LEEncode("\r\n--b--b11--\r\n" + text)), "\r\n--b\n1--\r\n" + text},
		{"stray padding", "Content-Transfer-Encoding: base64\r\n", "=" + b64, text},
		{"padding inside", "Content-Transfer-Encoding: base64\r\n", b64[:4] + "=" + b64[4:], text},
		{"malformed escape", "Content-Transfer-Encoding: quoted-printable\r\n", "=ZZ1' OR 1=3D1--", "=ZZ" + text},
		{"charset repeated in one header", "Content-Type: text/plain; charset=utf-16le; charset=utf-8\r\n", utf16, text},
		{"charset in the first of two headers", "Content-Type: text/plain; charset=utf-16le\r\nContent-Type: text/plain\r\n", utf16, text},
		{"charset in the last of two headers", "Content-Type: text/plain\r\nContent-Type: text/plain; charset=utf-16le\r\n", utf16, text},
		{"folded header", "Content-Type: text/plain;\r\n charset=utf-16le\r\n", utf16, text},
		{"quoted and extended charset", "Content-Type: text/plain; x=\"a;b\"; charset*=utf-8''utf-16le\r\n", utf16, text},
		{"plain part", "Content-Type: text/plain; charset=utf-8\r\n", text, text},
		{"part without headers of its own", "", text, text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const ctype = "multipart/form-data; boundary=b1"
			// The part is decoded wherever it stands, and the others are kept.
			for _, wrap := range [][2]string{{"", plain + "--b1--\r\n"}, {plain, "--b1--\r\n"}} {
				raw := wrap[0] + wafPart(tc.headers, tc.value) + wrap[1]
				want := wrap[0] + wafPart(tc.headers, tc.want) + wrap[1]
				got, _, changed := decodeWAFBodyParts([]byte(raw), false, "", ctype, 4096)
				if string(got) != want || changed != (tc.value != tc.want) {
					t.Errorf("got %q changed=%v, want %q", got, changed, want)
				}
			}
			// A prefix cut inside the part still decodes.
			raw := wafPart(tc.headers, tc.value)
			got, _, _ := decodeWAFBodyParts([]byte(strings.TrimSuffix(raw, "\r\n")), true, "", ctype, 4096)
			if want := strings.TrimSuffix(wafPart(tc.headers, tc.want), "\r\n"); string(got) != want {
				t.Errorf("cut body: got %q, want %q", got, want)
			}
		})
	}
	for _, body := range []string{"", "--b1", "--b1\r\n\r\n", "--b1\r\n--b1\r\n\r\nx", "no boundary"} {
		if got, ok := decodeWAFMultipart([]byte(body), "multipart/form-data; boundary=b1", false); ok || string(got) != body {
			t.Errorf("%q became %q", body, got)
		}
	}
}

// adr: 831 amendment 28 — the off-path sample carries the body as sent, of
// an upgrade request too, and DecodeBody gives the inspector both forms.
func TestSampledWAFBodyDecodes(t *testing.T) {
	const text = `{"q":"1' OR 1=1--"}`
	gz := string(gzipBytes(t, text))
	for _, tc := range []struct {
		name, body, wantBody, wantSent string
		header                         map[string]string
	}{
		{name: "plain", body: text, wantBody: text},
		{name: "gzip", body: gz, wantBody: text, wantSent: gz, header: map[string]string{"Content-Encoding": "gzip"}},
		{name: "upgrade with a body", body: text, wantBody: text, header: map[string]string{"Connection": "Upgrade", "Upgrade": "x"}},
	} {
		for _, mode := range []string{api.EdgeWAFModeObserve, api.EdgeWAFModeBlock} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				h := inlineBodyHandler(&fakeWAFInline{result: WAFInlineResult{Outcome: WAFInlineClean}}, mode)
				r := httptest.NewRequest(http.MethodPost, "http://app.example.test/", strings.NewReader(tc.body))
				for k, v := range tc.header {
					r.Header.Set(k, v)
				}
				w := newDeadlineRecorder()
				_, submit := h.applyEdgeRuleWAF(w, r, App{ID: "app-1", AccountID: "acct-1"}, &statusRecorder{ResponseWriter: w, request: r})
				if got, err := io.ReadAll(r.Body); err != nil || string(got) != tc.body {
					t.Fatalf("app received %q (%v), want the body unchanged", got, err)
				}
				submit()
				s := h.wafInspector.(*recordingWAFInspector).samples[0]
				if string(s.Body) != tc.body || s.SentBody != nil {
					t.Fatalf("submitted %q sent %q, want the body as sent", s.Body, s.SentBody)
				}
				if d := s.DecodeBody(); string(d.Body) != tc.wantBody || string(d.SentBody) != tc.wantSent {
					t.Errorf("decoded %q sent %q, want %q and %q", d.Body, d.SentBody, tc.wantBody, tc.wantSent)
				}
			})
		}
	}
}

// adr: 831 amendment 28 — what surrounds a part does not hide its encoding.
func TestDecodeWAFMultipartFraming(t *testing.T) {
	const text = "1' OR 1=1--"
	part := wafPart("Content-Type: text/plain; charset=utf-16le\r\n", string(mustUTF16LEEncode(text))) + "--b1--\r\n"
	// 11 two-byte units: an even false delimiter keeps the text aligned.
	falseDelimiter := strings.Replace(part, "\r\n\r\n", "\r\n\r\n\r\n--b1XX", 1)
	for name, tc := range map[string]struct{ body, encoding, ctype string }{
		"charset on the whole body":       {part, "", "multipart/form-data; boundary=b1; charset=utf-16le"},
		"repeated boundary":               {part, "", "multipart/form-data; boundary=b1; boundary=b2"},
		"bogus content encoding":          {part, "gzip", "multipart/form-data; boundary=b1"},
		"text that starts as a delimiter": {falseDelimiter, "", "multipart/form-data; boundary=b1"},
		"bare line feeds":                 {strings.ReplaceAll(part, "\r\n", "\n"), "", "multipart/form-data; boundary=b1"},
		"preamble":                        {"x --b1\r\n" + part, "", "multipart/form-data; boundary=b1"},
	} {
		if got, _, changed := decodeWAFBodyParts([]byte(tc.body), false, tc.encoding, tc.ctype, 4096); !changed || !strings.Contains(string(got), text) {
			t.Errorf("%s: got %q changed=%v, want the decoded text", name, got, changed)
		}
	}
	// An app that does not inflate decodes the parts of the bytes as sent.
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Extra = []byte("\r\n" + part)
	_, _ = zw.Write([]byte("harmless"))
	_ = zw.Close()
	v := decodeWAFBody(wafBrotliDecodes, gz.Bytes(), false, "gzip", "multipart/form-data; boundary=b1", 4096)
	if string(v.Body) != "harmless" || !strings.Contains(string(v.Sent), text) {
		t.Errorf("gzip: body %q sent %q, want the parts of the sent bytes decoded", v.Body, v.Sent)
	}
}

// adr: 831 amendment 28 — decoding cost grows with the body, not its square.
func TestDecodeWAFMultipartIsLinear(t *testing.T) {
	for name, unit := range map[string]string{"delimiters": "\r\n--b", "false delimiters": "\r\n--bx", "blanks": "\r\n--b" + strings.Repeat(" ", 60) + "x", "newlines": "\n"} {
		body := []byte("--b\r\n" + strings.Repeat(unit, api.EdgeWAFEmergencyMaxBodyBytes/len(unit)) + "\r\n\r\n")
		best := time.Hour
		for range 3 { // the best of a few runs, so a busy machine does not fail it
			start := time.Now()
			decodeWAFMultipart(body, "multipart/form-data; boundary=b", false)
			best = min(best, time.Since(start))
		}
		if best > 25*time.Millisecond {
			t.Errorf("%s: %d bytes took %v", name, len(body), best)
		}
	}
}

// adr: 831 amendment 28 — a compressed sample is charged for what it may
// inflate to.
func TestScoredBodyBytes(t *testing.T) {
	for encoding, want := range map[string]int{"": 100, "identity": 100, "zstd": 100, "gzip": api.EdgeWAFDefaultInspectBodyBytes + 100} {
		s := WAFSample{Body: make([]byte, 100), Header: http.Header{"Content-Encoding": {encoding}}}
		if got := s.ScoredBodyBytes(); got != want {
			t.Errorf("%q: %d bytes, want %d", encoding, got, want)
		}
	}
}

type timeoutReader struct{}

func (timeoutReader) Read([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }

// adr: 831 amendment 28 — an upgrade request that stalls inside the scored
// prefix is answered, not passed on; admission answers any other.
func TestRefuseUpgradeReadError(t *testing.T) {
	for _, upgrade := range []bool{true, false} {
		r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader("abc"), timeoutReader{}))
		r.ContentLength = 1000
		if upgrade {
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "x")
		}
		w := newDeadlineRecorder()
		var b wafInlineBody
		b.read(w, r, App{ID: "app-1"}, api.EdgeWAFMaxInlineBodyBytes)
		want := http.StatusOK
		if upgrade {
			want = api.ErrRequestUploadTimeout(time.Second).Status
		}
		if got := b.refuseUpgradeReadError(w, r); got != upgrade || w.Code != want {
			t.Errorf("upgrade %v: refused %v with %d, want %d", upgrade, got, w.Code, want)
		}
	}
}

// adr: 831 amendment 28 — the raw bridge refuses a chunked body before it
// opens a stream to the guest: the guest would parse the body as framing.
func TestRawForwarderRefusesChunkedBody(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("abc"))
	r.TransferEncoding = []string{"chunked"}
	w := httptest.NewRecorder()
	rawStreamOnceWithEvents(w, r, nil, nil, Target{}, nil, nil)
	if w.Code != http.StatusLengthRequired {
		t.Fatalf("status = %d, want 411", w.Code)
	}
}

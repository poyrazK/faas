package gateway

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		{"a decoded delimiter is dropped", "Content-Type: text/plain; charset=utf-16le\r\n", string(mustUTF16LEEncode("\r\n--b1--\r\n" + text)), "\r\n--\r\n" + text},
		{"plain part", "Content-Type: text/plain; charset=utf-8\r\n", text, text},
		{"part without headers of its own", "", text, text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const ctype = "multipart/form-data; boundary=b1"
			// The part is decoded wherever it stands, and the others are kept.
			for _, wrap := range [][2]string{{"", plain + "--b1--\r\n"}, {plain, "--b1--\r\n"}} {
				raw := wrap[0] + wafPart(tc.headers, tc.value) + wrap[1]
				want := wrap[0] + wafPart(tc.headers, tc.want) + wrap[1]
				got, _, changed := decodeWAFBody([]byte(raw), false, "", ctype, 4096)
				if string(got) != want || changed != (tc.value != tc.want) {
					t.Errorf("got %q changed=%v, want %q", got, changed, want)
				}
			}
			// A prefix cut inside the part still decodes.
			raw := wafPart(tc.headers, tc.value)
			got, _, _ := decodeWAFBody([]byte(strings.TrimSuffix(raw, "\r\n")), true, "", ctype, 4096)
			if want := strings.TrimSuffix(wafPart(tc.headers, tc.want), "\r\n"); string(got) != want {
				t.Errorf("cut body: got %q, want %q", got, want)
			}
		})
	}
	for _, body := range []string{"", "--b1", "--b1\r\n\r\n", "--b1\r\n--b1\r\n\r\nx", "no boundary"} {
		if got, ok := decodeWAFMultipart([]byte(body), "multipart/form-data; boundary=b1"); ok || string(got) != body {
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

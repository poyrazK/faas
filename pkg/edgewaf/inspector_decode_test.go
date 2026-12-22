package edgewaf

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"testing"
)

// adr: 831 amendment 28 — the sampled check scores a compressed body as the
// app inflates it, and as sent when that is clean.
func TestSampledCheckDecodesBody(t *testing.T) {
	waf, _ := sharedInspector(t).engine(1)
	zip := func(s string) string {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write([]byte(s))
		_ = w.Close()
		return b.String()
	}
	const attack, clean = `{"q":"1' OR 1=1--"}`, `{"q":"blue shoes"}`
	for _, tc := range []struct {
		name, encoding, body string
		want                 bool
	}{
		{"plain attack", "", attack, true},
		{"gzip attack", "gzip", zip(attack), true},
		{"gzip clean", "gzip", zip(clean), false},
		{"attack that is not gzip as declared", "gzip", attack, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sample(http.MethodPost, "/", nil, tc.body)
			if tc.encoding != "" {
				s.Header.Set("Content-Encoding", tc.encoding)
			}
			res, err := evaluateDecoded(waf, s)
			if err != nil || res.Detected != tc.want {
				t.Fatalf("detected = %v (rules %v, err %v), want %v", res.Detected, res.RuleIDs, err, tc.want)
			}
		})
	}
}

// adr: 831 amendment 28 — ordinary upload headers are not detections, while
// the restricted headers with a known abuse still are.
func TestRestrictedHeaders(t *testing.T) {
	waf, _ := sharedInspector(t).engine(1)
	for _, tc := range []struct {
		header, value string
		want          bool
	}{
		{"Content-Encoding", "br", false},
		{"Content-Encoding", " GZIP , Deflate", false},
		{"Content-Encoding", "identity, x-gzip", false},
		// The checks cannot undo these, so the header still counts.
		{"Content-Encoding", "zstd", true},
		{"Content-Encoding", "gzip, zstd", true},
		{"Content-Encoding", "gzip, gzip, gzip", true},
		{"Content-Range", "bytes 0-10/20", false},
		{"Expect", "100-continue", false},
		{"Proxy", "http://e2e.invalid", true},
		{"X-Http-Method-Override", "DELETE", true},
		{"X-Middleware-Subrequest", "middleware", true},
	} {
		s := sample(http.MethodPut, "/", http.Header{tc.header: {tc.value}}, `{"q":"blue shoes"}`)
		res, err := evaluateDecoded(waf, s)
		if err != nil || res.Detected != tc.want {
			t.Errorf("%s: detected = %v (rules %v, err %v), want %v", tc.header, res.Detected, res.RuleIDs, err, tc.want)
		}
	}
}

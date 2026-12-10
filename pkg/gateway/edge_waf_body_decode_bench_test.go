package gateway

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"crypto/rand"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/andybalholm/brotli"

	"github.com/onebox-faas/faas/pkg/api"
)

// BenchmarkDecodeWAFBody measures the worst cases a client can make the
// gateway decode before an in-path check (ADR-20261202210153 amendment 9):
// bodies that inflate to the read bound, two codings, and charsets. It
// tells whether decode time needs charging to the app's check budget
// (api.EdgeWAFInlineMsPerAppPerSecond).
func BenchmarkDecodeWAFBody(b *testing.B) {
	limit := api.EdgeWAFEmergencyMaxBodyBytes
	zeros := make([]byte, 16<<20) // inflates far past the bound
	noise := make([]byte, limit)
	_, _ = rand.Read(noise)
	gz := func(p []byte) []byte {
		var buf bytes.Buffer
		w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = w.Write(p)
		_ = w.Close()
		return buf.Bytes()
	}
	fl := func(p []byte) []byte {
		var buf bytes.Buffer
		w, _ := flate.NewWriter(&buf, flate.BestCompression)
		_, _ = w.Write(p)
		_ = w.Close()
		return buf.Bytes()
	}
	br := func(p []byte) []byte {
		var buf bytes.Buffer
		w := brotli.NewWriterOptions(&buf, brotli.WriterOptions{Quality: 11, LGWin: 24})
		_, _ = w.Write(p)
		_ = w.Close()
		return buf.Bytes()
	}
	jsonText := `{"q":"` + strings.Repeat("a", limit/2) + `"}`
	u16 := utf16.Encode([]rune(jsonText))
	utf16Body := make([]byte, 0, 2*len(u16))
	for _, u := range u16 {
		utf16Body = append(utf16Body, byte(u), byte(u>>8))
	}
	utf7Body := []byte(`{"q":"` + strings.Repeat("+ACQAew-", limit/8) + `"}`)
	cases := []struct {
		name, coding, ctype string
		body                []byte
	}{
		{"gzip bomb", "gzip", "application/json", gz(zeros)},
		{"gzip noise", "gzip", "application/json", gz(noise)},
		{"deflate bomb", "deflate", "application/json", fl(zeros)},
		{"br bomb", "br", "application/json", br(zeros)},
		{"br noise", "br", "application/json", br(noise)},
		{"gzip of br bomb", "br, gzip", "application/json", gz(br(zeros))},
		{"utf-16 64 KiB", "", "application/json; charset=utf-16le", utf16Body[:min(len(utf16Body), limit)]},
		{"utf-7 64 KiB", "", "application/json; charset=utf-7", utf7Body[:min(len(utf7Body), limit)]},
		{"gzip + utf-16", "gzip", "application/json; charset=utf-16le", gz(utf16Body)},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(c.body)))
			for b.Loop() {
				decodeWAFBody(c.body, false, c.coding, c.ctype, limit)
			}
		})
	}
}

package api

import "testing"

func TestEdgeWAFInlineBodyInspectable(t *testing.T) {
	for enc, want := range map[string]bool{
		"":           true,
		"identity":   true,
		" Identity ": true,
		"gzip":       true,
		"br":         true,
		"deflate":    true,
		"gzip, br":   true,
		"zstd":       false,
		"compress":   false,
		"gzip, zstd": false,
		"br, br, br": false,
	} {
		if got := EdgeWAFInlineBodyInspectable(enc); got != want {
			t.Errorf("EdgeWAFInlineBodyInspectable(%q) = %v, want %v", enc, got, want)
		}
	}
}

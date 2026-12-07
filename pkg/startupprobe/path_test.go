package startupprobe

import (
	"strings"
	"testing"
)

func TestDiagnosticPath(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"/readyz/%76%31?token=marker#fragment", "/readyz/%76%31"},
		{"/readyz#fragment", "/readyz"},
		{"/readyz+v1", "/readyz+v1"},
		{"//example.test/readyz", ""},
		{"/%2Fexample.test/readyz", ""},
		{"/readyz/%0a", ""},
		{"/readyz/%z", ""},
		{"/" + strings.Repeat("a", 256), ""},
	} {
		if got := DiagnosticPath(tc.input); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.input, got, tc.want)
		}
	}
}

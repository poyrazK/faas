// adr: 20261225220552 §6
package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseSandboxPreviewHostname(t *testing.T) {
	for in, want := range map[string]string{
		"demo.preview.theirs.com":     "demo.preview.theirs.com",
		" Demo.Preview.Theirs.com. ":  "demo.preview.theirs.com",
		"3000-app.preview.theirs.com": "3000-app.preview.theirs.com",
		"demo":                        "",
		"-demo.preview.theirs.com":    "",
		"*.preview.theirs.com":        "",
		"a_b.preview.theirs.com":      "",
		"3000-11111111-1111-4111-8111-111111111111.preview.theirs.com": "",
	} {
		got, err := api.ParseSandboxPreviewHostname(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
}

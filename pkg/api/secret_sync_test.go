package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseSecretSyncSource(t *testing.T) {
	for source, want := range map[string]string{
		"doppler:shop/prd":         "doppler",
		"op://Production/stripe":   "1password",
		"op://v1abc/Stripe live":   "1password",
		"op://Production":          "",
		"op://Production/a/b":      "",
		"op://-flag/stripe":        "",
		"op:///stripe":             "",
		"vault:secret/shop":        "",
		"aws-sm:prod/api":          "",
		"doppler:Shop/prd":         "",
		"op://Production/str\nipe": "",
	} {
		got, prob := api.ParseSecretSyncSource(source)
		if got != want || (prob == nil) != (want != "") {
			t.Fatalf("%q = %q, %v; want %q", source, got, prob, want)
		}
	}
}

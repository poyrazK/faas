package apidserver_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// Prod hunt r88: `webhook create --target-url http://<app>.gregale.app/...`
// was accepted and every delivery timed out on port 80.
func TestValidateWebhookURLRefusesPlainHTTPAppHost(t *testing.T) {
	previous := *apidserver.AppsDomainFunc
	*apidserver.AppsDomainFunc = func() string { return "gregale.app" }
	t.Cleanup(func() { *apidserver.AppsDomainFunc = previous })
	for _, tc := range []struct {
		url    string
		refuse bool
	}{
		{"http://shop.gregale.app/hook", true},
		{"http://SHOP.Gregale.App./hook", true},
		{"http://gregale.app/hook", true},
		{"https://shop.gregale.app/hook", false},
		{"http://example.com/hook", false},
		{"http://notgregale.app/hook", false},
	} {
		if got := apidserver.ValidateWebhookURL(tc.url) != nil; got != tc.refuse {
			t.Errorf("ValidateWebhookURL(%q) refused=%v, want %v", tc.url, got, tc.refuse)
		}
	}
}

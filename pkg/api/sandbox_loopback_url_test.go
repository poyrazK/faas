// adr: 20261128180713 §3 — a browser action in none or registries mode
// loads only the session's own loopback pages, never the browser's CDP or
// live view ports or guest-init's, however the port is written.
package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidSandboxLoopbackURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://localhost:3000/":       true,
		"http://127.0.0.1/":            true,
		"https://[::1]:8443/x":         true,
		"http://localhost:9222/json":   false,
		"http://localhost:09222/json":  false,
		"http://localhost:9221/":       false,
		"http://127.0.0.1:009223/":     false,
		"http://localhost:03000/":      false,
		"http://localhost:0/":          false,
		"http://localhost:65536/":      false,
		"http://example.com:3000/":     false,
		"file:///etc/passwd":           false,
		"http://user@localhost:3000/":  false,
		"http://localhost:3000/ space": false,
	} {
		if got := api.ValidSandboxLoopbackURL(raw); got != want {
			t.Errorf("ValidSandboxLoopbackURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

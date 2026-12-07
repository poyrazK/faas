package fcvm

import (
	"testing"
	"time"
)

// adr: 20261027090013 step 10 — an image session's sandbox.json is the
// version-1 marker, or version 2 when a template brings commands.
func TestSandboxManifest(t *testing.T) {
	for _, tc := range []struct {
		start, ready string
		timeout      time.Duration
		docker       sandboxManifestDocker
		want         string
	}{
		{"", "", 0, sandboxManifestDocker{}, `{"kind":"sandbox","version":1}`},
		{"serve", "", time.Minute, sandboxManifestDocker{}, `{"kind":"sandbox","version":2,"start_cmd":"serve"}`},
		{"serve", "probe", 90 * time.Second, sandboxManifestDocker{}, `{"kind":"sandbox","version":2,"start_cmd":"serve","ready_cmd":"probe","ready_timeout_ms":90000}`},
		// adr: 20261207161113 §3 — a docker session's cold boot starts
		// Docker before its commands; without commands the host starts it.
		{"serve", "", 0, sandboxManifestDocker{Docker: true, Mirror: true}, `{"kind":"sandbox","version":2,"start_cmd":"serve","docker":true,"docker_registry_mirror":true}`},
		{"serve", "", 0, sandboxManifestDocker{Docker: true}, `{"kind":"sandbox","version":2,"start_cmd":"serve","docker":true}`},
		{"", "", 0, sandboxManifestDocker{Docker: true, Mirror: true}, `{"kind":"sandbox","version":1}`},
		{"serve", "", 0, sandboxManifestDocker{Mirror: true}, `{"kind":"sandbox","version":2,"start_cmd":"serve"}`},
	} {
		got, err := sandboxManifest(tc.start, tc.ready, tc.timeout, tc.docker)
		if err != nil || string(got) != tc.want {
			t.Errorf("sandboxManifest(%q, %q, %v) = %s, %v; want %s", tc.start, tc.ready, tc.timeout, got, err, tc.want)
		}
	}
}

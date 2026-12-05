// adr: 20261018101500 — amendment 2026-12-04: GREGALE_API_URL from the domain layout.
package hostidentity

import "testing"

func TestPublicAPIURL(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit string
		env      map[string]string
		want     string
	}{
		{"explicit URL wins, trimmed", " https://api.example.test/ ", map[string]string{EnvPlatformDomain: "gregale.dev"}, "https://api.example.test"},
		// Production: apps on gregale.app, the API under the platform domain.
		{"platform domain", "", map[string]string{EnvPlatformDomain: "gregale.dev", EnvAppsDomain: "gregale.app"}, "https://api.gregale.dev"},
		{"apps domain when no platform domain", "", map[string]string{EnvAppsDomain: "example.test"}, "https://api.example.test"},
		// A dev box or harness without a layout must not point workloads
		// at another installation's API.
		{"no layout", "", map[string]string{}, ""},
		{"invalid layout", "", map[string]string{EnvAppsDomain: "not a domain"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := PublicAPIURL(tc.explicit, func(k string) string { return tc.env[k] }); got != tc.want {
				t.Fatalf("PublicAPIURL = %q, want %q", got, tc.want)
			}
		})
	}
}

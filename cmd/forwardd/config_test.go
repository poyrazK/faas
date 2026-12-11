package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The overlay listener is mTLS only: listen_addr without all three tls_*
// paths, or not a tcp:// target, fails startup (connection-survival ADR §6).
func TestLoadConfigOverlay(t *testing.T) {
	for _, tc := range []struct {
		name    string
		toml    string
		wantErr bool
	}{
		{"missing file is the defaults", "", false},
		{"unix only", `metrics_addr = "127.0.0.1:9161"`, false},
		{"overlay with TLS", `listen_addr = "tcp://10.20.0.2:9107"
tls_cert_path = "/etc/faas/tls/forwardd/server.crt"
tls_key_path = "/etc/faas/tls/forwardd/server.key"
tls_ca_path = "/etc/faas/tls/ca/ca.crt"`, false},
		{"overlay without TLS", `listen_addr = "tcp://10.20.0.2:9107"`, true},
		{"overlay not tcp", `listen_addr = "10.20.0.2:9107"
tls_cert_path = "/a"
tls_key_path = "/b"
tls_ca_path = "/c"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "forwardd.toml")
			if tc.toml != "" {
				if err := os.WriteFile(path, []byte(tc.toml), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := loadConfig(path)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if err == nil && cfg.SocketPath != "/run/faas/forwardd.sock" {
				t.Fatalf("socket path %q", cfg.SocketPath)
			}
		})
	}
}

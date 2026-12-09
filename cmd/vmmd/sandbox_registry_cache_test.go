package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestSandboxRegistryCacheFromEnv(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	log := slog.New(slog.DiscardHandler)
	noFloor := func() int64 { return 0 }
	notADir := filepath.Join(t.TempDir(), "file")
	//nolint:forbidigo // the test's own temp dir
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		env     map[string]string
		serves  bool
		wantErr bool
	}{
		{name: "unset", env: map[string]string{}},
		{name: "off", env: map[string]string{"FAAS_VMMD_SANDBOX_REGISTRY_CACHE": "off"}},
		{name: "typo", env: map[string]string{"FAAS_VMMD_SANDBOX_REGISTRY_CACHE": "yes"}, wantErr: true},
		{name: "bad cap", env: map[string]string{"FAAS_VMMD_SANDBOX_REGISTRY_CACHE": "on", "FAAS_VMMD_SANDBOX_REGISTRY_CACHE_GB": "0"}, wantErr: true},
		{name: "bad mirror", env: map[string]string{"FAAS_VMMD_SANDBOX_REGISTRY_CACHE": "on", "FAAS_DOCKER_HUB_MIRRORS": "https://mirror.gcr.io"}, wantErr: true},
		// An unopenable cache directory serves no cache but keeps vmmd up.
		{name: "unopenable dir", env: map[string]string{"FAAS_VMMD_SANDBOX_REGISTRY_CACHE": "on", "FAAS_VMMD_SANDBOX_REGISTRY_CACHE_DIR": filepath.Join(notADir, "cache")}},
		{name: "on", env: map[string]string{"FAAS_VMMD_SANDBOX_REGISTRY_CACHE": "on", "FAAS_VMMD_SANDBOX_REGISTRY_CACHE_DIR": dir,
			"FAAS_VMMD_SANDBOX_REGISTRY_CACHE_GB": "2", "FAAS_DOCKER_HUB_MIRRORS": "mirror.gcr.io"}, serves: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := sandboxRegistryCacheFromEnv(func(k string) string { return tc.env[k] }, noFloor, prometheus.NewRegistry(), log)
			if (err != nil) != tc.wantErr || (h != nil) != tc.serves {
				t.Fatalf("handler %v, err %v", h != nil, err)
			}
			if !tc.serves {
				return
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("version check: %d", rec.Code)
			}
			//nolint:forbidigo // the test's own temp dir
			if info, err := os.Stat(filepath.Join(dir, "blobs")); err != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("cache dir: %v %v", info, err)
			}
		})
	}
}

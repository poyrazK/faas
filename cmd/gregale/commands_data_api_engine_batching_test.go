package main_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// The runtime batches unless told not to (ADR-20261220183129): off stores
// the opt-out and on removes it; the receipt names the change either way.
func TestDataAPIConfigureEngineBatching(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"on", "DELETE /v1/apps/shop-data/secrets/DATA_API_ENGINE_BATCHING"},
		{"off", "PUT /v1/apps/shop-data/secrets/DATA_API_ENGINE_BATCHING"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			main.ResetJSONOut(t)
			s := newMCPSettingsAPI(t)
			out, restore := main.CaptureStdout(t)
			defer restore()
			if code := main.Run([]string{"data-api", "configure", "shop-data", "--engine-batching", tc.mode, "--no-restart", "--json"}); code != 0 {
				t.Fatalf("exit %d: %s", code, out.String())
			}
			if got := s.joined(); got != tc.want {
				t.Fatalf("calls = %s", got)
			}
			if tc.mode == "off" && !strings.Contains(s.bodies[tc.want], `"0"`) {
				t.Fatalf("stored %s", s.bodies[tc.want])
			}
			if !strings.Contains(out.String(), `"engine_batching"`) {
				t.Fatalf("receipt = %s", out.String())
			}
		})
	}
}

func TestDataAPIConfigureEngineBatchingRefusesOtherValues(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	_, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.Run([]string{"data-api", "configure", "shop-data", "--engine-batching", "maybe", "--no-restart"}); code == 0 {
		t.Fatal("an unknown value was accepted")
	}
	if got := s.joined(); got != "" {
		t.Fatalf("calls = %s", got)
	}
}

// adr: 20261026201726 — only a replay may carry its cron's id.
package gateway_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
)

func TestDispatchCronIDOnlyOnAReplay(t *testing.T) {
	t.Parallel()
	inv, parent, cron := "0b6e1c9a-3f1d-4a5e-8b2c-7d9e0f1a2b3c", "1c7f2d0b-4a2e-4b6f-9c3d-8e0f1a2b3c4d", "2d803e1c-5b3f-4c70-8d4e-9f1a2b3c4d5e"
	for _, tc := range []struct {
		name, source, cronID string
		ok                   bool
	}{
		{"replay of a cron run", "replay", cron, true},
		{"replay of anything else", "replay", "", true},
		{"async invoke claiming a cron", "async_invoke", cron, false},
		{"replay with an invalid cron id", "replay", "not-a-uuid", false},
		{"replay with the nil cron id", "replay", "00000000-0000-0000-0000-000000000000", false},
	} {
		err := gateway.ValidateDispatchMetadata(tc.source, inv, parent, tc.cronID, 1)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
	// A cron run is never a replay: it carries no lineage and no cron id here.
	if err := gateway.ValidateDispatchMetadata("cron", inv, "", cron, 0); err == nil {
		t.Error("a cron source carrying the replay cron id was accepted")
	}
}

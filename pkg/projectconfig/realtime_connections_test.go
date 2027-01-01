package projectconfig

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/capgrant"
)

func TestRealtimeConnectionGrantFromManifest(t *testing.T) {
	const manifest = `project:
  services:
    web:
      uses:
        realtime_connections:
          - endpoint: 76327060-c923-42d7-9eb6-0f1c5f094306
            channels: "job:*"
            send: true
`
	cfg, found, err := FromManifest([]byte(manifest))
	if err != nil || !found {
		t.Fatalf("parse = %v, %v", found, err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	scope := cfg.Services["web"].Uses
	self := capgrant.Target{Self: true}
	if scope == nil || !scope.PermitsRealtimeSubscribe(self, "76327060-c923-42d7-9eb6-0f1c5f094306", "job:1") ||
		!scope.PermitsRealtimeSend(self, "76327060-c923-42d7-9eb6-0f1c5f094306") {
		t.Fatalf("unexpected scope: %+v", scope)
	}
}

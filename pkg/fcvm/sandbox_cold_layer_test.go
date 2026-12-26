package fcvm

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209094558 §1.4 — a session capture that cannot restore cold
// boots on the capture's own drive1, so its disk outlives its memory; a
// session with a workspace volume keeps its disk there instead.
func TestSandboxColdFallbackKeepsTheCapturedDisk(t *testing.T) {
	const mem = "snap/acct-1/captures/cap-1/v2/mem"
	drive := state.SnapshotDriveKey(state.Snapshot{StorageKey: mem})
	if drive == "" {
		t.Fatal("the capture has no drive key")
	}
	snap := &Snapshot{StorageKey: mem}
	tests := []struct {
		name string
		req  SandboxWakeRequest
		want string
	}{
		{name: "session capture", req: SandboxWakeRequest{LayerKey: "layer", Snapshot: snap, SessionCapture: true}, want: drive},
		{name: "with a workspace volume", req: SandboxWakeRequest{LayerKey: "layer", Snapshot: snap, SessionCapture: true, Volume: "/vol"}, want: "layer"},
		// adr: 20261224185300 — a filesystem pause resumes on the captured
		// disk, with its volume beside it.
		{name: "disk only with a workspace volume", req: SandboxWakeRequest{LayerKey: "layer", Snapshot: snap, SessionCapture: true, DiskOnly: true, Volume: "/vol"}, want: drive},
		{name: "warm template snapshot", req: SandboxWakeRequest{LayerKey: "layer", Snapshot: snap}, want: "layer"},
		{name: "new session", req: SandboxWakeRequest{LayerKey: "layer"}, want: "layer"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := layerKeyForColdBoot(WakeRequest{LayerKey: tc.req.LayerKey, sandboxColdLayerKey: sandboxColdLayerKey(tc.req)})
			if got != tc.want {
				t.Fatalf("cold layer = %q, want %q", got, tc.want)
			}
		})
	}
}

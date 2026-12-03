// adr: 20261201081510 §1 — a recorded session's recorder starts with what
// the recording may still store, the plan's rate and segment length, and
// continues the numbering and clock of a recording the session already has.
package vmmdgrpc_test

import (
	"slices"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestRecordOnArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   *vmmdpb.RunSandboxRecording
		want []string
	}{
		{"new", &vmmdpb.RunSandboxRecording{MaxBytes: 100 << 20},
			[]string{"gregale-browser", "record-on", "--max-bytes", "104857600", "--fps", "2", "--segment-sec", "10"}},
		{"continued at its cap", &vmmdpb.RunSandboxRecording{MaxBytes: 0, FirstSegment: 7, OffsetMs: 60_000},
			[]string{"gregale-browser", "record-on", "--max-bytes", "0", "--fps", "2", "--segment-sec", "10", "--first-segment", "7",
				"--offset-ms", "60000"}},
		{"negative bytes clamp", &vmmdpb.RunSandboxRecording{MaxBytes: -5, FirstSegment: 1},
			[]string{"gregale-browser", "record-on", "--max-bytes", "0", "--fps", "2", "--segment-sec", "10"}},
	} {
		if got := vmmdgrpc.RecordOnArgs("gregale-browser", tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// adr: 20261124075005 amendment 7 — a desktop records with gregale-desktop,
// through the same commands, and its actions carry their ID after act.
func TestDesktopRecorder(t *testing.T) {
	desktop := fcvm.SandboxWakeRequest{BaseKey: storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")}
	if got := vmmdgrpc.RecorderCmd(desktop); got != "gregale-desktop" {
		t.Errorf("desktop recorder = %q", got)
	}
	if got := vmmdgrpc.RecorderCmd(fcvm.SandboxWakeRequest{Browser: true}); got != "gregale-browser" {
		t.Errorf("browser recorder = %q", got)
	}
	got := vmmdgrpc.RecordOnArgs("gregale-desktop", &vmmdpb.RunSandboxRecording{MaxBytes: 1 << 20})
	if want := []string{"gregale-desktop", "record-on", "--max-bytes", "1048576", "--fps", "2", "--segment-sec", "10"}; !slices.Equal(got, want) {
		t.Errorf("desktop record-on = %q, want %q", got, want)
	}
	const id = "0b9f3c2e-1d4a-4c8b-9e2f-123456789abc"
	for _, tc := range []struct {
		name    string
		argv    []string
		desktop bool
		want    []string
	}{
		{"desktop", []string{"gregale-desktop", "act", "--settle-ms", "500", "--", "key", "Return"}, true,
			[]string{"gregale-desktop", "act", "--action-id", id, "--settle-ms", "500", "--", "key", "Return"}},
		{"browser", []string{"gregale-browser", "act", "click", "--x", "1"}, false,
			[]string{"gregale-browser", "act", "click", "--action-id", id, "--x", "1"}},
		{"short", []string{"gregale-desktop"}, true, []string{"gregale-desktop"}},
	} {
		if got := vmmdgrpc.WithActionID(slices.Clone(tc.argv), id, tc.desktop); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

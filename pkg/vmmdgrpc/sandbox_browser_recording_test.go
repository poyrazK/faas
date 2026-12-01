// adr: 20261201081510 §1 — a recorded session's recorder starts with what
// the recording may still store, the plan's rate and segment length, and
// continues the numbering and clock of a recording the session already has.
package vmmdgrpc_test

import (
	"slices"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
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
		if got := vmmdgrpc.RecordOnArgs(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

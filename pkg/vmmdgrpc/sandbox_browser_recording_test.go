// adr: 20261201081510 §1 — a recorded session's recorder starts with what
// the recording may still store, the plan's rate and segment length, and
// continues the numbering and clock of a recording the session already has.
package vmmdgrpc_test

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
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

// recordingVMM's guest has one closed segment.
type recordingVMM struct {
	*profileVMM
	acked bool
}

func (v *recordingVMM) RunSandboxTask(ctx context.Context, instance, sandboxID string, argv []string, d time.Duration, n int64) (fcvm.SandboxTaskResult, error) {
	res, err := v.profileVMM.RunSandboxTask(ctx, instance, sandboxID, argv, d, n)
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case slices.Contains(argv, "recording-ack"):
		v.acked = true
	case slices.Contains(argv, "recording-take") && !v.acked:
		res.Output = []byte(`{"recording":false,"segments":[{"n":1,"start_ms":0,"end_ms":10000,"frames":4,"bytes":64}]}`)
	}
	return res, err
}

// adr: 20261201081510 amendment 1 — a segment whose grant names a key is
// stored only encrypted to it, and reported so; without one it is stored
// as it is, as an older agentd expects.
func TestRecordingSegmentIsEncryptedToTheGrantsKey(t *testing.T) {
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	for _, recipient := range []string{"", identity.Recipient().String()} {
		store := &memStorage{blob: map[string][]byte{}}
		cli := newWorkspaceClient(t, &recordingVMM{profileVMM: newProfileVMM(t)}, store)
		start := sandboxRunStart()
		start.GetStart().Browser = true
		start.GetStart().Recording = &vmmdpb.RunSandboxRecording{MaxBytes: 1 << 20}
		stream, ev, err := openProfileSession(t, cli, start)
		if err != nil || ev.GetBooted() == nil {
			t.Fatalf("first event = %v, %v", ev, err)
		}
		if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
			t.Fatal(err)
		}
		key := "agents/browser-recordings/acct-1/sbx-1/000001.seg"
		var d *vmmdpb.RunSandboxPersistDone
		select {
		case d = <-agentdSide(t, stream, &vmmdpb.RunSandboxPersistGrant{SnapshotId: "rec-1", StorageKey: key, MaxBytes: 1 << 20, SealRecipient: recipient}, true):
		case <-time.After(10 * time.Second):
			t.Fatal("the close uploaded no segment")
		}
		if d.GetFailed() || d.GetBytes() != int64(len(workspaceArchive)) || d.GetSealed() != (recipient != "") {
			t.Fatalf("recipient %q: record %+v", recipient, d)
		}
		keys := store.keys()
		if recipient == "" {
			if len(keys) != 1 || keys[key] != workspaceArchive {
				t.Fatalf("stored %v", keys)
			}
			continue
		}
		if _, plain := keys[key]; plain || len(keys) != 1 || strings.Contains(keys[key+crashcrypt.Suffix], workspaceArchive) {
			t.Fatalf("stored %v; want only the encrypted segment", keys)
		}
		r, err := crashcrypt.Backend{Inner: store, Identity: identity}.Get(context.Background(), key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || string(got) != workspaceArchive {
			t.Fatalf("segment opens to %q, %v", got, err)
		}
	}
}

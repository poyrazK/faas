package executor

// adr: 171 — amendment 15: a full disk is reported by name.

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/runfile"
)

type fullAfter struct{ left int }

func (w *fullAfter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		n := w.left
		w.left = 0
		return n, &os.PathError{Op: "write", Path: "x", Err: unix.ENOSPC}
	}
	w.left -= len(p)
	return len(p), nil
}

func TestSpillWriterKeepsReadingPastAFullDisk(t *testing.T) {
	w := &spillWriter{dst: &fullAfter{left: 5}}
	for range 3 {
		if n, err := w.Write([]byte("abcd")); n != 4 || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if !diskFull(w.full) {
		t.Fatalf("full = %v, want ENOSPC", w.full)
	}
	broken := errors.New("broken")
	if _, err := (&spillWriter{dst: writerFunc(func([]byte) (int, error) { return 0, broken })}).Write([]byte("a")); !errors.Is(err, broken) {
		t.Fatalf("another error = %v, want it returned", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// Every input is received even after the disk fills, and the caller learns why.
func TestStoredInputsAreDrainedOnceTheDiskIsFull(t *testing.T) {
	var received []int
	req := executionproto.Request{
		InputFiles: []runfile.Descriptor{{Path: "a"}, {Path: "b"}, {Path: "c"}},
		GuestFiles: &executionproto.GuestFileIO{Receive: func(_ context.Context, i int, dst io.Writer) error {
			received = append(received, i)
			if i == 1 {
				dst.(*spillWriter).dst = &fullAfter{}
			}
			_, err := dst.Write([]byte("data"))
			return err
		}},
	}
	if err := stageStoredInputs(t.Context(), req, t.TempDir()); !diskFull(err) {
		t.Fatalf("err = %v, want ENOSPC", err)
	}
	if len(received) != 3 {
		t.Fatalf("received %v, want all three files", received)
	}
	req.GuestFiles.Receive = func(context.Context, int, io.Writer) error { return executionproto.ErrInvalidRequest }
	if err := stageStoredInputs(t.Context(), req, t.TempDir()); err == nil || diskFull(err) {
		t.Fatalf("a broken transfer = %v, want its own error", err)
	}
}

func TestAFailedRunWithAFullDiskSaysSo(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node unavailable")
	}
	real := freeBytes
	t.Cleanup(func() { freeBytes = real })
	for name, tc := range map[string]struct {
		free   uint64
		source string
		output []string
		want   string
	}{
		"full, throws":             {0, `export default () => { throw new Error("ENOSPC"); }`, nil, executionproto.FailureDiskFull},
		"room left, throws":        {1 << 20, `export default () => { throw new Error("no"); }`, nil, "guest_error"},
		"full, still worked":       {0, `export default () => 1`, nil, ""},
		"full, output not written": {0, `export default () => 1`, []string{"missing.txt"}, "artifact_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			freeBytes = func(string) (uint64, error) { return tc.free, nil }
			version := executionproto.Version
			if tc.output != nil {
				version = executionproto.ArtifactVersion
			}
			result, err := New().Handle(t.Context(), executionproto.Request{Version: version, ExecutionID: "full", Runtime: api.ExecutionRuntimeNode22,
				Source: tc.source, OutputFiles: tc.output, Input: []byte("null"), TimeoutMS: nodeExecutionTestTimeoutMS, MaxOutput: 4096, NetworkMode: api.ExecutionNetworkNone}, nil, nil)
			if err != nil || result.FailureCode != tc.want {
				t.Fatalf("Handle = %+v, %v; want code %q", result, err, tc.want)
			}
		})
	}
}

func TestFreeBytesReadsTheFilesystem(t *testing.T) {
	if free, err := freeBytes(t.TempDir()); err != nil || free == 0 {
		t.Fatalf("freeBytes = %d, %v", free, err)
	}
	if code := scratchFailure(filepath.Join(t.TempDir(), "missing"), "guest_error"); code != "guest_error" {
		t.Fatalf("an unreadable filesystem changed the code to %q", code)
	}
}

// adr: 20261027090013 — what a sandbox streams is stored and billed by the
// host's own count, never the guest's.
package vmmdgrpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
)

// hostileVMM's guest answers every request with the same raw bytes.
type hostileVMM struct {
	VmmdAPI
	answer []byte
}

func (v hostileVMM) DialSandboxSession(context.Context, string, string) (net.Conn, error) {
	host, guest := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, guest) }()
	go func() {
		_, _ = guest.Write(v.answer)
		_ = guest.Close()
	}()
	return host, nil
}

func hostileServer(t *testing.T, answer []byte) (*Server, storage.StorageBackend) {
	t.Helper()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Server{vmm: hostileVMM{answer: answer}, sandboxStorage: store, log: slog.New(slog.DiscardHandler)}, store
}

func guestFrame(frameType uint32, body string) []byte {
	b := binary.BigEndian.AppendUint32(nil, frameType)
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	return append(b, body...)
}

func guestStream(data, result string) []byte {
	return append(guestFrame(sandboxproto.FrameData, data), guestFrame(sandboxproto.FrameResult, result)...)
}

func readStored(t *testing.T, store storage.StorageBackend, key string) ([]byte, bool) {
	t.Helper()
	r, err := store.Get(t.Context(), key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b, true
}

// checkArchive stores the guest's answer as an archive of at most limit
// bytes and reports whether it was accepted. An accepted one is recorded as
// what is stored; a refused one leaves nothing.
func checkArchive(t *testing.T, answer []byte, limit int64) bool {
	t.Helper()
	s, store := hostileServer(t, answer)
	req := sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Path: ".", MaxBytes: limit}
	result, err := s.writeGuestArchive(t.Context(), "vm", "sbx", req, store, "a/b")
	stored, kept := readStored(t, store, "a/b")
	if err != nil {
		if kept {
			t.Fatalf("a refused archive left %d bytes: %v", len(stored), err)
		}
		return false
	}
	sum := sha256.Sum256(stored)
	if !kept || int64(len(stored)) > limit || result.Bytes != int64(len(stored)) || result.SHA256 != hex.EncodeToString(sum[:]) ||
		result.Entries < 0 || (result.UnpackedBytes != nil && *result.UnpackedBytes < 0) {
		t.Fatalf("recorded %+v for %d stored bytes (limit %d)", result, len(stored), limit)
	}
	return true
}

func checkGuestFile(t *testing.T, answer []byte, limit int64) bool {
	t.Helper()
	s, store := hostileServer(t, answer)
	n := s.storeGuestFile(t.Context(), fcvm.SandboxWakeRequest{Instance: "vm", SandboxID: "sbx"}, "shot.png", "a/b", limit, "screenshot")
	stored, kept := readStored(t, store, "a/b")
	if kept != (n > 0) || n != int64(len(stored)) || n > limit {
		t.Fatalf("reported %d bytes for %d stored (kept %v, limit %d)", n, len(stored), kept, limit)
	}
	return kept
}

func TestGuestArchiveIsRecordedAsTheHostCountedIt(t *testing.T) {
	for _, tc := range []struct {
		name, data, result string
		ok                 bool
	}{
		{"honest", "archive", `{"bytes":7,"entries":1}`, true},
		{"false digest", "archive", `{"bytes":7,"entries":1,"sha256":"00"}`, true},
		{"false size", "archive", `{"bytes":1,"entries":1}`, false},
		{"over its reservation", "an archive over it", `{"bytes":7,"entries":1}`, false},
		{"empty", "", `{"bytes":0,"entries":0}`, false},
		{"negative entries", "archive", `{"bytes":7,"entries":-1}`, false},
		{"negative unpacked size", "archive", `{"bytes":7,"entries":1,"unpacked_bytes":-1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok := checkArchive(t, guestStream(tc.data, tc.result), 8); ok != tc.ok {
				t.Fatalf("accepted = %v, want %v", ok, tc.ok)
			}
		})
	}
}

func TestAMisreportedArchiveIsNotBlamedOnTheStore(t *testing.T) {
	s, store := hostileServer(t, guestStream("archive", `{"bytes":1,"entries":1}`))
	req := sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Path: ".", MaxBytes: 8}
	if _, err := s.writeGuestArchive(t.Context(), "vm", "sbx", req, store, "a/b"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("err = %v", err)
	}
}

func TestGuestFileIsKeptOnlyWithinItsLimit(t *testing.T) {
	if !checkGuestFile(t, guestStream("image", `{"bytes":5}`), 5) {
		t.Fatal("an honest file was refused")
	}
	for name, answer := range map[string][]byte{
		"over the limit": guestStream("images", `{"bytes":5}`),
		"false size":     guestStream("image", `{"bytes":1}`),
		"truncated":      guestStream("image", `{"bytes":5,"truncated":true}`),
	} {
		if checkGuestFile(t, answer, 5) {
			t.Errorf("%s: the file was kept", name)
		}
	}
}

func TestExecFileReadStopsAtTheHostsLimit(t *testing.T) {
	chunk := string(bytes.Repeat([]byte("x"), 1<<20))
	var answer []byte
	for n := 0; n <= api.SandboxExecFileReadMaxBytes; n += len(chunk) {
		answer = append(answer, guestFrame(sandboxproto.FrameData, chunk)...)
	}
	answer = append(answer, guestFrame(sandboxproto.FrameResult, fmt.Sprintf(`{"bytes":%d}`, api.SandboxExecFileReadMaxBytes))...)
	conn, _ := hostileVMM{answer: answer}.DialSandboxSession(t.Context(), "vm", "sbx")
	if out, err := execFileRead(t.Context(), conn, api.SandboxExecAction{Path: "f"}); err == nil {
		t.Fatalf("read %d bytes from a guest that ignored the limit", len(out))
	}
}

// A segment the store can never take is dropped, not retried: a retry holds
// up every later segment of the recording.
func TestImpossibleRecordingSegmentIsDropped(t *testing.T) {
	s, _ := hostileServer(t, nil)
	for _, seg := range []recordingSegmentMeta{
		{N: 1, Frames: -1},
		{N: 1, Frames: math.MaxInt32 + 1},
		{N: 1, StartMS: -1},
		{N: 1, StartMS: 2, EndMS: 1},
		{N: 1, Bytes: math.MaxInt64},
	} {
		dropped, err := s.uploadRecordingSegment(t.Context(), fcvm.SandboxWakeRequest{}, nil, seg)
		if !dropped || err != nil {
			t.Fatalf("%+v: dropped %v, err %v", seg, dropped, err)
		}
	}
}

// Whatever the guest streams, only what the host counted within the limit is
// stored and reported, and a refused stream leaves nothing behind.
func FuzzGuestDownloadToStorage(f *testing.F) {
	f.Add(guestStream("archive", `{"bytes":7,"entries":1}`), uint8(7))
	f.Add(guestStream("archive", `{"bytes":7,"entries":1}`), uint8(3))
	f.Add(guestStream("archive", `{"bytes":-7,"entries":1}`), uint8(9))
	f.Add(guestStream("archive", `{"bytes":7,"bytes":1,"entries":1,"unpacked_bytes":-1}`), uint8(9))
	f.Add(guestFrame(sandboxproto.FrameError, `{"code":"too_large"}`), uint8(9))
	f.Add(guestFrame(sandboxproto.FrameData, "no result"), uint8(9))
	f.Fuzz(func(t *testing.T, answer []byte, limit uint8) {
		checkArchive(t, answer, int64(limit)+1)
		checkGuestFile(t, answer, int64(limit)+1)
	})
}

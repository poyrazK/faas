//go:build linux

// adr: 20261205174347 amendment 8 — the read-back picks the swapped pages of
// a segment and joins neighbours into one run; it reads nothing from a
// process with no swapped memory.
package fcvm

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSwappedRuns(t *testing.T) {
	const page = 4096
	entries := []uint64{0, pagemapSwapped, pagemapSwapped | 7, pagemapPresent, pagemapSwapped, 0}
	raw := make([]byte, len(entries)*8)
	for i, e := range entries {
		binary.LittleEndian.PutUint64(raw[i*8:], e)
	}
	path := filepath.Join(t.TempDir(), "pagemap")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	r := segmentReader{pagemap: f, page: page}
	if want := r.swappedRuns(0, int64(len(entries))*page); want != 3*page {
		t.Fatalf("swapped bytes = %d, want %d", want, 3*page)
	}
	want := []unix.RemoteIovec{{Base: page, Len: 2 * page}, {Base: 4 * page, Len: page}}
	if len(r.runs) != len(want) || r.runs[0] != want[0] || r.runs[1] != want[1] {
		t.Fatalf("runs = %+v, want %+v", r.runs, want)
	}
}

func TestReadBackOfAProcessWithoutSwap(t *testing.T) {
	if _, err := readBackSwapped(t.Context(), os.Getpid(), 2); err != nil {
		t.Fatal(err)
	}
}

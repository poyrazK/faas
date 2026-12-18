// adr: 633
package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const localDriveKey = "snap/dep/captures/c1/v2/drive"

func TestLocalSnapshotDrivePublication(t *testing.T) {
	for _, tc := range []struct {
		name, base string
		offset     int64
	}{
		{"file", "", 0},
		{"delta base", "apps/dep.ext4", 0},
		{"partial file", "", 4096},
		{"partial delta base", "apps/dep.ext4", 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			be := newTestBackend(t)
			src, err := os.CreateTemp(be.Root(), "frozen-*")
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			drive := make([]byte, 1<<20)
			copy(drive, "first block")
			copy(drive[8192:], "guest update")
			if _, err := src.Write(drive); err != nil {
				t.Fatal(err)
			}
			if _, err := src.Seek(tc.offset, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			if err := be.Put(t.Context(), localDriveKey, WithDriveDeltaBase(src, tc.base)); err != nil {
				t.Fatal(err)
			}
			// A hard link would let a later write corrupt the saved capture.
			if _, err := src.WriteAt([]byte("overwritten"), 8192); err != nil {
				t.Fatal(err)
			}
			if got := mustReadAll(t, be, localDriveKey); got != string(drive[tc.offset:]) {
				t.Fatalf("published drive differs from frozen bytes at offset %d", tc.offset)
			}
		})
	}
}

type cancelOnDriveEOF struct{ cancel context.CancelFunc }

func (r cancelOnDriveEOF) Read(buf []byte) (int, error) {
	r.cancel()
	return copy(buf, "replacement"), io.EOF
}

func TestLocalSnapshotDriveCanceledBeforePublish(t *testing.T) {
	be := newTestBackend(t)
	if err := be.Put(t.Context(), localDriveKey, bytes.NewBufferString("original")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := be.Put(ctx, localDriveKey, cancelOnDriveEOF{cancel}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Put = %v", err)
	}
	if got := mustReadAll(t, be, localDriveKey); got != "original" {
		t.Fatal("canceled Put replaced the live drive")
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Join(be.Root(), localDriveKey)))
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected publication directory: %v, %v", entries, err)
	}
}

// Both cases publish the same bytes through LocalStorageBackend.Put, including
// fsync and rename. Hiding the file behind io.Reader forces the old copy path.
func BenchmarkLocalSnapshotDrivePublication(b *testing.B) {
	be, err := NewLocalStorageBackend(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	src, err := os.CreateTemp(be.Root(), "frozen-*")
	if err != nil {
		b.Fatal(err)
	}
	defer src.Close()
	if _, err := src.Write(bytes.Repeat([]byte{0x55}, 8<<20)); err != nil {
		b.Fatal(err)
	}
	if err := src.Sync(); err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"stream", "file"} {
		b.Run(name, func(b *testing.B) {
			r := WithDriveDeltaBase(src, "apps/dep.ext4")
			if name == "stream" {
				r = struct{ io.Reader }{r}
			}
			for b.Loop() {
				if _, err := src.Seek(0, io.SeekStart); err != nil {
					b.Fatal(err)
				}
				if err := be.Put(b.Context(), localDriveKey, r); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// Every guest vsock write is at most vsockWriteMax bytes, so Linux 6.18 never
// sends it as a multi-descriptor packet that Firecracker can truncate
// (vsock_write.go).
func TestVsockWriteAllCapsEachWrite(t *testing.T) {
	for _, size := range []int{0, 1, vsockWriteMax - 1, vsockWriteMax, vsockWriteMax + 1, 5*vsockWriteMax + 7} {
		var got bytes.Buffer
		var sizes []int
		write := func(p []byte) (int, error) {
			sizes = append(sizes, len(p))
			return got.Write(p)
		}
		p := bytes.Repeat([]byte{0xa5}, size)
		n, err := vsockWriteAll(write, p)
		if err != nil || n != size || !bytes.Equal(got.Bytes(), p) {
			t.Fatalf("size %d: wrote %d, %v", size, n, err)
		}
		for _, s := range sizes {
			if s > vsockWriteMax {
				t.Fatalf("size %d: one write of %d bytes, over %d", size, s, vsockWriteMax)
			}
		}
	}
}

func TestVsockWriteAllShortAndFailedWrites(t *testing.T) {
	// A writer that takes a few bytes at a time still gets everything.
	var got bytes.Buffer
	n, err := vsockWriteAll(func(p []byte) (int, error) { return got.Write(p[:min(len(p), 3)]) }, []byte("hello, vsock"))
	if err != nil || n != 12 || got.String() != "hello, vsock" {
		t.Fatalf("short writes: %d %v %q", n, err, got.String())
	}
	// No progress is an error, not a spin.
	if _, err := vsockWriteAll(func([]byte) (int, error) { return 0, nil }, []byte("x")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("zero write: %v", err)
	}
	// An error reports what was written before it.
	boom := errors.New("boom")
	calls := 0
	n, err = vsockWriteAll(func(p []byte) (int, error) {
		if calls++; calls == 2 {
			return 0, boom
		}
		return len(p), nil
	}, make([]byte, 2*vsockWriteMax))
	if !errors.Is(err, boom) || n != vsockWriteMax {
		t.Fatalf("failed write: %d %v", n, err)
	}
}

// recordingWriter counts each Write; it has no ReadFrom of its own.
type recordingWriter struct {
	buf   bytes.Buffer
	sizes []int
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.sizes = append(w.sizes, len(p))
	return vsockWriteAll(w.buf.Write, p)
}

func TestVsockReadFromGoesThroughWrite(t *testing.T) {
	// A reader that is also a WriterTo, and one that is not.
	for name, src := range map[string]io.Reader{
		"WriterTo": strings.NewReader(strings.Repeat("v", 3*vsockWriteMax+1)),
		"Reader":   io.LimitReader(strings.NewReader(strings.Repeat("v", 3*vsockWriteMax+1)), 3*vsockWriteMax+1),
	} {
		w := &recordingWriter{}
		n, err := vsockReadFrom(w, src)
		if err != nil || n != 3*vsockWriteMax+1 || w.buf.Len() != int(n) {
			t.Fatalf("%s: copied %d, %v", name, n, err)
		}
		if len(w.sizes) == 0 {
			t.Fatalf("%s: the copy bypassed Write", name)
		}
	}
}

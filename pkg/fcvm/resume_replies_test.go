// adr: 022, 680 — buffer replies without losing the reseed capability or timing frame.
package fcvm

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/onebox-faas/faas/pkg/resumetimingproto"
)

const resumeConnectLine = "OK 1073741824\n"

type resumeReadCounter struct {
	r     io.Reader
	reads int
}

func (c *resumeReadCounter) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

func timedResumeReply(t testing.TB) []byte {
	t.Helper()
	frame, err := resumetimingproto.AppendFrame([]byte{0, resumeCapUserspaceReseed | resumetimingproto.CapTimings},
		resumetimingproto.Timings{ReadUs: 55, TotalUs: 1234, IPv6: true, IdentityDigest: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestResumeReplyReads(t *testing.T) {
	for _, tc := range []struct {
		name string
		wrap func(io.Reader) io.Reader
	}{
		{"one write per reply", nil},
		{"byte fragments", iotest.OneByteReader},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Firecracker replies to CONNECT, then guest-init sends its frame.
			src := io.MultiReader(strings.NewReader(resumeConnectLine), bytes.NewReader(timedResumeReply(t)))
			if tc.wrap != nil {
				src = tc.wrap(src)
			}
			counter := &resumeReadCounter{r: src}
			replies := newResumeReplyReader(counter)
			if err := readResumeConnectAck(replies); err != nil {
				t.Fatal(err)
			}
			if ack, err := replies.ReadByte(); err != nil || ack != 0 {
				t.Fatalf("ACK = %d, %v", ack, err)
			}
			frame, err := readResumeCapabilities(replies)
			if err != nil || frame == nil || frame.TotalUs != 1234 || !frame.IPv6 || frame.IdentityDigest != "fixture" {
				t.Fatalf("timing frame = %+v, %v", frame, err)
			}
			if tc.wrap == nil && counter.reads != 2 {
				t.Fatalf("underlying reads = %d, want two", counter.reads)
			}
		})
	}
}

func TestResumeConnectRejectsPrematureReply(t *testing.T) {
	for _, early := range [][]byte{{0}, {0, resumeCapUserspaceReseed}, timedResumeReply(t)} {
		// A single underlying read contains both the CONNECT line and data
		// that arrived before the host could send its request.
		replies := newResumeReplyReader(bytes.NewReader(append([]byte(resumeConnectLine), early...)))
		if err := readResumeConnectAck(replies); !errors.Is(err, errPrematureResumeReply) {
			t.Fatalf("CONNECT with %d trailing bytes: got %v, want premature reply", len(early), err)
		}
	}
}

func TestBufferedResumeRequiresReseedCapability(t *testing.T) {
	for _, frame := range [][]byte{{0}, {0, 0}, {0, resumetimingproto.CapTimings}} {
		r := newResumeReplyReader(bytes.NewReader(frame))
		if ack, err := r.ReadByte(); err != nil || ack != 0 {
			t.Fatalf("ACK = %d, %v", ack, err)
		}
		if _, err := readResumeCapabilities(r); !errors.Is(err, ErrGuestLacksRestoreReseed) {
			t.Fatalf("reply %x: got %v, want missing reseed capability", frame, err)
		}
	}
}

// BenchmarkResumeReplyReads isolates the two replies on a connected Unix
// socket. Both arms include the two peer writes and timing JSON decoding.
// The direct arm models the former per-byte CONNECT and separate frame reads.
func BenchmarkResumeReplyReads(b *testing.B) {
	// Short socket path for macOS.
	dir, err := os.MkdirTemp("", "resume-")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = os.Remove(dir) }()
	addr := filepath.Join(dir, "s")
	l, err := net.Listen("unix", addr)
	if err != nil {
		b.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("unix", addr)
	if err != nil {
		b.Fatal(err)
	}
	defer client.Close()
	peer, err := l.Accept()
	if err != nil {
		b.Fatal(err)
	}
	defer peer.Close()
	connect, frame := []byte(resumeConnectLine), timedResumeReply(b)
	for _, mode := range []string{"direct", "buffered"} {
		b.Run(mode, func(b *testing.B) {
			src := &resumeReadCounter{r: client}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := peer.Write(connect); err != nil {
					b.Fatal(err)
				}
				var r io.Reader = src
				var replies *bufio.Reader
				if mode == "buffered" {
					replies = newResumeReplyReader(src)
					if err := readResumeConnectAck(replies); err != nil {
						b.Fatal(err)
					}
					r = replies
				} else if ok, err := readConnectAck(src); err != nil || ok != "OK" {
					b.Fatalf("CONNECT = %q, %v", ok, err)
				}
				if _, err := peer.Write(frame); err != nil {
					b.Fatal(err)
				}
				if replies != nil {
					if ack, err := replies.ReadByte(); err != nil || ack != 0 {
						b.Fatalf("ACK = %d, %v", ack, err)
					}
				} else {
					var ack [1]byte
					if _, err := io.ReadFull(src, ack[:]); err != nil || ack[0] != 0 {
						b.Fatalf("ACK = %d, %v", ack[0], err)
					}
				}
				if got, err := readResumeCapabilities(r); err != nil || got == nil || got.TotalUs != 1234 {
					b.Fatalf("timings = %+v, %v", got, err)
				}
			}
			b.ReportMetric(float64(src.reads)/float64(b.N), "reads/op")
		})
	}
}

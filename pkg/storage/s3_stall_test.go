package storage

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stallingS3 is a fakeS3 whose first stalls uploads of one part go silent:
// it reads a little of the body and then nothing, as OVH's store did.
type stallingS3 struct {
	*fakeS3
	part     string // partNumber to stall; empty means a single PUT
	stalls   int32
	attempts atomic.Int32
	release  chan struct{}
}

func newStallingS3(t *testing.T, part string, stalls int32) (*stallingS3, *S3StorageBackend) {
	t.Helper()
	s := &stallingS3{part: part, stalls: stalls, release: make(chan struct{}),
		fakeS3: &fakeS3{objects: map[string]fakeS3Object{}, uploads: map[string]map[int][]byte{}}}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { close(s.release); srv.Close() })
	backend, err := newS3StorageBackendWithLimits(S3Config{
		Bucket: "gregale-artifacts", Endpoint: srv.URL, Region: "bhs",
		AccessKeyID: "AK", SecretAccessKey: "SK", PathStyle: true,
	}, "", s3UploadLimits{writeStall: 250 * time.Millisecond, attempts: defaultS3UploadLimits.attempts, maxBackoff: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return s, backend
}

func (s *stallingS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut && r.URL.Query().Get("partNumber") == s.part {
		if s.attempts.Add(1) <= s.stalls {
			_, _ = io.CopyN(io.Discard, r.Body, 64<<10)
			<-s.release
			return
		}
	}
	s.fakeS3.ServeHTTP(w, r)
}

func TestS3UploadStartsOverOnAStalledConnection(t *testing.T) {
	for _, tc := range []struct {
		name string
		part string
		size int
	}{
		{"multipart", "2", 2*s3PartSize + 12345},
		{"single put", "", s3PartSize - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// More stalls in a row than the client's other requests may have.
			fake, backend := newStallingS3(t, tc.part, 4)
			payload := make([]byte, tc.size)
			for i := range payload {
				payload[i] = byte(i * 7)
			}
			if err := backend.Put(t.Context(), "layers/stalled", bytes.NewReader(payload)); err != nil {
				t.Fatal(err)
			}
			if got := readAllAndClose(t, mustGet(t, backend, "layers/stalled")); !bytes.Equal(got, payload) {
				t.Fatal("object differs after stalled uploads")
			}
			if got := fake.attempts.Load(); got != 5 {
				t.Fatalf("attempts = %d, want 4 stalled and 1 good", got)
			}
		})
	}
}

func TestS3UploadGivesUpWhenEveryConnectionStalls(t *testing.T) {
	fake, backend := newStallingS3(t, "1", 1000)
	err := backend.Put(t.Context(), "layers/dead", bytes.NewReader(make([]byte, s3PartSize+1)))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Put error = %v, want the write deadline", err)
	}
	if got := int(fake.attempts.Load()); got != defaultS3UploadLimits.attempts {
		t.Fatalf("attempts = %d, want %d", got, defaultS3UploadLimits.attempts)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.aborted != 1 {
		t.Fatalf("aborted = %d, want the upload aborted", fake.aborted)
	}
}

func TestWriteStallConn(t *testing.T) {
	pipe := func(t *testing.T, stall time.Duration) (*writeStallConn, net.Conn) {
		t.Helper()
		client, server := net.Pipe()
		t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
		return &writeStallConn{Conn: client, stall: stall}, server
	}
	t.Run("slow but moving", func(t *testing.T) {
		conn, server := pipe(t, time.Second)
		const writes = 12
		got := make(chan int, 1)
		go func() {
			n, buf := 0, make([]byte, 8)
			for range writes {
				time.Sleep(100 * time.Millisecond)
				m, err := io.ReadFull(server, buf)
				n += m
				if err != nil {
					break
				}
			}
			got <- n
		}()
		start := time.Now()
		for range writes {
			if _, err := conn.Write([]byte(strings.Repeat("x", 8))); err != nil {
				t.Fatalf("write after %s: %v", time.Since(start), err)
			}
		}
		if elapsed := time.Since(start); elapsed < conn.stall {
			t.Fatalf("writes took %s, want longer than the %s stall limit", elapsed, conn.stall)
		}
		if n := <-got; n != writes*8 {
			t.Fatalf("server read %d bytes, want %d", n, writes*8)
		}
	})
	t.Run("silent peer", func(t *testing.T) {
		conn, _ := pipe(t, 20*time.Millisecond)
		if _, err := conn.Write([]byte("x")); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("write error = %v, want the deadline", err)
		}
	})
	t.Run("the user's earlier deadline holds", func(t *testing.T) {
		conn, _ := pipe(t, time.Hour)
		if err := conn.SetWriteDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Write([]byte("x")); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("write error = %v, want the deadline", err)
		}
	})
}

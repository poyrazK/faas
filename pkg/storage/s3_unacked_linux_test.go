//go:build linux

package storage

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// smallBufferListener gives every connection a small receive window, so an
// unread request stops being acknowledged while the client's kernel still
// holds its end.
type smallBufferListener struct{ net.Listener }

func (l smallBufferListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetReadBuffer(4 << 10)
	}
	return conn, nil
}

// The end of a part fits in the client's send buffer, so no write waits and
// the write stall limit never runs. Such a stall used to last until the 60 s
// response header timeout, longer than a snapshot capture's whole budget:
// captures on production-us failed and their apps never had a snapshot
// (2026-12-22).
func TestS3UploadStartsOverWhenThePartsEndIsNeverAcknowledged(t *testing.T) {
	fake := &stallingS3{part: "", stalls: 1, release: make(chan struct{}),
		fakeS3: &fakeS3{objects: map[string]fakeS3Object{}, uploads: map[string]map[int][]byte{}}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && fake.attempts.Add(1) <= fake.stalls {
			<-fake.release // never reads the body
			return
		}
		fake.fakeS3.ServeHTTP(w, r)
	}))
	srv.Listener = smallBufferListener{srv.Listener}
	srv.Start()
	t.Cleanup(func() { close(fake.release); srv.Close() })
	backend, err := newS3StorageBackendWithLimits(S3Config{
		Bucket: "gregale-artifacts", Endpoint: srv.URL, Region: "bhs",
		AccessKeyID: "AK", SecretAccessKey: "SK", PathStyle: true,
	}, "", s3UploadLimits{writeStall: time.Minute, unacked: 500 * time.Millisecond, attempts: 3, maxBackoff: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	payload := bytes.Repeat([]byte("snapshot"), 256<<10/8)
	if err := backend.Put(ctx, "snap/tail", bytes.NewReader(payload)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got := fake.attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 1 stalled and 1 good", got)
	}
	if got := readAllAndClose(t, mustGet(t, backend, "snap/tail")); !bytes.Equal(got, payload) {
		t.Fatal("object differs after the stalled upload")
	}
}

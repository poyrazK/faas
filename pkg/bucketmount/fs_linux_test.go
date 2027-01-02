package bucketmount

// Package bucketmount itself: a handle is made only by a mounted folder.

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"
)

// A listing ends when the program is interrupted, whatever storage does.
func TestAListingIsInterrupted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()
	client := NewClient(0, 4, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	})
	d := &dirNode{mount: &mount{client: client, tree: NewTree(client)}}
	fh, _, e := d.OpendirHandle(t.Context(), 0)
	if e != 0 {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	begun := time.Now()
	if _, e := fh.(*dirHandle).Readdirent(ctx); e != syscall.EINTR || time.Since(begun) > 5*time.Second {
		t.Errorf("interrupted listing: %v after %v", e, time.Since(begun))
	}
}

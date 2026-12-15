package forwardstream

import (
	"errors"
	"io"
	"net"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// PeerFilter hands on only admitted peers; a refused or unreadable peer is
// closed and reported, and the next admitted peer still comes through
// (connection-survival ADR §6).
func TestPeerFilter(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// Each dial's uid comes from this queue, in accept order.
	uids := make(chan int, 3)
	var refused []int
	f := &peerFilter{
		Listener: ln,
		allowed:  func(uid int) bool { return uid == 0 || uid == 4243 },
		onRefuse: func(uid int, _ error) { refused = append(refused, uid) },
		peerUID: func(syscall.Conn) (int, error) {
			uid := <-uids
			if uid < 0 {
				return 0, errors.New("no credentials")
			}
			return uid, nil
		},
	}
	dial := func() net.Conn {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	accept := func() {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			c, err := f.Accept()
			if err == nil {
				_ = c.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Accept did not return an admitted peer")
		}
	}

	// A stranger, then a peer with no credentials, then forwardd.
	uids <- 1000
	uids <- -1
	uids <- 4243
	stranger := dial()
	dial()
	dial()
	accept()
	if len(refused) != 2 || refused[0] != 1000 || refused[1] != -1 {
		t.Fatalf("refused = %v, want [1000 -1]", refused)
	}
	// A refused connection is closed: its peer reads EOF.
	_ = stranger.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := stranger.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("stranger read err = %v, want EOF", err)
	}
	// vmmd (uid 0) is admitted too.
	uids <- 0
	dial()
	accept()

	_ = ln.Close()
	if _, err := f.Accept(); err == nil {
		t.Fatal("Accept on a closed listener returned a connection")
	}
}

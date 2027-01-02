package main

// adr: 20261231182920 — a closed stream never reads another one's bytes, and a
// resume is answered only once the folders have forgotten their old names.

import (
	"bufio"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestClosedHostConnReadsNothingElse(t *testing.T) {
	until := time.Now().Add(time.Second)
	var wg sync.WaitGroup
	for id := range byte(8) {
		wg.Go(func() {
			for time.Now().Before(until) && !t.Failed() {
				pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
				if err != nil {
					t.Error(err)
					return
				}
				c, err := newHostConn(pair[0])
				if err != nil {
					t.Error(err)
					return
				}
				msg := make([]byte, 4096)
				for i := range msg {
					msg[i] = id
				}
				_, _ = unix.Write(pair[1], msg)
				done := make(chan struct{})
				go func() {
					defer close(done)
					buf := make([]byte, 64)
					for {
						n, err := c.Read(buf)
						for _, b := range buf[:n] {
							if b != id {
								t.Errorf("stream %d read a byte of stream %d", id, b)
								return
							}
						}
						if err != nil {
							return
						}
					}
				}()
				_ = c.Close()
				_ = unix.Close(pair[1])
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("closing did not end the read")
					return
				}
			}
		})
	}
	wg.Wait()
}

// fakeHelper answers refreshes after wait, as the helper process does.
func fakeHelper(t *testing.T, wait time.Duration) (h *bucketHelper, refreshed func() int) {
	t.Helper()
	childIn, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, childOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	n := 0
	go func() {
		for asked := bufio.NewScanner(childIn); asked.Scan(); {
			time.Sleep(wait)
			mu.Lock()
			n++
			mu.Unlock()
			_, _ = fmt.Fprintln(childOut, asked.Text())
		}
	}()
	h = &bucketHelper{log: slog.New(slog.DiscardHandler)}
	h.setPipe(&bucketHelperPipe{in: in, out: out, lines: bufio.NewReader(out)})
	t.Cleanup(func() {
		h.setPipe(nil)
		_, _ = childIn.Close(), childOut.Close()
	})
	return h, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func TestResumeWaitsUntilFoldersForgotTheirNames(t *testing.T) {
	a, b := sandboxproto.BucketMount{Position: 0, MountPath: "/a"}, sandboxproto.BucketMount{Position: 1, MountPath: "/b"}
	s := &sandboxServer{log: slog.New(slog.DiscardHandler)}
	first, firstDone := fakeHelper(t, 200*time.Millisecond)
	second, secondDone := fakeHelper(t, 200*time.Millisecond)
	s.buckets.mounted, s.buckets.helpers = []sandboxproto.BucketMount{a, b}, []*bucketHelper{first, second}
	// The bucket of /a was deleted during the second pause.
	for i, mounts := range [][]sandboxproto.BucketMount{{a, b}, {b}} {
		if _, err := s.bucketsMount(sandboxproto.Request{BucketMounts: mounts}); err != nil {
			t.Fatalf("resume with %v: %v", mounts, err)
		}
		if firstDone() != i+1 || secondDone() != i+1 {
			t.Errorf("resume %d answered after %d and %d refreshes", i, firstDone(), secondDone())
		}
	}
	if _, err := s.bucketsMount(sandboxproto.Request{BucketMounts: []sandboxproto.BucketMount{{Position: 0, MountPath: "/b"}}}); err == nil {
		t.Error("a folder the session never had was accepted")
	}
}

func TestALateRefreshAnswerIsNotTheNextOne(t *testing.T) {
	h, done := fakeHelper(t, 100*time.Millisecond)
	if err := h.pipe.refresh(20 * time.Millisecond); err == nil {
		t.Fatal("no error from a helper that did not answer")
	}
	if err := h.pipe.refresh(5 * time.Second); err != nil || done() != 2 {
		t.Errorf("answered after %d refreshes, %v", done(), err)
	}
}

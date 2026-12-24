//go:build linux

package main

// adr: 20261223130000 §2 — on a real kernel, a connection to any port of a
// private name's address reaches the relay with that name and port.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestPrivateRelayTakesEveryPort(t *testing.T) {
	if unix.Geteuid() != 0 {
		t.Skip("needs root for a private network namespace and bpf(2)")
	}
	done := make(chan error, 1)
	go func() {
		// The thread stays locked and exits with the goroutine, so the
		// namespace never leaks to another goroutine.
		runtime.LockOSThread()
		done <- privateRelayInNetns()
	}()
	err := <-done
	var skip errSkip
	if errors.As(err, &skip) {
		t.Skip(string(skip))
	}
	if err != nil {
		t.Fatal(err)
	}
}

func privateRelayInNetns() error {
	if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
		return errSkip(fmt.Sprintf("unshare netns: %v", err))
	}
	if err := bringUpLoopback(); err != nil {
		return err
	}
	names := newPrivateNames([]string{"billing.internal", "*.sandbox.internal"})
	ln, err := listenPrivateRelay()
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	// The host answers with the dial it read, then echoes.
	go servePrivateRelay(ln, names, slog.New(slog.DiscardHandler), func() (io.ReadWriteCloser, error) {
		guest, host := net.Pipe()
		go func() {
			defer func() { _ = host.Close() }()
			r := bufio.NewReader(host)
			d, err := sandboxproto.ReadPrivateDial(r)
			if err != nil {
				return
			}
			_, _ = fmt.Fprintf(host, "%s %d\n", d.Name, d.Port)
			_, _ = io.Copy(host, r)
		}()
		return guest, nil
	})
	for _, tc := range []struct {
		name string
		port int
	}{{"billing.internal", 80}, {"billing.internal", 10081}, {"db.sandbox.internal", 5432}, {"db.sandbox.internal", 1}, {"db.sandbox.internal", 65535}} {
		addr, ok := names.addr(tc.name)
		if !ok {
			return fmt.Errorf("%s has no address", tc.name)
		}
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("%s:%d", addr, tc.port), 2*time.Second)
		if err != nil {
			return err
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(conn, "ping\n"); err != nil {
			return err
		}
		r := bufio.NewReader(conn)
		for _, want := range []string{fmt.Sprintf("%s %d\n", tc.name, tc.port), "ping\n"} {
			if got, err := r.ReadString('\n'); err != nil || got != want {
				return fmt.Errorf("%s:%d answered %q, %w; want %q", tc.name, tc.port, got, err, want)
			}
		}
		_ = conn.Close()
	}
	// An address with no name is refused, not left open.
	conn, err := net.DialTimeout("tcp4", "198.19.200.1:80", 2*time.Second)
	if err == nil {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, err = conn.Read(make([]byte, 1))
		_ = conn.Close()
		if !errors.Is(err, unix.ECONNRESET) {
			return fmt.Errorf("an unnamed address answered %w, want a reset", err)
		}
	}
	// Other addresses and the resolver's own ports are left alone.
	for _, addr := range []string{"127.0.0.1:80", "198.19.0.1:80"} {
		if conn, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
			_ = conn.Close()
			return fmt.Errorf("%s was taken over", addr)
		}
	}
	return nil
}

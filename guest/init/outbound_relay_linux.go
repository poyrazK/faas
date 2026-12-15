//go:build linux

package main

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// outboundRelayHostPort mirrors fcvm.VsockOutboundRelayHostPort (ADR-989).
const outboundRelayHostPort = 1032

// startOutboundRelay exposes GREGALE_OUTBOUND_URL on loopback. It fails soft
// like the other platform proxies; vmmd closes the stream when the relay is
// not configured, so apps get a prompt connection error.
func startOutboundRelay(log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	ln, err := net.Listen("tcp4", outboundRelayListenAddr)
	if err != nil {
		return fmt.Errorf("outbound relay listen: %w", err)
	}
	go serveOutboundRelay(ln, dialOutboundRelayHost, log)
	log.Info("outbound relay started", "endpoint", OutboundRelayEndpoint)
	return nil
}

// vsockStream is a connected AF_VSOCK stream. net.FileConn cannot wrap
// AF_VSOCK, so a non-blocking *os.File gives poller-backed I/O whose Close
// also interrupts a blocked Read.
type vsockStream struct{ *os.File }

// Write, WriteString and ReadFrom cap each write at vsockWriteMax
// (vsock_write.go); the embedded *os.File's own would write past it.
func (s vsockStream) Write(p []byte) (int, error) { return vsockWriteAll(s.File.Write, p) }

func (s vsockStream) WriteString(str string) (int, error) { return s.Write([]byte(str)) }

func (s vsockStream) ReadFrom(r io.Reader) (int64, error) { return vsockReadFrom(s, r) }

func (s vsockStream) CloseWrite() error {
	raw, err := s.SyscallConn()
	if err != nil {
		return err
	}
	var shutdownErr error
	if err := raw.Control(func(fd uintptr) { shutdownErr = unix.Shutdown(int(fd), unix.SHUT_WR) }); err != nil {
		return err
	}
	return shutdownErr
}

func dialOutboundRelayHost() (relayHostConn, error) {
	return dialPlatformVsock(outboundRelayHostPort, "outbound relay")
}

func dialPlatformVsock(port uint32, name string) (vsockStream, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return vsockStream{}, fmt.Errorf("%s socket: %w", name, err)
	}
	if err := unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_HOST, Port: port}); err != nil {
		_ = unix.Close(fd)
		return vsockStream{}, fmt.Errorf("%s connect: %w", name, err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return vsockStream{}, fmt.Errorf("%s nonblock: %w", name, err)
	}
	return vsockStream{File: os.NewFile(uintptr(fd), name+" vsock")}, nil
}

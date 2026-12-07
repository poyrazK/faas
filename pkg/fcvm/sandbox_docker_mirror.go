package fcvm

// adr: 20261207161113 §6 — vmmd serves the node's Docker Hub cache to each
// Docker session on a guest-initiated vsock port.

import (
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// sandboxDockerMirrorConnections bounds the cache's streams across
	// every VM (each VM's listener is capped too).
	sandboxDockerMirrorConnections = 512
	// sandboxDockerMirrorIdle closes a guest connection left idle.
	sandboxDockerMirrorIdle = 2 * time.Minute
)

// RegisterSandboxDockerMirror serves h, the node's Docker Hub cache, to
// sessions running Docker: guest-init relays dockerd's mirror requests to
// sandboxproto.DockerMirrorHostPort, and docker_start then tells the guest
// to use it. Other VMs get no listener on the port. NOT safe to call
// concurrently with Wake; production wires it before serving traffic.
func (m *Manager) RegisterSandboxDockerMirror(v *JailerVMM, h http.Handler) error {
	ln := newHandoffListener()
	err := v.registerGuestVsockLeaseHandler(sandboxproto.DockerMirrorHostPort, sandboxDockerMirrorConnections, func(lease Lease, conn net.Conn) (string, error) {
		return serveSandboxDockerMirror(ln, lease, conn)
	})
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: sandboxDockerMirrorIdle}
	// Serve returns only when the listener closes, which vmmd never does.
	go func() { _ = srv.Serve(ln) }()
	m.sandboxDockerMirror = true
	return nil
}

// serveSandboxDockerMirror hands one guest stream to the cache's server and
// waits until the server is done with it: the receiver closes conn when
// this returns.
func serveSandboxDockerMirror(ln *handoffListener, lease Lease, conn net.Conn) (string, error) {
	if !lease.sandboxDocker {
		return "refused", errors.New("fcvm: the Docker Hub cache serves only Docker sessions")
	}
	done, err := ln.hand(conn)
	if err != nil {
		return "closed", err
	}
	<-done
	return "", nil
}

// handoffListener is a net.Listener fed connections that were accepted
// elsewhere, so one http.Server serves streams from every VM's listener.
type handoffListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newHandoffListener() *handoffListener {
	return &handoffListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

// hand passes conn to the server; done closes once the server closed it.
func (l *handoffListener) hand(conn net.Conn) (<-chan struct{}, error) {
	c := &handedConn{Conn: conn, done: make(chan struct{})}
	select {
	case l.conns <- c:
		return c.done, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// Accept implements net.Listener.
func (l *handoffListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l *handoffListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

// Addr implements net.Listener.
func (l *handoffListener) Addr() net.Addr { return handoffAddr{} }

type handoffAddr struct{}

func (handoffAddr) Network() string { return "vsock" }
func (handoffAddr) String() string  { return "sandbox-docker-mirror" }

type handedConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *handedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.done) })
	return err
}

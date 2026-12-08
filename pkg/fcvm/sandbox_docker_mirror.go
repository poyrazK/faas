package fcvm

// adr: 20261207161113 §6 — vmmd serves the node's Docker Hub cache to each
// Docker session on a guest-initiated vsock port.

import (
	"errors"
	"fmt"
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
	// sandboxDockerMirrorPerVM bounds one session's streams. dockerd pulls
	// three layers at a time by default, so 16 leaves room for manifests
	// and a second pull while one session cannot hold the node's budget.
	sandboxDockerMirrorPerVM = 16
	// sandboxDockerMirrorPerAccount bounds one account's streams across its
	// sessions on the node, so no account holds more than an eighth of
	// sandboxDockerMirrorConnections.
	sandboxDockerMirrorPerAccount = 64
	// sandboxDockerMirrorIdle closes a guest connection left idle. dockerd
	// reopens one when it pulls again, so a short timeout costs little and
	// stops idle keep-alives holding slots.
	sandboxDockerMirrorIdle = 15 * time.Second
)

// RegisterSandboxDockerMirror serves h, the node's Docker Hub cache, to
// sessions running Docker: guest-init relays dockerd's mirror requests to
// sandboxproto.DockerMirrorHostPort, and docker_start then tells the guest
// to use it. Other VMs get no listener on the port. NOT safe to call
// concurrently with Wake; production wires it before serving traffic.
func (m *Manager) RegisterSandboxDockerMirror(v *JailerVMM, h http.Handler) error {
	ln := newHandoffListener()
	budget := newMirrorBudget(sandboxDockerMirrorPerVM, sandboxDockerMirrorPerAccount)
	err := v.registerGuestVsockLeaseHandler(sandboxproto.DockerMirrorHostPort, sandboxDockerMirrorConnections, func(lease Lease, conn net.Conn) (string, error) {
		return serveSandboxDockerMirror(ln, budget, lease, conn)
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
func serveSandboxDockerMirror(ln *handoffListener, budget *mirrorBudget, lease Lease, conn net.Conn) (string, error) {
	if !lease.sandboxDocker {
		return "refused", errors.New("fcvm: the Docker Hub cache serves only Docker sessions")
	}
	if !budget.take(lease.Instance, lease.AccountID) {
		return "overload", fmt.Errorf("fcvm: the Docker Hub cache allows %d streams per session and %d per account", budget.perVM, budget.perAccount)
	}
	defer budget.give(lease.Instance, lease.AccountID)
	done, err := ln.hand(conn)
	if err != nil {
		return "closed", err
	}
	<-done
	return "", nil
}

// mirrorBudget counts the cache's open streams per session and per account,
// so one tenant cannot hold the node-wide budget and starve its neighbours.
type mirrorBudget struct {
	perVM, perAccount int
	mu                sync.Mutex
	vms, accounts     map[string]int
}

func newMirrorBudget(perVM, perAccount int) *mirrorBudget {
	return &mirrorBudget{perVM: perVM, perAccount: perAccount, vms: map[string]int{}, accounts: map[string]int{}}
}

// take reserves one stream for instance and account; false means either is
// at its cap.
func (b *mirrorBudget) take(instance, account string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.vms[instance] >= b.perVM || b.accounts[account] >= b.perAccount {
		return false
	}
	b.vms[instance]++
	b.accounts[account]++
	return true
}

// give returns a stream take reserved.
func (b *mirrorBudget) give(instance, account string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.vms[instance]--; b.vms[instance] <= 0 {
		delete(b.vms, instance)
	}
	if b.accounts[account]--; b.accounts[account] <= 0 {
		delete(b.accounts, account)
	}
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

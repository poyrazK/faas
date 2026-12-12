package pgtunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/onebox-faas/faas/pkg/apptaskmux"
)

// Client is the CLI side of a tunnel: each Dial becomes one apptaskmux
// stream over the session. It opens no listening socket, so no other local
// process can reach the authenticated connection.
type Client struct {
	listener *memListener
	done     chan struct{}
	err      error
}

// NewClient relays streams over toPeer and fromPeer until ctx ends or the
// peer's frame stream does.
func NewClient(ctx context.Context, toPeer io.Writer, fromPeer io.Reader) *Client {
	c := &Client{listener: newMemListener(), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.err = apptaskmux.Forward(ctx, c.listener, toPeer, fromPeer)
	}()
	return c
}

// Dial opens a stream; network and address are ignored. Its signature
// matches pgconn.Config.DialFunc.
func (c *Client) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	local, remote := net.Pipe()
	select {
	case c.listener.conns <- remote:
		return local, nil
	case <-c.listener.closed:
		return nil, errors.New("pgtunnel: the tunnel is closed")
	case <-c.done:
		return nil, errors.New("pgtunnel: the tunnel ended")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close stops accepting streams and waits for the relay to end once the
// peer's stream does. The caller closes the session to end that stream.
func (c *Client) Close() error {
	_ = c.listener.Close()
	<-c.done
	return c.err
}

// memListener hands Dial's pipe ends to apptaskmux.Forward.
type memListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newMemListener() *memListener {
	return &memListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *memListener) Addr() net.Addr { return memAddr{} }

type memAddr struct{}

func (memAddr) Network() string { return "pgtunnel" }
func (memAddr) String() string  { return "pgtunnel" }

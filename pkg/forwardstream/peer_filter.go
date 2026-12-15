package forwardstream

import (
	"net"
	"syscall"
)

// PeerFilter wraps a unix listener so Accept returns only connections whose
// peer uid (SO_PEERCRED) allowed admits (connection-survival ADR §6: a
// bridge's data socket admits vmmd and forwardd only). A refused or
// unreadable peer is closed and reported to onRefuse, which may be nil; uid
// is -1 when the credentials could not be read. Listener errors pass through.
func PeerFilter(ln net.Listener, allowed func(uid int) bool, onRefuse func(uid int, err error)) net.Listener {
	return &peerFilter{Listener: ln, allowed: allowed, onRefuse: onRefuse, peerUID: PeerUID}
}

type peerFilter struct {
	net.Listener
	allowed  func(uid int) bool
	onRefuse func(uid int, err error)
	peerUID  func(syscall.Conn) (int, error)
}

func (l *peerFilter) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uid, perr := -1, error(nil)
		if sc, ok := conn.(syscall.Conn); ok {
			uid, perr = l.peerUID(sc)
			if perr != nil {
				uid = -1
			}
		} else {
			perr = errNotUnix
		}
		if perr == nil && l.allowed(uid) {
			return conn, nil
		}
		_ = conn.Close()
		if l.onRefuse != nil {
			l.onRefuse(uid, perr)
		}
	}
}

type peerFilterError string

func (e peerFilterError) Error() string { return string(e) }

const errNotUnix = peerFilterError("connection has no peer credentials")

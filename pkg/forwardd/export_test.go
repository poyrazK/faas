package forwardd

import (
	"net"

	"google.golang.org/grpc/credentials"
)

// SetPeerUID replaces the bridge peer-credential read (SO_PEERCRED is
// Linux-only).
func (s *Server) SetPeerUID(f func(*net.UnixConn) (int, error)) { s.peerUID = f }

// AllowRaw lets forwardd carry raw streams for the test.
func AllowRaw(t interface{ Cleanup(func()) }) {
	rawThroughForwardd = true
	t.Cleanup(func() { rawThroughForwardd = false })
}

// LocalCreds are the unix socket's credentials with peer replacing the
// peer-credential read.
func LocalCreds(uid int, peer func(net.Conn) (int, error)) credentials.TransportCredentials {
	return localCreds{uid: uid, peerUID: peer}
}

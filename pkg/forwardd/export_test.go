package forwardd

import "net"

// SetPeerUID replaces the bridge peer-credential read (SO_PEERCRED is
// Linux-only).
func (s *Server) SetPeerUID(f func(*net.UnixConn) (int, error)) { s.peerUID = f }

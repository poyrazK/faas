//go:build !linux

package agentproxy

import "net"

// socketCounters needs Linux's TCP_INFO; elsewhere a connection's bytes are
// counted when it ends.
func socketCounters(net.Conn) func() (up, down int64, ok bool) { return nil }

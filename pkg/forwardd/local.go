package forwardd

// forwardd's unix socket admits only the node's gateways (connection-survival
// ADR §6), by the kernel's peer credentials, as vmmd's local data socket
// does: being in the socket's group is not enough to forward into an
// instance.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/onebox-faas/faas/pkg/forwardstream"
)

// LocalServerOptions are the grpc.Server options of forwardd's unix socket:
// peer-uid authentication admitting only uid.
func LocalServerOptions(uid int) []grpc.ServerOption {
	return []grpc.ServerOption{grpc.Creds(localCreds{uid: uid, peerUID: connPeerUID})}
}

// LocalPeer is the AuthInfo of an admitted unix socket connection.
type LocalPeer struct {
	credentials.CommonAuthInfo
	UID int
}

// AuthType implements credentials.AuthInfo.
func (LocalPeer) AuthType() string { return "peercred" }

type localCreds struct {
	uid     int
	peerUID func(net.Conn) (int, error)
}

func (c localCreds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	uid, err := c.peerUID(conn)
	if err != nil {
		return nil, nil, fmt.Errorf("forwardd socket: peer credentials: %w", err)
	}
	if uid != c.uid {
		return nil, nil, fmt.Errorf("forwardd socket: uid %d may not connect", uid)
	}
	return conn, LocalPeer{CommonAuthInfo: credentials.CommonAuthInfo{SecurityLevel: credentials.PrivacyAndIntegrity}, UID: uid}, nil
}

func (localCreds) ClientHandshake(context.Context, string, net.Conn) (net.Conn, credentials.AuthInfo, error) {
	return nil, nil, errors.New("forwardd socket credentials are server-side only")
}

func (localCreds) Info() credentials.ProtocolInfo {
	return credentials.ProtocolInfo{SecurityProtocol: "peercred"}
}

func (c localCreds) Clone() credentials.TransportCredentials { return c }

func (localCreds) OverrideServerName(string) error { return nil }

func connPeerUID(conn net.Conn) (int, error) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return 0, fmt.Errorf("%T has no file descriptor", conn)
	}
	return forwardstream.PeerUID(sc)
}

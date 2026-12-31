package wire

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
)

// Limits on a connection that carries customer traffic to another machine.
const (
	// NodeUnackedLimit is how long the machine may acknowledge nothing of
	// what was sent before the connection counts as dead. Shorter would cut
	// calls that a brief network loss only delays.
	NodeUnackedLimit = 10 * time.Second
	// NodeConnectTimeout bounds one attempt to reconnect, which the calls
	// that find no connection wait for.
	NodeConnectTimeout = 5 * time.Second
	// nodeReconnectDelay is the most time between attempts, so calls work
	// soon after the machine is back.
	nodeReconnectDelay = 5 * time.Second
)

// nodeKeepAlive probes a quiet connection. TCP_USER_TIMEOUT replaces the probe
// count: the connection ends at the first timer past NodeUnackedLimit with a
// probe unanswered, so several probes must fit inside the limit, or one lost
// packet would cut every call on the connection.
var nodeKeepAlive = net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3}

type dialTCPFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// DialNode is DialContext for customer traffic to another machine. A machine
// that disappears sends no reset, so calls on its open connection would hang
// until TCP gives up, after about 15 minutes; here they fail about
// NodeUnackedLimit after it disappears, calls that only wait for an answer
// too. That also ends a connection whose machine reads nothing for that long
// while data waits for it.
func DialNode(ctx context.Context, target string, tlsCfg *tls.Config) (*grpc.ClientConn, error) {
	return dialWith(ctx, target, tlsCfg, dialNodeTCP, grpc.WithConnectParams(grpc.ConnectParams{
		Backoff:           backoff.Config{BaseDelay: 100 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: nodeReconnectDelay},
		MinConnectTimeout: NodeConnectTimeout,
	}))
}

func dialNodeTCP(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := (&net.Dialer{Timeout: NodeConnectTimeout, KeepAliveConfig: nodeKeepAlive}).DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if err := LimitUnacked(conn, NodeUnackedLimit); err != nil {
		slog.Default().Warn("wire: limit unacknowledged data to a node", "addr", addr, "err", err)
	}
	return conn, nil
}

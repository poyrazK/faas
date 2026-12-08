package vmmdgrpc

// Raw, TCP and UDP connections as sessions on the instance's bridge
// (connection-survival ADR §2, phase P1b). With FAAS_INSTANCE_BRIDGE_SESSIONS=1
// each such connection is one unix stream connection to the instance's
// persistent bridge instead of a process spawned for it (nsenter, a setns
// and an exec per connect). A session looks to the forward handlers like
// the per-connection process did: request bytes in, response bytes out
// until EOF, and Wait reporting a clean or failed end. The process path
// stays the fallback and the default.

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

const instanceBridgeSessionsEnv = "FAAS_INSTANCE_BRIDGE_SESSIONS"

// instanceBridgeSessionsEnabled reports whether raw, TCP and UDP
// connections use the persistent bridge, which needs the v2 bridge.
func instanceBridgeSessionsEnabled() bool {
	return os.Getenv(instanceBridgeSessionsEnv) == "1" && currentStreamBridgeVersion() == "v2" && persistentStreamBridgeEnabled()
}

// errSessionsUnsupported is a bridge that does not speak the session
// protocol; the connection falls back to its own process.
var errSessionsUnsupported = forwardstream.ErrSessionsUnsupported

// bridgeWaiter ends a bridge connection: Wait is nil for a clean end.
type bridgeWaiter interface{ Wait() error }

// bridgeConn is one raw, TCP or UDP connection to the guest: a session
// on the instance bridge or a per-connection bridge process.
type bridgeConn struct {
	run    bridgeWaiter
	kill   func()
	input  io.WriteCloser // Close ends the request
	output io.Reader      // EOF at the bridge's end, clean or not
	stderr func() string
	close  func()
}

// bridgeFailed reports a bridge that ended in failure: a process's
// nonzero exit or a session's failed end.
func bridgeFailed(err error) bool {
	var exitErr *exec.ExitError
	var sessionErr *instancebridge.SessionError
	return errors.As(err, &exitErr) || errors.As(err, &sessionErr)
}

// openBridgeConn opens a kind connection to the guest's port: a session
// when sessions are on, else (or when the bridge cannot serve one) a
// per-connection process.
func (s *Server) openBridgeConn(ctx context.Context, kind, instance, netnsName string, id bridgeIdentity, pid int, port uint32) (*bridgeConn, error) {
	if instanceBridgeSessionsEnabled() && s.streamBridges != nil {
		conn, err := s.openBridgeSession(ctx, kind, instance, netnsName, id, port)
		if !errors.Is(err, errSessionsUnsupported) {
			return conn, err
		}
		s.log.Warn("vmmd: instance bridge served no session; using a bridge process", "instance", instance, "kind", kind)
	}
	return openBridgeProcess(ctx, kind, id, pid, port)
}

func openBridgeProcess(ctx context.Context, kind string, id bridgeIdentity, pid int, port uint32) (*bridgeConn, error) {
	if kind == instancebridge.KindRaw {
		cmd, stdinR, stdinW, stdoutR, stderr, err := rawBridgeSpawn(ctx, id, pid, port)
		if err != nil {
			return nil, err
		}
		return processConn(cmd, stdinW, stdoutR, stderr.String, stdinR, stdinW, stdoutR), nil
	}
	pathEnv, path := tcpBridgePathEnv, vmmdTCPBridgePath
	if kind == instancebridge.KindUDP {
		pathEnv, path = udpBridgePathEnv, vmmdUDPBridgePath
	}
	cmd, stdinW, stdoutR, readyR, stderr, err := namespaceBridgeSpawn(ctx, id, pid, port, pathEnv, path)
	if err != nil {
		return nil, err
	}
	return processConn(cmd, stdinW, stdoutR, stderr.String, stdinW, stdoutR, readyR), nil
}

func processConn(cmd *exec.Cmd, input *os.File, output *os.File, stderr func() string, files ...*os.File) *bridgeConn {
	return &bridgeConn{
		run:    cmd,
		kill:   func() { _ = cmd.Process.Kill() },
		input:  input,
		output: output,
		stderr: stderr,
		close:  func() { closeFiles(files...) },
	}
}

// openBridgeSession leases the instance's bridge and starts a session.
// A raw session whose guest dial failed is returned already ended, with
// the dial error as its stderr, as the raw process reported it; TCP and
// UDP fail the open, as their process readiness did.
func (s *Server) openBridgeSession(ctx context.Context, kind, instance, netnsName string, id bridgeIdentity, port uint32) (*bridgeConn, error) {
	lease, err := s.streamBridges.acquireSession(ctx, instance, netnsName, id, port)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "instance bridge: %v", err)
	}
	session, err := dialBridgeSession(ctx, lease.entry.socket, id, kind, port)
	if err != nil {
		lease.release()
		return nil, err
	}
	session.OnRelease = lease.release
	return sessionConn(session), nil
}

// dialBridgeSession opens a session on a bridge's data socket
// (pkg/forwardstream, which forwardd shares), checking the peer is the
// bridge's uid.
func dialBridgeSession(ctx context.Context, socket string, id bridgeIdentity, kind string, port uint32) (*forwardstream.Session, error) {
	return forwardstream.Dial(ctx, socket, id.verifyBridgePeer, kind, port)
}

func sessionConn(s *forwardstream.Session) *bridgeConn {
	return &bridgeConn{run: s, kill: s.Kill, input: s.Input(), output: s, stderr: s.Stderr, close: s.Release}
}

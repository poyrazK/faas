package fcvm

// adr: 20261223130000 §2 — a session's guest gets the names it may call, and
// its connections to them go to gatewayd-internal with the identity vmmd
// attests.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxPrivateStartTimeout bounds private_start: a few system calls in the
// guest.
const sandboxPrivateStartTimeout = 10 * time.Second

// sandboxPrivateBootPath is sandbox-private.json in the optimized layout, a
// file of its own as sandbox-docker.json is.
const sandboxPrivateBootPath = "upper/etc/faas/sandbox-private.json"

// SandboxPrivateError is a session whose private access did not start.
type SandboxPrivateError struct {
	Instance string
	Detail   string
}

func (e *SandboxPrivateError) Error() string {
	return fmt.Sprintf("fcvm: sandbox %s private access: %s", e.Instance, e.Detail)
}

// sandboxPrivateBoot encodes sandbox-private.json for a session that boots
// with template commands; "" when private_start comes soon enough.
func sandboxPrivateBoot(domains []string, commands bool) (string, error) {
	if len(domains) == 0 || !commands {
		return "", nil
	}
	b, err := json.Marshal(domains)
	return string(b), err
}

// stageSandboxPrivateBootForOwner writes sandbox-private.json beside the
// session's sandbox.json on its private drive1.
func (v *JailerVMM) stageSandboxPrivateBootForOwner(ctx context.Context, owner nativeLaunchRecord, instance string, body []byte) error {
	if v.chrootBase == "" {
		return errors.New("vmm: stageSandboxPrivateBoot: chrootBase not configured")
	}
	drive1Img := filepath.Join(v.chrootRoot(instance), layerImageName)
	return v.stageDriveFile(ctx, owner, instance, drive1Img, driveFile{what: "vmm: stageSandboxPrivateBoot", path: sandboxPrivateBootPath,
		want: body, mode: 0o644})
}

// startSandboxPrivate tells the guest the session's private names.
func startSandboxPrivate(ctx context.Context, dialer SandboxDialer, instance string, domains []string) error {
	startCtx, cancel := context.WithTimeout(ctx, sandboxPrivateStartTimeout)
	defer cancel()
	conn, err := dialer.DialSandbox(startCtx, instance)
	if err != nil {
		return fmt.Errorf("fcvm: sandbox %s private access: %w", instance, err)
	}
	defer func() { _ = conn.Close() }()
	err = sandboxproto.Do(startCtx, conn, sandboxproto.Request{Op: sandboxproto.OpPrivateStart, PrivateDomains: domains},
		func(uint32, []byte) error { return nil }, &struct{}{})
	var guest *sandboxproto.GuestError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &guest) && guest.Code == sandboxproto.CodeInvalidRequest:
		// A guest-init from before private_start refuses the op as unknown.
		return &SandboxPrivateError{Instance: instance, Detail: "this node's sandbox guest cannot give private access yet"}
	case errors.As(err, &guest):
		return &SandboxPrivateError{Instance: instance, Detail: guest.Message}
	}
	return fmt.Errorf("fcvm: sandbox %s private access: %w", instance, err)
}

// SandboxPrivateDialer opens gatewayd-internal's sandbox socket.
type SandboxPrivateDialer func(ctx context.Context) (net.Conn, error)

// RegisterSandboxPrivateRelay sends each private connection of a session's or
// a hosted agent run's guest to the gateway. NOT safe to call concurrently with Wake; production
// wires it before serving traffic.
func (m *Manager) RegisterSandboxPrivateRelay(ctx context.Context, v *JailerVMM, nodeID string, dial SandboxPrivateDialer) error {
	budget := newMirrorBudget(api.SandboxPrivateConnsPerSession, api.SandboxPrivateConnsPerAccount)
	return v.registerGuestVsockLeaseHandler(sandboxproto.PrivateHostPort, api.SandboxPrivateConnsPerNode, func(lease Lease, conn net.Conn) (string, error) {
		return m.relaySandboxPrivate(ctx, nodeID, dial, budget, lease, conn)
	})
}

// relaySandboxPrivate relays one guest stream. A refusal is the guest's
// doing, not the node's: it closes the stream and reports no failure.
func (m *Manager) relaySandboxPrivate(ctx context.Context, nodeID string, dial SandboxPrivateDialer, budget *mirrorBudget, lease Lease, conn net.Conn) (string, error) {
	header, ok := m.privateCaller(lease)
	if !ok || !budget.take(lease.Instance, header.AccountID) {
		return "", nil
	}
	defer budget.give(lease.Instance, header.AccountID)
	timeout := api.SandboxPrivateConnectTimeoutSec * time.Second
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return "read", err
	}
	r := bufio.NewReaderSize(conn, sandboxprivate.MaxHeaderBytes)
	d, err := sandboxproto.ReadPrivateDial(r)
	if err != nil {
		return "", nil //nolint:nilerr // the guest sent something else
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	up, err := dial(dialCtx)
	if err != nil {
		return "connect", fmt.Errorf("fcvm: sandbox private relay: %w", err)
	}
	defer func() { _ = up.Close() }()
	header.NodeID, header.Instance, header.Name, header.Port = nodeID, lease.Instance, d.Name, d.Port
	if err := sandboxprivate.WriteHeader(up, header); err != nil {
		return "write", err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return "read", err
	}
	guest, host := &bufferedConn{Conn: conn, r: r}, &bufferedConn{Conn: up, r: up}
	if relay := m.agentPrivateOpened(lease.Instance); relay != nil {
		// A run paused while it waits on the model resumes for an answer.
		defer relay.Close()
		guest.r, host.r = relay.Reader(ctx, guest.r, false), relay.Reader(ctx, host.r, true)
	}
	sandboxprivate.Splice(guest, host)
	return "", nil
}

// privateCaller names the session or the hosted agent run whose VM opened a
// private stream, and counts the stream against its rate. Not ok refuses it.
func (m *Manager) privateCaller(lease Lease) (sandboxprivate.Header, bool) {
	if lease.sandboxCLI != nil {
		return sandboxprivate.Header{SandboxID: lease.sandboxCLI.sessionID, AccountID: lease.AccountID},
			lease.AccountID != "" && m.ownsSandboxCLILease(lease) && lease.sandboxCLI.privateDials.Allow()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.live[lease.Instance]
	if inst == nil || !inst.AgentRunOnly || inst.AgentRunRelay == nil || inst.AccountID == "" || inst.Lease.Slot != lease.Slot ||
		lease.processGeneration == 0 || m.processGenerations[lease.Instance] != lease.processGeneration ||
		m.instanceStops[lease.Instance] != nil || m.pendingCleanup[lease.Instance] != nil {
		return sandboxprivate.Header{}, false
	}
	if inst.privateDials == nil {
		inst.privateDials = rate.NewLimiter(api.SandboxPrivateDialsPerSecond, api.SandboxPrivateDialBurst)
	}
	return sandboxprivate.Header{AgentRunID: inst.AgentRunRelay.RunID, AccountID: inst.AccountID}, inst.privateDials.Allow()
}

// bufferedConn reads what r buffered before the rest of the connection.
type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

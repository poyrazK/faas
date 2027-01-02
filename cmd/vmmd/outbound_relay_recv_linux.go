//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/outbound/relaywire"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// VsockOutboundRelayHostPort is the host endpoint guest-init's loopback
// outbound relay connects to (ADR-989).
const VsockOutboundRelayHostPort uint32 = fcvm.VsockOutboundRelayHostPort

// OutboundRelayReceiver splices an app's relay connection to outboundd. The
// per-instance listener identifies the app; vmmd never parses the bytes.
type OutboundRelayReceiver struct {
	ctx         context.Context
	log         *slog.Logger
	mgr         *fcvm.Manager
	signer      *workloadidentity.Signer
	dial        outboundRelayDialer // one attempt per gateway
	wait        outboundRelayDialer // keeps trying; nil never waits
	waiters     outboundRelayWaiters
	now         func() time.Time
	deployments workloadIdentityDeployments

	warnMu               sync.Mutex
	lastUnconfiguredWarn time.Time
}

// UseDeployments names each app relay assertion's environment, so outboundd
// can keep stage instances off production's managed integrations.
func (r *OutboundRelayReceiver) UseDeployments(d workloadIdentityDeployments) {
	if r != nil {
		r.deployments = d
	}
}

// StartOutboundRelayReceiver binds the relay port. Without a signer or a
// target the port still accepts and answers an outbound_relay_unavailable 503,
// so apps fail fast with a reason instead of a dropped connection.
func StartOutboundRelayReceiver(ctx context.Context, log *slog.Logger, mgr *fcvm.Manager, signer *workloadidentity.Signer, dialer *relaywire.Dialer, jailer *fcvm.JailerVMM) (*OutboundRelayReceiver, error) {
	if ctx == nil || jailer == nil {
		return nil, errors.New("outbound relay vsock: context and jailer are required")
	}
	if log == nil {
		log = slog.Default()
	}
	r := &OutboundRelayReceiver{ctx: ctx, log: log, mgr: mgr, signer: signer, now: time.Now}
	if dialer != nil {
		r.dial, r.wait = dialer.DialNow, dialer.Dial
	}
	if err := jailer.RegisterGuestVsockStreamHandler(VsockOutboundRelayHostPort, r.handleGuestStream); err != nil {
		return nil, fmt.Errorf("outbound relay receiver register port %d: %w", VsockOutboundRelayHostPort, err)
	}
	log.Info("outbound relay receiver registered", "vsock_host_port", VsockOutboundRelayHostPort,
		"enabled", signer != nil && dialer != nil)
	return r, nil
}

func (r *OutboundRelayReceiver) Close() {}

// outboundRelayUnconfiguredWarnEvery bounds the log line an unconfigured node
// writes for each relay attempt.
const outboundRelayUnconfiguredWarnEvery = time.Minute

func (r *OutboundRelayReceiver) warnUnconfigured(instance string) {
	now := r.now()
	r.warnMu.Lock()
	due := r.lastUnconfiguredWarn.IsZero() || now.Sub(r.lastUnconfiguredWarn) >= outboundRelayUnconfiguredWarnEvery
	if due {
		r.lastUnconfiguredWarn = now
	}
	r.warnMu.Unlock()
	if due {
		r.log.Warn("outbound relay: refused app connection; workload identity or outboundd target is not configured on this node",
			"instance", instance, "signer", r.signer != nil, "target", r.dial != nil)
	}
}

func (r *OutboundRelayReceiver) handleGuestStream(instance string, guest net.Conn) (string, error) {
	if r.mgr == nil {
		return "", nil
	}
	app, account, run, err := r.mgr.InstanceRehearsalRelayIdentity(r.ctx, instance)
	if err != nil {
		if session, sessionErr := r.mgr.InstanceRehearsalRecorder(instance); sessionErr == nil {
			session.Fail()
		}
		return "protocol", err
	}
	if run != "" {
		session, err := r.mgr.InstanceRehearsalRecorder(instance)
		if err != nil {
			return "protocol", err
		}
		return "", r.serveRehearsalRelay(session, instance, app, account, run, guest)
	}
	if r.signer == nil || r.dial == nil {
		// Not a transport failure: this node has no workload-identity key or
		// outboundd target. Tell the app instead of dropping the connection,
		// so the failure is visible to the customer and in vmmd's log.
		r.warnUnconfigured(instance)
		detail := outboundRelayNoGateway
		if r.signer == nil {
			detail = outboundRelayNoIdentity
		}
		writeOutboundRelayUnavailable(guest, guest, detail)
		return "", nil
	}
	preamble, err := r.relayPreamble(instance)
	if err != nil {
		return "protocol", err
	}
	upstream, fromGuest, err := r.connect(instance, guest)
	if errors.Is(err, errOutboundRelayGuestGone) {
		return "", nil
	}
	if err != nil {
		writeOutboundRelayUnavailable(guest, fromGuest, outboundRelayNoAnswer)
		return "write", fmt.Errorf("outbound relay: dial outboundd: %w", err)
	}
	defer func() { _ = upstream.Close() }()
	if err := relaywire.Write(upstream, preamble); err != nil {
		return "write", err
	}
	// ADR-20261027090012: an agent run whose model-wait pause is on reports
	// its relay bytes, and outboundd's bytes resume a paused VM before they
	// are written to it.
	if relay := r.mgr.AgentRelayOpened(instance); relay != nil {
		defer relay.Close()
		spliceOutboundRelayReaders(guest, upstream, relay.Reader(r.ctx, fromGuest, false), relay.Reader(r.ctx, upstream, true))
		return "", nil
	}
	spliceOutboundRelayReaders(guest, upstream, fromGuest, upstream)
	return "", nil
}

// connect opens a gateway connection for guest and returns the reader that
// yields the guest's bytes from the start. When no gateway answers at once it
// waits, unless too many streams already do.
func (r *OutboundRelayReceiver) connect(instance string, guest net.Conn) (net.Conn, io.Reader, error) {
	ctx, cancel := context.WithTimeout(r.ctx, relaywire.DialWindow)
	defer cancel()
	upstream, err := r.dial(ctx)
	if err == nil || r.wait == nil || !r.waiters.enter(instance) {
		return upstream, guest, err
	}
	defer r.waiters.leave(instance)
	return waitOutboundRelay(ctx, r.wait, guest)
}

// relayPreamble identifies the instance as an agent run (ADR-20261027090010 §7), a
// sandbox session (ADR-20261231093237), a
// Run with granted integrations (ADR-990) or an app (ADR-989). A Run
// without grants, an agent run without a relay principal, or any other
// instance, gets no relay.
func (r *OutboundRelayReceiver) relayPreamble(instance string) (relaywire.Preamble, error) {
	app, account, run, simErr := r.mgr.InstanceRehearsalRelayIdentity(r.ctx, instance)
	if simErr != nil {
		return relaywire.Preamble{}, simErr
	}
	if run != "" {
		token, err := r.signer.MintRehearsalRelay(r.now(), account, app, instance, run)
		if err != nil {
			return relaywire.Preamble{}, err
		}
		return relaywire.Preamble{Assertion: token.BearerValue()}, nil
	}
	if accountID, relay, err := r.mgr.AgentRunRelayIdentity(instance); err == nil {
		// ADR-20261027090010 §7: an agent run's relay names the run, its lease and its
		// tenant; outboundd checks the lease and the version's integrations
		// on every request.
		token, mintErr := r.signer.MintAgentRun(r.now(), workloadidentity.AgentRunClaims{AccountID: accountID, RunID: relay.RunID,
			LeaseToken: relay.LeaseToken, TenantID: relay.TenantID, AgentID: relay.AgentID, AgentVersion: relay.AgentVersion},
			workloadidentity.OutboundRelayAudience)
		if mintErr != nil {
			return relaywire.Preamble{}, fmt.Errorf("outbound relay: mint agent run assertion: %w", mintErr)
		}
		return relaywire.Preamble{Assertion: token.BearerValue()}, nil
	}
	accountID, sandboxID, err := r.mgr.SandboxRelayIdentity(instance)
	if errors.Is(err, fcvm.ErrSandboxRelayLimited) {
		return relaywire.Preamble{}, err
	}
	if err == nil {
		// ADR-20261231093237: a session's relay reaches its MCP gateway alone;
		// outboundd reads what it may call on every request.
		token, mintErr := r.signer.MintSandboxRelay(r.now(), accountID, sandboxID, instance)
		if mintErr != nil {
			return relaywire.Preamble{}, fmt.Errorf("outbound relay: mint sandbox assertion: %w", mintErr)
		}
		return relaywire.Preamble{Assertion: token.BearerValue()}, nil
	}
	appID, accountID, err := r.mgr.InstanceExternalActionIdentity(r.ctx, instance)
	if err != nil {
		return relaywire.Preamble{}, err
	}
	if accountID, executionID, leaseToken, integrations, err := r.mgr.ExecutionRelayIdentity(instance); err == nil {
		token, mintErr := r.signer.MintExecution(r.now(), accountID, executionID, leaseToken, workloadidentity.OutboundRelayAudience)
		if mintErr != nil {
			return relaywire.Preamble{}, fmt.Errorf("outbound relay: mint execution assertion: %w", mintErr)
		}
		return relaywire.Preamble{Assertion: token.BearerValue(), ExecutionIntegrations: integrations}, nil
	}
	if appID == "" || accountID == "" {
		return relaywire.Preamble{}, fmt.Errorf("outbound relay: instance identity unavailable")
	}
	environment, err := instanceEnvironment(r.ctx, r.mgr, r.deployments, instance)
	if err != nil {
		return relaywire.Preamble{}, fmt.Errorf("outbound relay: %w", err)
	}
	token, err := r.signer.MintEnvironment(r.now(), accountID, appID, instance, environment, workloadidentity.OutboundRelayAudience)
	if err != nil {
		return relaywire.Preamble{}, fmt.Errorf("outbound relay: mint assertion: %w", err)
	}
	return relaywire.Preamble{Assertion: token.AccessToken}, nil
}

// spliceOutboundRelayReaders copies both directions. When either direction
// fails rather than reaching EOF, both connections close so the other copy
// cannot block forever. Once outboundd has closed, the guest's stream closes
// too: Firecracker passes no half-close on, so the guest would keep the
// stream, and a place under its cap, for the VM's life (ADR-989 am. 2). It
// reads the guest's bytes from fromGuest and outboundd's from fromUpstream,
// readers that wrap the two connections.
func spliceOutboundRelayReaders(guest, upstream net.Conn, fromGuest, fromUpstream io.Reader) {
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if _, err := io.Copy(upstream, fromGuest); err != nil {
			_ = guest.Close()
			_ = upstream.Close()
			return
		}
		if half, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
	}()
	_, _ = io.Copy(guest, fromUpstream)
	_ = guest.Close()
	_ = upstream.Close()
	<-sent
}

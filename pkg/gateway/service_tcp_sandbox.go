package gateway

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/tcpmetrics"
)

// SandboxSessionTarget is a running sandbox session an app may connect to.
type SandboxSessionTarget struct {
	SandboxID, AccountID, NodeID, InstanceID string
	// CallerAccountID and CallerPlan are the calling app's. Its account's
	// private TCP sessions bound these connections too.
	CallerAccountID string
	CallerPlan      api.Plan
	// CallerAppID, CallerApp and CallerEnvironment name the calling app.
	CallerAppID, CallerApp, CallerEnvironment string
}

// ServiceTCPSandboxes carries apps' connections to the sandbox sessions that
// let them in (ADR-20261225075804 §1). A session's address is in the service
// address block and means that session only to the app it was given to.
type ServiceTCPSandboxes struct {
	// Resolve returns the session at address for the calling deployment.
	// ok=false means none let it in; ErrServiceTCPTargetUnavailable means the
	// session has no running VM, which a connection never starts; target still
	// names both sides.
	Resolve func(ctx context.Context, callerAppID, callerDeploymentID string, address netip.Addr) (target SandboxSessionTarget, ok bool, err error)
	// Forward carries conn to a port of the session.
	Forward func(ctx context.Context, conn net.Conn, target SandboxSessionTarget, port int) error
	// Refused, when set, hears of a connection refused for reason, one of
	// api's private call reasons.
	Refused func(target SandboxSessionTarget, port int, reason string)
}

func (s *ServiceTCPSandboxes) refused(target SandboxSessionTarget, port uint16, reason string) {
	if s.Refused != nil {
		s.Refused(target, int(port), reason)
	}
}

// serveSandbox handles a connection to an address of the sessions' half of
// the block. handled=false leaves it to the apps: one from before the block
// was split may hold the address.
func (p *ServiceTCPProxy) serveSandbox(ctx context.Context, conn net.Conn, session *tcpmetrics.Session, callerAppID, callerDeploymentID string, dst netip.AddrPort) (handled bool, outcome, reason string, err error) {
	sandboxes := p.cfg.Sandboxes
	if sandboxes == nil {
		return false, "", "", nil
	}
	if index, ok := api.ServiceAddressIndexOf(dst.Addr()); !ok || index < api.SandboxAddressIndexMin {
		return false, "", "", nil
	}
	target, ok, err := sandboxes.Resolve(ctx, callerAppID, callerDeploymentID, dst.Addr())
	switch {
	case errors.Is(err, ErrServiceTCPTargetUnavailable):
		sandboxes.refused(target, dst.Port(), api.SandboxPrivateNotRunning)
		return true, "", "target_unavailable", err
	case err != nil:
		return true, "", "registry_unavailable", err
	case !ok:
		return false, "", "", nil
	case slices.Contains(api.SandboxPrivateRefusedPorts, int(dst.Port())):
		sandboxes.refused(target, dst.Port(), api.SandboxPrivatePort)
		return true, "", "reserved_port", nil
	}
	session.Bind(target.AccountID)
	releaseAccount, ok := p.accounts.acquire(target.CallerAccountID, p.cfg.SessionsPerAccount(target.CallerPlan))
	if !ok {
		sandboxes.refused(target, dst.Port(), api.SandboxPrivateConnectionLimit)
		return true, "", "account_limit", nil
	}
	defer releaseAccount()
	releaseApp, ok := p.accounts.acquire("sandboxes of "+callerAppID, api.SandboxCallerConnsPerApp)
	if !ok {
		sandboxes.refused(target, dst.Port(), api.SandboxPrivateConnectionLimit)
		return true, "", "account_limit", nil
	}
	defer releaseApp()
	err = sandboxes.Forward(ctx, conn, target, int(dst.Port()))
	if err != nil {
		return true, "error", "", err
	}
	return true, "success", "", nil
}

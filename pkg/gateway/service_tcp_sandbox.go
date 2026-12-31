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
}

// ServiceTCPSandboxes carries apps' connections to the sandbox sessions that
// let them in (ADR-20261225075804 §1). A session's address is in the service
// address block and means that session only to the app it was given to.
type ServiceTCPSandboxes struct {
	// Resolve returns the session at address for the calling deployment.
	// ok=false means none let it in; ErrServiceTCPTargetUnavailable means the
	// session has no running VM, which a connection never starts.
	Resolve func(ctx context.Context, callerAppID, callerDeploymentID string, address netip.Addr) (target SandboxSessionTarget, ok bool, err error)
	// Forward carries conn to a port of the session; target.AppID is its id.
	Forward func(ctx context.Context, conn net.Conn, target Target) error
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
		return true, "", "target_unavailable", err
	case err != nil:
		return true, "", "registry_unavailable", err
	case !ok:
		return false, "", "", nil
	case slices.Contains(api.SandboxPrivateRefusedPorts, int(dst.Port())):
		return true, "", "reserved_port", nil
	}
	session.Bind(target.AccountID)
	releaseAccount, ok := p.accounts.acquire(target.CallerAccountID, p.cfg.SessionsPerAccount(target.CallerPlan))
	if !ok {
		return true, "", "account_limit", nil
	}
	defer releaseAccount()
	releaseApp, ok := p.accounts.acquire("sandboxes of "+callerAppID, api.SandboxCallerConnsPerApp)
	if !ok {
		return true, "", "account_limit", nil
	}
	defer releaseApp()
	err = sandboxes.Forward(ctx, conn, Target{AppID: target.SandboxID, NodeID: target.NodeID, InstanceID: target.InstanceID, Port: int(dst.Port())})
	if err != nil {
		return true, "error", "", err
	}
	return true, "success", "", nil
}

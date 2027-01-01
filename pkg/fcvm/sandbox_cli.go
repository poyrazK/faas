package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A single VM's streams are also capped by its listener.
const sandboxCLIWorkerConnections = 128

type sandboxCLIBindings interface {
	SandboxCLIBinding(ctx context.Context, accountID, sandboxID, nodeID, instance string) (agentstore.SandboxCLIApp, error)
	SandboxIdentityBinding(ctx context.Context, accountID, sandboxID, nodeID, instance string) (string, error)
	SandboxSigningAllowed(ctx context.Context, accountID, sandboxID, nodeID, instance string) (bool, error)
	SandboxInfo(ctx context.Context, accountID, sandboxID, nodeID, instance string) (agentstore.SandboxInfo, error)
}

type sandboxCLIDeployments interface {
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
	ListDeploymentsForApp(ctx context.Context, appID string, limit, offset int) ([]state.Deployment, error)
	ListDeploymentLogs(ctx context.Context, deploymentID string, beforeSeq int64, limit int) ([]state.LogEntry, bool, error)
}

// The host stamps this on its lease before the guest can run template commands.
type sandboxCLIIdentity struct {
	sessionID string
	requests  *rate.Limiter
	// privateDials limits new private connections (ADR-20261223130000 §4).
	privateDials *rate.Limiter
	// mcpDials limits new connections to the MCP gateway (ADR-20261231093237).
	mcpDials *rate.Limiter
}

func newSandboxCLIIdentity(sessionID string) *sandboxCLIIdentity {
	return &sandboxCLIIdentity{sessionID: sessionID, requests: rate.NewLimiter(api.SandboxCLIRequestsPerSecond, api.SandboxCLIRequestBurst),
		privateDials: rate.NewLimiter(api.SandboxPrivateDialsPerSecond, api.SandboxPrivateDialBurst),
		mcpDials:     rate.NewLimiter(rate.Limit(api.SandboxMCPDialsPerSecond), api.SandboxMCPDialBurst)}
}

// RegisterSandboxCLIReceiver ties requests to the Firecracker process that
// opened the stream. The guest has no API credentials or target selectors.
func (m *Manager) RegisterSandboxCLIReceiver(ctx context.Context, v *JailerVMM, nodeID string, bindings sandboxCLIBindings, deployments sandboxCLIDeployments) error {
	dbSlots := make(chan struct{}, api.SandboxCLIDBConcurrency)
	return v.registerGuestVsockLeaseHandler(sandboxproto.CLIHostPort, sandboxCLIWorkerConnections, func(lease Lease, conn net.Conn) (string, error) {
		deadline := time.Now().Add(sandboxproto.CLITimeout)
		if err := conn.SetDeadline(deadline); err != nil {
			return "read", err
		}
		req, err := sandboxproto.ReadCLIRequest(conn)
		if err != nil {
			var transportErr net.Error
			if errors.As(err, &transportErr) {
				return "read", err
			}
			return "protocol", err
		}
		requestCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		reply := m.readSandboxCLI(requestCtx, lease, nodeID, bindings, deployments, dbSlots, req)
		if err := json.NewEncoder(conn).Encode(reply); err != nil {
			return "write", err
		}
		return "", nil
	})
}

func (m *Manager) ownsSandboxCLILease(lease Lease) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, quarantined := m.restartQuarantine[lease.Instance]
	if lease.sandboxCLI == nil || lease.processGeneration == 0 || m.processGenerations[lease.Instance] != lease.processGeneration ||
		quarantined || m.instanceStops[lease.Instance] != nil || m.pendingCleanup[lease.Instance] != nil {
		return false
	}
	if inst := m.live[lease.Instance]; inst != nil {
		return inst.SandboxID == lease.sandboxCLI.sessionID && inst.Lease.Slot == lease.Slot &&
			inst.Lease.AccountID == lease.AccountID && inst.Lease.sandboxCLI == lease.sandboxCLI
	}
	// A cold guest may be running its template before Manager publishes the
	// live instance. The database still requires its exact scheduled placement.
	return true
}

func (m *Manager) readSandboxCLI(ctx context.Context, lease Lease, nodeID string, bindings sandboxCLIBindings,
	store sandboxCLIDeployments, dbSlots chan struct{}, req sandboxproto.CLIRequest) sandboxproto.CLIReply {
	refused := sandboxproto.CLIReply{Error: "the sandbox session is unavailable"}
	if lease.AccountID == "" || nodeID == "" || !m.ownsSandboxCLILease(lease) {
		return refused
	}
	if !lease.sandboxCLI.requests.Allow() {
		return sandboxproto.CLIReply{Error: "sandbox CLI rate limit reached. Try again shortly."}
	}
	// The connection limit bounds waiters. Let short database contention clear
	// within the request deadline so a one-shot template command can proceed.
	select {
	case dbSlots <- struct{}{}:
		defer func() { <-dbSlots }()
	case <-ctx.Done():
		return sandboxproto.CLIReply{Error: "sandbox CLI is busy. Try again shortly."}
	}
	id := lease.sandboxCLI.sessionID
	if req.Command == sandboxproto.CLIIdentityToken {
		return m.mintSandboxIdentity(ctx, lease, nodeID, bindings, req.Audience)
	}
	if req.Command == sandboxproto.CLISignRequest {
		return m.signSandboxRequest(ctx, lease, nodeID, bindings, req.Authority)
	}
	if req.Command == sandboxproto.CLIInfo {
		info, err := bindings.SandboxInfo(ctx, lease.AccountID, id, nodeID, lease.Instance)
		if err != nil || !m.ownsSandboxCLILease(lease) {
			return refused
		}
		return sandboxproto.CLIReply{SandboxID: id, Session: sandboxCLISession(info)}
	}
	app, err := bindings.SandboxCLIBinding(ctx, lease.AccountID, id, nodeID, lease.Instance)
	if err != nil || !m.ownsSandboxCLILease(lease) {
		return refused
	}
	reply := sandboxproto.CLIReply{SandboxID: id}
	if app.ID != "" {
		reply.App = &sandboxproto.CLIApp{Slug: app.Slug, Status: app.Status}
	}
	if req.Command == sandboxproto.CLIWhoami {
		return reply
	}
	if app.ID == "" {
		return sandboxproto.CLIReply{Error: "no app access; create the session with --cli-app"}
	}
	if err := readSandboxCLIApp(ctx, store, app.ID, req, &reply); err != nil {
		return sandboxproto.CLIReply{Error: "could not read the linked app"}
	}
	// Recheck lifecycle and app eligibility after reading their data.
	bound, err := bindings.SandboxCLIBinding(ctx, lease.AccountID, id, nodeID, lease.Instance)
	if err != nil || bound.ID != app.ID || !m.ownsSandboxCLILease(lease) {
		return refused
	}
	return reply
}

func readSandboxCLIApp(ctx context.Context, store sandboxCLIDeployments, appID string, req sandboxproto.CLIRequest, reply *sandboxproto.CLIReply) error {
	switch req.Command {
	case sandboxproto.CLIStatus:
		reply.App.Environment = api.DefaultEnvScope
		d, err := store.LiveDeploymentForScope(ctx, appID, reply.App.Environment)
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		live := sandboxCLIDeployment(d)
		reply.App.LiveDeployment = &live
	case sandboxproto.CLIDeployments:
		rows, err := store.ListDeploymentsForApp(ctx, appID, req.Limit, 0)
		if err != nil {
			return err
		}
		for _, d := range rows {
			reply.Recent = append(reply.Recent, sandboxCLIDeployment(d))
		}
	case sandboxproto.CLILogs:
		rows, err := store.ListDeploymentsForApp(ctx, appID, 1, 0)
		if err != nil || len(rows) == 0 {
			return err
		}
		deployment := sandboxCLIDeployment(rows[0])
		if deployment.Environment == "" {
			deployment.Environment = api.DefaultEnvScope
		}
		reply.LogDeployment = &deployment
		logs, _, err := store.ListDeploymentLogs(ctx, deployment.ID, 0, req.Limit)
		if err != nil {
			return err
		}
		for i := len(logs) - 1; i >= 0; i-- {
			line := logs[i]
			text := line.Line
			if len(text) > sandboxproto.CLIMaxLogBytes {
				text = strings.ToValidUTF8(text[:sandboxproto.CLIMaxLogBytes], "") + "…"
			}
			reply.Logs = append(reply.Logs, sandboxproto.CLILog{Stream: line.Stream, Line: text, WrittenAt: line.WrittenAt})
		}
	default:
		return fmt.Errorf("unknown sandbox CLI command")
	}
	return nil
}

func sandboxCLISession(i agentstore.SandboxInfo) *sandboxproto.CLISession {
	return &sandboxproto.CLISession{Kind: i.Kind, Preset: i.Preset, RAMMB: i.RAMMB, VCPU: i.VCPU, VolumeGB: i.VolumeGB, Docker: i.Docker,
		Network: i.NetworkMode, EgressAllow: i.EgressAllow, EgressDeny: i.EgressDeny, ExpiresAt: i.ExpiresAt.UTC(), IdleTimeoutS: i.IdleTimeoutSec,
		PrivatePorts: i.PrivatePorts, PublicPorts: i.PublicPorts, MCPServers: i.MCPServers, SelfService: i.SelfService,
		RefusedHosts: i.RefusedDomains, Briefing: i.Briefing}
}

func sandboxCLIDeployment(d state.Deployment) sandboxproto.CLIDeployment {
	return sandboxproto.CLIDeployment{ID: d.ID, Status: string(d.Status), Environment: d.Scope, CreatedAt: d.CreatedAt}
}

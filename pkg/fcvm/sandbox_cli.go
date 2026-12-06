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

type sandboxCLIBindings interface {
	SandboxCLIBinding(ctx context.Context, accountID, sandboxID, nodeID, instance string) (agentstore.SandboxCLIApp, error)
}

type sandboxCLIDeployments interface {
	LiveDeployment(ctx context.Context, appID string) (state.Deployment, error)
	ListDeploymentsForApp(ctx context.Context, appID string, limit, offset int) ([]state.Deployment, error)
	ListDeploymentLogs(ctx context.Context, deploymentID string, beforeSeq int64, limit int) ([]state.LogEntry, bool, error)
}

// RegisterSandboxCLIReceiver ties requests to the Firecracker process that
// opened the stream. The guest has no API credentials or target selectors.
func (m *Manager) RegisterSandboxCLIReceiver(v *JailerVMM, nodeID string, bindings sandboxCLIBindings, deployments sandboxCLIDeployments) error {
	dbSlots := make(chan struct{}, api.SandboxCLIDBConcurrency)
	return v.registerGuestVsockLeaseHandler(sandboxproto.CLIHostPort, func(lease Lease, conn net.Conn) (string, error) {
		deadline := time.Now().Add(sandboxproto.CLITimeout)
		if err := conn.SetDeadline(deadline); err != nil {
			return "read", err
		}
		req, err := sandboxproto.ReadCLIRequest(conn)
		if err != nil {
			return "protocol", err
		}
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		defer cancel()
		reply := m.readSandboxCLI(ctx, lease, nodeID, bindings, deployments, dbSlots, req)
		if err := json.NewEncoder(conn).Encode(reply); err != nil {
			return "write", err
		}
		return "", nil
	})
}

func (m *Manager) sandboxCLIInstance(lease Lease) *Instance {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.live[lease.Instance]
	_, quarantined := m.restartQuarantine[lease.Instance]
	if inst == nil || inst.SandboxID == "" || m.instanceStops[lease.Instance] != nil || m.pendingCleanup[lease.Instance] != nil ||
		quarantined || inst.Lease.Slot != lease.Slot ||
		inst.Lease.processGeneration != lease.processGeneration || inst.Lease.AccountID != lease.AccountID {
		return nil
	}
	if inst.sandboxCLIRate == nil {
		inst.sandboxCLIRate = rate.NewLimiter(api.SandboxCLIRequestsPerSecond, api.SandboxCLIRequestBurst)
	}
	return inst
}

func (m *Manager) readSandboxCLI(ctx context.Context, lease Lease, nodeID string, bindings sandboxCLIBindings,
	store sandboxCLIDeployments, dbSlots chan struct{}, req sandboxproto.CLIRequest) sandboxproto.CLIReply {
	refused := sandboxproto.CLIReply{Error: "the sandbox session is unavailable"}
	inst := m.sandboxCLIInstance(lease)
	if inst == nil || lease.AccountID == "" || nodeID == "" {
		return refused
	}
	if !inst.sandboxCLIRate.Allow() {
		return sandboxproto.CLIReply{Error: "sandbox CLI rate limit reached. Try again shortly."}
	}
	select {
	case dbSlots <- struct{}{}:
		defer func() { <-dbSlots }()
	default:
		return sandboxproto.CLIReply{Error: "sandbox CLI is busy. Try again shortly."}
	}
	id := inst.SandboxID
	app, err := bindings.SandboxCLIBinding(ctx, lease.AccountID, id, nodeID, lease.Instance)
	if err != nil {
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
	if err != nil || bound.ID != app.ID || m.sandboxCLIInstance(lease) != inst {
		return refused
	}
	return reply
}

func readSandboxCLIApp(ctx context.Context, store sandboxCLIDeployments, appID string, req sandboxproto.CLIRequest, reply *sandboxproto.CLIReply) error {
	switch req.Command {
	case sandboxproto.CLIStatus:
		d, err := store.LiveDeployment(ctx, appID)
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
		logs, _, err := store.ListDeploymentLogs(ctx, rows[0].ID, 0, req.Limit)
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

func sandboxCLIDeployment(d state.Deployment) sandboxproto.CLIDeployment {
	return sandboxproto.CLIDeployment{ID: d.ID, Status: string(d.Status), CreatedAt: d.CreatedAt}
}

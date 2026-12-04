package state

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// appTaskServiceAddressCallers is service DNS's view of the running app task
// VMs on hostIP (ADR-576, ADR-20261118070000): the identity the service proxy
// admits through AppTaskCallersByHostIP, gated on node readiness by the
// task's created_at, which precedes the task VM's namespace.
func (s *PgStore) appTaskServiceAddressCallers(ctx context.Context, nodeName, hostIP string) ([]ServiceAddressCaller, error) {
	rows, err := sqlc.New().AppTaskServiceAddressCallersByHostIP(ctx, s.pool,
		sqlc.AppTaskServiceAddressCallersByHostIPParams{HostIp: hostIP, NodeName: nodeName})
	if err != nil {
		return nil, fmt.Errorf("state: app task service address caller lookup: %w", err)
	}
	callers := make([]ServiceAddressCaller, 0, len(rows))
	for _, r := range rows {
		caller := ServiceAddressCaller{AppID: r.AppID, AccountID: r.AccountID, DeploymentID: r.DeploymentID, StartedAt: r.CreatedAt.Time}
		if r.ServiceAddressReadyAt.Valid {
			at := r.ServiceAddressReadyAt.Time
			caller.NodeReadyAt = &at
		}
		callers = append(callers, caller)
	}
	return callers, nil
}

// appTaskServiceAddressCallersLocked is the MemStore half of
// appTaskServiceAddressCallers. The caller holds m.mu.
func (m *MemStore) appTaskServiceAddressCallersLocked(nodeName string, address netip.Addr) []ServiceAddressCaller {
	var callers []ServiceAddressCaller
	for id, n := range m.appTaskNetworks {
		task, ok := m.appTasks[id]
		host, err := netip.ParseAddr(n.hostIP)
		if !ok || err != nil || host != address || !n.active || task.Status != AppTaskRunning ||
			task.LeaseToken == nil || *task.LeaseToken != n.leaseToken || task.LeaseExpiresAt == nil ||
			!task.LeaseExpiresAt.After(time.Now()) || task.CancelRequested != nil {
			continue
		}
		// The MemStore records a task's network without a node when the
		// caller names none, like AppTaskCallersByHostIP accepts.
		node, known := m.computeNodes[n.nodeID]
		if nodeName != "" && (!known || node.Name != nodeName) {
			continue
		}
		app, ok := m.apps[task.AppID]
		if !ok || app.Status == AppDeleted {
			continue
		}
		caller := ServiceAddressCaller{AppID: app.ID, AccountID: app.AccountID, DeploymentID: task.DeploymentID, StartedAt: task.CreatedAt}
		if at, ok := m.serviceAddressReadyAt[node.ID]; known && ok {
			caller.NodeReadyAt = &at
		}
		callers = append(callers, caller)
	}
	return callers
}

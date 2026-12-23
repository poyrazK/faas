package state

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Mirrors of pkg/events kinds; pkg/state cannot import pkg/events.
const (
	runtimeLivenessFailedKind  = "instances.liveness_failed"
	runtimeRestartLoopParkKind = "instances.parked_liveness_exhausted"
	runtimeBootCompletedKind   = "wake.boot_completed"
)

// RuntimeFailureEventReader reads the runtime failures that open Issues
// (ADR-20261215205834). It is optional so narrow test stores need not
// implement it; apid runs no runtime-failure projector on a store without it.
type RuntimeFailureEventReader interface {
	// ListRuntimeFailureEventsAfter lists OOM kills, failed VM boots,
	// liveness failures and restart-loop parks after the (afterAt, afterID)
	// cursor and before until, oldest first, at most limit rows.
	ListRuntimeFailureEventsAfter(ctx context.Context, afterAt time.Time, afterID int64, until time.Time, limit int) ([]Event, error)
	// RuntimeFailureNodeServedOtherDeployment reports whether the failure's
	// node completed a boot of another deployment in [since, until]. The node
	// is nodeID, or else the node of instanceID.
	RuntimeFailureNodeServedOtherDeployment(ctx context.Context, nodeID, instanceID, deploymentID string, since, until time.Time) (bool, error)
	// ListDeploymentLivenessFailures lists the deployment's liveness
	// failures in [since, until], oldest first, at most limit rows.
	ListDeploymentLivenessFailures(ctx context.Context, deploymentID string, since, until time.Time, limit int) ([]Event, error)
}

func runtimeTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// ListRuntimeFailureEventsAfter runs the sqlc query.
func (s *PgStore) ListRuntimeFailureEventsAfter(ctx context.Context, afterAt time.Time, afterID int64, until time.Time, limit int) ([]Event, error) {
	rows, err := sqlc.New().ListRuntimeFailureEventsAfter(ctx, s.pool, sqlc.ListRuntimeFailureEventsAfterParams{
		AfterAt: runtimeTime(afterAt), AfterID: afterID, Until: runtimeTime(until), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list runtime failure events: %w", err)
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, Event{ID: r.ID, At: r.At.Time, Kind: r.Kind, Data: r.Data})
	}
	return out, nil
}

// RuntimeFailureNodeServedOtherDeployment runs the sqlc query. An instance id
// that is not a UUID names no instance.
func (s *PgStore) RuntimeFailureNodeServedOtherDeployment(ctx context.Context, nodeID, instanceID, deploymentID string, since, until time.Time) (bool, error) {
	var instance pgtype.UUID
	if id, err := uuid.Parse(instanceID); err == nil {
		instance = pgtype.UUID{Bytes: id, Valid: true}
	}
	served, err := sqlc.New().RuntimeFailureNodeServedOtherDeployment(ctx, s.pool, sqlc.RuntimeFailureNodeServedOtherDeploymentParams{
		WindowStart: runtimeTime(since), WindowEnd: runtimeTime(until), NodeID: nodeID, InstanceID: instance, DeploymentID: deploymentID,
	})
	if err != nil {
		return false, fmt.Errorf("state: runtime failure node evidence: %w", err)
	}
	return served, nil
}

// ListDeploymentLivenessFailures runs the sqlc query.
func (s *PgStore) ListDeploymentLivenessFailures(ctx context.Context, deploymentID string, since, until time.Time, limit int) ([]Event, error) {
	rows, err := sqlc.New().ListDeploymentLivenessFailures(ctx, s.pool, sqlc.ListDeploymentLivenessFailuresParams{
		Since: runtimeTime(since), Until: runtimeTime(until), DeploymentID: deploymentID, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list deployment liveness failures: %w", err)
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, Event{ID: r.ID, At: r.At.Time, Kind: runtimeLivenessFailedKind, Data: r.Data})
	}
	return out, nil
}

type runtimeEventData struct {
	AppID        *string `json:"app_id"`
	DeploymentID string  `json:"deployment_id"`
	NodeID       string  `json:"node_id"`
	Reason       string  `json:"reason"`
	Mirror       *bool   `json:"mirror"`
}

func runtimeFailureListed(e Event) bool {
	var d runtimeEventData
	if json.Unmarshal(e.Data, &d) != nil || d.AppID == nil {
		return false
	}
	switch e.Kind {
	case workloadOOMFailedKind, runtimeLivenessFailedKind, runtimeRestartLoopParkKind:
		return true
	case wakeBootFailedKind:
		return d.Reason == vmmBootFailedReason && d.Mirror == nil
	}
	return false
}

func sortEventsAscending(events []Event) {
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].At.Equal(events[j].At) {
			return events[i].At.Before(events[j].At)
		}
		return events[i].ID < events[j].ID
	})
}

func copyEvent(e Event) Event {
	e.Data = append(json.RawMessage(nil), e.Data...)
	return e
}

// ListRuntimeFailureEventsAfter is the in-memory equivalent of the PgStore query.
func (m *MemStore) ListRuntimeFailureEventsAfter(_ context.Context, afterAt time.Time, afterID int64, until time.Time, limit int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	for _, e := range m.events {
		after := e.At.After(afterAt) || (e.At.Equal(afterAt) && e.ID > afterID)
		if after && e.At.Before(until) && runtimeFailureListed(e) {
			out = append(out, copyEvent(e))
		}
	}
	sortEventsAscending(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// RuntimeFailureNodeServedOtherDeployment is the in-memory equivalent of the
// PgStore query.
func (m *MemStore) RuntimeFailureNodeServedOtherDeployment(_ context.Context, nodeID, instanceID, deploymentID string, since, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if nodeID == "" {
		if _, err := uuid.Parse(instanceID); err == nil {
			nodeID = m.instances[instanceID].NodeID
		}
	}
	if nodeID == "" {
		return false, nil
	}
	for _, e := range m.events {
		if e.Kind != runtimeBootCompletedKind || e.At.Before(since) || e.At.After(until) {
			continue
		}
		var d runtimeEventData
		if json.Unmarshal(e.Data, &d) == nil && d.NodeID == nodeID && d.DeploymentID != deploymentID {
			return true, nil
		}
	}
	return false, nil
}

// ListDeploymentLivenessFailures is the in-memory equivalent of the PgStore query.
func (m *MemStore) ListDeploymentLivenessFailures(_ context.Context, deploymentID string, since, until time.Time, limit int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	for _, e := range m.events {
		if e.Kind != runtimeLivenessFailedKind || e.At.Before(since) || e.At.After(until) {
			continue
		}
		var d runtimeEventData
		if json.Unmarshal(e.Data, &d) == nil && d.DeploymentID == deploymentID {
			out = append(out, copyEvent(e))
		}
	}
	sortEventsAscending(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

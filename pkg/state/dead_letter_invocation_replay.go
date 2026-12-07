package state

import "context"

// DeadLetterInvocationReplayTarget identifies the execution shown to the operator.
// The ledger ID stays the same when a replay of that invocation fails again.
type DeadLetterInvocationReplayTarget struct {
	DeadLetterID, InvocationID string
	ReplayGeneration           int64
}

type DeadLetterInvocationReplayStore interface {
	ReplayDeadLetterInvocation(ctx context.Context, accountID, appID string, target DeadLetterInvocationReplayTarget) (DeadLetterEvent, error)
}

func (s *PgStore) ReplayDeadLetterInvocation(ctx context.Context, accountID, appID string, target DeadLetterInvocationReplayTarget) (DeadLetterEvent, error) {
	if appID == "" || !target.valid() {
		return DeadLetterEvent{}, ErrInvalidArgument
	}
	return s.productionDeadLetterReplay(ctx, accountID, appID, target.DeadLetterID, &target)
}

func (m *MemStore) ReplayDeadLetterInvocation(_ context.Context, accountID, appID string, target DeadLetterInvocationReplayTarget) (DeadLetterEvent, error) {
	if appID == "" || !target.valid() {
		return DeadLetterEvent{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invocations[target.InvocationID]
	if !ok || !sameMemUUID(inv.AccountID, accountID) || !sameMemUUID(inv.AppID, appID) || inv.State != InvocationDeadLetter ||
		inv.ReplayGeneration != target.ReplayGeneration || unifiedDeadLetterEventID("invocation", inv.ID) != target.DeadLetterID {
		return DeadLetterEvent{}, ErrConflict
	}
	// The shared transition addresses the source row using its stored IDs.
	return m.replayDeadLetterEventLocked(inv.AccountID, inv.AppID, target.DeadLetterID)
}

func (t DeadLetterInvocationReplayTarget) valid() bool {
	return t.DeadLetterID != "" && t.InvocationID != "" && t.ReplayGeneration >= 0
}

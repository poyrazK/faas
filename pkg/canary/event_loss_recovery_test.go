package canary

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type eventLossWorkerStore struct {
	*stubStore
	deadline time.Time
}

func (s *eventLossWorkerStore) CanaryEventLossDeadline(context.Context, string) (time.Time, error) {
	return s.deadline, nil
}

type eventLossWorkerClient struct {
	stubAPID
	calls int
	step  int
}

func (c *eventLossWorkerClient) RecoverCanaryEventLoss(_ context.Context, _ string, step int) (api.CanaryEventLossRecoveryResponse, error) {
	c.calls++
	c.step = step
	return api.CanaryEventLossRecoveryResponse{Aborted: true, AuditID: "7"}, nil
}

func TestEventLossDeadlineRecoveryRunsBeforeOtherGates(t *testing.T) {
	now := time.Now()
	row := mirrorCleanRow(t, now)
	row.CanaryStepStarted = now
	store := &eventLossWorkerStore{
		stubStore: &stubStore{rows: []CanaryRow{row}, mirrorErr: errors.New("mirror not ready")},
		deadline:  now.Add(time.Second),
	}
	client := &eventLossWorkerClient{}
	p := NewProgression(store, client, nil, slog.Default())
	p.Now = func() time.Time { return now }
	if stats, err := p.Once(t.Context()); err != nil || client.calls != 0 || stats.Aborted != 0 {
		t.Fatalf("worker recovered before deadline: %+v, calls %d, %v", stats, client.calls, err)
	}
	store.deadline = now
	if stats, err := p.Once(t.Context()); err != nil || client.calls != 1 || client.step != row.CanaryStep ||
		len(client.advances) != 0 || stats.Aborted != 1 {
		t.Fatalf("expired hold recovery: %+v, calls %d, advances %v, %v", stats, client.calls, client.advances, err)
	}
}

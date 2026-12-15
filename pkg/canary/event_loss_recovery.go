package canary

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type eventLossDeadlineReader interface {
	CanaryEventLossDeadline(context.Context, string) (time.Time, error)
}

type eventLossRecoveryClient interface {
	RecoverCanaryEventLoss(context.Context, string, int) (api.CanaryEventLossRecoveryResponse, error)
}

func (p *Progression) recoverEventLossHold(ctx context.Context, row CanaryRow, now time.Time, stats *Stats) bool {
	reader, ok := p.Store.(eventLossDeadlineReader)
	if !ok {
		return false
	}
	client, ok := p.APID.(eventLossRecoveryClient)
	if !ok {
		return false
	}
	deadline, err := reader.CanaryEventLossDeadline(ctx, row.ID)
	if err != nil {
		p.Log.Warn("canary: read event loss deadline", "deployment_id", row.ID, "err", err)
		return false
	}
	if deadline.IsZero() || now.Before(deadline) {
		return false
	}
	result, err := client.RecoverCanaryEventLoss(ctx, row.ID, row.CanaryStep)
	if err != nil {
		// The ordinary progression path can still advance if its own fresh
		// evidence passes. A refused rollback must not expire the worker lease.
		p.Log.Warn("canary: event loss deadline recovery held", "deployment_id", row.ID, "err", err)
		return false
	}
	if !result.Aborted {
		return false
	}
	stats.Aborted++
	p.Log.Warn("canary: event loss deadline restored stable traffic", "deployment_id", row.ID, "audit_id", result.AuditID)
	return true
}

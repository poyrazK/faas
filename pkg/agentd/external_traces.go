// adr: 20261228150000
package agentd

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// traceSettleInterval is how often each replica looks for traces of outside
	// agents that went quiet, traceSettleTimeout how long one batch may take.
	traceSettleInterval = 15 * time.Second
	traceSettleTimeout  = 30 * time.Second
)

// settleTraces marks loops in outside traces that got no more steps, and
// queues some for grading (ADR-20261228150000 amendment 1).
func (a *Agentd) settleTraces(ctx context.Context) {
	for {
		if err := a.SettleTracesOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: settle outside traces", "err", err)
		}
		if !sleep(ctx, traceSettleInterval) {
			return
		}
	}
}

// SettleTracesOnce settles the traces that are due.
func (a *Agentd) SettleTracesOnce(ctx context.Context) error {
	for {
		n, err := a.settleTraceBatch(ctx)
		if err != nil || n < api.AgentTraceSettleBatch {
			return err
		}
	}
}

func (a *Agentd) settleTraceBatch(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, traceSettleTimeout)
	defer cancel()
	return a.store.SettleExternalTraces(ctx)
}

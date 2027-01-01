package alerts

// ADR-20270101090000 §5: sandbox_refused_connections counts the connections
// the account's sandbox sessions tried and were not allowed to make. A firing
// notification names the destinations refused most.

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (e *Evaluator) observeSandboxRefusals(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	store, ok := optional.As[state.SandboxRefusalStore](e.store)
	if !ok {
		return 0, false, skipDegraded
	}
	n, err := store.CountSandboxRefusals(ctx, rule.AccountID, e.windowStart(rule.WindowSpec, e.now()))
	if err != nil {
		e.log.Warn("alerts: count sandbox refusals", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	return float64(n), compareFloat(float64(n), rule.Comparison, rule.Threshold), ""
}

// sandboxRefusalNotes names the destinations refused most. A read failure
// leaves the notification without notes.
func (e *Evaluator) sandboxRefusalNotes(ctx context.Context, rule state.AlertRule) []string {
	store, ok := optional.As[state.SandboxRefusalStore](e.store)
	if !ok {
		return nil
	}
	refused, err := store.ListSandboxRefusals(ctx, rule.AccountID, e.windowStart(rule.WindowSpec, e.now()), api.SandboxRefusalAlertHostsMax)
	if err != nil {
		e.log.Warn("alerts: read sandbox refusal notes", "rule", rule.ID, "err", err)
		return nil
	}
	notes := make([]string, 0, len(refused))
	for _, r := range refused {
		notes = append(notes, routeAlertNote(sandboxRefusalNote(r)))
	}
	return notes
}

func sandboxRefusalNote(r state.SandboxRefusal) string {
	host := r.Host
	if host == "" {
		host = "unknown host"
	}
	if r.Port > 0 {
		host = net.JoinHostPort(host, strconv.Itoa(r.Port))
	}
	return fmt.Sprintf("%s refused %d times in %d sandboxes (%s)", host, r.Refusals, r.Sandboxes, r.Reason)
}

package customers

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// PartOutreach: outreach emails (ADR-20261224150000).
const PartOutreach = "outreach"

// OutreachMessage is the owner's view of an outreach email.
func OutreachMessage(m state.CustomerOutreachMessage, customer string) api.CustomerOutreachMessage {
	return api.CustomerOutreachMessage{ID: m.ID, TenantID: m.TenantID, Customer: customer, Trigger: m.Trigger, Status: m.Status,
		Reason: m.Reason, CauseAt: m.CauseAt, CreatedAt: m.CreatedAt, ExpiresAt: m.ExpiresAt, Attempts: m.Attempts,
		ContactedAt: m.ContactedAt, FinishedAt: m.FinishedAt}
}

// OutreachBlocked says why a customer cannot be mailed: it is in no linked
// Auth organization, or that app's key is not stored.
func OutreachBlocked(target state.CustomerOutreachTarget, linked bool) string {
	switch {
	case !linked:
		return state.CustomerOutreachReasonNoOrganization
	case len(target.KeySealed) == 0:
		return state.CustomerOutreachReasonNoKey
	}
	return ""
}

// outreach reads what the customer was mailed when the capability is on.
func (g *gather) outreach() {
	store, ok := g.s.Host.Store().(state.CustomerOutreachStore)
	if !ok || !g.s.Host.OutreachEnabled(g.r, g.acct) {
		return
	}
	id := g.in.Tenant.ID
	targets, err := store.CustomerOutreachTargets(g.ctx, g.acct.ID, id, "")
	if err != nil {
		g.missing(PartOutreach, err)
		return
	}
	stops, err := store.CustomerOutreachOptOuts(g.ctx, g.acct.ID, id)
	if err != nil {
		g.missing(PartOutreach, err)
		return
	}
	messages, err := store.ListCustomerOutreachMessages(g.ctx, g.acct.ID,
		state.CustomerOutreachFilter{TenantID: id, Limit: api.Customer360OutreachMessages})
	if err != nil {
		g.missing(PartOutreach, err)
		return
	}
	target, linked := targets[id]
	out := &api.Customer360Outreach{Blocked: OutreachBlocked(target, linked), Messages: []api.CustomerOutreachMessage{}}
	for _, stop := range stops {
		out.StoppedBy, out.StoppedAt = stop.Source, &stop.OptedOutAt
	}
	for _, m := range messages {
		out.Messages = append(out.Messages, OutreachMessage(m, g.in.Tenant.Name))
	}
	g.in.Outreach = out
}

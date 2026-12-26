// Package outreach mails platform tenants when a trial ends, a statement is
// overdue, their plan is too small or their health drops
// (ADR-20261224150000). It decides who is mailed about what; the owner's
// Gregale Auth app sends the mail. Like the other apid domains (ADR-982) it
// reaches apid through Host.
package outreach

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what outreach needs from apid.
type Host interface {
	Store() state.Store
	// HealthEnabled and UpgradeSignalsEnabled report whether the account
	// has the capability a trigger reads (§1).
	HealthEnabled(acct state.Account) bool
	UpgradeSignalsEnabled(acct state.Account) bool
	// SuggestPlan is the smallest self-serve plan that would have allowed
	// what the tenant was refused; nil when none would.
	SuggestPlan(ctx context.Context, acct state.Account, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error)
}

// Service drafts and queues outreach emails.
type Service struct {
	Host Host
}

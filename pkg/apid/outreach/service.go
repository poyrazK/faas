// Package outreach mails platform tenants when a trial ends, a statement is
// overdue, their plan is too small or their health drops
// (ADR-20261224150000). It decides who is mailed about what; the owner's
// Gregale Auth app sends the mail. Like the other apid domains (ADR-982) it
// reaches apid through Host.
package outreach

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what outreach needs from apid.
type Host interface {
	Store() state.Store
	// TenantsAllowed reports whether the account may use platform tenants,
	// TenantByPath resolves the {id} tenant and LoadApp an app; on false
	// they have written the problem.
	TenantsAllowed(w http.ResponseWriter, acct state.Account) bool
	TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool)
	LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool)
	// HealthEnabled and UpgradeSignalsEnabled report whether the account
	// has the capability a trigger reads (§1).
	HealthEnabled(acct state.Account) bool
	UpgradeSignalsEnabled(acct state.Account) bool
	// SuggestPlan is the smallest self-serve plan that would have allowed
	// what the tenant was refused; nil when none would.
	SuggestPlan(ctx context.Context, acct state.Account, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error)

	Log() *slog.Logger
	// Enabled reports whether the account may send outreach emails (§8).
	Enabled(acct state.Account) bool
	// PlanLink opens the tenant's plan page for ttl; empty when it cannot
	// choose a plan itself.
	PlanLink(ctx context.Context, acct state.Account, tenantID string, ttl time.Duration) (string, error)
	// AppOrigin is the https origin of an app on the platform's domain. The
	// admin key goes there and never to a custom domain.
	AppOrigin(app state.App) string
	// PublicOrigin is the https origin the stop page is served from.
	PublicOrigin() string
	// Recipients and Identities seal and open account-domain values.
	Recipients() ([]*agekey.Recipient, error)
	Identities() []*agekey.Identity
	// ClientIP is the request's client address behind the trusted proxy.
	ClientIP(r *http.Request) string
	Audit(ctx context.Context, event, accountID string, fields map[string]any)
}

// Service drafts, queues and sends outreach emails.
type Service struct {
	Host Host
	// Client calls the owners' Auth apps; nil uses a default one.
	Client *http.Client
	stops  stopLimiter
}

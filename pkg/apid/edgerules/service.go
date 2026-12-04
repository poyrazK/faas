// Package edgerules is apid's edge rules surface: per-app edge rules and
// their versions, rule lists, events, stats and edge protection, plus the
// fleet convergence that publishes rule generations to serving gateways and
// waits for their acknowledgements. It was lifted out of cmd/apid by ADR-977.
//
// Everything it needs from apid goes through Host, which cmd/apid implements
// by reading its own fields at call time.
package edgerules

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

// Notifier is the pg_notify surface edge rule convergence uses to announce a
// new generation and collect gateway acknowledgements.
type Notifier interface {
	Notify(ctx context.Context, channel, payload string) error
	Subscribe(ctx context.Context, channels []string) (<-chan db.Notification, func(), error)
}

// Host is what the edge rules surface needs from apid.
type Host interface {
	httpkit.AppLoader
	Store() state.Store
	Logger() *slog.Logger
	EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any)
	Notifier() Notifier
	// PromQL is nil when no Prometheus endpoint is configured.
	PromQL() *promql.Client
	// PlatformFlagEnabled decides a platform flag (ADR-1700) for acct.
	PlatformFlagEnabled(flagKey string, acct state.Account) bool
}

// Service is the edge rules surface.
type Service struct {
	Host Host

	// SettingCheck refuses an edge rule kind whose capability is not released
	// to the account (ADR-20261023115741); nil allows every kind.
	SettingCheck func(acct state.Account, kind string) *api.Problem

	// AuthorizeApp applies the organization access check to an app a request
	// changes without naming it, such as an app whose rules use an edited
	// list (ADR-091 amendment 2026-10-30); nil allows every app.
	AuthorizeApp func(r *http.Request, acct state.Account, app state.App) *api.Problem

	// FleetRequired is true on named multi-box control planes. Those
	// deployments must see at least one active serving gateway before a
	// policy mutation can commit; legacy single-box/dev installs have no
	// compute registry and apply the same generation locally without fleet
	// ACKs.
	FleetRequired bool

	// Metrics counts convergence skips and failures; nil records nothing.
	Metrics *Metrics

	// SealHeaderValue seals a secret request header value to the edge seal
	// domain (ADR-20261108110000); nil refuses secret header values.
	SealHeaderValue func(plaintext string) ([]byte, error)

	// EnvironmentPolicyHost names the stable environment URL whose rules an
	// environment edge policy changes, for the backfill's convergence; nil
	// leaves environment policies to their next write.
	EnvironmentPolicyHost func(ctx context.Context, policy state.ProjectEnvironmentEdgePolicy) (string, error)

	// EmergencyRules returns the WAF emergency rule set the gateways run
	// (ADR-20261202210153): what customers see and may exclude.
	EmergencyRules func(context.Context) api.EdgeWAFEmergencyRuleSet
	// StoredEmergencyRules returns the stored set, which gateways may not
	// run yet; a customer may exclude its rules ahead of the rollout. nil
	// means only EmergencyRules' rules can be excluded.
	StoredEmergencyRules func() api.EdgeWAFEmergencyRuleSet

	// RouteSplitGuard refuses a rule change that would undo a live route
	// split (ADR-20261121170000 amendment 5). before is nil for a new rule,
	// after nil for a deleted one; nil allows every change.
	RouteSplitGuard func(ctx context.Context, before, after *state.EdgeRule) *api.Problem
}

// RouteSplitProblem is RouteSplitGuard's verdict, or nil without a guard.
func (s *Service) RouteSplitProblem(ctx context.Context, before, after *state.EdgeRule) *api.Problem {
	if s.RouteSplitGuard == nil {
		return nil
	}
	return s.RouteSplitGuard(ctx, before, after)
}

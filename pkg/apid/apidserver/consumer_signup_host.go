package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/consumersignup"
	"github.com/onebox-faas/faas/pkg/apid/mcplisting"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// consumerSignupHost adapts *server to consumersignup.Host (ADR-982,
// ADR-20261021143000).
type consumerSignupHost struct{ s *server }

var (
	_ consumersignup.Host = consumerSignupHost{}
	_ mcplisting.Host     = consumerSignupHost{}
)

func (h consumerSignupHost) Store() state.Store { return h.s.store }

func (h consumerSignupHost) CreatorBills(ctx context.Context, app state.App) bool {
	return h.s.creatorBills(ctx, app)
}

func (h consumerSignupHost) Released(accountID string) bool { return h.s.apiMonetizationFor(accountID) }

// ServerStatusReleased decides mcp_server_status for the account and its
// plan (ADR-20261209184217). A deleted account is not released; any other
// read error is returned so a caller can retry rather than act on a no.
func (h consumerSignupHost) ServerStatusReleased(ctx context.Context, accountID string) (bool, error) {
	acct, err := h.s.store.AccountByID(ctx, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("server status release: account: %w", err)
	}
	return h.s.platformFlagFor(platformflags.MCPServerStatus, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}), nil
}

func (h consumerSignupHost) AppRoute(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	return h.s.consumerApp(w, r, acct)
}

func (h consumerSignupHost) ConsumerFeatureAllowed(w http.ResponseWriter, acct state.Account) bool {
	return h.s.consumerFeatureAllowed(w, acct)
}

func (h consumerSignupHost) KeyScopesProblem(acct state.Account, scopes []string) *api.Problem {
	return h.s.consumerKeyScopesProblem(acct, scopes)
}

func (h consumerSignupHost) ReleasedKeyScopes(acct state.Account, scopes []string) []string {
	return h.s.releasedConsumerKeyScopes(acct, scopes)
}

func (h consumerSignupHost) StripeKey(ctx context.Context, accountID string) (string, bool, *api.Problem) {
	return h.s.statementInvoices.StripeKey(ctx, accountID)
}

func (h consumerSignupHost) IssueConsumerKey(ctx context.Context, acct state.Account, consumer state.APIConsumer, name string,
	scopes []string) (state.ConsumerKey, string, *api.Problem) {
	return h.s.issueConsumerKey(ctx, acct, consumer, name, scopes, nil)
}

func (h consumerSignupHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}

// AppHosts are the hosts app answers on now: its platform URL and its
// default custom domain (ADR-20261126175800).
func (h consumerSignupHost) AppHosts(ctx context.Context, app state.App) []string {
	hosts := []string{}
	if u, err := url.Parse(appURLForDomain(app.Slug, h.s.domain)); err == nil && u.Host != "" {
		hosts = append(hosts, u.Host)
	}
	if domain := h.s.defaultCustomDomain(ctx, app.ID); domain != "" {
		hosts = append(hosts, domain)
	}
	return hosts
}

func (h consumerSignupHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h consumerSignupHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

// TeamsReleased decides api_consumer_teams for the account and its plan
// (ADR-20261209184216).
func (h consumerSignupHost) TeamsReleased(ctx context.Context, accountID string) bool {
	return consumerTeamHost(h).Released(ctx, accountID)
}

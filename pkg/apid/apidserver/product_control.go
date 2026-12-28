package apidserver

import (
	"context"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// WithProductControlEnabled releases Product Control to every account
// regardless of the product_control platform flag. Tests and harnesses use it;
// production decides by the flag (ADR-20261215133653).
func (s *server) WithProductControlEnabled(enabled bool) *server {
	s.productControl.Enabled = enabled
	s.operation.ProductControlEnabled = enabled
	s.wireProductControlRelease()
	return s
}

// configureProductControl reads the retired startup switch: the
// product_control_enabled TOML key, overridden by FAAS_PRODUCT_CONTROL_ENABLED
// ("1" on, any other nonempty value off). seedEnvPlatformFlags records it as
// the product_control flag's boot fallback (version 0), which decides until an
// operator writes the flag (ADR-20261215133653).
func (s *server) configureProductControl(cfg Config, getenv func(string) string) {
	enabled := cfg.ProductControlEnabled
	if value := getenv("FAAS_PRODUCT_CONTROL_ENABLED"); value != "" {
		enabled = value == "1"
	}
	s.productControlLegacy = enabled
	s.wireProductControlRelease()
}

// wireProductControlRelease gives every Product Control consumer the flag
// decision for an app owner's account.
func (s *server) wireProductControlRelease() {
	s.productControl.Released = s.productControlFor
	s.productControl.ReleasedAnywhere = s.productControlAnywhere
	s.operation.ProductControlReleased = s.productControlFor
}

// productControlFor decides Product Control for the account that owns an app
// (ADR-20261215133653). The flag is decided by account only, as its workers
// know nothing else.
func (s *server) productControlFor(accountID string) bool {
	if s.productControl.Enabled {
		return true
	}
	return s.platformFlags().Enabled(platformflags.ProductControl, platformflags.Subject{AccountID: accountID})
}

// productControlAnywhere reports whether the product_control flag can release
// any account: its kill switch is on and its default, a rule or a self-serve
// opt-in can match. While it cannot, Product Control routes answer 404 before
// authentication and its workers pause, as with the startup switch off.
func (s *server) productControlAnywhere() bool {
	if s.productControl.Enabled {
		return true
	}
	snapshot := s.platformFlags().Snapshot()
	def, _, ok := snapshot.Definition(platformflags.ProductControl)
	if !ok || !def.Enabled {
		return false
	}
	if def.Default || len(def.Rules) > 0 {
		return true
	}
	optIns, _ := snapshot.OptIns(platformflags.ProductControl)
	return def.SelfServe != nil && def.SelfServe.Enabled && optIns.Count() > 0
}

func (s *server) registerProductControl(mux *http.ServeMux) {
	p := &s.productControl
	read := func(next accountHandler) http.HandlerFunc {
		return p.Gate(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(next))))
	}
	write := func(next accountHandler) http.HandlerFunc {
		return p.Gate(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(next)))))
	}
	mux.HandleFunc("GET /v1/apps/{slug}/product", read(p.GetCatalog))
	mux.HandleFunc("GET /v1/apps/{slug}/product/doctor", read(p.Doctor))
	mux.HandleFunc("GET /v1/apps/{slug}/product/plan-policy", read(p.GetPlanPolicy))
	mux.HandleFunc("GET /v1/apps/{slug}/product/team-policy", read(p.GetTeamPolicy))
	mux.HandleFunc("POST /v1/apps/{slug}/product/team-policy/preview", write(p.PreviewTeamPolicy))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/team-policy", write(p.ApplyTeamPolicy))
	mux.HandleFunc("POST /v1/apps/{slug}/product/plan-policy/preview", write(p.PreviewPlanPolicy))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/plan-policy", write(p.ApplyPlanPolicy))
	mux.HandleFunc("GET /v1/apps/{slug}/product/access", read(p.GetAccess))
	mux.HandleFunc("POST /v1/apps/{slug}/product/access/preview", write(p.PreviewAccess))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/access", write(p.ApplyAccess))
	mux.HandleFunc("PUT /v1/apps/{slug}/product", write(p.PutCatalog))
	mux.HandleFunc("GET /v1/apps/{slug}/product/customers", read(p.ListCustomers))
	mux.HandleFunc("GET /v1/apps/{slug}/product/customers/overview", read(p.CustomersOverview))
	mux.HandleFunc("GET /v1/apps/{slug}/product/customers/activity", read(p.CustomerActivity))
	mux.HandleFunc("GET /v1/apps/{slug}/product/help", read(p.HelpList))
	mux.HandleFunc("GET /v1/apps/{slug}/product/email-deliveries", read(p.EmailDeliveries))
	mux.HandleFunc("GET /v1/apps/{slug}/product/email-recoveries", read(p.EmailRecoveries))
	mux.HandleFunc("GET /v1/apps/{slug}/product/email-opt-outs", read(p.EmailOptOuts))
	mux.HandleFunc("POST /v1/apps/{slug}/product/email-deliveries/{delivery}/retry", write(p.EmailRetry))
	mux.HandleFunc("GET /v1/apps/{slug}/product/help/{request}", read(p.HelpGet))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/help/{request}", write(p.HelpUpdate))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/customers/{tenant}", write(p.SetCustomer))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/customers/{tenant}/trial", write(p.PutCustomerTrial))
	mux.HandleFunc("GET /v1/apps/{slug}/product/customers/{tenant}/keys", read(p.OwnerCustomerKeys))
	mux.HandleFunc("DELETE /v1/apps/{slug}/product/customers/{tenant}/keys/{key}", write(p.OwnerRevokeCustomerKey))
	mux.HandleFunc("DELETE /v1/apps/{slug}/product/customers/{tenant}/trial", write(p.DeleteCustomerTrial))
	mux.HandleFunc("POST /v1/apps/{slug}/product/onboarding/workspaces", write(p.OnboardingWorkspaces))
	mux.HandleFunc("POST /v1/apps/{slug}/product/onboarding/preview", write(p.OnboardingPreview))
	mux.HandleFunc("POST /v1/apps/{slug}/product/onboarding/confirm", write(p.OnboardingConfirm))
	mux.HandleFunc("GET /v1/apps/{slug}/product/onboarding/{onboarding}", read(p.OnboardingStatus))
	mux.HandleFunc("GET /v1/apps/{slug}/product/usage", read(p.Usage))
	mux.HandleFunc("GET /v1/apps/{slug}/product/operations/{operation}/explain", read(p.Explain))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/review", read(p.BillingReview))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/receipts", read(p.BillingReceipts))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/documents", read(p.BillingDocuments))
	mux.HandleFunc("POST /v1/apps/{slug}/product/billing/statements/finalize", write(p.BillingFinalize))
	mux.HandleFunc("POST /v1/apps/{slug}/product/billing/receipts/{operation}/waive", write(p.BillingWaive))
	mux.HandleFunc("POST /v1/apps/{slug}/product/billing/credits", write(p.BillingCredit))
	mux.HandleFunc("POST /v1/apps/{slug}/product/billing/documents/{document}/handoff", write(p.BillingHandoff))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/documents/{document}/handoff", read(p.BillingGetHandoff))
	mux.HandleFunc("POST /v1/apps/{slug}/product/billing/documents/{document}/invoice", write(p.BillingExport))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/documents/{document}/invoice", read(p.BillingGetExport))
	mux.HandleFunc("POST /v1/apps/{slug}/product/billing/documents/{document}/credit-note", write(p.BillingExportCreditNote))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/documents/{document}/credit-note", read(p.BillingGetCreditNoteExport))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/overdue-policy", read(p.GetOverduePolicy))
	mux.HandleFunc("PUT /v1/apps/{slug}/product/billing/overdue-policy", write(p.PutOverduePolicy))
	mux.HandleFunc("DELETE /v1/apps/{slug}/product/billing/overdue-policy", write(p.DeleteOverduePolicy))
	mux.HandleFunc("GET /v1/apps/{slug}/product/billing/overdue-holds", read(p.OverdueHolds))
	mux.HandleFunc("GET /v1/platform-tenant-self/product/billing", p.Gate(s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.productControlAccount(p.CustomerBilling)))))
	mux.HandleFunc("GET /v1/platform-tenant-self/product", p.Gate(s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.productControlAccount(p.Portal)))))
	mux.HandleFunc("POST /v1/platform-tenant-self/product/start", p.Gate(s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.productControlAccount(p.Start)))))
	mux.HandleFunc("POST /v1/platform-tenant-self/product/submissions/lookup", p.Gate(s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.productControlAccount(p.LookupSubmission)))))
	mux.HandleFunc("GET /v1/product-control/portal", p.Gate(p.PortalPage))
	mux.HandleFunc("POST /v1/product-control/email/resend-events", p.Gate(p.EmailFeedback))
	mux.HandleFunc("GET /v1/product-control/portal-plans.js", p.Gate(p.PortalPlans))
	mux.HandleFunc("GET /v1/product-control/portal-team.js", p.Gate(p.PortalTeam))
	mux.HandleFunc("GET /v1/product-control/portal-guidance.js", p.Gate(p.PortalGuidance))
	mux.HandleFunc("GET /v1/product-control/portal-help.js", p.Gate(p.PortalHelp))
	mux.HandleFunc("GET /v1/product-control/portal-email.js", p.Gate(p.PortalEmail))
	mux.HandleFunc("GET /v1/product-control/portal-keys.js", p.Gate(p.PortalKeys))
	mux.HandleFunc("GET /v1/product-control/portal-notifications.js", p.Gate(p.PortalNotifications))
	mux.HandleFunc("GET /v1/product-control/portal-activity.js", p.Gate(p.PortalActivity))
	mux.HandleFunc("GET /v1/product-control/portal-run.js", p.Gate(p.PortalRun))
	mux.HandleFunc("GET /v1/product-control/portal-history.js", p.Gate(p.PortalHistory))
	mux.HandleFunc("GET /v1/product-control/portal-signup.js", p.Gate(p.PortalSignup))
	mux.HandleFunc("GET /v1/product-control/portal.js", p.Gate(p.PortalScript))
	mux.HandleFunc("GET /v1/product-control/portal-core.js", p.Gate(p.PortalCore))
	mux.HandleFunc("GET /v1/product-control/portal.css", p.Gate(p.PortalStyle))
	s.registerProductCustomers(mux)
	s.registerProductOwnerConsole(mux)
}

// productControlAccount answers a platform-tenant route like a missing one
// unless Product Control is released to the authenticated account, which owns
// the app (ADR-20261215133653).
func (s *server) productControlAccount(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if !s.productControlFor(acct.ID) {
			w.Header().Set("Cache-Control", "no-store")
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the requested resource is unavailable"))
			return
		}
		next(w, r, acct)
	}
}

func (s *server) registerProductCustomers(mux *http.ServeMux) {
	p := &s.productControl
	limited := func(next http.HandlerFunc) http.HandlerFunc {
		return p.Gate(middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(next).ServeHTTP)
	}
	mux.HandleFunc("GET /v1/product-control/email/unsubscribe", limited(p.EmailUnsubscribePage))
	mux.HandleFunc("POST /v1/product-control/email/unsubscribe", limited(p.EmailUnsubscribe))
	mux.HandleFunc("GET /v1/product-control/email-unsubscribe.js", p.Gate(p.EmailUnsubscribeScript))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/session", limited(p.CustomerLogin))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/account-recovery", limited(p.CustomerRecovery))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/session/refresh", limited(p.CustomerRefresh))
	mux.HandleFunc("DELETE /v1/product-control/customer/{slug}/session", limited(p.CustomerLogout))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/workspaces", limited(p.CustomerWorkspaces))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/offer", limited(p.CustomerSignupOffer))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/signup", limited(p.CustomerSignup))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/product", limited(p.CustomerOrKey("", p.CustomerPortal)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/guidance", limited(p.CustomerOrKey("", p.CustomerGuidance)))
	// The customer MCP server (ADR-20261223083954) calls the customer routes
	// of this router for its tools.
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/mcp-resource", limited(p.CustomerMCPResourceMetadata))
	mux.HandleFunc("OPTIONS /v1/product-control/customer/{slug}/mcp-resource", limited(p.CustomerMCPPreflight))
	mux.HandleFunc("OPTIONS /v1/product-control/customer/{slug}/mcp", limited(p.CustomerMCPPreflight))
	p.Dispatch = mux
	// An MCP client's first call carries no credential: the 401 tells it
	// where to sign in. That is discovery, not a failed sign-in, so it does
	// not count toward the address's failed-authentication limit; a wrong
	// key or token still does.
	// Those calls still read the product before they are answered, so they
	// have their own, larger limit per address.
	discovery := middleware.NewLimiter(middleware.AuthLimitConfig{MaxFailures: api.ProductControlMCPDiscoveryPerMinuteDefault, Log: s.log, MaxFailuresFn: func() int {
		return s.runtimeInt(runtimeConfigProductControlMCPDiscoveryRate, api.ProductControlMCPDiscoveryPerMinuteDefault)
	}})
	mcpLimited := func(next http.HandlerFunc) http.HandlerFunc {
		signIn := middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log, Discovery: middleware.AuthDiscoverySkipped}, s.apiAuthLimiter)(next)
		return p.Gate(middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log, Discovery: middleware.AuthDiscoveryOnly}, discovery)(signIn).ServeHTTP)
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		mux.HandleFunc(method+" /v1/product-control/customer/{slug}/mcp", mcpLimited(p.CustomerMCPAccess(p.CustomerMCP)))
	}
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/email-preferences", limited(p.Customer("", p.CustomerEmailPreferences)))
	mux.HandleFunc("PUT /v1/product-control/customer/{slug}/email-preferences", limited(p.Customer("", p.CustomerEmailUpdate)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/email-recovery", limited(p.Customer("", p.CustomerEmailRecover)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/email-recoveries", limited(p.Customer("", p.CustomerEmailRecoveries)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/email-opt-outs", limited(p.Customer("", p.CustomerEmailOptOuts)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/email-deliveries", limited(p.Customer("", p.CustomerEmailDeliveries)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/notifications", limited(p.Customer("", p.CustomerNotifications)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/activity", limited(p.Customer("", p.CustomerWorkspaceActivity)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/notifications/read", limited(p.Customer("", p.CustomerNotificationRead)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/help", limited(p.Customer("", p.CustomerHelpCreate)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/help", limited(p.Customer("", p.CustomerHelpList)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/help/{request}", limited(p.Customer("", p.CustomerHelpGet)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/payment-method", limited(p.Customer(api.ProductPermissionManageBilling, p.CustomerPaymentMethod)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/payment-method/checkout", limited(p.Customer(api.ProductPermissionManageBilling, p.CustomerPaymentMethodCheckout)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/payment-method/complete", limited(p.Customer(api.ProductPermissionManageBilling, p.CustomerPaymentMethodComplete)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/billing-details", limited(p.Customer(api.ProductPermissionManageBilling, p.CustomerBillingDetails)))
	mux.HandleFunc("PUT /v1/product-control/customer/{slug}/billing-details", limited(p.Customer(api.ProductPermissionManageBilling, p.PutCustomerBillingDetails)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/keys", limited(p.Customer(api.ProductPermissionManageKeys, p.CustomerKeyList)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/keys", limited(p.Customer(api.ProductPermissionManageKeys, p.CustomerKeyCreate)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/keys/{key}/rotate", limited(p.Customer(api.ProductPermissionManageKeys, p.CustomerKeyRotate)))
	mux.HandleFunc("DELETE /v1/product-control/customer/{slug}/keys/{key}", limited(p.Customer(api.ProductPermissionManageKeys, p.CustomerKeyRevoke)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/plans", limited(p.Customer(api.ProductPermissionManagePlan, p.CustomerPlans)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/team", limited(p.Customer(api.ProductPermissionManageTeam, p.CustomerTeam)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/team/preview", limited(p.Customer(api.ProductPermissionManageTeam, p.CustomerTeamPreview)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/team/confirm", limited(p.Customer(api.ProductPermissionManageTeam, p.CustomerTeamConfirm)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/team/actions", limited(p.Customer(api.ProductPermissionManageTeam, p.CustomerTeamHistory)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/team/actions/{change}", limited(p.Customer(api.ProductPermissionManageTeam, p.CustomerTeamAction)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/plans/preview", limited(p.Customer(api.ProductPermissionManagePlan, p.CustomerPlanPreview)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/plans/confirm", limited(p.Customer(api.ProductPermissionManagePlan, p.CustomerPlanConfirm)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/plans/changes", limited(p.Customer(api.ProductPermissionManagePlan, p.CustomerPlanHistory)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/plans/changes/{change}", limited(p.Customer(api.ProductPermissionManagePlan, p.CustomerPlanChange)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/billing", limited(p.CustomerOrKey(api.ProductPermissionViewBilling, p.CustomerBilling)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/billing/check-payment", limited(p.Customer(api.ProductPermissionViewBilling, p.CustomerCheckOverduePayment)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/start", limited(p.CustomerOrKey(api.ProductPermissionRunWork, p.CustomerStart)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/submissions/lookup", limited(p.CustomerOrKey(api.ProductPermissionViewWork, p.LookupSubmission)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/work-history", limited(p.CustomerOrKey(api.ProductPermissionViewWork, p.CustomerWorkHistory)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/operations/{id}", limited(p.CustomerOrKey(api.ProductPermissionViewWork, s.operation.GetPlatformTenantSelfOperation)))
	// The independent receipt outlives operation detail retention. Its store
	// boundary validates account/app/tenant and current customer authority.
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/operations/{operation}/details", limited(p.CustomerOrKey(api.ProductPermissionViewWork, p.CustomerRunDetails)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/operations/{id}/events", limited(p.CustomerOrKey(api.ProductPermissionViewWork, s.operation.GetPlatformTenantSelfOperationEvents)))
	mux.HandleFunc("POST /v1/product-control/customer/{slug}/operations/{id}/cancel", limited(p.CustomerOrKey(api.ProductPermissionRunWork, s.operation.CancelPlatformTenantSelfOperation)))
	mux.HandleFunc("GET /v1/product-control/customer/{slug}/operations/{id}/artifacts/{artifact}", limited(p.CustomerOrKey(api.ProductPermissionViewWork, s.operation.DownloadPlatformTenantOperationArtifact)))
}

func (s *server) productAuthOrigin(ctx context.Context, acct state.Account, slug string) (state.App, string, error) {
	app, err := s.store.AppBySlug(ctx, slug)
	if err != nil || app.AccountID != acct.ID {
		return state.App{}, "", state.ErrNotFound
	}
	isAuth, err := s.appHasAuthBinding(ctx, acct, app)
	if err != nil {
		return state.App{}, "", err
	}
	if !isAuth {
		return state.App{}, "", state.ErrProductAccess
	}
	// Use the platform app hostname, not a caller-supplied URL or a custom
	// domain. This cannot turn owner configuration into an arbitrary proxy.
	origin := appURLForDomain(app.Slug, s.domain)
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return state.App{}, "", state.ErrProductAccess
	}
	return app, origin, nil
}

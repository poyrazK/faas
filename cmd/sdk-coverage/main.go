// sdk-coverage is the CI drift gate for the public Go SDK
// (pkg/api.Client). It scans api/openapi.yaml for every documented
// v1 route and walks pkg/api/*.go for every method on *Client, then
// fails when:
//
//   - a route in the spec has no corresponding SDK method (spec → SDK drift).
//   - an SDK method claims a route that's not in the spec (over-spec — usually
//     a renaming mistake; reported as a soft warning so adding new SDK methods
//     ahead of spec work isn't a blocker).
//
// Pure read-only tool: prints a one-line PASS or a numbered list of
// missing methods with the route they belong to, exit 0/1. Designed
// for `make sdk-check` to mirror `make spec-check`'s recipe shape.
//
// Mapping table lives here (not magic) so adding a route is a one-
// line edit. When a route's natural verb clashes with the SDK's name
// (e.g. POST /v1/account/restore ↔ Client.RestoreAccount) the
// explicit table takes precedence over the auto-derivation.
//
// Routes deliberately not exposed in the SDK (anon endpoints, public
// status) are filtered via routeExclude — they're either shape-only
// for documentation or they require authentication schemes the SDK
// doesn't model (HMAC webhooks, session cookies). Future SDK calls
// that add a typed wrapper to those routes are encouraged.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	specRelPath    = "api/openapi.yaml"
	sdkRelPath     = "pkg/api"
	sdkPackageName = "api"
)

// The paid pilot uses these contracts in the console. An operation requires
// SDK coverage when its x-internal marker is removed.
var monetizationConsoleRoutes = map[string]bool{
	"DELETE /v1/account/billing-run-schedule/draft":                                              true,
	"GET /v1/account/billing-runs/{id}/collections":                                              true,
	"GET /v1/account/billing-runs/{id}/draft-exports":                                            true,
	"GET /v1/account/billing-runs/{id}/usage-holds/{consumer_id}":                                true,
	"GET /v1/account/statement-invoices/{statement_id}/send":                                     true,
	"GET /v1/apps/{slug}/consumers/{consumer_id}/billing-progress":                               true,
	"GET /v1/apps/{slug}/monetization-funnel":                                                    true,
	"POST /v1/account/billing-runs/{id}/draft-exports":                                           true,
	"POST /v1/account/billing-runs/{id}/usage-holds/{consumer_id}":                               true,
	"POST /v1/account/statement-invoices/{statement_id}/refresh":                                 true,
	"POST /v1/account/statement-invoices/{statement_id}/send":                                    true,
	"POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice/draft": true,
	"PUT /v1/account/billing-connections/stripe/setup":                                           true,
	"PUT /v1/account/billing-run-schedule/draft":                                                 true,
	"PUT /v1/account/billing-runs/{id}/draft-exports/{consumer_id}/stripe-customer":              true,
}

// routeExclude lists spec routes that have no SDK method by design.
// Authentication/transport exceptions apply only to this SDK gate. Routes
// intentionally absent from OpenAPI also belong in
// scripts/ci/speccompliance/spec_compliance_test.go::routeExclude.
var routeExclude = map[string]bool{
	"POST /v1/analytics/organic":                              true, // first-party website events, no Go client credentials
	"GET /v1/referrals/checkout":                              true, // private browser checkout hint; mounted in sales.go
	"GET /v1/sales/templates":                                 true, // private sales message tools; session authentication
	"POST /v1/sales/templates":                                true,
	"GET /v1/sales/templates/{template}":                      true,
	"PUT /v1/sales/templates/{template}":                      true,
	"GET /v1/sales/leads/{lead}/templates/{template}/preview": true,

	"GET /v1/sales/qualification":              true, // private qualification and closing analysis
	"GET /v1/sales/leads/{lead}/qualification": true,
	"PUT /v1/sales/leads/{lead}/qualification": true,

	"GET /v1/sales/alerts":                   true, // private sales attention and history
	"GET /v1/sales/leads/{lead}/activities":  true,
	"POST /v1/sales/leads/{lead}/activities": true,

	// ADR-20261112134100: private staff inbox metadata, outside the customer SDK.
	"GET /v1/admin/support/notifications":          true,
	"POST /v1/admin/support/tickets/{ticket}/read": true,
	// ADR-202610171453: default-off internal hosting is absent from public OpenAPI/SDK discovery.
	"DELETE /v1/internal/hosting/sites/{site}":                                     true,
	"DELETE /v1/internal/hosting/sites/{site}/automation-credentials/{credential}": true,
	"DELETE /v1/internal/hosting/sites/{site}/domains/{domain}":                    true,
	"DELETE /v1/internal/hosting/sites/{site}/oidc-trusts/{trust}":                 true,
	"DELETE /v1/internal/hosting/sites/{site}/previews/{preview}":                  true,
	"DELETE /v1/internal/hosting/sites/{site}/releases/{release}":                  true,
	"GET /v1/internal/hosting/capabilities":                                        true,
	"GET /v1/internal/hosting/sites":                                               true,
	"GET /v1/internal/hosting/sites/{site}":                                        true,
	"GET /v1/internal/hosting/sites/{site}/automation-credentials":                 true,
	"GET /v1/internal/hosting/sites/{site}/ci/{run}":                               true,
	"GET /v1/internal/hosting/sites/{site}/cleanup":                                true,
	"GET /v1/internal/hosting/sites/{site}/diagnostics":                            true,
	"GET /v1/internal/hosting/sites/{site}/domains":                                true,
	"GET /v1/internal/hosting/sites/{site}/history":                                true,
	"GET /v1/internal/hosting/sites/{site}/oidc-trusts":                            true,
	"GET /v1/internal/hosting/sites/{site}/preview-capacity":                       true,
	"GET /v1/internal/hosting/sites/{site}/previews":                               true,
	"GET /v1/internal/hosting/sites/{site}/releases":                               true,
	"GET /v1/internal/hosting/sites/{site}/runs":                                   true,
	"GET /v1/internal/hosting/sites/{site}/status":                                 true,
	"GET /v1/internal/hosting/sites/{site}/traffic":                                true,
	"GET /v1/internal/hosting/usage":                                               true,
	"POST /v1/internal/hosting/oidc/exchange":                                      true,
	"POST /v1/internal/hosting/sites":                                              true,
	"POST /v1/internal/hosting/sites/{site}/automation-credentials":                true,
	"POST /v1/internal/hosting/sites/{site}/ci-setup":                              true,
	"POST /v1/internal/hosting/sites/{site}/ci/{run}/cancel":                       true,
	"POST /v1/internal/hosting/sites/{site}/ci/{run}/preview":                      true,
	"POST /v1/internal/hosting/sites/{site}/domains":                               true,
	"POST /v1/internal/hosting/sites/{site}/domains/{domain}/recover":              true,
	"POST /v1/internal/hosting/sites/{site}/oidc-trusts":                           true,
	"POST /v1/internal/hosting/sites/{site}/previews":                              true,
	"POST /v1/internal/hosting/sites/{site}/promotions":                            true,
	"POST /v1/internal/hosting/sites/{site}/releases":                              true,
	"POST /v1/internal/hosting/sites/{site}/releases/{release}/finalize":           true,
	"POST /v1/internal/hosting/sites/{site}/releases/{release}/uploads":            true,
	"PUT /v1/internal/hosting/sites/{site}/ci/{run}":                               true,
	"PUT /v1/internal/hosting/sites/{site}/retention":                              true,
	"PUT /v1/internal/hosting/sites/{site}/suspension":                             true,

	"POST /integrations/slack/actions":                                                  true, // ADR-1497 signed managed Slack actions.
	"POST /integrations/slack/events":                                                   true, // ADR-1497 signed Slack uninstall/revocation callbacks.
	"POST /integrations/slack/issues/{app_id}":                                          true, // ADR-1496 Slack-signed provider callback.
	"GET /dashboard/apps/{slug}/issues/tracker-notifications":                           true, // authenticated browser-only tracker review/notification surface
	"POST /dashboard/apps/{slug}/issues/tracker-notifications":                          true, // authenticated browser-only tracker review/notification surface
	"GET /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}":  true, // authenticated browser-only tracker review/notification surface
	"POST /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}": true, // authenticated browser-only tracker review/notification surface
	"GET /dashboard/apps/{slug}/issues/tracker-review":                                  true, // authenticated browser-only tracker review/notification surface
	"GET /dashboard/apps/{slug}/issues/{issue_id}/tracker-sync/{link_id}":               true, // authenticated browser-only tracker review/notification surface
	"POST /dashboard/apps/{slug}/issues/frequency-alerts":                               true, // authenticated browser-only frequency alert form
	// Browser session and named-CSRF adapters for documented MCP APIs.
	"POST /dashboard/mcp/apps/{slug}/alerts":                           true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}":                      true,
	"POST /dashboard/mcp/apps/{slug}/incidents/{id}/attention-actions": true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/pagerduty":            true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/reminder-defaults":    true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/fallback":             true,
	"POST /dashboard/mcp/apps/{slug}/maintenance":                      true,
	"POST /dashboard/mcp/apps/{slug}/maintenance/{id}/cancel":          true,
	"POST /dashboard/mcp/apps/{slug}/notifications/actions":            true,
	"POST /dashboard/mcp/apps/{slug}/oauth":                            true,
	"POST /dashboard/mcp/retirements/{id}":                             true,
	// Browser session and named-CSRF adapters for the incident API (ADR-20261022193512).
	"POST /dashboard/incidents/{id}/acknowledge": true,
	"POST /dashboard/incidents/{id}/notes":       true,

	"POST /v1/events":                                                        true, // ADR 20261205221000: ingest-key auth from customer backends and browsers, not the account Bearer Client.
	"POST /v1/issue-events/browser":                                          true, // ADR-20261230093736: browser-key auth from web pages, not the account Bearer Client.
	"GET /v1/apps/{slug}/entities/connect":                                   true, // WebSocket frames require the durable-session transport, not Client.do.
	"GET /v1/apps/{slug}/entities/session-connect":                           true, // Browser grant subprotocol and Origin authentication, not Bearer HTTP.
	"GET /v1/apps/{slug}/product/billing/documents":                          true,
	"GET /v1/apps/{slug}/product/billing/documents/{document}/handoff":       true,
	"GET /v1/apps/{slug}/product/billing/documents/{document}/invoice":       true,
	"GET /v1/apps/{slug}/product/billing/documents/{document}/credit-note":   true,
	"GET /v1/apps/{slug}/product/billing/overdue-policy":                     true,
	"PUT /v1/apps/{slug}/product/billing/overdue-policy":                     true,
	"DELETE /v1/apps/{slug}/product/billing/overdue-policy":                  true,
	"GET /v1/apps/{slug}/product/billing/overdue-holds":                      true,
	"GET /v1/apps/{slug}/product/billing/receipts":                           true,
	"POST /v1/apps/{slug}/product/onboarding/workspaces":                     true,
	"POST /v1/apps/{slug}/product/onboarding/preview":                        true,
	"POST /v1/apps/{slug}/product/onboarding/confirm":                        true,
	"GET /v1/apps/{slug}/product/onboarding/{onboarding}":                    true,
	"GET /v1/apps/{slug}/product/team-policy":                                true,
	"POST /v1/apps/{slug}/product/team-policy/preview":                       true,
	"PUT /v1/apps/{slug}/product/team-policy":                                true,
	"GET /v1/product-control/portal-guidance.js":                             true,
	"GET /v1/product-control/portal-email.js":                                true,
	"GET /v1/product-control/email/unsubscribe":                              true,
	"POST /v1/product-control/email/unsubscribe":                             true,
	"GET /v1/product-control/email-unsubscribe.js":                           true,
	"GET /v1/apps/{slug}/product/email-opt-outs":                             true,
	"GET /v1/product-control/customer/{slug}/email-opt-outs":                 true,
	"POST /v1/product-control/email/resend-events":                           true,
	"GET /v1/product-control/customer/{slug}/email-preferences":              true,
	"PUT /v1/product-control/customer/{slug}/email-preferences":              true,
	"GET /v1/apps/{slug}/product/email-recoveries":                           true,
	"POST /v1/product-control/customer/{slug}/email-recovery":                true,
	"GET /v1/product-control/customer/{slug}/email-recoveries":               true,
	"GET /v1/product-control/customer/{slug}/email-deliveries":               true,
	"GET /v1/product-control/portal-activity.js":                             true,
	"GET /v1/product-control/portal-history.js":                              true,
	"GET /v1/product-control/customer/{slug}/work-history":                   true,
	"GET /v1/product-control/portal-run.js":                                  true,
	"GET /v1/product-control/customer/{slug}/operations/{operation}/details": true,
	"GET /v1/product-control/customer/{slug}/activity":                       true,
	"GET /v1/product-control/portal-notifications.js":                        true,
	"GET /v1/product-control/customer/{slug}/notifications":                  true,
	"GET /v1/product-control/customer/{slug}/account-recovery":               true,
	"POST /v1/product-control/customer/{slug}/notifications/read":            true,
	"GET /v1/product-control/portal-help.js":                                 true,
	"POST /v1/product-control/customer/{slug}/help":                          true,
	"GET /v1/product-control/customer/{slug}/help":                           true,
	"GET /v1/product-control/customer/{slug}/help/{request}":                 true,
	"GET /v1/apps/{slug}/product/help":                                       true,
	"GET /v1/apps/{slug}/product/help/{request}":                             true,
	"PUT /v1/apps/{slug}/product/help/{request}":                             true,
	"GET /v1/product-control/portal-team.js":                                 true,
	"GET /v1/product-control/customer/{slug}/team":                           true,
	"POST /v1/product-control/customer/{slug}/team/preview":                  true,
	"POST /v1/product-control/customer/{slug}/team/confirm":                  true,
	"GET /v1/product-control/customer/{slug}/team/actions":                   true,
	"GET /v1/product-control/customer/{slug}/team/actions/{change}":          true,
	"GET /v1/product-control/portal-plans.js":                                true,
	"GET /v1/apps/{slug}/product/plan-policy":                                true,
	"POST /v1/apps/{slug}/product/plan-policy/preview":                       true,
	"PUT /v1/apps/{slug}/product/plan-policy":                                true,
	"GET /v1/product-control/customer/{slug}/plans":                          true,
	"GET /v1/product-control/customer/{slug}/billing-details":                true,
	"PUT /v1/product-control/customer/{slug}/billing-details":                true,
	"GET /v1/product-control/customer/{slug}/offer":                          true,
	"POST /v1/product-control/customer/{slug}/signup":                        true,
	"GET /v1/product-control/customer/{slug}/payment-method":                 true,
	"POST /v1/product-control/customer/{slug}/payment-method/checkout":       true,
	"POST /v1/product-control/customer/{slug}/payment-method/complete":       true,
	"GET /v1/product-control/portal-signup.js":                               true,
	"POST /v1/product-control/customer/{slug}/plans/preview":                 true,
	"POST /v1/product-control/customer/{slug}/plans/confirm":                 true,
	"GET /v1/product-control/customer/{slug}/plans/changes":                  true,
	"GET /v1/product-control/customer/{slug}/plans/changes/{change}":         true,
	"GET /v1/apps/{slug}/product/access":                                     true,
	"POST /v1/apps/{slug}/product/access/preview":                            true,
	"PUT /v1/apps/{slug}/product/access":                                     true,
	"GET /v1/apps/{slug}/product/doctor":                                     true,
	"GET /v1/apps/{slug}/product/billing/review":                             true,
	"GET /v1/platform-tenant-self/product/billing":                           true,
	"GET /v1/product-control/customer/{slug}/billing":                        true,
	"POST /v1/apps/{slug}/product/billing/credits":                           true,
	"POST /v1/apps/{slug}/product/billing/documents/{document}/handoff":      true,
	"POST /v1/apps/{slug}/product/billing/documents/{document}/invoice":      true,
	"POST /v1/apps/{slug}/product/billing/documents/{document}/credit-note":  true,
	"POST /v1/apps/{slug}/product/billing/receipts/{operation}/waive":        true,
	"POST /v1/apps/{slug}/product/billing/statements/finalize":               true,
	// ADR-1701: internal Product Control pilot; mirror spec compliance exclusions.
	"POST /v1/platform-tenant-self/product/start":                                  true,
	"GET /v1/apps/{slug}/product":                                                  true,
	"PUT /v1/apps/{slug}/product":                                                  true,
	"GET /v1/apps/{slug}/product/customers":                                        true,
	"GET /v1/apps/{slug}/product/customers/activity":                               true,
	"GET /v1/apps/{slug}/product/customers/overview":                               true,
	"PUT /v1/apps/{slug}/product/customers/{tenant}":                               true,
	"GET /v1/apps/{slug}/product/usage":                                            true,
	"GET /v1/apps/{slug}/product/operations/{operation}/explain":                   true,
	"GET /v1/platform-tenant-self/product":                                         true,
	"GET /v1/product-control/portal":                                               true,
	"GET /v1/product-control/portal.js":                                            true,
	"GET /v1/product-control/portal.css":                                           true,
	"GET /v1/consumer-signup/{slug}/page":                                          true,
	"GET /v1/consumer-signup/{slug}/signup.js":                                     true,
	"GET /v1/consumer-signup/{slug}/signup.css":                                    true,
	"GET /v1/consumer-signup/{slug}/listing/page":                                  true,
	"GET /v1/consumer-signup/{slug}/listing.js":                                    true,
	"GET /v1/consumer-signup/{slug}/listing.css":                                   true,
	"GET /v1/platform-tenant-upgrade":                                              true,
	"GET /v1/platform-tenant-upgrade.js":                                           true,
	"GET /v1/platform-tenant-upgrade.css":                                          true,
	"GET /v1/consumer-email/{slug}/unsubscribe":                                    true,
	"POST /v1/consumer-email/{slug}/unsubscribe":                                   true,
	"GET /v1/customer-outreach/stop":                                               true, // hosted HTML stop page (ADR-20261224150000)
	"POST /v1/customer-outreach/stop":                                              true,
	"POST /v1/platform-tenant-self/product/submissions/lookup":                     true,
	"POST /v1/product-control/customer/{slug}/session":                             true,
	"POST /v1/product-control/customer/{slug}/session/refresh":                     true,
	"DELETE /v1/product-control/customer/{slug}/session":                           true,
	"GET /v1/product-control/customer/{slug}/workspaces":                           true,
	"GET /v1/product-control/customer/{slug}/guidance":                             true,
	"GET /v1/product-control/customer/{slug}/product":                              true,
	"POST /v1/product-control/customer/{slug}/start":                               true,
	"POST /v1/product-control/customer/{slug}/submissions/lookup":                  true,
	"GET /v1/product-control/customer/{slug}/operations/{id}":                      true,
	"GET /v1/product-control/customer/{slug}/operations/{id}/events":               true,
	"POST /v1/product-control/customer/{slug}/operations/{id}/cancel":              true,
	"GET /v1/product-control/customer/{slug}/operations/{id}/artifacts/{artifact}": true,
	"GET /v1/product-control/portal-core.js":                                       true,
	// ADR-1730: the generated runtime reports with a short-lived, dedicated
	// workload assertion. Owner API keys cannot publish these observations.
	"POST /v1/runtime/data-api/connection-observations": true,
	"POST /v1/runtime/data-api/usage":                   true,
	"POST /v1/runtime/data-api/budget":                  true, // Dedicated workload identity; owner API keys cannot spend credits.
	"POST /v1/workload/object-storage/credentials":      true, // gregale:bindings workload identity; guest-init's loopback endpoint calls it, never customer code (ADR-20261122191423).
	"POST /v1/runtime/data-api/events":                  true,
	"POST /v1/runtime/data-api/change-status":           true,
	"POST /v1/runtime/data-api/embedding-status":        true,

	// ADR-1027 in-place major upgrades: a preview gated by
	// FAAS_MANAGED_POSTGRES_UPGRADE_ACCOUNTS and answering like unregistered
	// routes outside it, so it stays out of the public OpenAPI spec and
	// generated SDKs until launch. pkg/api keeps its client for the CLI.
	// Mirror across this list AND scripts/ci/speccompliance/spec_compliance_test.go::routeExclude.
	"POST /v1/postgres/databases/{id}/upgrade":              true,
	"GET /v1/postgres/databases/{id}/upgrades/{upgrade_id}": true,
	// ADR-20261102123523 PR preview databases, behind the preview-databases
	// capability until launch.
	"PUT /v1/postgres/databases/{id}/previews": true,

	"GET /v1/account/dpa":                                                    true, // public markdown (no Bearer; SDK consumers don't render HTML)
	"GET /v1/apps/{slug}/tasks/{id}/attach":                                  true, // ADR-1037 WebSocket attach; the CLI drives it directly
	"GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/attach":                       true, // ADR-1330 WebSocket attach; the CLI drives it directly
	"POST /v1/webhooks/stripe":                                               true, // HMAC-signed webhook; outside the Bearer-auth surface
	"POST /v1/webhooks/resend":                                               true, // Svix-signed webhook (issue #246 / ADR-115); outside the Bearer-auth surface
	"POST /v1/secret-syncs/{id}/webhook":                                     true, // Doppler HMAC-signed webhook (ADR-20261218082208); outside the Bearer-auth surface
	"POST /v1/hooks/{token}":                                                 true, // ADR-212 provider-signed ingress; outside the Bearer-auth SDK
	"GET /v1/openapi.yaml":                                                   true, // metadata
	"GET /v1/openapi.json":                                                   true, // metadata
	"GET /docs":                                                              true, // anonymous Swagger UI metadata page
	"GET /v1/internal/metrics/targets":                                       true, // issue #1219 — loopback Prometheus HTTP-SD endpoint
	"GET /v1/internal/metrics/promtail-targets":                              true, // issue #274 — loopback Promtail HTTP-SD endpoint
	"POST /v1/cli-auth/code":                                                 true, // anonymous device-code (CLI uses wrapper)
	"POST /v1/cli-auth/exchange":                                             true,
	"GET /status/slo.json":                                                   true,
	"GET /status":                                                            true,
	"POST /dashboard/apps/{slug}/crons/{id}/policy":                          true, // HTML form, scheduled-work policy editor (ADR-385)
	"POST /dashboard/jobs/{name}/policy":                                     true, // HTML form, scheduled-work policy editor (ADR-385)
	"POST /dashboard/jobs/{name}/runs/{id}/replay-failed":                    true, // HTML form, failed job partition replay (ADR-385)
	"POST /dashboard/apps/{slug}/issues/{issue_id}/tracker-sync":             true, // ADR-1474: authenticated HTML review/recovery form with named CSRF.
	"POST /dashboard/apps/{slug}/issues/{issue_id}/linear-connection":        true, // ADR-1474: owner HTML credential form with session MFA and CSRF.
	"POST /hooks/issue-trackers/linear/{app_id}":                             true, // ADR-1476: raw-body HMAC provider protocol, outside the Bearer-auth DTO/SDK surface.
	"GET /dashboard/apps/{slug}/issues/lifecycle-alerts":                     true, // ADR-1499: authenticated HTML policy editor; JSON API remains checked.
	"POST /dashboard/apps/{slug}/issues/lifecycle-alerts":                    true, // ADR-1499: session/MFA/CSRF HTML adapter for public update/preview APIs.
	"GET /dashboard/apps/{slug}/issues/slack-routing":                        true, // ADR-1498 owner-only Slack routing editor.
	"GET /oauth/slack/callback":                                              true, // ADR-1497 owner session and one-use state confirmation.
	"GET /oauth/linear/callback":                                             true, // ADR-1478: owner session OAuth callback and HTML team picker with PKCE and one-use state.
	"POST /v1/webhooks/mcp-readiness/pagerduty/{id}":                         true, // Provider HMAC authentication, not Bearer HTTP.
	"POST /v1/webhooks/mcp-readiness/pagerduty/{id}/{destination}":           true, // Destination-scoped provider HMAC ingress (ADR-20261017191529).
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/pagerduty-acknowledgements": true, // Named-CSRF browser adapter.
	"POST /v1/apps/{slug}/otlp/v1/metrics":                                   true, // ADR-745 OTLP/HTTP ingestion; called by OpenTelemetry exporters, not the SDK

	// Issue #555 trace endpoint. Operator-only surface (X-Faas-Trace-Auth
	// header), not a customer-Bearer-auth endpoint. The SDK does not
	// model the operator token; the route is excluded from the
	// coverage map.
	"GET /v1/traces/{trace_id}": true,

	// ADR-20261016151947 live queries: a preview gated by FAAS_LIVE_QUERIES_ACCOUNTS
	// and answering like unregistered routes outside it, so it stays out of
	// the public OpenAPI spec and generated SDKs until launch. pkg/api keeps
	// its client for the operator CLI. Mirror across this list AND scripts/ci/speccompliance/spec_compliance_test.go::routeExclude.
	"GET /v1/postgres/databases/{id}/live":         true,
	"POST /v1/postgres/databases/{id}/live":        true,
	"DELETE /v1/postgres/databases/{id}/live":      true,
	"POST /v1/postgres/databases/{id}/live/rotate": true,

	// ADR-744: the internal anomaly preview is served when the anomaly-alerts
	// capability is enabled. The released Go SDK covers the alert rule routes.
	"GET /v1/apps/{slug}/alerts/anomaly-preview": true,

	// ADR-20261027090010 agents: the internal agents capability, answering like
	// unregistered routes to every account it is not released to, so it stays
	// out of the public OpenAPI spec and generated SDKs until launch. Mirror
	// across this list AND scripts/ci/speccompliance/spec_compliance_test.go::routeExclude.
	"POST /v1/agents": true,
	// ADR-20261224150000: the internal customer-outreach capability.
	"GET /v1/account/customer-outreach":                                true,
	"PUT /v1/account/customer-outreach/triggers/{trigger}":             true,
	"PUT /v1/account/customer-outreach/keys/{app}":                     true,
	"DELETE /v1/account/customer-outreach/keys/{app}":                  true,
	"GET /v1/account/customer-outreach/messages":                       true,
	"GET /v1/account/customer-outreach/messages/{message_id}":          true,
	"POST /v1/account/customer-outreach/messages/{message_id}/approve": true,
	"POST /v1/account/customer-outreach/messages/{message_id}/dismiss": true,
	"PUT /v1/account/platform-tenants/{id}/outreach-stop":              true,
	"DELETE /v1/account/platform-tenants/{id}/outreach-stop":           true,
	// ADR-20261222164500 slice 2: the internal agent-offers capability.
	"GET /v1/agent-offers":                                                   true,
	"GET /v1/agent-offers/{agent}":                                           true,
	"PUT /v1/agent-offers/{agent}":                                           true,
	"DELETE /v1/agent-offers/{agent}":                                        true,
	"GET /v1/account/platform-tenant-plans/{plan_id}/agents":                 true,
	"PUT /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}":         true,
	"DELETE /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}":      true,
	"GET /v1/account/platform-tenants/{id}/agent-charges":                    true,
	"POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/waive":    true,
	"POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/dispute":  true,
	"GET /v1/account/agent-charge-disputes":                                  true,
	"GET /v1/account/platform-tenants/{id}/agent-model-keys":                 true,
	"DELETE /v1/account/platform-tenants/{id}/agent-model-keys/{provider}":   true,
	"GET /v1/platform-tenant-self/agent-model-keys":                          true,
	"PUT /v1/platform-tenant-self/agent-model-keys/{provider}":               true,
	"DELETE /v1/platform-tenant-self/agent-model-keys/{provider}":            true,
	"GET /v1/account/agent-customer-settings":                                true,
	"PUT /v1/account/agent-customer-settings":                                true,
	"GET /v1/account/platform-tenants/{id}/agent-settings":                   true,
	"PUT /v1/account/platform-tenants/{id}/agent-settings":                   true,
	"GET /v1/platform-tenant-self/agents":                                    true,
	"GET /v1/platform-tenant-self/agent-usage":                               true,
	"GET /v1/platform-tenant-self/agent-runs":                                true,
	"GET /v1/platform-tenant-self/agent-runs/{id}":                           true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/events":                    true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/outputs":                   true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/outputs/files/{name...}":   true,
	"POST /v1/platform-tenant-self/agents/{agent}/runs":                      true,
	"DELETE /v1/platform-tenant-self/agent-runs/{id}":                        true,
	"PUT /v1/platform-tenant-self/agent-runs/{id}/rating":                    true,
	"DELETE /v1/platform-tenant-self/agent-runs/{id}/rating":                 true,
	"POST /v1/platform-tenant-self/agent-runs/{id}/dispute":                  true,
	"GET /v1/agent-offers/{agent}/ratings":                                   true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/approvals":                 true,
	"POST /v1/platform-tenant-self/agent-runs/{id}/approvals/{approval_id}":  true,
	"POST /v1/account/platform-tenants/{id}/agents-link":                     true,
	"DELETE /v1/account/platform-tenants/{id}/agents-link":                   true,
	"GET /v1/platform-tenant-self/agent-schedules":                           true,
	"POST /v1/platform-tenant-self/agents/{agent}/schedules":                 true,
	"PUT /v1/platform-tenant-self/agent-schedules/{id}":                      true,
	"DELETE /v1/platform-tenant-self/agent-schedules/{id}":                   true,
	"GET /v1/platform-tenant-self/agent-webhook":                             true,
	"PUT /v1/platform-tenant-self/agent-webhook":                             true,
	"DELETE /v1/platform-tenant-self/agent-webhook":                          true,
	"POST /v1/platform-tenant-self/agents/{agent}/files":                     true,
	"POST /v1/platform-tenant-self/agents/{agent}/conversations":             true,
	"GET /v1/platform-tenant-self/agent-conversations":                       true,
	"GET /v1/platform-tenant-self/agent-conversations/{id}":                  true,
	"DELETE /v1/platform-tenant-self/agent-conversations/{id}":               true,
	"GET /v1/platform-tenant-self/agent-conversations/{id}/messages":         true,
	"POST /v1/platform-tenant-self/agent-conversations/{id}/messages":        true,
	"POST /v1/platform-tenant-self/agent-conversations/{id}/stop":            true,
	"GET /v1/account/platform-tenants/{id}/agent-schedules":                  true,
	"DELETE /v1/account/platform-tenants/{id}/agent-schedules/{schedule_id}": true,
	"GET /v1/account/agent-page":                                             true,
	"PUT /v1/account/agent-page":                                             true,
	"PUT /v1/account/agent-page/logo":                                        true,
	"DELETE /v1/account/agent-page/logo":                                     true,
	"POST /v1/customer-agents/email":                                         true,
	"GET /v1/account/agent-signups":                                          true,
	"GET /v1/account/agent-widget":                                           true,
	"PUT /v1/account/agent-widget":                                           true,
	"DELETE /v1/account/agent-widget":                                        true,
	"GET /v1/customer-agents/widget.js":                                      true,
	"GET /v1/customer-agents/widget":                                         true,
	"GET /v1/customer-agents/widget/public":                                  true,
	"GET /v1/customer-agents/widget/logo":                                    true,
	"POST /v1/customer-agents/widget/signup":                                 true,
	"POST /v1/customer-agents/widget/session":                                true,
	"GET /v1/customer-agents/widget/session":                                 true,
	"DELETE /v1/customer-agents/widget/session":                              true,
	"POST /v1/customer-agents/widget/page-link":                              true,
	"GET /v1/customer-agents/widget/self/{path...}":                          true,
	"POST /v1/customer-agents/widget/self/{path...}":                         true,
	"PUT /v1/customer-agents/widget/self/{path...}":                          true,
	"DELETE /v1/customer-agents/widget/self/{path...}":                       true,
	"PUT /v1/account/platform-tenants/{id}/agent-standing":                   true,
	"GET /v1/customer-agents/public":                                         true,
	"GET /v1/customer-agents/public/logo":                                    true,
	"POST /v1/customer-agents/signup":                                        true,
	"POST /v1/customer-agents/signup/auth":                                   true,
	"POST /v1/customer-agents/signup/link":                                   true,
	"GET /v1/customer-agents":                                                true,
	"GET /v1/customer-agents.js":                                             true,
	"GET /v1/customer-agents.css":                                            true,
	"POST /v1/customer-agents/session":                                       true,
	"GET /v1/customer-agents/session":                                        true,
	"DELETE /v1/customer-agents/session":                                     true,
	"GET /v1/customer-agents/self/{path...}":                                 true,
	"POST /v1/customer-agents/self/{path...}":                                true,
	"PUT /v1/customer-agents/self/{path...}":                                 true,
	"DELETE /v1/customer-agents/self/{path...}":                              true,
	// ADR-20261116163508 customer-granted support access: dark behind the
	// support_grants platform flag, so it stays out of the public OpenAPI spec
	// and generated SDKs until launch. Mirror across this list AND
	// scripts/ci/speccompliance/spec_compliance_test.go::routeExclude.
	"GET /v1/orgs/{slug}/support-access":                                  true,
	"POST /v1/orgs/{slug}/support-access/grants":                          true,
	"POST /v1/orgs/{slug}/support-access/grants/{id}/revoke":              true,
	"POST /v1/orgs/{slug}/support-access/requests/{id}/approve":           true,
	"POST /v1/orgs/{slug}/support-access/requests/{id}/decline":           true,
	"POST /v1/admin/support-access/requests":                              true, // operator-only
	"GET /v1/admin/support-access/grants":                                 true, // operator-only
	"POST /v1/agent-callbacks":                                            true,
	"POST /v1/agent-callbacks/{token}":                                    true,
	"POST /v1/agent-callbacks/revocations":                                true,
	"GET /v1/agent-tools/.well-known/rap-toolset":                         true,
	"POST /v1/agent-tools/invoke":                                         true,
	"POST /v1/agent-tools/close_thread":                                   true,
	"POST /v1/agent-tools/run-calls":                                      true, // host-to-host: capability gateway
	"POST /v1/agent-tools/run-screenshots":                                true, // host-to-host: capability gateway
	"POST /v1/agent-tools/webhooks/{id}":                                  true, // internal signed agent event delivery
	"POST /v1/agent-tools/inbox/resolve":                                  true, // authenticated runtime delivery for the internal agents capability
	"POST /v1/agent-tools/webhooks/{id}/signing-key":                      true, // internal app setup for the delivery endpoint
	"GET /v1/apps/{slug}/agent-artifacts/{id}":                            true, // private downloads under the internal agents capability
	"POST /v1/sandboxes":                                                  true,
	"POST /v1/sandboxes:batch_create":                                     true,
	"GET /v1/sandboxes":                                                   true,
	"GET /v1/sandboxes/{id}":                                              true,
	"PATCH /v1/sandboxes/{id}":                                            true,
	"DELETE /v1/sandboxes/{id}":                                           true,
	"GET /v1/outbound/ai-routes/{route}/evaluation-schedules":             true, // ADR-20261223220000
	"PUT /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}":    true, // ADR-20261223220000
	"DELETE /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}": true, // ADR-20261223220000
	"GET /v1/sandbox-usage":                                               true,
	"GET /v1/sandboxes/{id}/usage":                                        true,
	"GET /v1/sandbox-snapshots":                                           true,
	"GET /v1/sandbox-snapshots/{id}":                                      true,
	"DELETE /v1/sandbox-snapshots/{id}":                                   true,
	"GET /v1/sandbox-templates":                                           true,
	"GET /v1/sandbox-templates/{name}":                                    true,
	"PUT /v1/sandbox-templates/{name}":                                    true,
	"DELETE /v1/sandbox-templates/{name}":                                 true,
	"POST /v1/sandboxes/{id}/file-links":                                  true,
	"POST /v1/sandboxes/{id}/ports":                                       true,
	"GET /v1/sandboxes/{id}/ports":                                        true,
	"GET /v1/sandboxes/{id}/ports/{port}":                                 true,
	"POST /v1/sandboxes/{id}/ports/{port}/tokens":                         true,
	"DELETE /v1/sandboxes/{id}/ports/{port}":                              true,
	"GET /v1/sandboxes/{id}/task":                                         true,
	"POST /v1/sandboxes/{id}/actions":                                     true, // ADR-20261128180713, dark behind FAAS_SANDBOX_BROWSER_ACTIONS_API
	"GET /v1/sandboxes/{id}/actions":                                      true,
	"POST /v1/sandboxes/{id}/live":                                        true, // dark behind FAAS_SANDBOX_BROWSER_LIVE
	"GET /v1/browser-profiles":                                            true, // dark behind FAAS_SANDBOX_BROWSER_PROFILES
	"DELETE /v1/browser-profiles/{name}":                                  true,
	"GET /v1/desktop-profiles":                                            true, // dark behind FAAS_SANDBOX_DESKTOP_PROFILES
	"DELETE /v1/desktop-profiles/{name}":                                  true,
	"GET /v1/browser-recordings":                                          true, // dark behind FAAS_SANDBOX_BROWSER_RECORDING
	"GET /v1/sandboxes/{id}/recording":                                    true,
	"GET /v1/sandboxes/{id}/recording/timeline":                           true,
	"GET /v1/sandboxes/{id}/recording/segments/{n}":                       true,
	"GET /v1/sandboxes/{id}/recording/player":                             true,
	"DELETE /v1/sandboxes/{id}/recording":                                 true,
	"GET /v1/sandboxes/{id}/actions/{seq}":                                true,
	"GET /v1/sandboxes/{id}/actions/{seq}/screenshot":                     true,
	"GET /v1/sandboxes/{id}/actions/{seq}/pdf":                            true,
	"POST /v1/sandboxes/{id}/runs":                                        true, // ADR-20261215080439, dark behind FAAS_SANDBOX_DESKTOP_RUNS
	"POST /v1/desktop-runs":                                               true, // ADR-20261215080439 amendment 7, dark behind FAAS_SANDBOX_DESKTOP_RUNS
	"POST /v1/browser-runs":                                               true, // ADR-20261223230500 §6, dark behind FAAS_SANDBOX_BROWSER_RUNS
	"POST /v1/browser-recipes":                                            true, // ADR-20261226090000, dark behind FAAS_SANDBOX_BROWSER_RECIPES
	"GET /v1/browser-recipes":                                             true,
	"GET /v1/browser-recipes/{name}":                                      true,
	"DELETE /v1/browser-recipes/{name}":                                   true,
	"POST /v1/browser-run-batches":                                        true, // ADR-20261226110000, dark behind FAAS_SANDBOX_BROWSER_BATCHES
	"GET /v1/browser-run-batches":                                         true,
	"GET /v1/browser-run-batches/{id}":                                    true,
	"POST /v1/browser-run-batches/{id}/cancel":                            true,
	"PUT /v1/browser-run-schedules/{name}":                                true,
	"GET /v1/browser-run-schedules":                                       true,
	"GET /v1/browser-run-schedules/{name}":                                true,
	"DELETE /v1/browser-run-schedules/{name}":                             true,
	"POST /v1/desktop-run-batches":                                        true, // ADR-20261215080439 amendment 10, dark behind FAAS_SANDBOX_DESKTOP_BATCHES
	"GET /v1/desktop-run-batches":                                         true,
	"GET /v1/desktop-run-batches/{id}":                                    true,
	"POST /v1/desktop-run-batches/{id}/cancel":                            true,
	"PUT /v1/desktop-run-schedules/{name}":                                true,
	"GET /v1/desktop-run-schedules":                                       true,
	"GET /v1/desktop-run-schedules/{name}":                                true,
	"DELETE /v1/desktop-run-schedules/{name}":                             true,
	"GET /v1/sandboxes/{id}/runs":                                         true,
	"GET /v1/sandboxes/{id}/runs/{run_id}":                                true,
	"POST /v1/sandboxes/{id}/runs/{run_id}/cancel":                        true,
	"GET /v1/sandboxes/{id}/runs/{run_id}/files/{name...}":                true, // amendment 8
	"GET /v1/sandboxes/{id}/egress":                                       true,
	"GET /v1/sandboxes/{id}/egress/suggestion":                            true,
	"GET /v1/sandboxes/{id}/traffic":                                      true,
	"GET /v1/sandboxes/{id}/traffic/refusals":                             true,
	"GET /v1/sandboxes/{id}/private-calls":                                true,
	"GET /v1/sandboxes/{id}/private-calls/refusals":                       true,
	"GET /v1/apps/{slug}/sandbox-calls":                                   true,
	"GET /v1/apps/{slug}/sandbox-calls/refusals":                          true,
	"GET /v1/sandbox-egress-policy":                                       true,
	"PUT /v1/sandbox-egress-policy":                                       true,
	"GET /v1/sandbox-network-policies":                                    true,
	"GET /v1/sandbox-network-policies/{name}":                             true,
	"PUT /v1/sandbox-network-policies/{name}":                             true,
	"DELETE /v1/sandbox-network-policies/{name}":                          true,
	"GET /v1/sandbox-preview-policy":                                      true,
	"PUT /v1/sandbox-preview-policy":                                      true,
	"GET /v1/sandbox-preview-domains":                                     true,
	"POST /v1/sandbox-preview-domains":                                    true,
	"GET /v1/sandbox-preview-domains/{domain}":                            true,
	"POST /v1/sandbox-preview-domains/{domain}/verify":                    true,
	"DELETE /v1/sandbox-preview-domains/{domain}":                         true,
	"GET /v1/sandbox-connectors":                                          true,
	"POST /v1/sandbox-connectors":                                         true,
	"DELETE /v1/sandbox-connectors/{name}":                                true,
	"GET /v1/sandbox-connectors/connect":                                  true,
	"GET /v1/sandbox-connectors/dial":                                     true,
	"GET /v1/sandbox-egress-proxies":                                      true,
	"POST /v1/sandbox-egress-proxies":                                     true,
	"DELETE /v1/sandbox-egress-proxies/{name}":                            true,
	"GET /v1/sandbox-telemetry":                                           true,
	"POST /v1/sandbox-telemetry":                                          true,
	"PATCH /v1/sandbox-telemetry/{name}":                                  true,
	"DELETE /v1/sandbox-telemetry/{name}":                                 true,
	"GET /v1/sandbox-egress-addresses":                                    true,
	"GET /v1/sandbox-browser-challenge-channels":                          true,
	"PUT /v1/sandbox-browser-challenge-channels":                          true,
	"GET /v1/orgs/{organization}/browser-profiles":                        true,
	"POST /v1/orgs/{organization}/browser-profiles":                       true,
	"DELETE /v1/orgs/{organization}/browser-profiles/{name}":              true,

	// Tenant connections belong to the same internal agents capability
	// (ADR-20261027090017).
	"GET /v1/oauth-clients":              true,
	"POST /v1/oauth-clients":             true,
	"DELETE /v1/oauth-clients/{id}":      true,
	"GET /v1/tenant-connections":         true,
	"POST /v1/tenant-connections":        true,
	"GET /v1/tenant-connections/{id}":    true,
	"DELETE /v1/tenant-connections/{id}": true,

	"GET /v1/agents":                                                  true,
	"GET /v1/agents/{agent}":                                          true,
	"DELETE /v1/agents/{agent}":                                       true,
	"POST /v1/agents/{agent}/versions":                                true,
	"GET /v1/agents/{agent}/versions/{version}":                       true,
	"POST /v1/agents/{agent}/runs":                                    true,
	"POST /v1/agents/{agent}/conversations":                           true,
	"GET /v1/agent-conversations":                                     true,
	"GET /v1/agent-conversations/{id}":                                true,
	"DELETE /v1/agent-conversations/{id}":                             true,
	"GET /v1/agent-conversations/{id}/messages":                       true,
	"POST /v1/agent-conversations/{id}/messages":                      true,
	"GET /v1/agent-conversations/{id}/stream":                         true,
	"POST /v1/agent-conversations/{id}/stop":                          true,
	"POST /v1/agent-conversations/{id}/tokens":                        true,
	"DELETE /v1/agent-conversations/{id}/tokens":                      true,
	"PATCH /v1/agent-conversations/{id}":                              true,
	"POST /v1/agent-conversations/{id}/files":                         true,
	"GET /v1/agent-conversations/{id}/messages/{seq}/files/{name...}": true,
	"POST /v1/agent-chat/files":                                       true,
	"GET /v1/agent-chat/messages/{seq}/files/{name...}":               true,
	"OPTIONS /v1/agent-chat/files":                                    true,
	"OPTIONS /v1/agent-chat/messages/{seq}/files/{name...}":           true,
	"GET /v1/agent-chat":                                              true,
	"GET /v1/agent-chat/messages":                                     true,
	"POST /v1/agent-chat/messages":                                    true,
	"GET /v1/agent-chat/stream":                                       true,
	"POST /v1/agent-chat/stop":                                        true,
	"OPTIONS /v1/agent-chat":                                          true,
	"OPTIONS /v1/agent-chat/messages":                                 true,
	"OPTIONS /v1/agent-chat/stream":                                   true,
	"OPTIONS /v1/agent-chat/stop":                                     true,
	"POST /v1/agents/{agent}/adoption":                                true,
	"GET /v1/agent-telemetry":                                         true,
	"POST /v1/agent-telemetry":                                        true,
	"PATCH /v1/agent-telemetry/{name}":                                true,
	"DELETE /v1/agent-telemetry/{name}":                               true,
	"GET /v1/agents/{agent}/stats":                                    true,
	"GET /v1/agents/{agent}/failures":                                 true,
	"GET /v1/agent-tool-calls":                                        true,
	"GET /v1/agent-runs/{id}/tool-calls":                              true,
	"POST /v1/agent-runs/{id}/tool-calls/{call_id}":                   true,
	"POST /v1/agents/{agent}/failures/{group}/fixes":                  true,
	"GET /v1/agents/{agent}/fixes":                                    true,
	"GET /v1/agents/{agent}/fixes/{id}":                               true,
	"POST /v1/agents/{agent}/fixes/{id}/apply":                        true,
	"GET /v1/agents/{agent}/failures/{group}/explanations":            true,
	"POST /v1/agents/{agent}/failures/{group}/explanations":           true,
	"GET /v1/agents/{agent}/memories":                                 true,
	"DELETE /v1/agents/{agent}/memories":                              true,
	"PATCH /v1/agents/{agent}/memories/{memory}":                      true,
	"DELETE /v1/agents/{agent}/memories/{memory}":                     true,
	"GET /v1/agents/{agent}/scoring":                                  true,
	"GET /v1/agents/{agent}/rollout":                                  true,
	"POST /v1/agents/{agent}/rollout":                                 true,
	"GET /v1/agent-tests/{deployment}":                                true,
	"POST /v1/agents/{agent}/dev-runs":                                true,
	"PUT /v1/agents/{agent}/dev-sources/{sha256}":                     true,
	"GET /v1/agent-runs":                                              true,
	"GET /v1/agent-runs/{id}":                                         true,
	"DELETE /v1/agent-runs/{id}":                                      true,
	"POST /v1/agent-runs/{id}/winner":                                 true,
	"GET /v1/agent-runs/{id}/events":                                  true,
	"GET /v1/agent-runs/{id}/events/{seq}/content":                    true,
	"GET /v1/apps/{slug}/issues/{issue_id}/explanations":              true,
	"POST /v1/apps/{slug}/issues/{issue_id}/explanations":             true,
	"GET /v1/apps/{slug}/issues/{issue_id}/explanations/{id}":         true,
	"GET /v1/agent-runs/{id}/inputs":                                  true,
	"GET /v1/agent-runs/{id}/outputs":                                 true,
	"GET /v1/agent-runs/{id}/outputs/files/{name...}":                 true,
	"GET /v1/agent-tools/pipelines/{id}/events":                       true, // internal app/workload Agent progress
	"GET /v1/agent-tools/pipelines/{id}":                              true, // internal app/workload Agent continuation receipt
	"GET /v1/agent-tools/runs/{id}":                                   true,
	"GET /v1/agent-tools/runs/{id}/artifacts/{artifact...}":           true,
	"GET /v1/agent-runs/{id}/scores":                                  true,
	"PUT /v1/agent-runs/{id}/scores/{name}":                           true,
	"DELETE /v1/agent-runs/{id}/scores/{name}":                        true,
	"POST /v1/agent-runs/{id}/score-tokens":                           true,
	"DELETE /v1/agent-runs/{id}/score-tokens":                         true,
	"GET /v1/agent-score":                                             true,
	"PUT /v1/agent-score":                                             true,
	"OPTIONS /v1/agent-score":                                         true,
	"POST /v1/agent-traces/v1/traces":                                 true,
	"GET /v1/agent-traces":                                            true,
	"GET /v1/agent-traces/{trace}":                                    true,
	"GET /v1/agent-traces/{trace}/spans/{span}/content":               true,
	"DELETE /v1/agent-traces/{trace}":                                 true,
	"GET /v1/agent-trace-stats":                                       true,
	"GET /v1/agent-trace-settings":                                    true,
	"PATCH /v1/agent-trace-settings":                                  true,
	// Workflow agent sessions and hosted-agent approvals: routes of the same
	// internal agents capability (IsAgentPath), served by the Node SDK
	// (agentSessions, defineSessionAgent). model-stream is SDK-internal.
	"GET /v1/agent-runs/{id}/approvals":                                                              true,
	"POST /v1/agent-runs/{id}/approvals/{approval_id}":                                               true,
	"GET /v1/apps/{slug}/session-agents":                                                             true,
	"GET /v1/apps/{slug}/workflows/{name}/agent-sessions":                                            true,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions":                                           true,
	"GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}":                                  true,
	"DELETE /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}":                               true,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/messages":                        true,
	"GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}":  true,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}": true,
	"GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/events":                true,
	"GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/patch":                 true,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/cancel":               true,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/model-stream":         true,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/retry":                true,

	// Issue #777 / ADR-091: operator observability backend. Same
	// operator-only posture as /v1/compute-nodes — admin scope
	// + FAAS_ADMIN_EMAILS allowlist. Mirror the exclusion across
	// BOTH this list AND cmd/apid/spec_compliance_test.go::routeExclude;
	// the two lists must move together.
	"GET /v1/sales/inquiries/challenge":             true, // website intake
	"POST /v1/sales/inquiries":                      true,
	"GET /v1/sales/inquiries":                       true, // private sales inbox
	"PUT /v1/sales/inquiries/{inquiry}/assignment":  true,
	"PUT /v1/sales/inquiries/{inquiry}/close":       true,
	"GET /v1/sales/reports":                         true, // private manager report
	"GET /v1/sales/team":                            true, // private sales CRM
	"GET /v1/sales/admin/team":                      true, // private sales manager
	"POST /v1/sales/admin/team":                     true, // private sales manager
	"PUT /v1/sales/admin/team/{member}":             true, // private sales manager
	"GET /v1/sales/admin/team/{member}/agreements":  true, // private sales owner admin
	"POST /v1/sales/admin/team/{member}/agreements": true, // private sales owner admin
	"GET /v1/sales/customers/{account}/credit":      true, // private sales credit history
	"PUT /v1/sales/customers/{account}/credit":      true, // private sales owner admin
	"POST /v1/sales/customers/{account}/payouts":    true, // private sales owner admin
	"GET /v1/sales/payouts":                         true, // private sales payout ledger
	"POST /v1/sales/payouts/{payout}/void":          true, // private sales owner admin
	"GET /v1/orgs/{slug}/referrals/checkout":        true, // browser-session salesperson code check
	"GET /v1/sales/leads":                           true, // private sales CRM
	"POST /v1/sales/leads":                          true, // private sales CRM
	"PUT /v1/sales/leads/{lead}":                    true, // private sales CRM
	"DELETE /v1/sales/leads/{lead}":                 true, // private sales CRM
	"GET /v1/sales/tasks":                           true, // private sales CRM
	"POST /v1/sales/tasks":                          true, // private sales CRM
	"PUT /v1/sales/tasks/{task}":                    true, // private sales CRM
	"GET /v1/sales/me":                              true, // private session-only sales workspace
	"POST /v1/sales/codes":                          true,
	"PATCH /v1/sales/codes/{code}":                  true,
	"PATCH /v1/sales/customers/{account}":           true,
	"POST /v1/referrals/selection":                  true, // explicit pre-signup code selection, no customer data
	"GET /v1/referrals/me":                          true, // private browser referral program
	"POST /v1/referrals/codes":                      true,
	"PATCH /v1/referrals/codes/{code}":              true,
	"GET /v1/admin/obs/overview":                    true, // ADR-091 — operator-only
	"GET /v1/admin/obs/capacity":                    true, // operator-only capacity projection
	"GET /v1/admin/obs/tenants":                     true, // ADR-091 — operator-only
	"GET /v1/admin/obs/tenants/{id}/360":            true, // operator-only tenant 360 projection
	"GET /v1/admin/obs/lookup":                      true, // operator-only identifier lookup (ADR-20261112170000)
	"GET /v1/admin/obs/attention":                   true, // operator-only customer attention signals (ADR-20261113123000)
	"GET /v1/admin/obs/tenants/{id}":                true, // ADR-091 — operator-only
	"GET /v1/admin/obs/tenants/{id}/activity":       true, // operator-only tenant activity drill-down
	"GET /v1/admin/obs/apps/{id}":                   true, // operator-only app workload drill-down
	"GET /v1/admin/obs/nodes":                       true, // ADR-091 — operator-only
	"GET /v1/admin/obs/nodes/{name}/detail":         true, // operator-only node workload drill-down
	"GET /v1/admin/obs/nodes/{name}/heartbeats":     true, // ADR-091 — operator-only
	"GET /v1/admin/obs/anomalies":                   true, // ADR-091 — operator-only (PR #2)
	"GET /v1/admin/obs/rate-limits":                 true, // ADR-091 — operator-only (PR #2)
	"GET /v1/admin/obs/audit-log/search":            true, // ADR-091 — operator-only (PR #3)
	"GET /v1/admin/obs/events":                      true, // ADR-091 — operator-only (PR #3)
	"GET /v1/admin/obs/traces/{trace_id}":           true, // operator-only exact trace correlation
	"GET /v1/admin/obs/nodes/events":                true, // ADR-091 — operator-only SSE (PR #3; successor to /v1/compute-nodes/events)
	"GET /v1/admin/obs/nodes/wake-latency":          true, // ADR-092 — operator-only per-node wake-latency quantiles (PR #4)
	"GET /v1/admin/obs/builder-heartbeats":          true, // ADR-091 — operator-only (operator-side mega-PR Commit 7 / P5)
	"GET /v1/admin/obs/health":                      true, // Obs-Meta + Trace-IDs Mega-PR / C7 — operator-only meta-obs health snapshot
	"GET /v1/admin/obs/incidents":                   true, // operator-only bounded incident correlation inbox

	"GET /v1/admin/obs/incidents/{kind}/{id}/evidence":               true,
	"GET /v1/admin/obs/incidents/platform_alert/recurrence":          true, // private retained-episode recurrence diagnostics
	"GET /v1/admin/obs/incidents/platform_alert/response-times":      true, // private retained-episode response analytics
	"GET /v1/admin/obs/wakes/{wake_id}":                              true, // private one-wake event timeline (gregalectl obs wake)
	"GET /v1/admin/obs/notification-health":                          true, // private notification pipeline health
	"GET /v1/admin/obs/serving-health":                               true, // private serving-probe coverage evidence
	"GET /v1/admin/obs/nodes/{name}/probe-notifications":             true, // private node notification submission evidence
	"GET /v1/admin/obs/collection-history":                           true, // private prospective collection evidence
	"GET /v1/admin/obs/rule-health":                                  true, // private current alert-rule diagnostics
	"GET /v1/admin/obs/rule-coverage":                                true, // private explicitly selected rule coverage
	"GET /v1/admin/obs/recording-coverage":                           true, // private explicitly selected recording coverage
	"GET /v1/admin/obs/input-health":                                 true, // private explicitly selected telemetry inputs
	"GET /v1/admin/obs/runtime-builds":                               true, // private sampled daemon identity evidence
	"GET /v1/admin/obs/incidents/platform_alert/summary":             true, // private retained-alert workload summary
	"GET /v1/admin/obs/incidents/platform_alert/{id}/triage-history": true, // private sanitized operator triage receipts
	"GET /v1/admin/obs/incidents/{kind}/{id}/context":                true, // private operator incident context
	"POST /v1/admin/obs/incidents/platform_alert/{id}/triage":        true, // operator cookie session + recent MFA; outside tenant SDK // operator-only bounded incident evidence

	// Operator-side observability mega-PR (PR #1099) P2 recovery
	// primitives. Same operator-only posture as the ADR-091
	// cluster above: admin scope + FAAS_ADMIN_EMAILS allowlist;
	// SDK consumers authenticate as a tenant, not an operator.
	// Mirror the exclusion across BOTH this list AND
	// cmd/apid/spec_compliance_test.go::routeExclude; the two
	// lists must move together.
	"POST /v1/admin/instances/{id}/force-park":                        true, // PR #1099 P2a — operator-only recovery primitive
	"POST /v1/admin/apps/{slug}/force-cold-boot":                      true, // PR #1099 P2b — operator-only recovery primitive
	"POST /v1/admin/instances/{id}/force-restart":                     true, // PR #1105 P2d — operator-only recovery primitive
	"POST /v1/admin/builds/sweep-stuck":                               true, // PR #1099 P2c — operator-only recovery primitive
	"GET /v1/admin/ops/jobs/runs":                                     true, // operator-only active job-run projection
	"GET /v1/admin/ops/data-repairs":                                  true, // operator-only repair health projection
	"GET /v1/admin/ops/jobs/runs/{id}":                                true, // operator-only job-run inspection
	"POST /v1/admin/ops/jobs/runs/{id}/cancel":                        true, // operator-only job-run cancellation
	"GET /v1/admin/ops/deployments":                                   true, // operator-only deployment incident projection
	"GET /v1/admin/ops/deployments/{id}":                              true, // operator-only deployment inspection
	"POST /v1/admin/ops/deployments/{id}/cancel":                      true, // operator-only deployment cancellation
	"POST /v1/admin/ops/deployments/{id}/retry":                       true, // operator-only deployment retry
	"GET /v1/admin/ops/github/recovery":                               true, // operator-only githubd queue projection
	"POST /v1/admin/ops/github/deliveries/{id}/retry":                 true, // operator-only githubd delivery recovery
	"POST /v1/admin/ops/github/check-updates/{id}/retry":              true, // operator-only githubd Check Run recovery
	"GET /v1/admin/ops/object-storage/multipart-recovery":             true, // operator-only multipart recovery queue
	"POST /v1/admin/ops/object-storage/multipart-recovery/{id}/retry": true, // operator-only multipart recovery retry
	"POST /v1/admin/ops/accounts/{id}/suspend":                        true, // operator-only tenant lifecycle control
	"POST /v1/admin/ops/accounts/{id}/restore":                        true, // operator-only tenant lifecycle control
	"POST /v1/admin/ops/accounts/{id}/revoke-sessions":                true, // operator-only tenant security control
	"POST /v1/admin/ops/accounts/{id}/reset-mfa":                      true, // operator-only account recovery
	"POST /v1/admin/ops/accounts/{id}/object-storage-ceiling":         true, // operator-only support grant (ADR-20261101214152)
	"POST /v1/admin/ops/nodes/{name}/drain":                           true, // operator-only node lifecycle control
	"POST /v1/admin/ops/nodes/{name}/force-drain":                     true, // operator-only destructive node lifecycle control
	"POST /v1/admin/ops/nodes/{name}/activate":                        true, // operator-only node lifecycle control
	"POST /v1/admin/ops/nodes/{name}/retire":                          true, // operator-only terminal node lifecycle control
	"GET /v1/admin/operator-intents/{id}":                             true, // PR #1099 P2.3 — operator-only intent polling endpoint
	"GET /v1/admin/config":                                            true, // operator-only runtime configuration catalog
	"PATCH /v1/admin/config/{key}":                                    true, // operator-only runtime configuration write
	"GET /v1/admin/config-operations/{id}":                            true, // operator-only runtime configuration operation polling
	"GET /v1/admin/config/{key}/revisions":                            true, // operator-only runtime configuration history
	"GET /v1/admin/flags":                                             true, // ADR-1700 operator-only platform flag catalog
	"GET /v1/admin/flags/{key}":                                       true, // ADR-1700 operator-only platform flag detail
	"GET /v1/admin/flags/{key}/decision":                              true, // ADR-1700 operator-only platform flag inspector
	"GET /v1/admin/accounts/{id}/flags":                               true, // ADR-1700 operator-only per-account platform flags
	"GET /v1/admin/managed-postgres/usage/{account_id}":               true, // operator-only COGS/capacity view; public SDK is customer-scoped

	// Dashboard auth (issue #165 PR #2, ADR-032). The SDK uses the
	// device-code flow for programmatic auth; the dashboard cookie
	// is the browser-only auth artifact. These routes are 302
	// redirects, HTML form posts, or session-cookie endpoints — none
	// of which the Bearer-auth SDK models. The CookieSession header
	// on responses is documented but the SDK's surface is the typed
	// Lgoin/Signup/Reset/SetPassword/Logout wrappers below.
	"GET /v1/auth/google":          true, // 302 to Google consent (browser-only)
	"GET /v1/auth/google/callback": true, // 302 to dashboard (browser-only)
	"GET /v1/auth/github":          true, // 302 to GitHub consent (browser-only)
	"GET /v1/auth/github/callback": true, // 302 to dashboard (browser-only)
	"GET /v1/auth/verify-email":    true, // HTML email-confirmation landing page (browser-only)
	"POST /v1/auth/verify-email":   true, // the landing page's confirmation form post (browser-only)
	"GET /auth/reset":              true, // HTML form render (browser-only)
	"POST /logout":                 true, // dashboard form post (browser-only); SDK's Logout wraps the same handler as a convenience

	// PR #722 review (cookie-only routes CLI rejects). The /v1/auth/sessions
	// handlers read sessionFrom(r), which is cookie-only per
	// pkg/auth/middleware/context.go:141; the SDK cannot model a
	// bearer-key caller and the dashboard is the supported surface.
	// /v1/auth/capabilities is mounted behind sessionAuth at
	// server.go:1085 — same exclusion.
	"GET /v1/auth/csrf":                 true, // browser-only CSRF envelope; the public SDK uses bearer auth
	"GET /v1/auth/sessions":             true, // sessionFrom cookie-only; PR #722 dropped
	"DELETE /v1/auth/sessions/{id}":     true, // same + CSRF cookie required
	"POST /v1/auth/sessions/revoke_all": true, // same — fails 401 on bearer-key
	"GET /v1/auth/capabilities":         true, // sessionAuth at server.go:1085

	// GitHub install bind picker (PR-B). Browser-only: the dashboard's
	// bind flow drives these via the JS island in the app-detail page
	// using the session cookie established by /v1/auth/github. The
	// Bearer-auth SDK does not model session-cookie POSTs, and the
	// body shape (installation_id + repo_full_name + production_branch)
	// is GitHub-side state — programmatic consumers shouldn't bind
	// apps via API. Mirrors the "browser-only dashboard routes"
	// exclusion above.
	"POST /v1/account/email":                                     true, // email change; session-cookie + named CSRF-only (ADR-20261107103000)
	"POST /v1/account/mfa/recovery-codes":                        true, // recovery codes; browser session + strict step-up only (ADR-20261107103000)
	"POST /v1/install/repos/list":                                true, // bind picker hydrates from this; browser-only
	"GET /v1/install/connections":                                true, // account connection manager; session-cookie-only
	"DELETE /v1/install/connections/{installationID}":            true, // account disconnect; session-cookie + named CSRF-only
	"POST /v1/install/connections/{installationID}/verify":       true, // account access verification; session-cookie + named CSRF-only
	"POST /v1/apps/{slug}/install/bind":                          true, // bind picker writes through this; browser-only
	"GET /v1/apps/{slug}/install/bind":                           true, // dashboard connection status; session-cookie-only
	"GET /v1/apps/{slug}/install":                                true, // canonical dashboard connection status; session-cookie-only
	"DELETE /v1/apps/{slug}/install/bind":                        true, // dashboard disconnect; session-cookie + CSRF-only
	"POST /v1/apps/{slug}/install/sync":                          true, // dashboard repair action; session-cookie + CSRF-only
	"POST /v1/apps/{slug}/install/activity/retry":                true, // dashboard activity recovery action; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/github/sync":                    true, // dashboard repair form; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/github/disconnect":              true, // dashboard disconnect form; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/github/activity/retry":          true, // dashboard activity recovery form; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/secret-references":              true, // HTML reference form; public SDK uses the JSON PUT route
	"POST /dashboard/apps/{slug}/secret-references/{key}/delete": true, // HTML reference removal; public SDK uses DELETE

	// Issue #961 / Mega-B PR-3 / ADR-116. The dashboard's
	// /dashboard/apps/new wizard renders GET /v1/templates as the
	// "Starting template" dropdown. Cookie-session-authenticated
	// (NOT API-key) — the dashboard is the install-token trust root
	// per ADR-116. The Bearer-auth SDK does not model session-cookie
	// GETs, and the response shape is the same embed.FS the CLI
	// reads locally (cmd/gregale/templates.Names) so SDK consumers
	// don't need a typed wrapper. Mirrors the dashboard-auth
	// exclusion above.
	"GET /v1/templates":                true, // dashboard wizard hydrates from this; session-cookie-only
	"GET /v1/templates/{name}/archive": true, // ADR-20261206162856: one-click starter archive; session-cookie-only

	// ADR-123 — alert-preset catalog dashboard form post. The
	// dashboard's preset-enable card on app_detail.html renders
	// `action="/apps/{slug}/alert-presets/{name}/enable"` and posts
	// x-www-form-urlencoded body to /dashboard/apps/{slug}/alert-
	// presets/{name}/enable. The SDK does not model the
	// session-cookie-only dashboard auth surface (mirrors /logout
	// above) — programatic enablement goes through
	// POST /v1/apps/{slug}/alert-presets/{name}/enable which the
	// SDK exposes as EnableAlertPreset.
	"POST /dashboard/apps/{slug}/alert-presets/{name}/enable": true,
	// ADR-123 PR-C commit 2: "Send test alert" dashboard form
	// (issue #1233). Sibling of the /enable exclusion above —
	// the dashboard's per-card test button posts to
	// /dashboard/apps/{slug}/alert-presets/{name}/test, but the
	// SDK does not model session-cookie-only dashboard auth.
	// Programmatic test-fire goes through the JSON sibling at
	// POST /v1/apps/{slug}/alert-presets/{name}/test, exposed as
	// TestAlertPreset in the SDK method map below.
	"POST /dashboard/apps/{slug}/alert-presets/{name}/test": true,

	// Dashboard debugger replay is a session-cookie form post protected by
	// CSRF. Programmatic callers use the JSON sibling at
	// POST /v1/apps/{slug}/debug/requests/{req_id}/replay, exposed as
	// ReplayAppDebugRequest in the Bearer-auth SDK.
	"POST /dashboard/apps/{slug}/debug/requests/{req_id}/replay": true,
	"GET /dashboard/apps/{slug}/postgres/rehearsals/{run}":       true, // Session-authenticated evidence linked from the GitHub check.

	// Unified Failed Events actions are dashboard-only form posts protected
	// by the session cookie and CSRF token. The public SDK does not model
	// browser form surfaces; these routes intentionally have no SDK twin.
	"POST /dashboard/failed-events/discard-all":          true,
	"POST /dashboard/failed-events/discard-selected":     true,
	"POST /dashboard/failed-events/replay-all":           true,
	"POST /dashboard/failed-events/replay-selected":      true,
	"POST /dashboard/failed-events/{slug}/{id}/discard":  true,
	"POST /dashboard/failed-events/{slug}/{id}/replay":   true,
	"POST /dashboard/failed-events/account/{id}/discard": true,
	"POST /dashboard/failed-events/account/{id}/replay":  true,

	// ADR-127 PR-D: OTLP sidecar protocol — not a REST endpoint
	// consumed by the generated SDK. OTel SDKs speak OTLP/HTTP
	// directly; the SDK would never mint IngestOtlpSpans as a
	// typed wrapper. Mirror in cmd/apid/spec_compliance_test.go::
	// routeExclude; the two lists must move together.
	"POST /v1/otel/v1/traces": true,

	// Issue #1182 §P1 PR-1 — resumable upload protocol (server-only
	// foundation). The 4 routes below ship in PR-1 but the SDK
	// methods (PostUploads, PatchUploadsId, PostUploadsIdCommit,
	// DeleteUploadsId) are NOT added until PR-2 wires the CLI's
	// uploadWithResume orchestrator. Excluding here keeps the gate
	// green for PR-1's "no CLI change" boundary; PR-2 must (a) add
	// the 4 SDK methods and (b) delete this block. Mirrors the
	// "no SDK method by design" pattern used for the cookie-only
	// /v1/auth/* routes above — same "B Bearer-key caller cannot
	// model the surface" rationale, applied to the PR-boundary
	// case instead.
	"POST /v1/uploads":             true, // issue #1182 §P1 PR-1
	"PATCH /v1/uploads/{id}":       true, // issue #1182 §P1 PR-1
	"POST /v1/uploads/{id}/commit": true, // issue #1182 §P1 PR-1
	"DELETE /v1/uploads/{id}":      true, // issue #1182 §P1 PR-1

	// Sandbox workflows remain under the internal agents capability.
	"POST /v1/sandboxes/{id}/checkout":                             true,
	"POST /v1/sandboxes/{id}/folders":                              true,
	"PUT /v1/sandbox-job-secrets/{project}/{environment}/{key}":    true,
	"DELETE /v1/sandbox-job-secrets/{project}/{environment}/{key}": true,
	"GET /v1/sandbox-job-definitions":                              true,
	"GET /v1/sandbox-job-definitions/{name}":                       true,
	"GET /v1/sandbox-job-definitions/{name}/history":               true,
	"GET /v1/sandbox-job-definitions/{name}/reliability":           true,
	"GET /v1/sandbox-job-definitions/{name}/compare":               true,
	"POST /v1/sandbox-job-definitions/{name}/evaluate-gate":        true,
	"POST /v1/sandbox-job-definitions/{name}/simulate-test-gate":   true,
	"POST /v1/sandbox-job-definitions/{name}/simulate-retries":     true,
	"POST /v1/sandbox-job-definitions/{name}/simulate-timeouts":    true,
	"PUT /v1/sandbox-job-definitions/{name}":                       true,
	"DELETE /v1/sandbox-job-definitions/{name}":                    true,
	"PUT /v1/sandbox-job-definitions/{name}/draft":                 true,
	"GET /v1/sandbox-job-definitions/{name}/protection":            true,
	"PUT /v1/sandbox-job-definitions/{name}/protection":            true,
	"DELETE /v1/sandbox-job-definitions/{name}/protection":         true,
	"GET /v1/sandbox-job-definitions/{name}/trigger":               true,
	"PUT /v1/sandbox-job-definitions/{name}/trigger":               true,
	"DELETE /v1/sandbox-job-definitions/{name}/trigger":            true,
	"POST /v1/sandbox-job-definitions/{name}/preview-promotion":    true,
	"POST /v1/sandbox-job-definitions/{name}/promote":              true,
	"POST /v1/sandbox-job-definitions/{name}/rollback":             true,
	"POST /v1/sandbox-job-definitions/{name}/check":                true,
	"POST /v1/sandbox-job-definitions/{name}/run":                  true,
	"GET /v1/sandbox-jobs":                                         true,
	"POST /v1/sandbox-jobs":                                        true,
	"GET /v1/sandbox-pipelines/{id}/insights":                      true,
	"GET /v1/sandbox-pipelines/{id}/compare":                       true,
	"POST /v1/sandbox-pipelines/{id}/simulate-gate":                true,
	"GET /v1/sandbox-storage/insights":                             true,
	"POST /v1/sandbox-storage/cleanup-preview":                     true,
	"PUT /v1/sandbox-storage/cache-policy":                         true,
	"DELETE /v1/sandbox-storage/cache-policy":                      true,
	"GET /v1/sandbox-pipelines/apps/{id}/daily-usage":              true,
	"PUT /v1/sandbox-pipelines/apps/{id}/daily-usage":              true,
	"DELETE /v1/sandbox-pipelines/apps/{id}/daily-usage":           true,
	"POST /v1/sandbox-pipelines/check":                             true,
	"POST /v1/sandbox-jobs/check":                                  true,
	"POST /v1/sandbox-jobs/replay-local-source":                    true,
	"GET /v1/sandbox-jobs/{id}":                                    true,
	"POST /v1/sandbox-jobs/{id}/cancel":                            true,
	"POST /v1/sandbox-jobs/{id}/debug":                             true,
	"GET /v1/sandbox-jobs/{id}/insights":                           true,
	"GET /v1/sandbox-jobs/{id}/logs":                               true,
	"GET /v1/sandbox-jobs/{id}/patch":                              true,
	"POST /v1/sandbox-jobs/{id}/rerun":                             true,
	"POST /v1/sandbox-jobs/{id}/rerun-workspace":                   true,
	"POST /v1/sandbox-jobs/{id}/workspace-source":                  true,
	"GET /v1/sandbox-snapshots/source/lookup":                      true,
	"POST /v1/sandbox-snapshots/source":                            true,
	"GET /v1/sandbox-snapshots/{id}/archive":                       true,
	"POST /v1/sandbox-snapshots/{id}/archive-link":                 true,
}

// sdkMethodExclude lists methods on *Client that aren't a 1:1 wire
// of any single spec route. Helpers (ListDeploymentsAll) and
// response-shape getters (HTTPClient/BaseURL/Token) belong here so
// the gate doesn't false-positive on them.
var sdkMethodExclude = map[string]bool{
	"HTTPClient":              true,
	"BaseURL":                 true,
	"Token":                   true,
	"ListDeploymentsAll":      true, // cursor walker; not a route
	"ListAppErrorRequestsAll": true, // cursor walker; not a route (ADR-096 / PR-B)
	"DeployMultipart":         true, // open-ended reader-based upload; CLI's DeployTarball is the wired route
	"MintCliAuthCode":         true, // anonymous device-code mint; route excluded above
	"ExchangeCliAuthCode":     true, // anonymous device-code poll; route excluded above
	"GetStatusSLO":            true, // public status; route excluded above
	"Logout":                  true, // POST /logout is a browser-form post (excluded above); the SDK wraps the same handler as a convenience
	"GetAccountDPA":           true, // public markdown; route excluded above (also reachable from /security)
	"GetMyOrg":                true, // GET /v1/orgs/me was added in PR #722 before the OpenAPI spec tracked it; track both in lockstep on the next spec pass
}

// methodRouteMap pins the routes whose natural SDK verb doesn't
// match the standard <Verb><Resource> derivation. Adding a new
// route? Add a row here ONLY if the auto-derivation picks the
// wrong method name; otherwise leave it auto-derived.
//
// Key = "<METHOD> <path>"; value = SDK method name.
var methodRouteMap = map[string]string{
	// Product Analytics preview routes (pkg/api/client_analytics_routes.go).
	"DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                           "DeleteOrgProjectFunnelReleaseMonitor",
	"DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}":                                                        "DeleteOrgProjectSavedAccountCohort",
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}":                                                                               "DeleteProjectAnalyticsDashboard",
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                                               "DeleteFunnelReleaseMonitor",
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}":                                                                            "DeleteSavedAccountCohort",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts":                                                                                      "ListOrgProjectInsightCohorts",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/flags":                                                                                        "GetOrgProjectFlags",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/flags/versions":                                                                               "ListOrgProjectFlagVersions",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity":                                                        "GetOrgProjectInsightAccountActivity",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards":                                                                          "ListOrgProjectAnalyticsDashboards",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/event-catalog":                                                                       "GetOrgProjectInsightEventCatalog",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events":                                                                              "GetOrgProjectInsightEvents",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                              "GetOrgProjectFunnelReleaseMonitor",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/notification-channels":                                                               "ListOrgProjectSavedInsightChannels",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews":                                                                     "ListOrgProjectFunnelReleaseReviews",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}":                                                            "GetOrgProjectFunnelReleaseReview",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries":                                                 "ListOrgProjectReleaseRecoveries",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}":                                      "GetOrgProjectReleaseRecovery",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts":                             "ListOrgProjectReleaseRecoveryAccounts",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts":                  "ListOrgProjectReleaseRecoveryValidationAccounts",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention":                 "CompareOrgProjectReleaseRecoveryValidationRetention",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot":        "GetOrgProjectReleaseRecoveryRetentionSnapshot",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/requests":                                                                            "GetOrgProjectInsightRequests",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved":                                                                               "ListOrgProjectSavedInsights",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts":                                                                       "ListOrgProjectInsightSavedAccountCohorts",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history":                                                           "ListOrgProjectSavedFunnelAlerts",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}":                                                "GetOrgProjectSavedFunnelAlert",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}":                "CompareOrgProjectSavedFunnelAlertRelease",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}":                                         "CompareOrgProjectSavedFunnelRelease",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/run":                                                                     "RunOrgProjectSavedInsight",
	"GET /v1/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity":                                                                            "GetProjectInsightAccountActivity",
	"GET /v1/projects/{slug}/environments/{environment}/insights/dashboards":                                                                                              "ListProjectAnalyticsDashboards",
	"GET /v1/projects/{slug}/environments/{environment}/insights/event-catalog":                                                                                           "GetProjectInsightEventCatalog",
	"GET /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                                                  "GetFunnelReleaseMonitor",
	"GET /v1/projects/{slug}/environments/{environment}/insights/notification-channels":                                                                                   "ListSavedInsightChannels",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews":                                                                                         "ListFunnelReleaseReviews",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}":                                                                                "GetFunnelReleaseReview",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries":                                                                     "ListReleaseRecoveries",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}":                                                          "GetReleaseRecovery",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts":                                                 "ListReleaseRecoveryAccounts",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts":                                      "ListReleaseRecoveryValidationAccounts",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention":                                     "CompareReleaseRecoveryValidationRetention",
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot":                            "GetReleaseRecoveryRetentionSnapshot",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts":                                                                                           "ListProjectInsightSavedAccountCohorts",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history":                                                                               "ListSavedFunnelAlerts",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}":                                                                    "GetSavedFunnelAlert",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}":                                    "CompareSavedFunnelAlertRelease",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}":                                                             "CompareSavedFunnelRelease",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts":                                                                                     "CreateOrgProjectInsightCohort",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts/{key}/refresh":                                                                       "RefreshOrgProjectInsightCohort",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards":                                                                         "CreateOrgProjectAnalyticsDashboard",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/accounts":                                                                    "PostOrgProjectInsightEventAccounts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/compare":                                                                     "CompareOrgProjectInsightTrendCohorts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/pair":                                                                        "CompareOrgProjectInsightTrendEvents",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/periods":                                                                     "CompareOrgProjectInsightTrendPeriods",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/release-comparison":                                                          "CompareOrgProjectInsightTrendRelease",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel":                                                                             "PostOrgProjectInsightFunnel",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/accounts":                                                                    "PostOrgProjectInsightFunnelAccounts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/drop-off":                                                                    "PostOrgProjectInsightFunnelDropOff",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/periods":                                                                     "PostOrgProjectInsightFunnelPeriods",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths":                                                                              "QueryOrgProjectEventPaths",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths/accounts":                                                                     "ListOrgProjectEventPathAccounts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews":                                                                    "CreateOrgProjectFunnelReleaseReview",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off":                                           "CompareOrgProjectReleaseFunnelDropOff",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts":                                  "ListOrgProjectReleaseFunnelDropOffAccounts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries":                                                "CreateOrgProjectReleaseRecovery",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation":                          "ValidateOrgProjectReleaseRecoveryFix",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort":          "CreateOrgProjectReleaseRecoveryValidationCohort",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts":                                        "PostOrgProjectRetentionReleaseAccounts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention":                                                                          "PostOrgProjectInsightRetention",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention/accounts":                                                                 "PostOrgProjectInsightRetentionAccounts",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention/compare":                                                                  "PostOrgProjectInsightRetentionComparison",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved":                                                                              "CreateOrgProjectSavedInsight",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts":                                                                      "CreateOrgProjectInsightSavedAccountCohort",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}":               "SaveOrgProjectFunnelAlertReleaseComparison",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}":                                        "SaveOrgProjectSavedFunnelReleaseComparison",
	"POST /v1/projects/{slug}/environments/{environment}/insights/dashboards":                                                                                             "CreateProjectAnalyticsDashboard",
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/accounts":                                                                                        "PostProjectInsightEventAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/compare":                                                                                         "CompareProjectInsightTrendCohorts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/pair":                                                                                            "CompareProjectInsightTrendEvents",
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/periods":                                                                                         "CompareProjectInsightTrendPeriods",
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/release-comparison":                                                                              "CompareProjectInsightTrendRelease",
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel/accounts":                                                                                        "PostProjectInsightFunnelAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel/drop-off":                                                                                        "PostProjectInsightFunnelDropOff",
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel/periods":                                                                                         "PostProjectInsightFunnelPeriods",
	"POST /v1/projects/{slug}/environments/{environment}/insights/paths":                                                                                                  "QueryProjectEventPaths",
	"POST /v1/projects/{slug}/environments/{environment}/insights/paths/accounts":                                                                                         "ListProjectEventPathAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews":                                                                                        "CreateFunnelReleaseReview",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off":                                                               "CompareReleaseFunnelDropOff",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts":                                                      "ListReleaseFunnelDropOffAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries":                                                                    "CreateReleaseRecovery",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation":                                              "ValidateReleaseRecoveryFix",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort":                              "CreateReleaseRecoveryValidationCohort",
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts":                                                            "PostRetentionReleaseAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/retention/accounts":                                                                                     "PostProjectInsightRetentionAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/retention/compare":                                                                                      "PostProjectInsightRetentionComparison",
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts":                                                                                          "CreateProjectInsightSavedAccountCohort",
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}":                                   "SaveFunnelAlertReleaseComparison",
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}":                                                            "SaveSavedFunnelReleaseComparison",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/deployment-changes":                                                                  "ListOrgProjectDeploymentTrafficChanges",
	"GET /v1/projects/{slug}/environments/{environment}/insights/deployment-changes":                                                                                      "ListProjectDeploymentTrafficChanges",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}":                                          "CompareOrgProjectFunnelDeployment",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}":                                                              "CompareProjectFunnelDeployment",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}":                                         "SaveOrgProjectFunnelDeploymentComparison",
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}":                                                             "SaveProjectFunnelDeploymentComparison",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}":                                                              "UpdateOrgProjectAnalyticsDashboard",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                              "PutOrgProjectFunnelReleaseMonitor",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix":                                  "SetOrgProjectReleaseRecoveryFix",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule":        "ScheduleOrgProjectReleaseRecoveryRetention",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot":        "SaveOrgProjectReleaseRecoveryRetentionSnapshot",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}":                                                                         "ReplaceOrgProjectSavedInsight",
	"PUT /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}":                                                                                  "UpdateProjectAnalyticsDashboard",
	"PUT /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                                                  "PutFunnelReleaseMonitor",
	"PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix":                                                      "SetReleaseRecoveryFix",
	"PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule":                            "ScheduleReleaseRecoveryRetention",
	"PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot":                            "SaveReleaseRecoveryRetentionSnapshot",
	"DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}":                                                           "DeleteOrgProjectAnalyticsDashboard",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}":                                                          "GetProjectSavedRetentionAlert",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}":                                      "GetOrgProjectSavedRetentionAlert",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts":                       "ListProjectSavedRetentionMissedAccounts",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts":   "ListOrgProjectSavedRetentionMissedAccounts",
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort":                     "SaveProjectRetentionFollowUpCohort",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort": "SaveOrgProjectRetentionFollowUpCohort",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}/retention-follow-up":                                                           "GetProjectRetentionFollowUp",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}/retention-follow-up":                                       "GetOrgProjectRetentionFollowUp",
	// Customer email (ADR-20261209094951): domain-named client methods.
	"GET /v1/email/domains":                         "ListEmailDomains",
	"POST /v1/email/domains":                        "CreateEmailDomain",
	"POST /v1/email/test-domain":                    "CreateEmailTestDomain",
	"GET /v1/email/domains/{id}":                    "GetEmailDomain",
	"POST /v1/email/domains/{id}/verify":            "VerifyEmailDomain",
	"DELETE /v1/email/domains/{id}":                 "DeleteEmailDomain",
	"POST /v1/email/messages":                       "SendEmail",
	"POST /v1/email/batch":                          "SendEmailBatch",
	"GET /v1/email/messages":                        "ListEmailMessages",
	"GET /v1/email/messages/{id}":                   "GetEmailMessage",
	"GET /v1/email/messages/{id}/events":            "ListEmailEvents",
	"GET /v1/email/suppressions":                    "ListEmailSuppressions",
	"POST /v1/email/suppressions":                   "AddEmailSuppression",
	"POST /v1/email/suppressions/release":           "ReleaseEmailSuppression",
	"GET /v1/email/bindings":                        "ListEmailBindings",
	"PUT /v1/email/bindings/{app}/{environment}":    "BindEmail",
	"DELETE /v1/email/bindings/{app}/{environment}": "UnbindEmail",
	// Release workflows use typed methods named for the operation.
	"GET /v1/apps/{slug}/deployment-check-policy":                                                     "GetDeploymentCheckPolicy",
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/{run_id}":    "GetPromotionRepairPatch",
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}":          "GetProductionReplayComparison",
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}":                            "GetProductionReplay",
	"GET /v1/apps/{slug}/github/pushes/{commit_sha}":                                                  "GetGitHubPushReleaseSelection",
	"POST /v1/apps/{slug}/github/pushes/{commit_sha}":                                                 "VerifyGitHubPushRelease",
	"GET /v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}":                                  "GetAppsSlugPreviewFixTracksPreviewIDCommit",
	"GET /v1/apps/{slug}/release-automation":                                                          "GetReleaseAutomation",
	"GET /v1/apps/{slug}/replay-comparisons/{comparison}/draft":                                       "GetProductionReplayDraft",
	"GET /v1/apps/{slug}/replay-comparisons/{comparison}/repair":                                      "GetProductionReplayRepair",
	"GET /v1/apps/{slug}/rollouts/active":                                                             "GetActiveProductionRollout",
	"GET /v1/apps/{slug}/rollouts/history":                                                            "ListProductionRolloutOutcomes",
	"GET /v1/deployments/{id}/check-retries/{retry_id}":                                               "GetDeploymentCheckRetry",
	"GET /v1/deployments/{id}/rebuilds/{rebuild_id}":                                                  "GetDeploymentRebuild",
	"GET /v1/preview/{slug}/browser-checks/{id}":                                                      "GetPreviewBrowserCheck",
	"GET /v1/preview/{slug}/browser-checks/{id}/compare":                                              "ComparePreviewBrowserFix",
	"GET /v1/preview/{slug}/browser-retries/{id}":                                                     "GetPreviewBrowserRetry",
	"GET /v1/preview/{slug}/production":                                                               "GetPreviewProductionForVerificationPath",
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs":            "StartPromotionRepairPatch",
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/revalidate": "RevalidatePromotionRepairPatch",
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/verify":                                  "VerifyDeploymentPromotion",
	"POST /v1/apps/{slug}/rollbacks/{operation}/verify":                                               "VerifyRegressionRollback",
	"POST /v1/apps/{slug}/webhooks/{id}/rollout-outcomes":                                             "SubscribeAppWebhookToRolloutOutcomes",
	"POST /v1/deployments/{id}/check-retries":                                                         "PlanDeploymentCheckRetry",
	"POST /v1/deployments/{id}/check-retries/{retry_id}/apply":                                        "ApplyDeploymentCheckRetry",
	"POST /v1/deployments/{id}/rebuilds":                                                              "PlanDeploymentRebuild",
	"POST /v1/deployments/{id}/rebuilds/{rebuild_id}/apply":                                           "ApplyDeploymentRebuild",
	"POST /v1/preview/{slug}/browser-retries":                                                         "PlanPreviewBrowserRetry",
	"POST /v1/preview/{slug}/browser-retries/{id}/apply":                                              "ApplyPreviewBrowserRetry",
	"PUT /v1/apps/{slug}/deployment-check-policy":                                                     "SetDeploymentCheckPolicy",
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}":          "StartProductionReplayComparison",
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}":                            "StartProductionReplay",
	"PUT /v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}":                                  "PutAppsSlugPreviewFixTracksPreviewIDCommit",
	"PUT /v1/apps/{slug}/regression-incidents/{id}/repair":                                            "RegisterRegressionIncidentRepair",
	"PUT /v1/apps/{slug}/release-automation":                                                          "SetReleaseAutomation",
	"PUT /v1/apps/{slug}/replay-comparisons/{comparison}/draft":                                       "PrepareProductionReplayDraft",
	"PUT /v1/apps/{slug}/replay-comparisons/{comparison}/draft/verification":                          "VerifyProductionReplayDraft",
	// Secret groups (ADR-20261130214124): one client method serves the
	// personal and organization routes; org selects the owner.
	"GET /v1/secret-syncs":                                                      "ListSecretSyncs",
	"POST /v1/secret-syncs":                                                     "CreateSecretSync",
	"GET /v1/secret-syncs/{id}":                                                 "GetSecretSync",
	"DELETE /v1/secret-syncs/{id}":                                              "DeleteSecretSync",
	"POST /v1/secret-syncs/{id}/run":                                            "RunSecretSync",
	"PUT /v1/secret-syncs/{id}/token":                                           "SetSecretSyncToken",
	"POST /v1/secret-syncs/{id}/detach":                                         "DetachSecretSyncKey",
	"POST /v1/secret-syncs/{id}/webhook-secret":                                 "RotateSecretSyncWebhook",
	"GET /v1/orgs/{organization}/secret-syncs":                                  "ListSecretSyncs",
	"POST /v1/orgs/{organization}/secret-syncs":                                 "CreateSecretSync",
	"GET /v1/orgs/{organization}/secret-syncs/{id}":                             "GetSecretSync",
	"DELETE /v1/orgs/{organization}/secret-syncs/{id}":                          "DeleteSecretSync",
	"POST /v1/orgs/{organization}/secret-syncs/{id}/run":                        "RunSecretSync",
	"PUT /v1/orgs/{organization}/secret-syncs/{id}/token":                       "SetSecretSyncToken",
	"POST /v1/orgs/{organization}/secret-syncs/{id}/detach":                     "DetachSecretSyncKey",
	"POST /v1/orgs/{organization}/secret-syncs/{id}/webhook-secret":             "RotateSecretSyncWebhook",
	"GET /v1/secret-groups":                                                     "ListSecretGroups",
	"POST /v1/secret-groups":                                                    "CreateSecretGroup",
	"GET /v1/secret-groups/{name}":                                              "GetSecretGroup",
	"DELETE /v1/secret-groups/{name}":                                           "DeleteSecretGroup",
	"PUT /v1/secret-groups/{name}/values/{key}":                                 "SetSecretGroupValue",
	"DELETE /v1/secret-groups/{name}/values/{key}":                              "DeleteSecretGroupValue",
	"POST /v1/secret-groups/{name}/values/{key}/rotate":                         "RotateSecretGroupValue",
	"GET /v1/secret-groups/{name}/values/{key}/versions":                        "ListSecretGroupValueVersions",
	"DELETE /v1/secret-groups/{name}/values/{key}/versions":                     "PurgeSecretGroupValueHistory",
	"POST /v1/secret-groups/{name}/values/{key}/undo":                           "UndoSecretGroupValue",
	"GET /v1/secret-groups/{name}/links":                                        "ListSecretGroupLinks",
	"POST /v1/secret-groups/{name}/links":                                       "LinkSecretGroup",
	"DELETE /v1/secret-groups/{name}/links/{link}":                              "UnlinkSecretGroup",
	"GET /v1/secret-groups/{name}/reach":                                        "SecretGroupReach",
	"GET /v1/orgs/{organization}/secret-groups":                                 "ListSecretGroups",
	"POST /v1/orgs/{organization}/secret-groups":                                "CreateSecretGroup",
	"GET /v1/orgs/{organization}/secret-groups/{name}":                          "GetSecretGroup",
	"DELETE /v1/orgs/{organization}/secret-groups/{name}":                       "DeleteSecretGroup",
	"PUT /v1/orgs/{organization}/secret-groups/{name}/values/{key}":             "SetSecretGroupValue",
	"DELETE /v1/orgs/{organization}/secret-groups/{name}/values/{key}":          "DeleteSecretGroupValue",
	"POST /v1/orgs/{organization}/secret-groups/{name}/values/{key}/rotate":     "RotateSecretGroupValue",
	"GET /v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions":    "ListSecretGroupValueVersions",
	"DELETE /v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions": "PurgeSecretGroupValueHistory",
	"POST /v1/orgs/{organization}/secret-groups/{name}/values/{key}/undo":       "UndoSecretGroupValue",
	"GET /v1/orgs/{organization}/secret-groups/{name}/links":                    "ListSecretGroupLinks",
	"POST /v1/orgs/{organization}/secret-groups/{name}/links":                   "LinkSecretGroup",
	"DELETE /v1/orgs/{organization}/secret-groups/{name}/links/{link}":          "UnlinkSecretGroup",
	"GET /v1/orgs/{organization}/secret-groups/{name}/reach":                    "SecretGroupReach",
	"GET /v1/secret-rotation-policies":                                          "ListSecretRotationPolicies",
	"PUT /v1/secret-rotation-policies":                                          "SetSecretRotationPolicy",
	"DELETE /v1/secret-rotation-policies":                                       "DeleteSecretRotationPolicy",
	"GET /v1/orgs/{organization}/secret-rotation-policies":                      "ListSecretRotationPolicies",
	"PUT /v1/orgs/{organization}/secret-rotation-policies":                      "SetSecretRotationPolicy",
	"DELETE /v1/orgs/{organization}/secret-rotation-policies":                   "DeleteSecretRotationPolicy",
	"GET /v1/secrets/rotation":                                                  "SecretRotationReport",
	"GET /v1/orgs/{organization}/secrets/rotation":                              "SecretRotationReport",
	"GET /v1/apps/{slug}/secrets/rotation":                                      "AppSecretRotationReport",
	"PUT /v1/apps/{slug}/secrets/{key}/rotation":                                "SetSecretRotationPolicy",
	"DELETE /v1/apps/{slug}/secrets/{key}/rotation":                             "DeleteSecretRotationPolicy",
	// API sandbox management and scoped partner workflows.
	"DELETE /v1/apps/{slug}/api-sandbox-scenarios/{scenario}":                              "DeleteAPISandboxLibraryScenario",
	"DELETE /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}":              "EndReleaseAPISandbox",
	"DELETE /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/partner":      "RevokeReleaseAPISandboxPartner",
	"GET /v1/api-sandbox-runs/{run}/receiver-invite":                                       "GetAPISandboxReceiverProof",
	"GET /v1/api-sandbox-runs/{run}/report":                                                "ReadSharedAPISandboxRun",
	"GET /v1/api-sandboxes/{sandbox}/invite":                                               "GetAPISandboxInvite",
	"GET /v1/apps/{slug}/api-sandbox-scenarios":                                            "ListAPISandboxLibraryScenarios",
	"GET /v1/apps/{slug}/api-sandbox-scenarios/{scenario}":                                 "GetAPISandboxLibraryScenario",
	"GET /v1/apps/{slug}/api-sandbox-suite":                                                "GetAPISandboxSuite",
	"GET /v1/apps/{slug}/debug/requests/{req_id}/sandbox-scenario-draft":                   "GetDebugAPISandboxScenarioDraft",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons":                 "ListAPISandboxComparisons",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons/{comparison}":    "GetAPISandboxComparison",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs":                        "ListAPISandboxRuns",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}":                  "GetAPISandboxRun",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/receiver-invite":  "GetAPISandboxReceiverInvite",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-scenario":                    "GetReleaseAPISandboxScenario",
	"GET /v1/apps/{slug}/deployments/{deployment}/api-sandboxes":                           "ListReleaseAPISandboxes",
	"GET /v1/deployments/{id}/approvals/sandbox-checks":                                    "ListSandboxApprovalChecks",
	"GET /v1/deployments/{id}/approvals/sandbox-checks/{check}":                            "GetSandboxApprovalCheck",
	"GET /v1/deployments/{id}/approvals/sandbox-suite-runs":                                "ListAPISandboxSuiteRuns",
	"GET /v1/deployments/{id}/approvals/sandbox-suite-runs/{run}":                          "GetAPISandboxSuiteRun",
	"POST /v1/api-sandbox-runs/{run}/receiver-invite":                                      "VerifyAPISandboxReceiver",
	"POST /v1/api-sandbox-runs/{run}/receiver-outcome":                                     "RecordAPISandboxReceiverOutcome",
	"POST /v1/api-sandbox-runs/{run}/receiver-ready":                                       "ReadyAPISandboxReceiver",
	"POST /v1/api-sandboxes/{sandbox}/redeem":                                              "RedeemAPISandboxPartnerInvite",
	"POST /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/invite":          "IssueAPISandboxRunInvite",
	"POST /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/receiver-invite": "CreateAPISandboxReceiverInvite",
	"POST /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/report-link":     "ShareAPISandboxRun",
	"POST /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/invites":        "CreateReleaseAPISandboxInvite",
	"POST /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/partner/invite": "IssueReleaseAPISandboxPartnerInvite",
	"PUT /v1/apps/{slug}/api-sandbox-scenarios/{scenario}":                                 "PutAPISandboxLibraryScenario",
	"PUT /v1/apps/{slug}/api-sandbox-suite":                                                "PutAPISandboxSuite",
	"PUT /v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons/{comparison}":    "CreateAPISandboxComparison",
	"PUT /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}":                  "CreateAPISandboxRun",
	"PUT /v1/apps/{slug}/deployments/{deployment}/api-sandbox-scenario":                    "PutReleaseAPISandboxScenario",
	"PUT /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}":                 "EnsureReleaseAPISandbox",
	"PUT /v1/deployments/{id}/approvals/sandbox-checks/{check}":                            "CreateSandboxApprovalCheck",
	"PUT /v1/deployments/{id}/approvals/sandbox-suite-runs/{run}":                          "CreateAPISandboxSuiteRun",

	// Claimable deploys (ADR-20261124080000).
	"POST /v1/anonymous/sessions": "CreateAnonymousSession",
	"POST /v1/account/claim-link": "CreateClaimLink",
	// Reviewed agent-tool publication, grants, invocation and execution credentials.
	"PUT /v1/agent-tools/mcp/connections/{id}":                 "BindHostedAgentMCPOAuth",
	"DELETE /v1/tool-grants/{id}":                              "RevokeToolGrant",
	"DELETE /v1/tool-oauth-connections/{id}":                   "RevokeToolOAuthConnection",
	"GET /v1/delegated-tool-connections/{grant}":               "GetDelegatedToolConnection",
	"GET /v1/delegated-tool-invocations/{id}":                  "GetDelegatedToolInvocation",
	"GET /v1/tool-grants":                                      "ListToolGrants",
	"GET /v1/tool-grants/{id}":                                 "GetToolGrant",
	"GET /v1/tool-invocations/{id}":                            "GetToolInvocation",
	"GET /v1/tool-oauth-connections":                           "ListToolOAuthConnections",
	"GET /v1/tool-oauth-connections/{id}":                      "GetToolOAuthConnection",
	"GET /v1/tool-oauth-connections/{id}/authorization":        "GetToolOAuthAuthorization",
	"GET /v1/tool-publications/{id}":                           "GetToolPublication",
	"POST /v1/task-tool-release-intents/{id}/recovery/retire":  "ParkTaskToolRetirement",
	"POST /v1/task-tool-release-intents/{id}/recovery/restore": "RestoreTaskToolRecovery",
	"GET /v1/task-tool-source-intents/{id}":                    "GetHostedTaskSourceIntent",
	"PUT /v1/task-tool-source-intents/{id}":                    "PrepareHostedTaskSourceIntent",
	"POST /v1/task-tool-source-intents/{id}/check":             "CheckHostedTaskSourceIntent",
	"GET /v1/task-tool-source-intents/{id}/bindings":           "GetHostedTaskBindings",
	"PUT /v1/task-tool-source-intents/{id}/bindings":           "SelectHostedTaskBindings",
	"POST /v1/task-tool-source-intents/{id}/bindings/check":    "CheckHostedTaskBindings",
	"POST /v1/task-tool-source-intents/{id}/bindings/revoke":   "RevokeHostedTaskBindings",
	"GET /v1/task-tool-source-intents/{id}/rehearsal":          "GetHostedTaskRehearsal",
	"PUT /v1/task-tool-source-intents/{id}/rehearsal":          "PrepareHostedTaskRehearsal",
	"PUT /v1/task-tool-source-intents/{id}/rehearsal/decision": "DecideHostedTaskRehearsal",
	"PUT /v1/task-tool-source-intents/{id}/decision":           "DecideHostedTaskSourceIntent",
	"GET /v1/task-tool-release-intents/{id}":                   "GetTaskToolReleaseIntent",
	"PUT /v1/task-tool-release-intents/{id}":                   "PrepareTaskToolReleaseIntent",
	"POST /v1/task-tool-release-intents/{id}/check":            "CheckTaskToolReleaseIntent",
	"PUT /v1/task-tool-release-intents/{id}/decision":          "DecideTaskToolReleaseIntent",
	"GET /v1/tool-registry":                                    "SearchToolRegistry",
	"GET /v1/tool-registry/{version}/tools/{name}":             "GetRegistryTool",
	"POST /v1/delegated-tool-invocations/{id}/execute":         "ExecutePrivateToolInvocation",
	"POST /v1/delegated-tool-invocations/{id}/{action}":        "DispatchDelegatedToolInvocation",
	"POST /v1/tool-invocations/{id}/{action}":                  "DispatchToolInvocation",
	"POST /v1/tool-oauth-connections/{id}/authorization":       "AuthorizeToolOAuthConnection",
	"POST /v1/tool-publications/{id}/outcome":                  "FinishToolPublication",
	"POST /v1/tool-publications/{id}/verification":             "VerifyToolPublication",
	"PUT /v1/delegated-tool-invocations/{id}":                  "BeginDelegatedToolInvocation",
	"PUT /v1/tool-grants/{id}":                                 "PutToolGrant",
	"PUT /v1/tool-invocations/{id}":                            "BeginToolInvocation",
	"PUT /v1/tool-oauth-connections/{id}":                      "PutToolOAuthConnection",
	"PUT /v1/tool-publications/{id}":                           "BeginToolPublication",
	"PUT /v1/tool-publications/{id}/verification":              "DecideToolPublicationVerification",

	// Customer support uses typed personal and organization methods.
	"GET /v1/support/tickets":                                   "ListSupportTickets",
	"GET /v1/support/notifications":                             "ListSupportNotifications",
	"POST /v1/support/tickets/{ticket}/read":                    "MarkSupportTicketRead",
	"GET /v1/orgs/{org}/support/notifications":                  "ListOrgSupportNotifications",
	"POST /v1/orgs/{org}/support/tickets/{ticket}/read":         "MarkOrgSupportTicketRead",
	"POST /v1/support/tickets":                                  "CreateSupportTicket",
	"GET /v1/support/tickets/{ticket}":                          "GetSupportTicket",
	"GET /v1/support/tickets/{ticket}/messages":                 "ListSupportMessages",
	"POST /v1/support/tickets/{ticket}/messages":                "ReplySupportTicket",
	"POST /v1/support/tickets/{ticket}/close":                   "CloseSupportTicket",
	"POST /v1/support/tickets/{ticket}/reopen":                  "ReopenSupportTicket",
	"GET /v1/support/tickets/{ticket}/satisfaction":             "GetSupportSatisfaction",
	"POST /v1/support/tickets/{ticket}/satisfaction":            "SetSupportSatisfaction",
	"GET /v1/orgs/{org}/support/tickets":                        "ListOrgSupportTickets",
	"POST /v1/orgs/{org}/support/tickets":                       "CreateOrgSupportTicket",
	"GET /v1/orgs/{org}/support/tickets/{ticket}":               "GetOrgSupportTicket",
	"GET /v1/orgs/{org}/support/tickets/{ticket}/messages":      "ListOrgSupportMessages",
	"POST /v1/orgs/{org}/support/tickets/{ticket}/messages":     "ReplyOrgSupportTicket",
	"POST /v1/orgs/{org}/support/tickets/{ticket}/close":        "CloseOrgSupportTicket",
	"POST /v1/orgs/{org}/support/tickets/{ticket}/reopen":       "ReopenOrgSupportTicket",
	"GET /v1/orgs/{org}/support/tickets/{ticket}/satisfaction":  "GetOrgSupportSatisfaction",
	"POST /v1/orgs/{org}/support/tickets/{ticket}/satisfaction": "SetOrgSupportSatisfaction",

	"POST /v1/orgs/{organization}/projects":                             "ApplyOrgProjectPlan",
	"DELETE /v1/orgs/{organization}/projects/{slug}/exclusions/{slug2}": "DeleteOrgProjectDeploymentScopeExclusion",

	// Compose --local-images staged uploads (ADR-20261130140000): literal
	// hyphen. One client method serves both forms; projectRoute adds the
	// organization when the context names one.
	"POST /v1/projects/_image-uploads":                       "StartProjectImageUpload",
	"GET /v1/projects/_image-uploads":                        "GetProjectImageUpload",
	"PATCH /v1/projects/_image-uploads":                      "AppendProjectImageUpload",
	"DELETE /v1/projects/_image-uploads":                     "CancelProjectImageUpload",
	"POST /v1/orgs/{organization}/projects/_image-uploads":   "StartProjectImageUpload",
	"GET /v1/orgs/{organization}/projects/_image-uploads":    "GetProjectImageUpload",
	"PATCH /v1/orgs/{organization}/projects/_image-uploads":  "AppendProjectImageUpload",
	"DELETE /v1/orgs/{organization}/projects/_image-uploads": "CancelProjectImageUpload",

	// Reviewed organization billing, project and PostgreSQL routes (ADRs 1348–1350).
	"GET /v1/orgs/{slug}/billing/status":                                                                                  "GetOrgBillingStatus",
	"GET /v1/orgs/{slug}/usage":                                                                                           "GetOrgUsage",
	"GET /v1/orgs/{slug}/invoices":                                                                                        "ListOrgInvoices",
	"GET /v1/orgs/{slug}/billing/portal":                                                                                  "GetOrgBillingPortal",
	"PATCH /v1/orgs/{slug}/plan":                                                                                          "ChangeOrgPlan",
	"GET /v1/orgs/{slug}/overage-cap":                                                                                     "GetOrgOverageCap", // ADR-20261030093512
	"POST /v1/orgs/{slug}/overage-cap":                                                                                    "SetOrgOverageCap",
	"GET /v1/orgs/{slug}/egress-overage":                                                                                  "GetOrgEgressOverage", // ADR-20261104204500
	"PUT /v1/orgs/{slug}/egress-overage":                                                                                  "SetOrgEgressOverage",
	"PUT /v1/orgs/{slug}/billing/email":                                                                                   "SetOrgBillingEmail",   // ADR-20261103131742
	"GET /v1/orgs/{slug}/billing/costs":                                                                                   "GetOrgFinancialCosts", // ADR-20261031211500
	"POST /v1/orgs/{slug}/billing/budgets/preview":                                                                        "PreviewOrgFinancialBudget",
	"GET /v1/orgs/{slug}/billing/budgets":                                                                                 "ListOrgFinancialBudgets",
	"POST /v1/orgs/{slug}/billing/budgets":                                                                                "CreateOrgFinancialBudget",
	"GET /v1/orgs/{slug}/billing/budgets/{id}":                                                                            "GetOrgFinancialBudget",
	"PUT /v1/orgs/{slug}/billing/budgets/{id}":                                                                            "UpdateOrgFinancialBudget",
	"DELETE /v1/orgs/{slug}/billing/budgets/{id}":                                                                         "DeleteOrgFinancialBudget",
	"GET /v1/orgs/{slug}/billing/budgets/{id}/revisions":                                                                  "ListOrgFinancialBudgetRevisions",
	"GET /v1/orgs/{organization}/github/installations":                                                                    "ListOrgGitHubInstallations",
	"GET /v1/orgs/{organization}/projects":                                                                                "ListOrgProjects",
	"GET /v1/orgs/{organization}/projects/{slug}":                                                                         "GetOrgProject",
	"PATCH /v1/orgs/{organization}/projects/{slug}":                                                                       "UpdateOrgProject",
	"DELETE /v1/orgs/{organization}/projects/{slug}":                                                                      "DeleteOrgProject",
	"GET /v1/orgs/{organization}/projects/{slug}/environments":                                                            "ListOrgProjectEnvironments",
	"POST /v1/orgs/{organization}/projects/{slug}/environments":                                                           "CreateOrgProjectEnvironment",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}":                                              "GetOrgProjectEnvironment",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes":                                      "ListOrgEnvironmentChanges",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}":                                 "GetOrgEnvironmentChange",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/approve":                        "ApproveOrgEnvironmentChange",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/reject":                         "RejectOrgEnvironmentChange",
	"GET /v1/projects/{slug}/environments/{environment}/changes":                                                          "ListEnvironmentChanges",
	"GET /v1/projects/{slug}/environments/{environment}/changes/{id}":                                                     "GetEnvironmentChange",
	"POST /v1/projects/{slug}/environments/{environment}/changes/{id}/approve":                                            "ApproveEnvironmentChange",
	"POST /v1/projects/{slug}/environments/{environment}/changes/{id}/reject":                                             "RejectEnvironmentChange",
	"PATCH /v1/orgs/{organization}/projects/{slug}/environments/{environment}":                                            "UpdateOrgProjectEnvironment",
	"DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}":                                           "DeleteOrgProjectEnvironment",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/releases":                                     "GetOrgProjectEnvironmentReleases",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets":                                 "ListOrgProjectReleaseSets",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets":                                "PublishOrgProjectReleaseSet",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/active":                          "GetActiveOrgProjectReleaseSet",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/{release}":                       "GetOrgProjectReleaseSet",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/activations":                     "ListOrgProjectReleaseActivations",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/activations/{activation}":        "GetOrgProjectReleaseActivationDiff",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/state":                                        "GetOrgProjectEnvironmentState",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/diff":                                         "GetOrgProjectEnvironmentDiff",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config":                                       "GetOrgProjectEnvironmentConfig",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config":                                       "UpdateOrgProjectEnvironmentConfig",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config/diff":                                  "GetOrgProjectEnvironmentConfigDiff",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config/versions":                              "ListOrgProjectEnvironmentConfigVersions",
	"GET /v1/projects/{slug}/environments/{environment}/config/versions":                                                  "ListProjectEnvironmentConfigVersions", // ADR-20261128195037 §1.6
	"GET /v1/projects/{slug}/environments/{environment}/secrets":                                                          "ListProjectEnvironmentSecrets",
	"PUT /v1/projects/{slug}/environments/{environment}/secrets/{key}":                                                    "SetProjectEnvironmentSecret",
	"POST /v1/projects/{slug}/environments/{environment}/secrets/{key}/rotate":                                            "RotateProjectEnvironmentSecret",
	"DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}":                                                 "DeleteProjectEnvironmentSecret",
	"DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}/versions":                                        "PurgeProjectEnvironmentSecretHistory",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview":                            "GetOrgProjectEnvironmentPromotionPreview",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/approvals/{approval}":                         "GetOrgProjectEnvironmentApprovalStatus",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}":                       "GetOrgProjectEnvironmentPromotionStatus",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions":                                   "ListOrgProjectEnvironmentPromotions",
	"GET /v1/orgs/{organization}/projects/{slug}/delete-preview":                                                          "PreviewDeleteOrgProject",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/routes":                  "UpdateOrgProjectEnvironmentRoutes",
	"POST /v1/orgs/{organization}/projects/scan":                                                                          "ScanOrgProject",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-check":                                 "GetOrgProjectEnvironmentBackupCheck",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-schedule-preview":                      "PreviewProjectEnvironmentBackupSchedule",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture":                       "GetOrgPostgresPromotionQueryCapturePolicy",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture/preview":               "PreviewOrgPostgresPromotionQueryAlert",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture":                       "SetOrgPostgresPromotionQueryCapturePolicy",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-impact":                                                  "PreviewProjectBackupScheduleImpact",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-recommendations":                                         "RecommendProjectBackupSchedule",
	"POST /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/plan":                                           "PlanProjectBackupScheduleChange",
	"POST /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/apply":                                "ApplyProjectBackupScheduleChange",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/first-run":                             "GetProjectBackupScheduleFirstRun",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview":                      "PreviewProjectBackupScheduleRecovery",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-status":                       "GetProjectBackupScheduleRecoveryStatus",
	"POST /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery/{operation_id}":              "StartProjectBackupScheduleRecovery",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes":                                                 "ListProjectBackupScheduleHistory",
	"GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-issues":                                                  "ListProjectBackupScheduleIssues",
	"GET /v1/orgs/{organization}/projects/environments/backup-alerts":                                                     "ListProjectEnvironmentBackupAlerts",
	"GET /v1/orgs/{organization}/projects/environments/backup-coverage":                                                   "ListProjectEnvironmentBackupCoverage",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-timeline":     "GetOrgPostgresPromotionTimeline",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-verification": "GetOrgPostgresPromotionVerification",
	// Client.WithProjectOrganization sends these personal methods to the
	// company forms.
	"POST /v1/orgs/{organization}/projects/scan/source-ref":                                                            "ScanProjectSourceRef",
	"POST /v1/orgs/{organization}/projects/apply-plan":                                                                 "ApplyCachedProjectPlan",
	"POST /v1/orgs/{organization}/projects/create":                                                                     "CreateProject",
	"POST /v1/orgs/{organization}/projects/safe-deploy":                                                                "ApplyProjectPlan",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/qualifications":                           "CreateOrgProjectEnvironmentQualification",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promote":                                  "PromoteOrgProjectEnvironment",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback":          "RollbackOrgProjectEnvironmentPromotion",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/resume":            "ResumeOrgProjectEnvironmentPromotion",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/abort":             "ControlOrgProjectEnvironmentPromotion",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/recover":           "ControlOrgProjectEnvironmentPromotion",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/recover-migration": "RecoverOrgProjectEnvironmentPromotionMigration",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview":                        "PreviewOrgProjectEnvironmentPromotionSecrets",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/policies":             "UpdateOrgProjectEnvironmentPolicies",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/approvals":                                "ApproveOrgProjectEnvironment",
	"POST /v1/orgs/{organization}/projects/{slug}/scan":                                                                "ScanOrgProjectDeployment",
	"POST /v1/orgs/{organization}/projects/{slug}/deploy":                                                              "DeployOrgProject",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings":       "GetOrgProjectEnvironmentQueueBindings",
	"PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings":       "ReplaceOrgProjectEnvironmentQueueBindings",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/send":                                                             "SendOrgQueueMessage",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/send-batch":                                                       "SendOrgQueueMessageBatch",
	"GET /v1/orgs/{organization}/apps/{slug}/queue-bindings":                                                           "ListOrgQueueBindings",
	"POST /v1/orgs/{organization}/apps/{slug}/queue-bindings":                                                          "CreateOrgQueueBinding",
	"GET /v1/orgs/{organization}/apps/{slug}/queue-bindings/{id}":                                                      "GetOrgQueueBinding",
	"PATCH /v1/orgs/{organization}/apps/{slug}/queue-bindings/{id}":                                                    "UpdateOrgQueueBinding",
	"DELETE /v1/orgs/{organization}/apps/{slug}/queue-bindings/{id}":                                                   "DeleteOrgQueueBinding",
	"GET /v1/orgs/{organization}/apps/{slug}/queue-bindings/{id}/status":                                               "GetOrgQueueBindingStatus",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/receive":                                                          "ReceiveOrgQueueResult",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/{id}/ack":                                                         "AckOrgQueueRow",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/{queue}/leases":                                                   "LeaseOrgQueueMessages",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/{queue}/leases:ack":                                               "AckOrgQueueLeases",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/{queue}/leases:nack":                                              "NackOrgQueueLeases",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/{queue}/leases:extend":                                            "ExtendOrgQueueLeases",
	"GET /v1/orgs/{organization}/apps/{slug}/queues/state":                                                             "GetOrgQueueState",
	"GET /v1/orgs/{organization}/apps/{slug}/queues/peek":                                                              "PeekOrgQueue",
	"GET /v1/orgs/{organization}/apps/{slug}/queues/dead_letter":                                                       "ListOrgQueueDeadLetters",
	"POST /v1/orgs/{organization}/apps/{slug}/queues/dead_letter/{id}/replay":                                          "ReplayOrgQueueDeadLetter",
	"GET /v1/orgs/{organization}/queue-usage":                                                                          "GetOrgQueueUsage",
	"GET /v1/orgs/{organization}/postgres/databases":                                                                   "ListOrgManagedPostgresDatabases",
	"POST /v1/orgs/{organization}/postgres/databases":                                                                  "CreateOrgManagedPostgresDatabase",
	"GET /v1/orgs/{organization}/postgres/capabilities":                                                                "GetOrgManagedPostgresCapabilities",
	"GET /v1/orgs/{organization}/postgres/databases/{id}":                                                              "GetOrgManagedPostgresDatabase",
	"DELETE /v1/orgs/{organization}/postgres/databases/{id}":                                                           "DeleteOrgManagedPostgresDatabase",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/bindings":                                                     "ListOrgManagedPostgresBindings",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/bindings":                                                    "CreateOrgManagedPostgresBinding",
	"GET /v1/orgs/{organization}/postgres/bindings/{id}":                                                               "GetOrgManagedPostgresBinding",
	"DELETE /v1/orgs/{organization}/postgres/bindings/{id}":                                                            "DeleteOrgManagedPostgresBinding",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/resizes/{resize_id}":                                          "GetOrgManagedPostgresResize",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/compute-policy-changes/{change_id}":                           "GetOrgManagedPostgresComputePolicyChange",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/recovery-region":                                              "SetOrgManagedPostgresRecoveryRegion",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/restore":                                                     "RestoreOrgManagedPostgresDatabase",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/masked-branches":                                             "CreateOrgManagedPostgresMaskedBranch",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/migration-check":                                             "CheckOrgManagedPostgresMigration",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/migration":                                                   "StartOrgManagedPostgresMigration",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/migration/stop":                                              "StopOrgManagedPostgresMigration",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/migration/prepare":                                           "PrepareOrgManagedPostgresMigration",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/migration/verify":                                            "VerifyOrgManagedPostgresMigration",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/migration":                                                    "GetOrgManagedPostgresMigration",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/extensions":                                                   "ListManagedPostgresExtensions",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/extensions/{extension}":                                       "EnableManagedPostgresExtension",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/backup-schedule":                                              "GetManagedPostgresBackupSchedule",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/backup-schedule":                                              "SetManagedPostgresBackupSchedule",
	"DELETE /v1/orgs/{organization}/postgres/databases/{id}/backup-schedule":                                           "DeleteManagedPostgresBackupSchedule",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/exports":                                                     "StartManagedPostgresExport",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/exports/{export_id}":                                          "GetManagedPostgresExport",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/exports/{export_id}/download":                                 "DownloadManagedPostgresExport",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/imports/check":                                               "CheckOrgManagedPostgresImport",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/imports":                                                     "StartOrgManagedPostgresImport",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/imports/{operation_id}/archive":                              "UploadManagedPostgresArchive",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/imports/{operation_id}":                                       "GetOrgManagedPostgresImport",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/sessions":                                                     "ListOrgManagedPostgresSessions",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/cancel-query":                                                "CancelOrgManagedPostgresQuery",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/tasks":                                                       "CreateOrgPostgresDatabaseTask", // ADR-20261204214006
	"GET /v1/orgs/{organization}/postgres/databases/{id}/tasks/{task_id}":                                              "GetOrgPostgresDatabaseTask",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/autovacuum":                                                   "GetOrgManagedPostgresAutovacuum",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/autovacuum":                                                   "SetOrgManagedPostgresAutovacuum",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/errors":                                                       "GetManagedPostgresErrorHistory",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/errors":                                                       "SetManagedPostgresErrorHistory",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/query-insights":                                               "GetOrgManagedPostgresQueryInsights",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/query-insights":                                               "SetOrgManagedPostgresQueryInsights",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/schema":                                                       "GetOrgManagedPostgresSchema",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/diagnostics":                                                  "GetOrgManagedPostgresDiagnostics",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/tables":                                                       "GetOrgManagedPostgresTableHealth",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/restore-drills":                                              "StartOrgManagedPostgresRestoreDrill",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/upgrade-rehearsals":                                          "StartOrgManagedPostgresUpgradeRehearsal",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drills/{drill_id}":                                    "GetOrgManagedPostgresRestoreDrill",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/upgrade-rehearsals/{rehearsal_id}":                            "GetOrgManagedPostgresUpgradeRehearsal",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-check":                                                "CheckOrgManagedPostgresRestore",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/undelete":                                                    "UndeleteOrgManagedPostgresDatabase",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/resize":                                                      "ResizeOrgManagedPostgresDatabase",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/compute-policy":                                              "ChangeOrgManagedPostgresComputePolicy",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/suspend-timeout":                                              "SetOrgManagedPostgresSuspendTimeout",
	"GET /v1/orgs/{organization}/postgres/bindings/{id}/timeouts":                                                      "GetOrgManagedPostgresBindingTimeouts",
	"PUT /v1/orgs/{organization}/postgres/bindings/{id}/timeouts":                                                      "SetOrgManagedPostgresBindingTimeouts",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/wake-with-app":                                                "SetOrgManagedPostgresWakeWithApp",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/activity":                                                     "GetOrgManagedPostgresActivity",
	"POST /v1/orgs/{organization}/postgres/bindings/{id}/rotate":                                                       "RotateOrgManagedPostgresBinding",
	"GET /v1/orgs/{organization}/postgres/usage":                                                                       "GetOrgManagedPostgresUsage",

	// Organization object storage (ADR-202610171907).
	"GET /v1/orgs/{organization}/apps/{slug}/buckets":                                              "ListOrgObjectBuckets",
	"POST /v1/orgs/{organization}/apps/{slug}/buckets":                                             "CreateOrgObjectBucket",
	"DELETE /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}":                                  "DeleteOrgObjectBucket",
	"GET /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/upload-capacity":                     "GetOrgObjectBucketUploadCapacity",
	"GET /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/access-grants":                       "ListOrgObjectBucketAccessGrants",
	"PUT /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/access-grants/{key}":                 "SetOrgObjectBucketAccessGrant",
	"DELETE /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/access-grants/{key}":              "DeleteOrgObjectBucketAccessGrant",
	"GET /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/s3-credentials":                      "ListOrgObjectS3Credentials",
	"POST /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/s3-credentials":                     "CreateOrgObjectS3Credential",
	"DELETE /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}":      "RevokeOrgObjectS3Credential",
	"GET /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/compute-bindings":                    "ListOrgObjectStorageComputeBindings",
	"POST /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/compute-bindings":                   "CreateOrgObjectStorageComputeBinding",
	"DELETE /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}":       "DeleteOrgObjectStorageComputeBinding",
	"POST /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/rotate":  "RotateOrgObjectStorageComputeBinding",
	"POST /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/keyless": "ConvertOrgObjectStorageComputeBindingToKeyless",
	"GET /v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/objects":                             "ListOrgBucketObjects",
	"GET /v1/orgs/{organization}/object-storage-usage":                                             "GetOrgObjectStorageUsage",

	"PUT /v1/orgs/{slug}/application-standard-enrollments/{app}/local-intent":                   "SetApplicationStandardLocalIntent",
	"POST /v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions":                    "ApproveApplicationStandardException",
	"POST /v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions/{exception}/revoke": "RevokeApplicationStandardException",
	// ADR-435: these hyphenated routes use the existing typed client names.
	"POST /v1/orgs/{slug}/application-standard-reviews/{review}/approve":      "ApproveApplicationStandardReview",
	"POST /v1/orgs/{slug}/application-standard-operations/{operation}/pause":  "PauseApplicationStandardOperation",
	"POST /v1/orgs/{slug}/application-standard-operations/{operation}/resume": "ResumeApplicationStandardOperation",
	"POST /v1/orgs/{slug}/application-standard-operations/{operation}/abort":  "AbortApplicationStandardOperation",

	"GET /v1/orgs/{slug}/application-standard-assignments":              "ListApplicationStandardAssignments",
	"GET /v1/orgs/{slug}/application-standard-assignments/{assignment}": "GetApplicationStandardAssignment",

	"POST /v1/orgs/{slug}/application-standard-reviews":                              "PreviewApplicationStandardAssignment",
	"GET /v1/orgs/{slug}/application-standard-reviews/{review}":                      "GetApplicationStandardReview",
	"GET /v1/orgs/{slug}/application-standard-operations/{operation}":                "GetApplicationStandardOperation",
	"GET /v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions":          "ListApplicationStandardExceptions",
	"GET /v1/orgs/{slug}/application-standard-enrollments/{app}":                     "GetApplicationStandardEnrollment",
	"GET /v1/orgs/{slug}/application-standards":                                      "ListApplicationStandards",
	"GET /v1/orgs/{slug}/application-standards/{standard}":                           "GetApplicationStandardVersion",
	"POST /v1/orgs/{slug}/application-standards/{standard}/versions":                 "PublishApplicationStandardVersion",
	"GET /v1/orgs/{slug}/application-standard-log-destinations":                      "ListApplicationStandardLogDestinations",
	"POST /v1/orgs/{slug}/application-standard-log-destinations":                     "CreateApplicationStandardLogDestination",
	"GET /v1/orgs/{slug}/application-standard-log-destinations/{resource}":           "GetApplicationStandardLogDestination",
	"GET /v1/orgs/{slug}/application-standard-publishers":                            "ListApplicationStandardPublishers",
	"POST /v1/orgs/{slug}/application-standard-publishers":                           "CreateApplicationStandardPublisher",
	"GET /v1/orgs/{slug}/application-standard-publishers/{resource}":                 "GetApplicationStandardPublisher",
	"GET /v1/apps/{slug}/release-review":                                             "GetAppReleaseReview",
	"GET /v1/apps/{slug}/resource-inventory":                                         "GetAppResourceInventory",
	"GET /v1/apps/{slug}/operation-preview":                                          "GetAppOperationPreview",
	"GET /v1/apps/{slug}/costs":                                                      "GetAppCosts",
	"GET /v1/apps/{slug}/scaling":                                                    "GetAppScaling",
	"POST /v1/apps/{slug}/scaling":                                                   "ApplyAppScaling",
	"GET /v1/apps/{slug}/scaling/requests/{request_id}":                              "GetAppScalingReceipt",
	"POST /v1/apps/{slug}/env/batch":                                                 "ApplyEnvBatch",
	"GET /v1/apps/{slug}/env/batch/requests/{request_id}":                            "GetEnvBatchReceipt",
	"GET /v1/apps/{slug}/config/rollback/requests/{request_id}":                      "GetConfigRollbackReceipt",
	"GET /v1/apps/{slug}/rollouts/{id}/observation":                                  "GetWorkerRolloutObservation",
	"GET /v1/apps/{slug}/route-budgets":                                              "GetEnvironmentRouteBudgets",
	"GET /v1/apps/{slug}/route-budgets/receipts/{request_id}":                        "GetEnvironmentRouteBudgetReceipt",
	"PUT /v1/apps/{slug}/route-budgets":                                              "SetEnvironmentRouteBudgets",
	"POST /v1/apps/{slug}/source-review":                                             "ReviewSourceRef",
	"POST /v1/projects/{slug}/environments/{environment}/approval-requests":          "RequestBrowserPromotionApproval",
	"POST /v1/projects/{slug}/environments/{environment}/approval-requests/exchange": "ExchangeBrowserPromotionApproval",
	"POST /v1/apps/{slug}/secret-requests":                                           "RequestSecretEntry",
	"POST /v1/apps/{slug}/secret-requests/status":                                    "GetSecretEntryStatus",
	// MCP readiness clients use explicit domain names rather than path-derived names.
	"GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty-acknowledgements":        "GetMCPReadinessPagerDutyAcknowledgements",
	"PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty-acknowledgements":        "SetMCPReadinessPagerDutyAcknowledgements",
	"GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty-acknowledgements/events": "ListMCPReadinessPagerDutyAcknowledgementEvents",
	"GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty":                         "GetMCPReadinessPagerDuty",
	"PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty":                         "SetMCPReadinessPagerDuty",
	"GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-reminder-defaults":                 "GetMCPReadinessReminderDefaults",
	"PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-reminder-defaults":                 "SetMCPReadinessReminderDefaults",
	"GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-fallback":                          "GetMCPReadinessFallback",
	"PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-fallback":                          "SetMCPReadinessFallback",
	"GET /v1/apps/{slug}/mcp-readiness-attention":                                     "ListMCPReadinessAttention",
	"GET /v1/apps/{slug}/mcp-readiness-incidents":                                     "ListMCPReadinessIncidents",
	"GET /v1/apps/{slug}/mcp-readiness-incidents/{id}/attention-actions":              "ListMCPReadinessAttentionHistory",
	"GET /v1/apps/{slug}/mcp-readiness-maintenance":                                   "ListMCPReadinessMaintenance",
	"GET /v1/apps/{slug}/mcp-readiness-notifications":                                 "ListMCPReadinessNotificationQueues",
	"GET /v1/apps/{slug}/mcp-readiness-policy":                                        "GetMCPReadinessPolicy",
	"GET /v1/apps/{slug}/mcp-readiness-policy/diff":                                   "DiffMCPReadinessPolicy",
	"GET /v1/apps/{slug}/mcp-readiness-policy/history":                                "ListMCPReadinessPolicyHistory",
	"GET /v1/apps/{slug}/mcp-readiness-policy/history/{revision}":                     "GetMCPReadinessPolicyRevision",
	"GET /v1/deployments/{id}/mcp-readiness":                                          "GetMCPReadiness",
	"POST /v1/apps/{slug}/mcp-readiness-incidents/{id}/attention-actions":             "ActMCPReadinessAttention",
	"POST /v1/apps/{slug}/mcp-readiness-maintenance":                                  "CreateMCPReadinessMaintenance",
	"POST /v1/apps/{slug}/mcp-readiness-maintenance/{id}/cancel":                      "CancelMCPReadinessMaintenance",
	"POST /v1/apps/{slug}/mcp-readiness-notifications/actions":                        "ActMCPReadinessNotification",
	"POST /v1/apps/{slug}/mcp-readiness-policy/history/{revision}/restore":            "RestoreMCPReadinessPolicy",
	"POST /v1/deployments/{id}/mcp-readiness":                                         "ProbeMCPReadiness",
	"POST /v1/deployments/{id}/mcp-readiness-overrides":                               "OverrideMCPReadiness",
	"PUT /v1/apps/{slug}/mcp-readiness-policy":                                        "SetMCPReadinessPolicy",

	// BEGIN managed realtime SDK routes
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials":                                                   "ListRealtimePublisherCredentials",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials":                                                  "IssueRealtimePublisherCredential",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials/{credential_id}/rotate":                           "RotateRealtimePublisherCredential",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials/{credential_id}/revoke":                           "RevokeRealtimePublisherCredential",
	"POST /v1/realtime/publishers/endpoints/{endpoint_id}/channels/{channel}/publish":                                   "PublishWithRealtimePublisherCredential",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials":                         "ListRealtimeWorkerCredentials",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials":                        "IssueRealtimeWorkerCredential",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials/{credential_id}/rotate": "RotateRealtimeWorkerCredential",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials/{credential_id}/revoke": "RevokeRealtimeWorkerCredential",
	"GET /v1/realtime/workers/groups/{group_id}":                                                                        "GetRealtimeWorkerGroup",
	"DELETE /v1/realtime/workers/groups/{group_id}":                                                                     "DeleteRealtimeWorkerGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims/batch":                       "ClaimRealtimeConsumerGroupBatch",
	"POST /v1/realtime/workers/groups/{group_id}/claims/batch":                                                          "ClaimRealtimeWorkerGroupBatch",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/pause":                              "PauseRealtimeConsumerGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/resume":                             "ResumeRealtimeConsumerGroup",
	"POST /v1/realtime/workers/groups/{group_id}/pause":                                                                 "PauseRealtimeWorkerGroup",
	"POST /v1/realtime/workers/groups/{group_id}/resume":                                                                "ResumeRealtimeWorkerGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/drain":                              "DrainRealtimeConsumerGroup",
	"POST /v1/realtime/workers/groups/{group_id}/drain":                                                                 "DrainRealtimeWorkerGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims/settle/batch":                "SettleRealtimeConsumerGroupBatch",
	"POST /v1/realtime/workers/groups/{group_id}/claims/settle/batch":                                                   "SettleRealtimeWorkerGroupBatch",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/messages/{sequence}/history":         "GetRealtimeConsumerGroupDeliveryHistory",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/circuit":                             "GetRealtimeConsumerGroupCircuit",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/circuit":                             "ConfigureRealtimeConsumerGroupCircuit",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/priority":                            "GetRealtimeConsumerGroupPriority",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/metrics":                             "GetRealtimeConsumerGroupMetrics",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/heartbeats":                          "GetRealtimeConsumerGroupWorkerHealth",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/heartbeats":                         "HeartbeatRealtimeConsumerGroup",
	"POST /v1/realtime/workers/groups/{group_id}/heartbeats":                                                            "HeartbeatRealtimeWorkerGroup",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claim-rate":                          "GetRealtimeConsumerGroupClaimRate",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claim-rate":                          "ConfigureRealtimeConsumerGroupClaimRate",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/retry-policy":                        "GetRealtimeConsumerGroupRetryPolicy",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/retry-policy":                        "ConfigureRealtimeConsumerGroupRetryPolicy",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letter-retention":               "GetRealtimeConsumerGroupDeadLetterRetention",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letter-retention":               "ConfigureRealtimeConsumerGroupDeadLetterRetention",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/lag-alert":                           "GetRealtimeConsumerGroupLagAlert",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/lag-alert":                           "ConfigureRealtimeConsumerGroupLagAlert",
	"POST /v1/realtime/workers/groups/{group_id}/claims":                                                                "ClaimRealtimeWorkerGroup",
	"POST /v1/realtime/workers/groups/{group_id}/claims/settle":                                                         "SettleRealtimeWorkerGroupClaim",
	"GET /v1/realtime/workers/groups/{group_id}/dead-letters":                                                           "ListRealtimeWorkerGroupDeadLetters",
	"POST /v1/realtime/workers/groups/{group_id}/dead-letters/{sequence}/replay":                                        "ReplayRealtimeWorkerGroupDeadLetter",
	"POST /v1/realtime/workers/groups/{group_id}/resync":                                                                "ResyncRealtimeWorkerGroup",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups":                                             "ListRealtimeConsumerGroups",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups":                                            "CreateRealtimeConsumerGroup",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}":                                     "GetRealtimeConsumerGroup",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}":                                  "DeleteRealtimeConsumerGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims":                             "ClaimRealtimeConsumerGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims/settle":                      "SettleRealtimeConsumerGroupClaim",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters":                        "ListRealtimeConsumerGroupDeadLetters",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/export":                 "ExportRealtimeConsumerGroupDeadLetters",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/preview":               "PreviewRealtimeConsumerGroupDeadLetters",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs":                         "ListRealtimeReplayJobs",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs":                        "CreateRealtimeReplayJob",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs/dry-run":                "CreateRealtimeReplayDryRun",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs/{job}/{action}":         "ControlRealtimeReplayJob",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/replay":                "BulkReplayRealtimeConsumerGroupDeadLetters",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/{sequence}/replay":     "ReplayRealtimeConsumerGroupDeadLetter",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/resync":                             "ResyncRealtimeConsumerGroup",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/acknowledgement":                                    "GetRealtimeChannelAcknowledgement",
	"GET /v1/apps/{slug}/webhooks/{id}/realtime-channel":                                                                "GetRealtimeChannelWebhookFilter",
	"PUT /v1/apps/{slug}/webhooks/{id}/realtime-channel":                                                                "SetRealtimeChannelWebhookFilter",
	"DELETE /v1/apps/{slug}/webhooks/{id}/realtime-channel":                                                             "DeleteRealtimeChannelWebhookFilter",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/tickets":                                                              "IssueRealtimeSubscriptionTicket",
	"GET /v1/usage/realtime":                                                     "GetRealtimeUsage",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/tickets":                     "RevokeRealtimeSubscriptionTickets",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/tickets/{ticket}":            "RevokeRealtimeSubscriptionTicket",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/occupancy":                      "GetManagedRealtimeOccupancy",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/{principal}/access":  "GetManagedRealtimeAccess",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/principals/{principal}/access": "ChangeManagedRealtimeAccess",
	// END managed realtime SDK routes
	"PUT /v1/apps/{slug}/buckets/{bucket}/compute-triggers":  "ReconcileObjectStorageComputeTriggers",
	"GET /v1/apps/{slug}/entities/quotas":                    "InspectDurableEntityTenantQuotas",
	"GET /v1/apps/{slug}/entities/readiness":                 "GetDurableEntityReadiness",
	"GET /v1/apps/{slug}/entities/quota-migration/plan":      "PlanDurableEntityQuotaMigration",
	"GET /v1/apps/{slug}/entities/quota-migration":           "InspectDurableEntityQuotaMigration",
	"POST /v1/apps/{slug}/entities/quota-migration/start":    "StartDurableEntityQuotaMigration",
	"POST /v1/apps/{slug}/entities/quota-migration/step":     "StepDurableEntityQuotaMigration",
	"GET /v1/apps/{slug}/entities/quota-policy":              "InspectDurableEntityQuotaPolicy",
	"POST /v1/apps/{slug}/entities/quota-policy/preview":     "PreviewDurableEntityQuotaPolicy",
	"POST /v1/apps/{slug}/entities/quota-policy/apply":       "ApplyDurableEntityQuotaPolicy",
	"GET /v1/apps/{slug}/entities/registry":                  "ListDurableEntityRegistry",
	"POST /v1/apps/{slug}/entities/registry/enable":          "EnableDurableEntityRegistry",
	"GET /v1/apps/{slug}/entities/registry/cleanup":          "InspectDurableEntityRegistryCleanup",
	"POST /v1/apps/{slug}/entities/registry/cleanup/start":   "StartDurableEntityRegistryCleanup",
	"POST /v1/apps/{slug}/entities/registry/cleanup/step":    "StepDurableEntityRegistryCleanup",
	"GET /v1/apps/{slug}/entities/retirement":                "PreviewDurableEntityRetirement",
	"POST /v1/apps/{slug}/entities/retirement/start":         "StartDurableEntityRetirement",
	"POST /v1/apps/{slug}/entities/retirement/step":          "StepDurableEntityRetirement",
	"POST /v1/apps/{slug}/entities/session-grants":           "MintDurableEntitySessionGrant",
	"DELETE /v1/apps/{slug}/entities/session-grants/{grant}": "RevokeDurableEntitySessionGrant",

	// ADR-751: the change timeline reads as one noun, not "apps slug changes".
	"GET /v1/apps/{slug}/changes": "GetAppChangeTimeline",
	// ADR-20261018083536: hyphenated log-events segment; search reads as a verb.
	"GET /v1/apps/{slug}/log-events":        "SearchAppLogEvents",
	"GET /v1/apps/{slug}/log-events/facets": "GetAppLogEventFacets",

	// ADR-20261018083536 slice D saved log searches.
	"GET /v1/apps/{slug}/log-searches":           "ListAppLogSavedSearches",
	"PUT /v1/apps/{slug}/log-searches/{name}":    "PutAppLogSavedSearch",
	"DELETE /v1/apps/{slug}/log-searches/{name}": "DeleteAppLogSavedSearch",

	// ADR-20261022173833 custom dashboards.
	"GET /v1/dashboards":           "ListDashboards",
	"POST /v1/dashboards":          "CreateDashboard",
	"GET /v1/dashboards/{id}":      "GetDashboard",
	"PUT /v1/dashboards/{id}":      "ReplaceDashboard",
	"DELETE /v1/dashboards/{id}":   "DeleteDashboard",
	"GET /v1/dashboards/{id}/data": "GetDashboardData",

	// ADR-20261022193512 unified incidents.
	"GET /v1/incidents":                   "ListIncidents",
	"GET /v1/incidents/{id}":              "GetIncident",
	"POST /v1/incidents/{id}/acknowledge": "AcknowledgeIncident",
	"POST /v1/incidents/{id}/notes":       "AddIncidentNote",
	// ADR-745: hyphenated custom-metrics segment.
	"GET /v1/apps/{slug}/custom-metrics/{name}/series": "GetCustomMetricSeries",
	// ADR-1131: the hyphenated path segment has no derivable Go identifier.
	"GET /v1/service-map": "GetServiceMap",
	// Profiling routes use domain-specific SDK names and hyphenated segments.
	"GET /v1/apps/{slug}/profiles":                            "GetAppProfiles",
	"POST /v1/apps/{slug}/profiles/compare":                   "CompareAppProfiles",
	"GET /v1/apps/{slug}/profiles/investigations":             "ListProfileInvestigations",
	"POST /v1/apps/{slug}/profiles/investigations":            "CreateProfileInvestigation",
	"GET /v1/apps/{slug}/profiles/investigations/{id}":        "GetProfileInvestigation",
	"PUT /v1/apps/{slug}/profiles/investigations/{id}":        "UpdateProfileInvestigation",
	"DELETE /v1/apps/{slug}/profiles/investigations/{id}":     "DeleteProfileInvestigation",
	"POST /v1/apps/{slug}/profiles/investigations/{id}/check": "CheckProfileRegression",
	"GET /v1/apps/{slug}/profiles/deployment-policy":          "GetProfileDeploymentPolicy",
	"PUT /v1/apps/{slug}/profiles/deployment-policy":          "SaveProfileDeploymentPolicy",
	"GET /v1/apps/{slug}/profiles/deployment-checks":          "ListProfileDeploymentChecks",
	"GET /v1/apps/{slug}/profiles/deployment-checks/{id}":     "GetProfileDeploymentCheck",
	"GET /v1/apps/{slug}/profiles/canary-checks/{deployment}": "ListProfileCanaryChecks",
	"GET /v1/apps/{slug}/profiles/periodic-monitors":          "ListProfilePeriodicMonitors",
	"GET /v1/deployments/{id}/canary/profile-gate":            "GetProfileCanaryGate",
	// ADR-1155: continuous heap profiles and on-demand captures.
	"GET /v1/apps/{slug}/profiles/heap":                "GetAppHeapProfile",
	"POST /v1/apps/{slug}/profiles/captures":           "CreateProfileCapture",
	"GET /v1/apps/{slug}/profiles/captures":            "ListProfileCaptures",
	"GET /v1/apps/{slug}/profiles/captures/{id}":       "GetProfileCapture",
	"DELETE /v1/apps/{slug}/profiles/captures/{id}":    "DeleteProfileCapture",
	"GET /v1/apps/{slug}/profiles/captures/{id}/view":  "GetProfileCaptureView",
	"GET /v1/apps/{slug}/profiles/captures/{id}/diff":  "DiffProfileCaptures",
	"GET /v1/apps/{slug}/profiles/captures/{id}/pprof": "DownloadProfileCapture",
	// ADR-566: financial preview routes use financial-domain client names.
	"GET /v1/billing/costs":                                                    "GetFinancialCosts",
	"GET /v1/billing/forecast":                                                 "GetFinancialForecast",
	"POST /v1/billing/budgets/preview":                                         "PreviewFinancialBudget",
	"GET /v1/billing/budgets":                                                  "ListFinancialBudgets",
	"GET /v1/billing/budgets/{id}":                                             "GetFinancialBudget",
	"POST /v1/billing/budgets":                                                 "CreateFinancialBudget",
	"PUT /v1/billing/budgets/{id}":                                             "UpdateFinancialBudget",
	"DELETE /v1/billing/budgets/{id}":                                          "DeleteFinancialBudget",
	"GET /v1/billing/budgets/{id}/revisions":                                   "ListFinancialBudgetRevisions",
	"GET /v1/billing/budgets/{id}/channels":                                    "GetFinancialBudgetChannels",
	"PUT /v1/billing/budgets/{id}/channels":                                    "SetFinancialBudgetChannels",
	"POST /v1/execution-workflows/{workflow_id}/cancel":                        "CancelExecutionPipeline",
	"POST /v1/execution-workflows":                                             "CreateManagedExecutionWorkflow",
	"GET /v1/execution-workflows/{workflow_id}":                                "GetExecutionWorkflow",
	"GET /v1/executions/capabilities":                                          "GetExecutionCapabilities",
	"POST /v1/executions/{id}/artifact-grants":                                 "CreateExecutionArtifactGrant",
	"DELETE /v1/execution-artifact-grants/{id}":                                "RevokeExecutionArtifactGrant",
	"POST /v1/apps/{slug}/issue-events":                                        "IngestIssueEvent",
	"POST /v1/apps/{slug}/issue-events/otlp/{signal}":                          "IngestIssueOTLP",
	"GET /v1/apps/{slug}/issues/{issue_id}/tracker-links":                      "ListIssueTrackerLinks",
	"POST /v1/apps/{slug}/issues/{issue_id}/tracker-links":                     "PutIssueTrackerLink",
	"DELETE /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}":         "DeleteIssueTrackerLink",
	"GET /v1/apps/{slug}/issue-teams":                                          "ListIssueTeams",
	"GET /v1/apps/{slug}/issue-teams/{team_key}":                               "GetIssueTeam",
	"PUT /v1/apps/{slug}/issue-teams/{team_key}":                               "PutIssueTeam",
	"DELETE /v1/apps/{slug}/issue-teams/{team_key}":                            "DeleteIssueTeam",
	"GET /v1/apps/{slug}/issue-saved-views":                                    "ListIssueSavedViews",
	"GET /v1/apps/{slug}/issue-saved-views/{view_key}":                         "GetIssueSavedView",
	"PUT /v1/apps/{slug}/issue-saved-views/{view_key}":                         "PutIssueSavedView",
	"DELETE /v1/apps/{slug}/issue-saved-views/{view_key}":                      "DeleteIssueSavedView",
	"GET /v1/apps/{slug}/issue-release-comparison":                             "CompareIssueReleases",
	"POST /v1/apps/{slug}/issues/bulk-actions":                                 "BulkActOnIssues",
	"PUT /v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps":        "PublishIssueSourceMaps",
	"GET /v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps":        "GetIssueSourceMaps",
	"DELETE /v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps":     "RetireIssueSourceMaps",
	"GET /v1/apps/{slug}/issues":                                               "ListIssues",
	"DELETE /v1/apps/{slug}/issues/{issue_id}":                                 "DeleteIssue",
	"GET /v1/apps/{slug}/issue-compound-alert-policy":                          "GetIssueCompoundAlertPolicy",
	"PUT /v1/apps/{slug}/issue-compound-alert-policy":                          "SetIssueCompoundAlertPolicy",
	"POST /v1/apps/{slug}/issue-compound-alert-policy/preview":                 "PreviewIssueCompoundAlert",
	"GET /v1/apps/{slug}/issue-lifecycle-alert-policy":                         "GetIssueLifecycleAlertPolicy",
	"PUT /v1/apps/{slug}/issue-lifecycle-alert-policy":                         "SetIssueLifecycleAlertPolicy",
	"POST /v1/apps/{slug}/issue-lifecycle-alert-policy/preview":                "PreviewIssueLifecycleAlert",
	"GET /v1/apps/{slug}/issue-frequency-alert-policy":                         "GetIssueFrequencyAlertPolicy",
	"PUT /v1/apps/{slug}/issue-frequency-alert-policy":                         "SetIssueFrequencyAlertPolicy",
	"GET /v1/apps/{slug}/issue-impact-alert-policy":                            "GetIssueImpactAlertPolicy",
	"PUT /v1/apps/{slug}/issue-impact-alert-policy":                            "SetIssueImpactAlertPolicy",
	"GET /v1/apps/{slug}/issue-ownership-rules":                                "GetIssueOwnershipRules",
	"PUT /v1/apps/{slug}/issue-ownership-rules":                                "SetIssueOwnershipRules",
	"POST /v1/apps/{slug}/issues/{issue_id}/split-preview":                     "PreviewIssueSplit",
	"POST /v1/apps/{slug}/issues/{issue_id}/split-rules":                       "CreateIssueSplitRule",
	"PATCH /v1/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}":            "UpdateIssueSplitRule",
	"POST /v1/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}/undo":        "UndoIssueSplitRule",
	"GET /v1/apps/{slug}/issues/{issue_id}":                                    "GetIssue",
	"POST /v1/apps/{slug}/issues/{issue_id}/actions":                           "ActOnIssue",
	"POST /v1/apps/{slug}/issue-ingest-tokens":                                 "CreateIssueIngestToken",
	"GET /v1/apps/{slug}/issue-ingest-tokens":                                  "ListIssueIngestTokens",
	"DELETE /v1/apps/{slug}/issue-ingest-tokens/{token_id}":                    "RevokeIssueIngestToken",
	"POST /v1/apps/{slug}/issue-browser-keys":                                  "CreateIssueBrowserKey",
	"GET /v1/apps/{slug}/issue-browser-keys":                                   "ListIssueBrowserKeys",
	"DELETE /v1/apps/{slug}/issue-browser-keys/{key_id}":                       "RevokeIssueBrowserKey",
	"GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}":                    "GetRuntimeConfigRestartStatus",
	"GET /v1/projects/{slug}/environments/{environment}/gitops":                "GetEnvironmentGitOps",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/source":        "CreateEnvironmentGitSource",
	"PATCH /v1/projects/{slug}/environments/{environment}/gitops/source":       "UpdateEnvironmentGitSource",
	"DELETE /v1/projects/{slug}/environments/{environment}/gitops/source":      "DetachEnvironmentGitSource",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/source/rebind": "RebindEnvironmentGitSource",
	"PUT /v1/environment-field-ownership":                                      "ClaimEnvironmentFieldOwnership",
	"DELETE /v1/environment-field-ownership":                                   "ReleaseEnvironmentFieldOwnership",

	"POST /v1/projects/{slug}/environments/{environment}/gitops/revisions/preview": "PreviewEnvironmentGitRevision",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/plan":              "PreviewEnvironmentGitPlan",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/promotion-plan":    "PreviewEnvironmentGitPromotion",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/rollback-plan":     "PreviewEnvironmentGitRollback",
	"GET /v1/projects/{slug}/environments/{environment}/gitops/releases":           "ListEnvironmentGitReleases",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/revisions/approve": "ApproveEnvironmentGitRevision",
	"GET /v1/projects/{slug}/environments/{environment}/gitops/adoption-preview":   "PreviewEnvironmentGitOpsAdoption",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/adopt":             "AdoptEnvironmentGitOps",
	"POST /v1/projects/{slug}/environments/{environment}/gitops/overrides":         "CreateEnvironmentGitOpsOverride",
	"DELETE /v1/projects/{slug}/environments/{environment}/gitops/overrides":       "RemoveEnvironmentGitOpsOverride",

	"GET /v1/dev/bridges":                                                          "ListDevBridges",
	"GET /v1/dev/bridges/{id}/activity":                                            "GetDevBridgeActivity",
	"POST /v1/dev/bridges":                                                         "CreateDevBridge",
	"GET /v1/dev/bridges/{id}":                                                     "GetDevBridge",
	"DELETE /v1/dev/bridges/{id}":                                                  "RevokeDevBridge",
	"POST /v1/dev/bridges/{id}/webhook-replays":                                    "ReplayDevBridgeWebhook",
	"GET /v1/dev/bridges/{id}/webhook-replays/{replay}":                            "GetDevBridgeWebhookReplay",
	"GET /v1/projects/{slug}/environments/{environment}/flags":                     "ProjectFlags",
	"PUT /v1/projects/{slug}/environments/{environment}/flags":                     "PublishProjectFlags",
	"GET /v1/projects/{slug}/environments/{environment}/flags/versions":            "ProjectFlagVersions",
	"GET /v1/projects/{slug}/environments/{environment}/flags/lifecycle":           "ProjectFlagLifecycle",
	"GET /v1/projects/{slug}/environments/{environment}/experiments":               "ListProjectFlagExperiments",
	"POST /v1/projects/{slug}/environments/{environment}/experiments":              "CreateProjectFlagExperiment",
	"GET /v1/projects/{slug}/environments/{environment}/experiments/{key}":         "GetProjectFlagExperiment",
	"DELETE /v1/projects/{slug}/environments/{environment}/experiments/{key}":      "DeleteProjectFlagExperiment",
	"POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/start":  "StartProjectFlagExperiment",
	"POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/stop":   "StopProjectFlagExperiment",
	"POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/ship":   "ShipProjectFlagExperiment",
	"GET /v1/projects/{slug}/environments/{environment}/experiments/{key}/results": "ProjectFlagExperimentResults",
	// ADR 20261119173702 §2: literal-hyphen paths follow their operationIds.
	"GET /v1/projects/{slug}/environments/{environment}/experiment-layers":          "ListProjectFlagExperimentLayers",
	"POST /v1/projects/{slug}/environments/{environment}/experiment-layers":         "CreateProjectFlagExperimentLayer",
	"DELETE /v1/projects/{slug}/environments/{environment}/experiment-layers/{key}": "DeleteProjectFlagExperimentLayer",
	"GET /v1/projects/{slug}/environments/{environment}/experiment-holdout":         "GetProjectFlagExperimentHoldout",
	"PUT /v1/projects/{slug}/environments/{environment}/experiment-holdout":         "SetProjectFlagExperimentHoldout",
	"GET /v1/projects/{slug}/environments/{environment}/experiment-holdout/report":  "GetProjectFlagExperimentHoldoutReport",
	"GET /v1/projects/{slug}/environments/{environment}/insights/events":            "ProjectInsightEvents",
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel":           "ProjectInsightFunnel",
	"POST /v1/projects/{slug}/environments/{environment}/insights/retention":        "ProjectInsightRetention",
	"GET /v1/projects/{slug}/environments/{environment}/insights/requests":          "ProjectInsightRequests",
	// Event sources and export (ADR 20261205221000).
	"POST /v1/projects/{slug}/environments/{environment}/insights/event-names":                  "RegisterProjectInsightEventNames",
	"GET /v1/projects/{slug}/environments/{environment}/insights/keys":                          "ListProjectAnalyticsIngestKeys",
	"POST /v1/projects/{slug}/environments/{environment}/insights/keys":                         "CreateProjectAnalyticsIngestKey",
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/keys/{id}":                  "RevokeProjectAnalyticsIngestKey",
	"GET /v1/projects/{slug}/environments/{environment}/insights/settings":                      "GetProjectAnalyticsSettings",
	"PATCH /v1/projects/{slug}/environments/{environment}/insights/settings":                    "UpdateProjectAnalyticsSettings",
	"GET /v1/projects/{slug}/environments/{environment}/insights/export":                        "ExportProjectAnalyticsEvents",
	"GET /v1/projects/{slug}/environments/{environment}/insights/export/destinations":           "ListProjectAnalyticsExportDestinations",
	"POST /v1/projects/{slug}/environments/{environment}/insights/export/destinations":          "CreateProjectAnalyticsExportDestination",
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/export/destinations/{name}": "DeleteProjectAnalyticsExportDestination",
	"GET /v1/projects/{slug}/environments/{environment}/cohorts":                                "ListProjectInsightCohorts",
	"POST /v1/projects/{slug}/environments/{environment}/cohorts":                               "CreateProjectInsightCohort",
	"GET /v1/projects/{slug}/environments/{environment}/cohorts/{key}":                          "GetProjectInsightCohort",
	"DELETE /v1/projects/{slug}/environments/{environment}/cohorts/{key}":                       "DeleteProjectInsightCohort",
	"PATCH /v1/projects/{slug}/environments/{environment}/cohorts/{key}":                        "UpdateProjectInsightCohort",
	"POST /v1/projects/{slug}/environments/{environment}/cohorts/{key}/refresh":                 "RefreshProjectInsightCohort",
	// Flag notifications (ADR-20261125085913).
	"GET /v1/projects/{slug}/environments/{environment}/flags/notifications": "ProjectFlagNotifications",
	"PUT /v1/projects/{slug}/environments/{environment}/flags/notifications": "SetProjectFlagNotifications",
	// Saved insights (ADR-20261122190000); PUT is SaveProjectInsight with replace.
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved":               "ListProjectSavedInsights",
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved":              "SaveProjectInsight",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}":         "GetProjectSavedInsight",
	"PUT /v1/projects/{slug}/environments/{environment}/insights/saved/{key}":         "SaveProjectInsight",
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/saved/{key}":      "DeleteProjectSavedInsight",
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/run":     "RunProjectSavedInsight",
	"POST /v1/projects/{slug}/environments/{environment}/flags/rollback":              "RollbackProjectFlags",
	"POST /v1/projects/{slug}/environments/{environment}/automation/resume":           "ResumeEnvironmentAutomation",
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/inspect":         "InspectProjectFlag",
	"GET /v1/projects/{slug}/environments/{environment}/flags/{key}/requests":         "ProjectFlagRequests",
	"GET /v1/projects/{slug}/environments/{environment}/flags/{key}/outcomes":         "ProjectFlagOutcomes",
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/rollout/promote": "PromoteProjectFlagRollout",
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/kill":            "KillProjectFlag",
	"GET /v1/runtime/flags":                 "RuntimeFlags",
	"POST /v1/runtime/flags/events":         "RuntimeFlagEvents",
	"GET /v1/previews":                      "ListPreviews",
	"PUT /v1/previews/{key}":                "JoinPreview",
	"DELETE /v1/previews/{key}":             "LeavePreview",
	"GET /v1/orgs/{slug}/previews":          "ListOrgPreviews",
	"PUT /v1/orgs/{slug}/previews/{key}":    "JoinOrgPreview",
	"DELETE /v1/orgs/{slug}/previews/{key}": "LeaveOrgPreview",

	"GET /v1/apps/{slug}/work-policies":                        "ListAppWorkPolicies",
	"PUT /v1/apps/{slug}/work-policies/{name}":                 "UpsertAppWorkPolicy",
	"DELETE /v1/apps/{slug}/work-policies/{name}":              "DeleteAppWorkPolicy",
	"POST /v1/apps/{slug}/work-policies/{name}/cancel-pending": "CancelPendingAppWork",
	// Exclusive-operation SDK helpers use domain names that differ from the
	// route-derived names, and hyphenated path segments need explicit mapping.
	"GET /v1/account/operation-policies":                                           "ListExclusiveWorkPolicies",
	"PUT /v1/account/operation-policies/{name}":                                    "UpsertExclusiveWorkPolicy",
	"DELETE /v1/account/operation-policies/{name}":                                 "RetireExclusiveWorkPolicy",
	"GET /v1/account/operation-trigger-bindings/{source}/{id}":                     "GetExclusiveTriggerBinding",
	"PUT /v1/account/operation-trigger-bindings/{source}/{id}":                     "UpsertExclusiveTriggerBinding",
	"DELETE /v1/account/operation-trigger-bindings/{source}/{id}":                  "DeleteExclusiveTriggerBinding",
	"PUT /v1/apps/{slug}/deployments/{deployment_id}/operation-definitions/{name}": "PutOperationDefinition",
	"GET /v1/apps/{slug}/operations/{id}/delivery":                                 "GetOperationDelivery",
	"GET /v1/apps/{slug}/operations/{id}/delivery-attempts":                        "GetOperationDeliveryAttempts",
	"POST /v1/apps/{slug}/operations/{id}/delivery-retries":                        "RetryOperationDeliveryWithReceipt",
	"GET /v1/apps/{slug}/deployments/{deployment_id}/operation-doctor":             "GetOperationDoctor",
	"GET /v1/apps/{slug}/deployments/{deployment_id}/operation-definitions":        "ListOperationDefinitions",
	"GET /v1/apps/{slug}/deployments/{deployment_id}/operation-definitions/{name}": "GetOperationDefinition",
	"GET /v1/platform-tenant-self/customer-operations/identity":                    "GetPlatformTenantSelfOperationIdentity",
	// Business workflow observation routes use domain-oriented SDK method names.
	"GET /v1/apps/{slug}/workflow-readiness/timeline":                                        "GetAccountWorkflowCoordinationTimeline",
	"GET /v1/platform-tenant-self/workflow-readiness/timeline":                               "GetPlatformTenantSelfWorkflowCoordinationTimeline",
	"POST /v1/apps/{slug}/workflow-readiness/playbook-progress/{id}/evidence-watch":          "ConfigureAccountWorkflowPlaybookEvidenceWatch",
	"POST /v1/platform-tenant-self/workflow-readiness/playbook-progress/{id}/evidence-watch": "ConfigurePlatformTenantSelfWorkflowPlaybookEvidenceWatch",
	"POST /v1/apps/{slug}/workflow-readiness/playbook-progress/{id}/reviews":                 "ReviewAccountWorkflowPlaybookProgress",
	"POST /v1/platform-tenant-self/workflow-readiness/playbook-progress/{id}/reviews":        "ReviewPlatformTenantSelfWorkflowPlaybookProgress",
	"POST /v1/apps/{slug}/workflow-readiness/playbook-progress":                              "StartAccountWorkflowPlaybookProgress",
	"PATCH /v1/apps/{slug}/workflow-readiness/playbook-progress/{id}":                        "UpdateAccountWorkflowPlaybookProgress",
	"POST /v1/platform-tenant-self/workflow-readiness/playbook-progress":                     "StartPlatformTenantSelfWorkflowPlaybookProgress",
	"PATCH /v1/platform-tenant-self/workflow-readiness/playbook-progress/{id}":               "UpdatePlatformTenantSelfWorkflowPlaybookProgress",
	"GET /v1/apps/{slug}/workflow-readiness/case":                                            "GetAccountWorkflowCase",
	"GET /v1/platform-tenant-self/workflow-readiness/case":                                   "GetPlatformTenantSelfWorkflowCase",
	"GET /v1/apps/{slug}/workflow-readiness/follow-ups":                                      "ListAccountWorkflowReadinessFollowUps",
	"GET /v1/platform-tenant-self/workflow-readiness/follow-ups":                             "ListPlatformTenantSelfWorkflowReadinessFollowUps",

	"POST /v1/apps/{slug}/workflow-readiness/subscriptions":                            "CreateAccountWorkflowReadinessSubscription",
	"GET /v1/apps/{slug}/workflow-readiness/subscriptions":                             "ListAccountWorkflowReadinessSubscriptions",
	"DELETE /v1/apps/{slug}/workflow-readiness/subscriptions/{id}":                     "DeleteAccountWorkflowReadinessSubscription",
	"GET /v1/apps/{slug}/workflow-readiness/subscriptions/{id}/notifications":          "GetAccountWorkflowReadinessInbox",
	"POST /v1/platform-tenant-self/workflow-readiness/subscriptions":                   "CreatePlatformTenantSelfWorkflowReadinessSubscription",
	"GET /v1/platform-tenant-self/workflow-readiness/subscriptions":                    "ListPlatformTenantSelfWorkflowReadinessSubscriptions",
	"DELETE /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}":            "DeletePlatformTenantSelfWorkflowReadinessSubscription",
	"GET /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}/notifications": "GetPlatformTenantSelfWorkflowReadinessInbox",
	"POST /v1/apps/{slug}/workflow-readiness/compare":                                  "CompareAccountWorkflowReadiness",
	"POST /v1/platform-tenant-self/workflow-readiness/compare":                         "ComparePlatformTenantSelfWorkflowReadiness",
	"GET /v1/apps/{slug}/workflow-readiness/queue":                                     "ListAccountWorkflowReadinessQueue",
	"GET /v1/platform-tenant-self/workflow-readiness/queue":                            "ListPlatformTenantSelfWorkflowReadinessQueue",
	"GET /v1/apps/{slug}/workflow-attention":                                           "ListAccountWorkflowAttention",
	"GET /v1/apps/{slug}/workflow-attention/summary":                                   "SummarizeAccountWorkflowAttention",
	"GET /v1/apps/{slug}/workflow-performance/summary":                                 "SummarizeAccountWorkflowPerformance",
	"GET /v1/apps/{slug}/workflow-performance/instances":                               "ListAccountWorkflowPerformanceInstances",
	"GET /v1/platform-tenant-self/workflow-performance/summary":                        "SummarizePlatformTenantSelfWorkflowPerformance",
	"GET /v1/platform-tenant-self/workflow-performance/instances":                      "ListPlatformTenantSelfWorkflowPerformanceInstances",
	"GET /v1/apps/{slug}/workflow-outcomes":                                            "ListAccountWorkflowOutcomes",
	"GET /v1/apps/{slug}/workflow-outcomes/summary":                                    "SummarizeAccountWorkflowOutcomes",
	"POST /v1/apps/{slug}/workflow-readiness":                                          "CheckAccountWorkflowReadiness",
	"POST /v1/apps/{slug}/workflow-actions/preview":                                    "PreviewAccountWorkflowActions",
	"GET /v1/platform-tenant-self/workflow-attention":                                  "ListPlatformTenantSelfWorkflowAttention",
	"GET /v1/platform-tenant-self/workflow-attention/summary":                          "SummarizePlatformTenantSelfWorkflowAttention",
	"GET /v1/platform-tenant-self/workflow-outcomes":                                   "ListPlatformTenantSelfWorkflowOutcomes",
	"GET /v1/platform-tenant-self/workflow-outcomes/summary":                           "SummarizePlatformTenantSelfWorkflowOutcomes",
	"POST /v1/platform-tenant-self/workflow-readiness":                                 "CheckPlatformTenantSelfWorkflowReadiness",
	"POST /v1/platform-tenant-self/workflow-actions/preview":                           "PreviewPlatformTenantSelfWorkflowActions",
	"POST /v1/apps/{slug}/operations/{id}/recover-receipt":                             "RecoverOperationWithReceipt",
	"POST /v1/platform-tenant-self/customer-operations/submissions/lookup":             "LookupPlatformTenantSelfOperationSubmission",
	"GET /v1/apps/{slug}/operation-milestones":                                         "ListAccountBusinessMilestones",
	"GET /v1/apps/{slug}/operations/{id}/milestones":                                   "GetAccountOperationMilestones",
	"GET /v1/platform-tenant-self/customer-operation-milestones":                       "ListPlatformTenantSelfBusinessMilestones",
	"GET /v1/platform-tenant-self/customer-operations/{id}/milestones":                 "GetPlatformTenantSelfOperationMilestones",
	"GET /v1/apps/{slug}/operations":                                                   "ListAccountOperations",
	"GET /v1/apps/{slug}/operations/{id}/events":                                       "GetAccountOperationEvents",
	"GET /v1/apps/{slug}/operations/{id}/executions":                                   "GetOperationExecutions",
	"GET /v1/apps/{slug}/operations/{id}/timeline":                                     "GetOperationTimeline",
	"POST /v1/apps/{slug}/operations/{id}/signals":                                     "SignalOperation",
	"POST /v1/apps/{slug}/operation-signals":                                           "SignalOperationsBySubject",
	"POST /v1/apps/{slug}/operations/{id}/retry-delivery":                              "RetryOperationDelivery",
	"GET /v1/apps/{slug}/operations/{id}/recovery-inspection":                          "InspectOperationRecovery",
	"POST /v1/apps/{slug}/operations/{id}/recovery-preview":                            "PreviewOperationRecovery",
	"POST /v1/apps/{slug}/operations/{id}/recover":                                     "RecoverOperation",
	"GET /v1/platform-tenant-self/customer-operations/{id}/artifacts/{artifact}":       "DownloadPlatformTenantSelfOperationArtifact",
	"GET /v1/apps/{slug}/operations/{id}/artifacts/{artifact}":                         "DownloadOperationArtifact",
	"POST /v1/runtime/operations/{id}/progress":                                        "ReportOperationProgress",
	"GET /v1/runtime/operations/{id}/control":                                          "GetOperationExecutionControl",
	"GET /v1/runtime/job-runs/{run}/tasks/{index}/objects":                             "GetJobPrefixTaskObjects",    // literal hyphen; operationId getJobPrefixTaskObjects (ADR-20261211103408)
	"GET /v1/runtime/job-runs/{run}/tasks/{index}/object-credentials":                  "GetJobPrefixTaskCredential", // operationId getJobPrefixTaskCredential
	"GET /v1/runtime/job-operations/{id}/control":                                      "GetJobOperationExecutionControl",
	"POST /v1/runtime/job-operations/{id}/progress":                                    "ReportJobOperationProgress",
	"POST /v1/runtime/job-operations/{id}/result":                                      "PrepareJobOperationResult",
	"POST /v1/runtime/job-operations/{id}/artifacts":                                   "PrepareJobOperationArtifact",
	"POST /v1/runtime/job-operations/{id}/artifact-receipts":                           "ReuseJobOperationArtifact",
	"POST /v1/runtime/job-operations/{id}/artifact-uploads":                            "UploadJobOperationArtifact",
	"POST /v1/runtime/job-operations/{id}/artifact-upload-receipts":                    "ReuseJobOperationUpload",
	"GET /v1/runtime/workflow-operations/{id}/control":                                 "GetWorkflowOperationExecutionControl",
	"POST /v1/runtime/workflow-operations/{id}/artifact-receipts":                      "ReuseWorkflowOperationArtifact",
	"POST /v1/runtime/workflow-operations/{id}/artifacts":                              "PrepareWorkflowOperationArtifact",
	"POST /v1/runtime/workflow-operations/{id}/artifact-uploads":                       "UploadWorkflowOperationArtifact",
	"POST /v1/runtime/workflow-operations/{id}/artifact-upload-receipts":               "ReuseWorkflowOperationUpload",
	"POST /v1/runtime/operations/{id}/artifacts":                                       "AttachOperationArtifact",
	"POST /v1/runtime/operations/{id}/artifact-uploads":                                "UploadOperationArtifact",
	"POST /v1/runtime/operations/{id}/artifact-upload-receipts":                        "ReuseOperationUpload",
	"POST /v1/runtime/operations/{id}/milestones":                                      "ReportOperationMilestone",
	"POST /v1/runtime/operations/{id}/milestones/validate":                             "ValidateOperationMilestones",
	"POST /v1/runtime/operations/{id}/workflow-states":                                 "ReportOperationWorkflowState",
	"POST /v1/runtime/operations/{id}/workflow-states/validate":                        "ValidateOperationWorkflowStates",
	"GET /v1/apps/{slug}/operations/{id}":                                              "GetOperation",
	"POST /v1/apps/{slug}/operations/{id}/cancel":                                      "CancelOperation",
	"POST /v1/apps/{slug}/operations/{id}/approvals/{step}":                            "DecideOperationApproval",
	"POST /v1/platform-tenant-self/customer-operations":                                "StartPlatformTenantSelfOperation",
	"GET /v1/platform-tenant-self/customer-operations":                                 "ListPlatformTenantSelfOperations",
	"GET /v1/platform-tenant-self/customer-operations/{id}":                            "GetPlatformTenantSelfOperation",
	"GET /v1/platform-tenant-self/customer-operations/{id}/events":                     "GetPlatformTenantSelfOperationEvents",
	"POST /v1/platform-tenant-self/customer-operations/{id}/cancel":                    "CancelPlatformTenantSelfOperation",
	"POST /v1/platform-tenant-self/customer-operations/{id}/approvals/{step}":          "DecidePlatformTenantSelfOperationApproval",
	"POST /v1/platform-tenant-self/customer-operations/{id}/signals":                   "SignalPlatformTenantSelfOperation",
	"POST /v1/platform-tenant-self/customer-operation-signals":                         "SignalPlatformTenantSelfOperationsBySubject",
	"POST /v1/apps/{slug}/operations":                                                  "SubmitExclusiveOperation",
	"POST /v1/account/platform-tenants/{tenant_id}/apps/{slug}/operations":             "SubmitExclusiveOperation",
	"POST /v1/platform-tenant-self/apps/{slug}/operations":                             "SubmitPlatformTenantExclusiveOperation",
	"POST /v1/apps/{slug}/operations/tasks":                                            "SubmitExclusiveAppTaskOperation",
	"POST /v1/jobs/{name}/operations":                                                  "SubmitExclusiveJobOperation",
	"GET /v1/operations/{id}":                                                          "GetExclusiveOperation",
	"POST /v1/operations/{id}/cancel":                                                  "CancelExclusiveOperation",
	"GET /v1/platform-tenant-self/operations/{id}":                                     "GetPlatformTenantExclusiveOperation",
	"POST /v1/platform-tenant-self/operations/{id}/cancel":                             "CancelPlatformTenantExclusiveOperation",
	"GET /v1/triggers/{id}/work-binding":                                               "GetTriggerWorkBinding",
	"PUT /v1/triggers/{id}/work-binding":                                               "PutTriggerWorkBinding",
	"DELETE /v1/triggers/{id}/work-binding":                                            "DeleteTriggerWorkBinding",
	"GET /v1/outbound/integrations":                                                    "ListOutboundIntegrationOffers",
	"POST /v1/outbound/integrations":                                                   "CreateOutboundIntegration",
	"DELETE /v1/outbound/integrations/{integration}":                                   "DeleteOutboundIntegration",
	"PUT /v1/outbound/integrations/{integration}/runs":                                 "SetOutboundIntegrationRunsEnabled",
	"GET /v1/outbound/integrations/{integration}/usage":                                "GetOutboundIntegrationUsage",
	"PUT /v1/outbound/integrations/{integration}/budget":                               "SetOutboundIntegrationDailyBudget",
	"PUT /v1/outbound/integrations/{integration}/request-policy":                       "SetOutboundIntegrationRequestPolicy",
	"GET /v1/apps/{slug}/outbound-bindings":                                            "ListOutboundAppBindings",
	"PUT /v1/apps/{slug}/outbound-bindings/{integration}":                              "BindOutboundIntegration",
	"PATCH /v1/apps/{slug}/outbound-bindings/{integration}":                            "UpdateOutboundBindingPolicy",
	"GET /v1/apps/{slug}/outbound-bindings/{integration}/usage":                        "GetOutboundBindingUsage",
	"PUT /v1/apps/{slug}/outbound-bindings/{integration}/budget":                       "SetOutboundBindingDailyBudget",
	"DELETE /v1/apps/{slug}/outbound-bindings/{integration}":                           "UnbindOutboundIntegration",
	"PUT /v1/outbound/integrations/{integration}/credential":                           "PutOutboundCredential",
	"DELETE /v1/outbound/integrations/{integration}/credential":                        "DeleteOutboundCredential",
	"GET /v1/apps/{slug}/route-monitor":                                                "GetRouteMonitor",
	"PUT /v1/apps/{slug}/route-monitor":                                                "SetRouteMonitor",
	"POST /v1/apps/{slug}/route-monitor/preview":                                       "PreviewRouteMonitor",
	"GET /v1/apps/{slug}/route-monitor/report":                                         "GetRouteMonitorReport",
	"GET /v1/apps/{slug}/route-monitor/incidents":                                      "ListRouteMonitorIncidents",
	"GET /v1/apps/{slug}/route-monitor/regressions/{incident}":                         "GetRouteRegressionEvidence",
	"GET /v1/apps/{slug}/route-monitor/incidents/{incident}":                           "GetRouteMonitorIncident",
	"GET /v1/apps/{slug}/route-health/gate":                                            "GetRouteHealthGate",
	"PUT /v1/apps/{slug}/route-health/gate":                                            "SetRouteHealthGate",
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}":                        "GetRouteHealthReport",
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/impact":                 "GetCanaryImpact",
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/investigation":          "GetRouteHealthInvestigation",
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/history":                "ListRouteHealthHistory",
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/history/{decision_id}":  "GetRouteHealthHistoryEntry",
	"GET /v1/apps/{slug}/route-requirements":                                           "GetSavedRouteRequirements",
	"PUT /v1/apps/{slug}/route-requirements":                                           "SaveRouteRequirements",
	"POST /v1/apps/{slug}/route-requirements/check":                                    "CheckRouteRequirements",
	"GET /v1/apps/{slug}/route-requirements/checks/{deployment}":                       "GetAutomaticRouteCheck",
	"POST /v1/apps/{slug}/route-requirements/checks/{deployment}/refresh":              "RefreshAutomaticRouteCheck",
	"GET /v1/apps/{slug}/route-requirements/checks/{deployment}/history":               "ListRouteCheckHistory",
	"GET /v1/apps/{slug}/route-requirements/checks/{deployment}/history/{check_id}":    "GetRouteCheckHistoryEntry",
	"GET /v1/apps/{slug}/route-lifecycle/history":                                      "ListRouteLifecycleHistory",
	"POST /v1/apps/{slug}/route-lifecycle/approvals":                                   "ApproveRouteLifecycle",
	"GET /v1/apps/{slug}/route-lifecycle/approvals/{approval_id}":                      "GetRouteLifecycleApproval",
	"GET /v1/apps/{slug}/route-removal/policy":                                         "GetRouteRemovalPolicy",
	"PUT /v1/apps/{slug}/route-removal/policy":                                         "SetRouteRemovalPolicy",
	"POST /v1/apps/{slug}/route-removal/approvals":                                     "ApproveRouteRemoval",
	"GET /v1/apps/{slug}/route-removal/check":                                          "CheckRouteRemoval",
	"GET /v1/apps/{slug}/routes/advice":                                                "GetRouteAdvice",
	"GET /v1/apps/{slug}/routes/awake":                                                 "GetRouteAwake",
	"GET /v1/apps/{slug}/routes/insights":                                              "GetRouteInsights",
	"POST /v1/apps/{slug}/routes/insights/{id}/fix":                                    "FixRouteInsight",
	"GET /v1/apps/{slug}/service-wake-ahead":                                           "GetServiceWakeAhead",
	"PUT /v1/apps/{slug}/service-wake-ahead":                                           "SetServiceWakeAhead",
	"GET /v1/apps/{slug}/route-priorities":                                             "GetRoutePriorities",
	"PUT /v1/apps/{slug}/route-priorities":                                             "SetRoutePriorities",
	"DELETE /v1/apps/{slug}/route-priorities":                                          "ResetRoutePriorities",
	"PUT /v1/outbound/integrations/{integration}/ai":                                   "SetOutboundIntegrationAIPolicy",
	"GET /v1/outbound/integrations/{integration}/ai-usage":                             "GetOutboundIntegrationAIUsage",
	"GET /v1/outbound/integrations/{integration}/ai-prices":                            "GetOutboundIntegrationAIPrices",
	"PUT /v1/outbound/integrations/{integration}/ai-prices":                            "SetOutboundIntegrationAIPrices",
	"PUT /v1/apps/{slug}/outbound-bindings/{integration}/ai-budget":                    "SetOutboundBindingAIBudget",
	"GET /v1/outbound/ai-prompts":                                                      "ListOutboundAIPrompts",
	"GET /v1/outbound/ai-prompts/{prompt}":                                             "GetOutboundAIPrompt",
	"DELETE /v1/outbound/ai-prompts/{prompt}":                                          "DeleteOutboundAIPrompt",
	"GET /v1/outbound/ai-prompts/{prompt}/versions":                                    "ListOutboundAIPromptVersions",
	"POST /v1/outbound/ai-prompts/{prompt}/versions":                                   "PushOutboundAIPromptVersion",
	"GET /v1/outbound/ai-prompts/{prompt}/versions/{version}":                          "GetOutboundAIPromptVersion",
	"PUT /v1/outbound/ai-prompts/{prompt}/live":                                        "SetOutboundAIPromptLive",
	"POST /v1/outbound/ai-prompts/{prompt}/rollback":                                   "RollBackOutboundAIPrompt",
	"PUT /v1/outbound/ai-prompts/{prompt}/canary":                                      "SetOutboundAIPromptCanary",
	"POST /v1/outbound/ai-prompts/{prompt}/canary/promote":                             "PromoteOutboundAIPromptCanary",
	"DELETE /v1/outbound/ai-prompts/{prompt}/canary":                                   "DeleteOutboundAIPromptCanary",
	"GET /v1/outbound/ai-prompts/{prompt}/stats":                                       "GetOutboundAIPromptStats",
	"POST /v1/outbound/ai-prompts/{prompt}/evaluations":                                "CreateOutboundAIPromptEvaluation",
	"GET /v1/outbound/ai-prompts/{prompt}/evaluations":                                 "ListOutboundAIPromptEvaluations",
	"GET /v1/outbound/ai-prompt-evaluations/{evaluation}":                              "GetOutboundAIPromptEvaluation",
	// Default-off AI evaluation pilot routes (literal hyphens): verbs follow the operationIds.
	"POST /v1/outbound/ai-routes/{route}/comparisons":                              "CompareOutboundAIModels",
	"POST /v1/outbound/ai-routes/{route}/comparisons/preview":                      "PreviewOutboundAIComparison",
	"GET /v1/outbound/ai-routes/{route}/comparisons/{comparison}":                  "GetOutboundAIComparison",
	"GET /v1/apps/{slug}/ai-development":                                           "GetAIDevelopment",
	"POST /v1/apps/{slug}/ai-development/tokens":                                   "IssueAIDevelopmentToken",
	"DELETE /v1/apps/{slug}/ai-development/tokens/{token}":                         "RevokeAIDevelopmentToken",
	"PUT /v1/apps/{slug}/ai-development/suites":                                    "ApproveAIDevelopmentSuite",
	"POST /v1/apps/{slug}/ai-development/checks":                                   "VerifyAIDevelopmentSuite",
	"GET /v1/apps/{slug}/ai-rollouts":                                              "ListAITaskRollouts",
	"POST /v1/apps/{slug}/ai-rollouts":                                             "LaunchAITaskRollout",
	"POST /v1/apps/{slug}/ai-rollouts/plan":                                        "PlanAITaskRollout",
	"POST /v1/apps/{slug}/ai-rollouts/trials":                                      "PrepareAIAgentTrial",
	"GET /v1/apps/{slug}/ai-rollouts/trials/{trial}":                               "GetAIAgentTrial",
	"POST /v1/apps/{slug}/ai-rollouts/agent-pins":                                  "GetAITaskAgentPins",
	"GET /v1/apps/{slug}/ai-rollouts/{rollout}":                                    "ReviewAITaskRollout",
	"POST /v1/apps/{slug}/ai-rollouts/{rollout}/decision":                          "DecideAITaskRollout",
	"GET /v1/apps/{slug}/ai-task-studies":                                          "ListAITaskStudies",
	"POST /v1/apps/{slug}/ai-task-studies":                                         "CreateAITaskStudy",
	"GET /v1/apps/{slug}/ai-task-studies/{study}":                                  "GetAITaskReport",
	"PUT /v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}":                     "StartAITask",
	"PUT /v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}/outcome":             "ReportAITaskOutcome",
	"GET /v1/outbound/ai-routes":                                                   "ListOutboundAIRoutes",
	"PUT /v1/outbound/ai-routes/{route}/canary":                                    "SetOutboundAIRouteCanary",
	"GET /v1/outbound/ai-routes/{route}/canary":                                    "GetOutboundAIRouteCanary",
	"POST /v1/outbound/ai-routes/{route}/canary/promote":                           "PromoteOutboundAIRouteCanary",
	"DELETE /v1/outbound/ai-routes/{route}/canary":                                 "DeleteOutboundAIRouteCanary",
	"GET /v1/outbound/ai-routes/{route}/stats":                                     "GetOutboundAIRouteStats",
	"POST /v1/outbound/ai-routes/{route}/evaluations":                              "CreateOutboundAIEvaluation",
	"GET /v1/outbound/ai-routes/{route}/evaluations":                               "ListOutboundAIEvaluations",
	"GET /v1/outbound/ai-evaluations/{evaluation}":                                 "GetOutboundAIEvaluation",
	"POST /v1/apps/{slug}/ai-access-tokens":                                        "CreateOutboundAIAccessToken",
	"GET /v1/apps/{slug}/ai-access-tokens":                                         "ListOutboundAIAccessTokens",
	"GET /v1/apps/{slug}/ai-deployments":                                           "ListAIDeployments",
	"DELETE /v1/apps/{slug}/ai-access-tokens/{token}":                              "RevokeOutboundAIAccessToken",
	"POST /v1/outbound/ai-routes":                                                  "CreateOutboundAIRoute",
	"GET /v1/outbound/ai-routes/{route}":                                           "GetOutboundAIRoute",
	"PUT /v1/outbound/ai-routes/{route}/targets":                                   "SetOutboundAIRouteRouting",
	"DELETE /v1/outbound/ai-routes/{route}":                                        "DeleteOutboundAIRoute",
	"PUT /v1/apps/{slug}/outbound-bindings/{integration}/ai-guardrails":            "SetOutboundBindingAIGuardrails",
	"GET /v1/outbound/integrations/{integration}/credential-keys":                  "ListOutboundCredentialKeys",
	"POST /v1/outbound/integrations/{integration}/credential-keys":                 "CreateOutboundCredentialKey",
	"DELETE /v1/outbound/integrations/{integration}/credential-keys/{key}":         "DeleteOutboundCredentialKey",
	"GET /v1/outbound/integrations/{integration}/ai-alerts":                        "ListOutboundAIBudgetAlerts",
	"GET /v1/outbound/integrations/{integration}/ai-requests":                      "ListOutboundAIRequestLog",
	"GET /v1/outbound/integrations/{integration}/ai-traces":                        "ListOutboundAITraces",
	"GET /v1/outbound/integrations/{integration}/ai-traces/{trace}":                "GetOutboundAITrace",
	"GET /v1/outbound/integrations/{integration}/ai-quality-alerts":                "ListOutboundAIQualityAlerts",
	"PUT /v1/outbound/integrations/{integration}/ai-requests/{request}/feedback":   "SetOutboundAIRequestFeedback",
	"GET /v1/outbound/integrations/{integration}/ai-requests/{request}/content":    "GetOutboundAIRequestContent",
	"POST /v1/outbound/integrations/{integration}/ai-requests/{request}/replays":   "CreateOutboundAIReplay",
	"GET /v1/outbound/ai-replays/{replay}":                                         "GetOutboundAIReplay",
	"PUT /v1/outbound/integrations/{integration}/ai-content-policy":                "SetOutboundAIContentPolicy",
	"GET /v1/outbound/integrations/{integration}/ai-usage/users":                   "GetOutboundAIUserUsage",
	"GET /v1/outbound/integrations/{integration}/ai-usage/tags":                    "GetOutboundAITagUsage",
	"GET /v1/outbound/integrations/{integration}/ai-usage/tags/export":             "ExportOutboundAITagUsage",
	"GET /v1/outbound/integrations/{integration}/ai-tag-limits":                    "GetOutboundAITagLimits",
	"PUT /v1/outbound/integrations/{integration}/ai-tag-limits":                    "SetOutboundAITagLimits",
	"GET /v1/outbound/integrations/{integration}/ai-usage/users/export":            "ExportOutboundAIUserUsage",
	"GET /v1/outbound/integrations/{integration}/ai-usage/customers":               "GetOutboundAICustomerUsage",
	"GET /v1/outbound/integrations/{integration}/ai-customer-limits":               "ListOutboundAICustomerLimits",
	"PUT /v1/outbound/integrations/{integration}/ai-customer-limits/{customer}":    "SetOutboundAICustomerLimit",
	"DELETE /v1/outbound/integrations/{integration}/ai-customer-limits/{customer}": "DeleteOutboundAICustomerLimit",
	"GET /v1/outbound/gregale-models":                                              "ListGregaleAIModels",
	"POST /v1/outbound/gregale-models/connection":                                  "ConnectGregaleAIModels",
	"GET /v1/outbound/gregale-models/credit":                                       "GetGregaleAICredit",
	"POST /v1/outbound/gregale-models/credit/checkouts":                            "BuyGregaleAICredit",
	"GET /v1/admin/ai-models":                                                      "GetAIModelCatalog",
	"PUT /v1/admin/ai-models/suppliers/{supplier}":                                 "PutAIModelSupplier",
	"PUT /v1/admin/ai-models/models":                                               "PutAISuppliedModel",
	"PUT /v1/admin/ai-models/allowances":                                           "PutAIModelAllowances",
	"POST /v1/admin/accounts/{id}/ai-model-credit":                                 "GrantAIModelCredit",
	"GET /v1/outbound/ai-price-catalog":                                            "GetOutboundAIPriceCatalog",

	"GET /v1/apps/{slug}/route-requirements/gate":                     "GetCanaryRouteGate",
	"PUT /v1/apps/{slug}/route-requirements/gate":                     "SetCanaryRouteGate",
	"POST /v1/apps/{slug}/route-policy/plan":                          "PlanRoutePolicy",
	"POST /v1/apps/{slug}/route-policy/apply":                         "ApplyRoutePolicy",
	"GET /v1/apps/{slug}/route-policy/receipts/{receipt_id}":          "GetRoutePolicyReceipt",
	"GET /v1/outbound/integrations/{integration}/probe-policy":        "GetOutboundBindingProbePolicy",
	"PUT /v1/outbound/integrations/{integration}/probe-policy":        "SetOutboundBindingProbePolicy",
	"DELETE /v1/outbound/integrations/{integration}/probe-policy":     "DeleteOutboundBindingProbePolicy",
	"POST /v1/deployments/{id}/promote-with-application-ack":          "PromoteDeploymentWithBindings",
	"POST /v1/deployments/{id}/promote-with-prepared-cache":           "PromoteDeploymentWithPreparedCache",
	"POST /v1/deployments/{id}/promote":                               "PromoteDeploymentWithBindings",
	"GET /v1/apps/{slug}/bindings":                                    "GetAppBindingInventory",
	"GET /v1/apps/{slug}/bindings/services/{service}/explanation":     "ExplainAppServiceBinding",
	"GET /v1/apps/{slug}/bindings/release-policy":                     "GetBindingReleasePolicy",
	"PUT /v1/apps/{slug}/bindings/release-policy":                     "SetBindingReleasePolicy",
	"PUT /v1/apps/{slug}/bindings/release-policy-with-object-storage": "SetObjectStorageBindingReleasePolicy",
	"PUT /v1/apps/{slug}/bindings/release-policy-with-queues":         "SetQueueBindingReleasePolicy",
	"GET /v1/apps/{slug}/alert-rollbacks":                             "ListAlertRollbacks",
	"GET /v1/apps/{slug}/alert-rollbacks/{fire}":                      "GetAlertRollback",
	"GET /v1/apps/{slug}/rollbacks/{operation}":                       "GetRollbackOperation",
	"GET /v1/apps/{slug}/rollbacks/preflight":                         "PreflightCheckedRollback",
	"GET /v1/apps/{slug}/rollbacks/targets":                           "AppRollbackTargets",
	"POST /v1/apps/{slug}/rollbacks/protect":                          "ProtectAppRollback",
	"POST /v1/apps/{slug}/rollbacks/{operation}/cancel":               "CancelCheckedRollback",
	"POST /v1/apps/{slug}/rollbacks/{operation}/recheck":              "RecheckRollbackHealth",
	"GET /v1/apps/{slug}/rollbacks/{operation}/undo/preview":          "PreviewAppRollbackUndo",
	"POST /v1/apps/{slug}/rollbacks/{operation}/undo":                 "UndoAppRollback",
	"GET /v1/apps/{slug}/operational-summary":                         "GetAppOperationalSummary",
	// The hyphenated path uses its explicit OpenAPI operationId in the Go SDK.
	"GET /v1/service-caller-keys": "GetServiceCallerKeys",
	// First-class queue bindings use a hyphenated path segment. Pin the
	// noun-oriented Go SDK names instead of the fallback's literal
	// "Queue-bindings" spelling.
	"PUT /v1/apps/{slug}/queue-workload":             "ConfigureQueueWorkload",
	"GET /v1/apps/{slug}/queue-bindings":             "ListQueueBindings",
	"POST /v1/apps/{slug}/queue-bindings":            "CreateQueueBinding",
	"GET /v1/apps/{slug}/queue-bindings/{id}":        "GetQueueBinding",
	"GET /v1/apps/{slug}/queue-bindings/{id}/status": "GetQueueBindingStatus",
	"PATCH /v1/apps/{slug}/queue-bindings/{id}":      "UpdateQueueBinding",
	"DELETE /v1/apps/{slug}/queue-bindings/{id}":     "DeleteQueueBinding",
	// Stage queue collections follow their OpenAPI operation IDs too.
	"GET /v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings": "GetProjectEnvironmentQueueBindings",
	"PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings": "ReplaceProjectEnvironmentQueueBindings",

	"DELETE /v1/orgs/{slug}/invitations/{invitation_id}":                 "RevokeInvitation",
	"GET /v1/github/repos":                                               "ListGitHubRepositories",
	"DELETE /v1/keys/{id}":                                               "DeleteKey",
	"GET /v1/agent-tools/inputs":                                         "ListAgentInputs",
	"POST /v1/agent-tools/inputs/{id}/answer":                            "AnswerAgentInput",
	"GET /v1/agent-connections":                                          "ListAgentConnections",
	"GET /v1/agent-approvals":                                            "ListAgentApprovals",
	"GET /v1/agent-approvals/{id}":                                       "GetAgentApproval",
	"GET /v1/agent-approvals/channels":                                   "GetAgentApprovalChannels",
	"PUT /v1/agent-approvals/channels":                                   "SetAgentApprovalChannels",
	"DELETE /v1/agent-connections/{id}":                                  "RevokeAgentConnection",
	"POST /v1/agent-connections/revoke_all":                              "RevokeAllAgentConnections",
	"PUT /v1/agent-connections/self":                                     "NameAgentClient",
	"DELETE /v1/agent-connections/self":                                  "DisconnectAgent",
	"GET /v1/agent-connections/self/activity":                            "AgentConnectionSelfActivity",
	"GET /v1/agent-connections/{id}/activity":                            "AgentConnectionActivity",
	"GET /v1/agent-connections/self/budget":                              "AgentConnectionSelfBudget",
	"GET /v1/agent-connections/{id}/budget":                              "AgentConnectionBudget",
	"PUT /v1/agent-connections/{id}/budget":                              "SetAgentConnectionBudget",
	"GET /v1/agent-connections/{id}/plan-mandate":                        "AgentConnectionPlanMandate",
	"PUT /v1/agent-connections/{id}/plan-mandate":                        "SetAgentConnectionPlanMandate",
	"DELETE /v1/agent-connections/{id}/plan-mandate":                     "ClearAgentConnectionPlanMandate",
	"POST /v1/agent-connections/self/plan-upgrade":                       "AgentUpgradePlan",
	"GET /v1/agent-connections/self/limits":                              "AgentConnectionLimits",
	"GET /v1/agent-connections/{id}/limits":                              "AgentConnectionLimits",
	"PUT /v1/agent-connections/{id}/limits":                              "SetAgentConnectionLimits",
	"PUT /v1/agent-connections/{id}/github-actions":                      "SetAgentConnectionGitHubActions", // literal hyphen; operationId setAgentConnectionGitHubActions
	"GET /v1/agent-connections/{id}/approvals":                           "AgentConnectionApprovals",
	"PUT /v1/agent-connections/{id}/approvals":                           "SetAgentConnectionApprovals",
	"DELETE /v1/agent-connections/{id}/approvals":                        "ResetAgentConnectionApprovals",
	"GET /v1/account/agent-approvals":                                    "AccountAgentApprovals",
	"PUT /v1/account/agent-approvals":                                    "SetAccountAgentApprovals",
	"DELETE /v1/account/agent-approvals":                                 "ResetAccountAgentApprovals",
	"POST /v1/agent-connections/self/undo/plan":                          "PlanSelfAgentUndo",
	"POST /v1/agent-connections/self/undo":                               "ApplySelfAgentUndo",
	"POST /v1/agent-connections/{id}/undo/plan":                          "PlanAgentUndo",
	"POST /v1/agent-connections/{id}/undo":                               "ApplyAgentUndo",
	"POST /v1/orgs/{slug}/agent-connections/{id}/undo/plan":              "PlanOrgAgentUndo",
	"POST /v1/orgs/{slug}/agent-connections/{id}/undo":                   "ApplyOrgAgentUndo",
	"GET /v1/orgs/{slug}/agent-connections/{id}/activity":                "OrgAgentConnectionActivity",
	"GET /v1/orgs/{slug}/agent-connections":                              "ListOrgAgentConnections",
	"DELETE /v1/orgs/{slug}/agent-connections/{id}":                      "RevokeOrgAgentConnection",
	"POST /v1/orgs/{slug}/agent-connections/revoke_all":                  "RevokeAllOrgAgentConnections",
	"GET /v1/orgs/{slug}/agent-policy":                                   "GetOrgAgentPolicy",
	"PUT /v1/orgs/{slug}/agent-policy":                                   "SetOrgAgentPolicy",
	"POST /v1/keys/{id}/rotate":                                          "RotateKey",
	"PATCH /v1/account/keys/grace_window_days":                           "SetGraceWindow",
	"GET /v1/account/keys/grace_window_days":                             "GetGraceWindow",
	"DELETE /v1/domains/{domain}":                                        "DeleteDomain",
	"DELETE /v1/crons/{id}":                                              "DeleteCron",
	"DELETE /v1/apps/{slug}":                                             "DeleteApp",
	"POST /v1/apps/{slug}/restore":                                       "RestoreApp",
	"GET /v1/deleted-apps":                                               "ListDeletedApps",
	"GET /v1/deleted-apps/{id}":                                          "GetDeletedApp",
	"POST /v1/deleted-apps/{id}/restore":                                 "RestoreDeletedApp",
	"POST /v1/deleted-apps/{id}/purge":                                   "PurgeDeletedApp",
	"DELETE /v1/apps/{slug}/secrets/{key}":                               "UnsetSecret",
	"GET /v1/apps/{slug}/secret-revocations/{revocation_id}":             "GetSecretRevocation",
	"GET /v1/apps/{slug}/config/revisions":                               "ListConfigRevisions",
	"GET /v1/apps/{slug}/config/revisions/{revision}":                    "GetConfigRevision",
	"GET /v1/apps/{slug}/config/guard":                                   "GetConfigGuard",
	"POST /v1/apps/{slug}/config/rollback":                               "RollbackConfig",
	"GET /v1/freezes":                                                    "ListReleaseFreezes",
	"POST /v1/freezes":                                                   "CreateReleaseFreeze",
	"DELETE /v1/freezes/{id}":                                            "LiftReleaseFreeze",
	"GET /v1/apps/{slug}/freeze-status":                                  "GetReleaseFreezeStatus",
	"GET /v1/apps/{slug}/freezes":                                        "ListAppReleaseFreezes",
	"POST /v1/apps/{slug}/freezes":                                       "CreateAppReleaseFreeze",
	"DELETE /v1/apps/{slug}/freezes/{id}":                                "LiftAppReleaseFreeze",
	"GET /v1/orgs/{slug}/freezes":                                        "ListOrgReleaseFreezes",
	"POST /v1/orgs/{slug}/freezes":                                       "CreateOrgReleaseFreeze",
	"DELETE /v1/orgs/{slug}/freezes/{id}":                                "LiftOrgReleaseFreeze",
	"GET /v1/apps/{slug}/release-gates":                                  "ListReleaseGates",
	"POST /v1/apps/{slug}/release-gates":                                 "CreateReleaseGate",
	"DELETE /v1/apps/{slug}/release-gates/{name}":                        "DeleteReleaseGate",
	"GET /v1/apps/{slug}/release-approval-policy":                        "GetReleaseApprovalPolicy",
	"PUT /v1/apps/{slug}/release-approval-policy":                        "SetReleaseApprovalPolicy",
	"DELETE /v1/apps/{slug}/release-approval-policy":                     "DeleteReleaseApprovalPolicy",
	"GET /v1/apps/{slug}/release-approvals":                              "ListReleaseApprovals",
	"GET /v1/deployments/{id}/approvals":                                 "GetReleaseApproval",
	"POST /v1/deployments/{id}/approvals":                                "DecideReleaseApproval",
	"POST /v1/deployments/{id}/release-outcome":                          "RecordReleaseOutcomeCheck",
	"GET /v1/deployments/{id}/diff":                                      "GetReleaseDiff",
	"GET /v1/deployments/{id}/diff/activations":                          "ListReleaseDiffActivations",
	"GET /v1/apps/{slug}/release-notes-delivery":                         "GetReleaseNotesDelivery",
	"PUT /v1/apps/{slug}/release-notes-delivery":                         "SetReleaseNotesDelivery",
	"DELETE /v1/apps/{slug}/release-notes-delivery":                      "DeleteReleaseNotesDelivery",
	"GET /v1/deployments/{id}/migration-check":                           "GetMigrationCheck",
	"GET /v1/deployments/{id}/release-notes":                             "GetReleaseNotes",
	"POST /v1/apps/{slug}/preview-comment-links":                         "CreatePreviewCommentLink",
	"POST /v1/apps/{slug}/preview-comment-links/external":                "CreateExternalPreviewCommentLink",
	"DELETE /v1/apps/{slug}/preview-comment-links":                       "RevokePreviewCommentLinks",
	"GET /v1/apps/{slug}/preview-comments":                               "ListPreviewComments",
	"PATCH /v1/apps/{slug}/preview-comments/{id}":                        "UpdatePreviewComment",
	"GET /v1/apps/{slug}/preview-tester":                                 "GetPreviewTester",
	"PUT /v1/apps/{slug}/preview-tester":                                 "SetPreviewTester",
	"DELETE /v1/apps/{slug}/preview-tester":                              "DeletePreviewTester",
	"GET /v1/apps/{slug}/preview-tests":                                  "ListPreviewTests",
	"POST /v1/apps/{slug}/preview-tests":                                 "CreatePreviewTest",
	"GET /v1/apps/{slug}/preview-tests/{id}":                             "GetPreviewTest",
	"POST /v1/apps/{slug}/preview-tests/{id}/cancel":                     "CancelPreviewTest",
	"GET /v1/apps/{slug}/preview-tests/{id}/pictures/{picture}":          "GetPreviewTestPicture",
	"GET /v1/apps/{slug}/visual-check":                                   "GetVisualCheckSettings",
	"PUT /v1/apps/{slug}/visual-check":                                   "SetVisualCheckSettings",
	"DELETE /v1/apps/{slug}/visual-check":                                "DeleteVisualCheckSettings",
	"GET /v1/deployments/{id}/visual-check":                              "GetVisualCheck",
	"POST /v1/deployments/{id}/visual-check/accept":                      "AcceptVisualCheck",
	"GET /v1/deployments/{id}/visual-check/pages/{page}/{picture}":       "GetVisualCheckPicture",
	"GET /v1/deployments/{id}/release-notes/summary":                     "GetReleaseNotesSummary",
	"POST /v1/deployments/{id}/release-notes/summary":                    "CreateReleaseNotesSummary",
	"GET /v1/deployments/{id}/timeline":                                  "GetReleaseTimeline",
	"GET /v1/scheduled-releases":                                         "ListScheduledReleases",
	"GET /v1/deployments/{id}/schedule":                                  "GetDeploymentSchedule",
	"PUT /v1/deployments/{id}/schedule":                                  "ScheduleDeployment",
	"DELETE /v1/deployments/{id}/schedule":                               "CancelDeploymentSchedule",
	"GET /v1/apps/{slug}/database-switches":                              "ListDatabaseSwitches",
	"POST /v1/apps/{slug}/database-switches":                             "CreateDatabaseSwitch",
	"GET /v1/apps/{slug}/database-switches/rollback-preview":             "PreviewRollbackDatabaseRestore",
	"GET /v1/apps/{slug}/database-switches/restore-preview":              "PreviewDatabaseRestoreSwitch",
	"GET /v1/apps/{slug}/database-switches/{id}/restore/verification":    "GetPostgresRestoreSwitchStatus",
	"POST /v1/apps/{slug}/database-switches/{id}/restore/verification":   "VerifyPostgresRestoreSwitch",
	"GET /v1/apps/{slug}/database-switches/migration":                    "ListMigrationDatabaseSwitches",
	"POST /v1/apps/{slug}/database-switches/migration":                   "ActivateManagedPostgresMigration",
	"GET /v1/apps/{slug}/database-switches/migration/{id}":               "GetMigrationDatabaseSwitch",
	"POST /v1/apps/{slug}/database-switches/migration/{id}/cancel":       "CancelMigrationDatabaseSwitch",
	"GET /v1/apps/{slug}/database-switches/{id}":                         "GetDatabaseSwitch",
	"POST /v1/apps/{slug}/database-switches/{id}/cancel":                 "CancelDatabaseSwitch",
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/check":         "GetPostgresAppRehearsalCheck",
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/preflight":     "CheckPostgresAppRehearsalAdmission",
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}":         "GetPostgresAppRehearsal",
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}/probe":   "GetPostgresAppRehearsalProbe",
	"PUT /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}":         "StartPostgresAppRehearsal",
	"POST /v1/apps/{slug}/database-switches/{id}/verify":                 "VerifyDatabaseSwitch",
	"PUT /v1/apps/{slug}/secrets/{key}":                                  "SetSecret",
	"POST /v1/apps/{slug}/secrets/{key}/undo":                            "UndoAppSecret",
	"DELETE /v1/apps/{slug}/secrets/{key}/versions":                      "PurgeAppSecretHistory",
	"POST /v1/apps/{slug}/env/exec":                                      "OpenAppEnvForExec",
	"GET /v1/apps/{slug}/secret-references":                              "ListAppSecretReferences",
	"PUT /v1/apps/{slug}/secret-references/{key}":                        "SetAppSecretReference",
	"DELETE /v1/apps/{slug}/secret-references/{key}":                     "DeleteAppSecretReference",
	"POST /v1/apps/{slug}/secrets/{key}/rotate":                          "RotateSecret",
	"PATCH /v1/apps/{slug}":                                              "UpdateApp",
	"POST /v1/apps/{slug}/rename":                                        "RenameApp",
	"GET /v1/apps/{slug}":                                                "GetApp",
	"GET /v1/apps/{slug}/tcp-listeners":                                  "ListAppTCPListeners",
	"POST /v1/apps/{slug}/tcp-listeners":                                 "CreateAppTCPListener",
	"PATCH /v1/apps/{slug}/tcp-listeners/{name}":                         "UpdateAppTCPListener",
	"DELETE /v1/apps/{slug}/tcp-listeners/{name}":                        "DeleteAppTCPListener",
	"GET /v1/apps/{slug}/tcp-listeners/{name}/tls-status":                "AppTCPListenerTLSStatus",
	"GET /v1/apps/{slug}/udp-listeners":                                  "ListAppUDPListeners",
	"POST /v1/apps/{slug}/udp-listeners":                                 "CreateAppUDPListener",
	"PATCH /v1/apps/{slug}/udp-listeners/{name}":                         "UpdateAppUDPListener",
	"DELETE /v1/apps/{slug}/udp-listeners/{name}":                        "DeleteAppUDPListener",
	"POST /v1/apps/{slug}/previews":                                      "CreatePreview",
	"GET /v1/apps/{slug}/instances":                                      "ListInstances",
	"POST /v1/apps/{slug}/park":                                          "Park",
	"POST /v1/apps/{slug}/park/conditional":                              "ParkIfDeployment",
	"POST /v1/apps/{slug}/wake":                                          "Wake",
	"POST /v1/apps/{slug}/restart":                                       "RestartApp",
	"DELETE /v1/apps/{slug}/cache":                                       "PurgeAppCache",
	"POST /v1/apps/{slug}/rollback":                                      "Rollback",
	"POST /v1/apps/{slug}/rollouts/recover":                              "RecoverRollout",
	"POST /v1/dev/sessions/{project}/syncs":                              "RecordDevSync",
	"POST /v1/dev/sessions/{project}/seed":                               "SeedDevSessionFromEnvironmentBranch",
	"PUT /v1/dev/test-runs/{run_id}":                                     "RegisterScenarioTest",
	"POST /v1/dev/test-runs/{run_id}/actions/seal":                       "SealScenarioTestActions",
	"POST /v1/dev/test-runs/{run_id}/objects":                            "CreateScenarioObjects",
	"POST /v1/dev/test-runs/{run_id}/objects/seal":                       "SealScenarioObjects",
	"DELETE /v1/dev/test-runs/{run_id}/objects":                          "DeleteScenarioObjects",
	"POST /v1/dev/test-runs/{run_id}/postgres":                           "CreateScenarioPostgres",
	"POST /v1/dev/test-runs/{run_id}/postgres/seal":                      "SealScenarioPostgres",
	"DELETE /v1/dev/test-runs/{run_id}/postgres":                         "DeleteScenarioPostgres",
	"POST /v1/dev/test-runs/{run_id}/suspend-resume":                     "BeginScenarioSuspendResume",
	"GET /v1/dev/test-runs/{run_id}/suspend-resume":                      "GetScenarioSuspendResume",
	"GET /v1/dev/test-runs/{run_id}/efficiency":                          "ScenarioEfficiency",
	"DELETE /v1/dev/test-runs/{run_id}":                                  "DeleteScenarioTest",
	"PUT /v1/dev/test-runs/{run_id}/chaos":                               "InjectScenarioTestChaos",
	"DELETE /v1/dev/test-runs/{run_id}/chaos":                            "ClearScenarioTestChaos",
	"GET /v1/dev/test-runs/{run_id}/chaos/matches":                       "ScenarioTestChaosMatches",
	"GET /v1/dev/sessions/{project}/history":                             "GetDevSyncHistory",
	"POST /v1/apps/{slug}/deployments":                                   "Deploy",
	"POST /v1/apps/{slug}/image-published":                               "PublishAppImage",
	"POST /v1/account/platform-tenants/{id}/reconciliation-plan/apply":   "ApplyPlatformTenantReconciliation",
	"GET /v1/account/platform-tenants/{id}/reconciliations":              "ListPlatformTenantReconciliationReceipts",
	"GET /v1/account/platform-tenants/{id}/reconciliations/{receipt_id}": "GetPlatformTenantReconciliationReceipt",
	"GET /v1/apps/{slug}/deployments":                                    "ListAppDeployments",
	"GET /v1/apps/{slug}/deployments/latest":                             "GetLatestAppDeployment",
	"GET /v1/apps/{slug}/verification-contract":                          "GetVerificationContract",    // ADR-20261122220000
	"PUT /v1/apps/{slug}/verification-contract":                          "PutVerificationContract",    // ADR-20261122220000
	"DELETE /v1/apps/{slug}/verification-contract":                       "DeleteVerificationContract", // ADR-20261122220000
	"GET /v1/apps/{slug}/deployment-aliases":                             "ListDeploymentAliases",
	"PUT /v1/apps/{slug}/deployment-aliases/{name}":                      "SetDeploymentAlias",
	"DELETE /v1/apps/{slug}/deployment-aliases/{name}":                   "DeleteDeploymentAlias",
	"GET /v1/apps/{slug}/deployments/{id}/summary":                       "GetAppDeploymentSummary",
	"GET /v1/apps/{slug}/deployments/{id}/efficiency":                    "GetReleaseEfficiency",
	"POST /v1/apps/{slug}/deployments/dev-source":                        "DeployDevSource",
	"POST /v1/apps/{slug}/deployments/source-ref":                        "DeployFromSourceRef", // issue #739 / DEPLOY-PROV-4 / ADR-092; headless CI deploy
	"GET /v1/projects":                                                   "ListProjects",
	"GET /v1/projects/{slug}":                                            "GetProject",
	"PATCH /v1/projects/{slug}":                                          "UpdateProject",
	"POST /v1/projects/{slug}/apps":                                      "AddAppToProject",
	"POST /v1/apps/{slug}/environments/{environment}/stop":               "StopAppScope",
	"GET /v1/projects/{slug}/rollbacks":                                  "ListProjectRollbacks",
	"POST /v1/projects/{slug}/rollbacks":                                 "StartProjectRollback",
	"GET /v1/projects/{slug}/rollbacks/preview":                          "PreviewProjectRollback",
	"GET /v1/projects/{slug}/rollbacks/targets":                          "ListProjectRollbackTargets",
	"POST /v1/projects/{slug}/rollbacks/targets/{deploy}/protection":     "ProtectProjectRollbackDeploy",
	"GET /v1/projects/{slug}/rollbacks/{operation}":                      "GetProjectRollback",
	"POST /v1/projects/{slug}/rollbacks/{operation}/pause":               "PauseProjectRollback",
	"POST /v1/projects/{slug}/rollbacks/{operation}/resume":              "ResumeReviewedProjectRollback",
	"GET /v1/projects/{slug}/rollbacks/{operation}/resume/preview":       "PreviewProjectRollbackResume",
	"POST /v1/projects/{slug}/rollbacks/{operation}/undo":                "UndoProjectRollback",
	"GET /v1/projects/{slug}/rollbacks/{operation}/undo/preview":         "PreviewProjectRollbackUndo",
	"GET /v1/projects/{slug}/environments":                               "ListProjectEnvironments",
	"POST /v1/projects/{slug}/environments":                              "CreateProjectEnvironment",
	"POST /v1/projects/{slug}/environment-clones":                        "CreateFullProjectEnvironmentClone",
	"GET /v1/projects/{slug}/environment-clones/{clone}":                 "GetProjectEnvironmentCloneOperation",
	"GET /v1/projects/{slug}/environments/{environment}":                 "GetProjectEnvironment",
	"POST /v1/projects/{slug}/environments/{environment}/branches":       "CreateProjectEnvironmentBranch",
	"GET /v1/projects/{slug}/environments/{environment}/branches":        "ListProjectEnvironmentBranches",

	// An environment branch's own view and lifecycle (ADR-20261031193635).
	"GET /v1/projects/{slug}/environments/{environment}/branch":         "GetProjectEnvironmentBranch",
	"POST /v1/projects/{slug}/environments/{environment}/branch/extend": "ExtendProjectEnvironmentBranch",
	"POST /v1/projects/{slug}/environments/{environment}/branch/reset":  "ResetProjectEnvironmentBranch",

	"PATCH /v1/projects/{slug}/environments/{environment}":                                                "UpdateProjectEnvironment",
	"POST /v1/projects/{slug}/environments/{environment}/qualifications":                                  "CreateProjectEnvironmentQualification",
	"GET /v1/projects/{slug}/environments/{environment}/releases":                                         "GetProjectEnvironmentReleases",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets":                                     "ListProjectReleaseSets",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/active":                              "GetActiveProjectReleaseSet",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/start":                               "PlanProjectReleaseStart",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/start":                              "StartProjectRelease",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/{release}":                           "GetProjectReleaseSet",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/activations":                         "ListProjectReleaseActivations",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/activations/{activation}":            "GetProjectReleaseActivationDiff",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs":                  "CreateProjectBindingVerificationRun",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}":             "GetProjectBindingVerificationRun",
	"DELETE /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}":          "CancelProjectBindingVerificationRun",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/resume":     "ResumeProjectBindingVerificationRun",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/complete":   "CompleteProjectBindingVerificationRun",
	"GET /v1/apps/{slug}/bindings/verification-runs/{run}/diagnostics":                                    "GetBindingVerificationRunDiagnostics",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/diagnostics": "GetProjectBindingVerificationRunDiagnostics",
	"POST /v1/apps/{slug}/bindings/verification-runs/review":                                              "ReviewBindingVerification",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/review":           "ReviewProjectBindingVerification",
	"GET /v1/apps/{slug}/bindings/verification-runs":                                                      "ListBindingVerificationRuns",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs":                   "ListProjectBindingVerificationRuns",
	"POST /v1/apps/{slug}/bindings/verification-runs":                                                     "CreateBindingVerificationRun",
	"GET /v1/apps/{slug}/bindings/verification-runs/{run}":                                                "GetBindingVerificationRun",
	"DELETE /v1/apps/{slug}/bindings/verification-runs/{run}":                                             "CancelBindingVerificationRun",
	"POST /v1/apps/{slug}/bindings/verification-runs/{run}/resume":                                        "ResumeBindingVerificationRun",
	"POST /v1/apps/{slug}/bindings/verification-runs/{run}/complete":                                      "CompleteBindingVerificationRun",
	"POST /v1/apps/{slug}/bindings/verification-runs/{run}/steps/{step}/admit":                            "AdmitBindingVerificationRunStep",
	"POST /v1/apps/{slug}/bindings/queue-canaries":                                                        "CreateQueueBindingCanary",
	"GET /v1/apps/{slug}/bindings/queue-canaries/{canary}":                                                "GetQueueBindingCanary",
	"DELETE /v1/apps/{slug}/bindings/queue-canaries/{canary}":                                             "CancelQueueBindingCanary",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/staging":                            "StageCheckedProjectRelease",
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/staging/{stage}":                     "GetProjectReleaseStage",
	"DELETE /v1/projects/{slug}/environments/{environment}/release-sets/staging/{stage}":                  "CancelProjectReleaseStage",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare":                            "PrepareCheckedProjectRelease",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare-rollback":                   "PrepareCheckedProjectRollback",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare-deactivation":               "PrepareCheckedProjectDeactivation",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/deactivate":                         "DeactivateCheckedProjectRelease",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/rollback":                           "RollbackCheckedProjectRelease",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/activate":                           "ActivateCheckedProjectRelease",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets":                                    "PublishProjectReleaseSet",
	"GET /v1/projects/{slug}/environments/{environment}/state":                                            "GetProjectEnvironmentState",
	"GET /v1/projects/{slug}/environments/{environment}/backup-check":                                     "GetProjectEnvironmentBackupCheck",
	"GET /v1/projects/{slug}/environments/{environment}/backup-schedule-preview":                          "PreviewProjectEnvironmentBackupSchedule",
	"GET /v1/projects/{slug}/environments/{environment}/postgres-query-capture":                           "GetPostgresPromotionQueryCapturePolicy",
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-timeline":         "GetPostgresPromotionTimeline",
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-verification":     "GetPostgresPromotionVerification",
	"GET /v1/projects/{slug}/environments/{environment}/postgres-query-capture/preview":                   "PreviewPostgresPromotionQueryAlert",
	"PUT /v1/projects/{slug}/environments/{environment}/postgres-query-capture":                           "SetPostgresPromotionQueryCapturePolicy",
	"GET /v1/projects/{slug}/backup-schedule-impact":                                                      "PreviewProjectBackupScheduleImpact",
	"GET /v1/projects/{slug}/backup-schedule-recommendations":                                             "RecommendProjectBackupSchedule",
	"POST /v1/projects/{slug}/backup-schedule-changes/plan":                                               "PlanProjectBackupScheduleChange",
	"POST /v1/projects/{slug}/backup-schedule-changes/{plan_id}/apply":                                    "ApplyProjectBackupScheduleChange",
	"GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/first-run":                                 "GetProjectBackupScheduleFirstRun",
	"GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview":                          "PreviewProjectBackupScheduleRecovery",
	"GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-status":                           "GetProjectBackupScheduleRecoveryStatus",
	"POST /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery/{operation_id}":                  "StartProjectBackupScheduleRecovery",
	"GET /v1/projects/{slug}/backup-schedule-changes":                                                     "ListProjectBackupScheduleHistory",
	"GET /v1/projects/{slug}/backup-schedule-issues":                                                      "ListProjectBackupScheduleIssues",
	"GET /v1/projects/environments/backup-alerts":                                                         "ListProjectEnvironmentBackupAlerts",
	"GET /v1/projects/environments/backup-coverage":                                                       "ListProjectEnvironmentBackupCoverage",
	"GET /v1/projects/{slug}/environments/{environment}/diff":                                             "GetProjectEnvironmentDiff",
	"GET /v1/projects/{slug}/environments/{environment}/promotions":                                       "ListProjectEnvironmentPromotions",
	"GET /v1/projects/{slug}/delete-preview":                                                              "PreviewDeleteProject",
	"DELETE /v1/projects/{slug}":                                                                          "DeleteProject",
	"GET /v1/uploads/{id}":                                                                                "GetUploadSession", // issue #1182; resumable session discovery after restart
	"POST /v1/apps/{slug}/diff":                                                                           "Diff",             // PR-1 of deploy-diff cluster; CI gate input
	// Issue #961 / Mega-C PR-1 / leaf 3 — preview-destroy route.
	// Auto-derivation would produce "PostPreviewSlugDestroy" (the
	// Swagger-style verb+resource concat), but the SDK convention
	// uses ResourceVerb — pin to DestroyPreview so the wire +
	// SDK verb surface stays uniform with Rollback/Park/Wake.
	"POST /v1/preview/{slug}/destroy":                            "DestroyPreview",
	"GET /v1/account/export":                                     "ExportAccount",
	"DELETE /v1/account":                                         "DeleteAccount",
	"PATCH /v1/account/plan":                                     "ChangePlan",
	"GET /v1/account":                                            "Whoami",
	"GET /v1/account/health":                                     "GetAccountHealth",
	"GET /v1/capabilities":                                       "GetCapabilities",
	"POST /v2/executions":                                        "CreateExecution",
	"POST /v2/execution-workflows":                               "CreateManagedExecutionWorkflow",
	"POST /v1/execution-files":                                   "PrepareExecutionFile",
	"GET /v1/execution-files/{id}":                               "GetExecutionFile",
	"DELETE /v1/execution-files/{id}":                            "DeleteExecutionFile",
	"PUT /v1/execution-files/{id}/content":                       "UploadExecutionFile",
	"GET /v1/execution-files/{id}/content":                       "DownloadExecutionFile",
	"POST /v1/execution-environments":                            "CreateExecutionEnvironment",
	"GET /v1/execution-environments":                             "ListExecutionEnvironments",
	"GET /v1/execution-environments/{id}":                        "GetExecutionEnvironment",
	"DELETE /v1/execution-environments/{id}":                     "DeleteExecutionEnvironment",
	"GET /v1/execution-pipelines/{id}/events":                    "ExecutionPipelineEvents",
	"POST /v2/execution-pipelines/{id}/reruns":                   "RerunExecutionPipeline",
	"GET /v1/execution-environments/{id}/events":                 "ExecutionEnvironmentEvents",
	"GET /v1/run-controls/budgets/{kind}/{ref}":                  "GetRunBudget",
	"PUT /v1/run-controls/budgets/{kind}/{ref}":                  "SetRunBudget",
	"GET /v1/run-controls/bindings/{kind}/{id}":                  "GetRunAttributionBinding",
	"PUT /v1/run-controls/bindings/{kind}/{id}":                  "SetRunAttributionBinding",
	"DELETE /v1/run-controls/bindings/{kind}/{id}":               "DeleteRunAttributionBinding",
	"GET /v1/run-history":                                        "ListRunHistory",
	"POST /v1/run-tasks":                                         "PublishExecutionTask",
	"GET /v1/run-tasks":                                          "ListExecutionTasks",
	"GET /v1/run-tasks/{name}/versions/{version}":                "GetExecutionTask",
	"DELETE /v1/run-tasks/{name}/versions/{version}":             "RetireExecutionTask",
	"POST /v1/run-tasks/invoke":                                  "InvokeExecutionTask",
	"POST /v1/executions":                                        "CreateExecution",
	"POST /v1/domains/{domain}/retry":                            "RetryDomainVerification",
	"GET /v1/executions":                                         "ListExecutions",
	"GET /v1/executions/{id}":                                    "GetExecution",
	"GET /v1/executions/{id}/events":                             "StreamExecution",
	"DELETE /v1/executions/{id}":                                 "CancelExecution",
	"GET /v1/apps/{slug}/tasks":                                  "ListAppTasks",
	"POST /v1/project-migrations":                                "CreateProjectMigration",
	"GET /v1/project-migrations":                                 "ListProjectMigrations",
	"GET /v1/project-migrations/{migration}":                     "GetProjectMigration",
	"POST /v1/project-migrations/{migration}/resume":             "ResumeProjectMigration",
	"POST /v1/apps/{slug}/migration-cutovers":                    "CreateMigrationCutover",
	"GET /v1/apps/{slug}/migration-cutovers":                     "ListMigrationCutovers",
	"GET /v1/apps/{slug}/migration-cutovers/{plan}":              "GetMigrationCutover",
	"POST /v1/apps/{slug}/migration-cutovers/{plan}/actions":     "ActOnMigrationCutover",
	"POST /v1/apps/{slug}/migration-verifications":               "CreateMigrationVerification",
	"GET /v1/apps/{slug}/migration-verifications":                "ListMigrationVerifications",
	"GET /v1/apps/{slug}/migration-verifications/{run}":          "GetMigrationVerification",
	"POST /v1/apps/{slug}/migration-verifications/{run}/advance": "AdvanceMigrationVerification",
	"POST /v1/apps/{slug}/migration-verifications/{run}/cancel":  "CancelMigrationVerification",
	"POST /v1/apps/{slug}/tasks":                                 "CreateAppTask",
	"GET /v1/apps/{slug}/tasks/{id}":                             "GetAppTask",
	"DELETE /v1/apps/{slug}/tasks/{id}":                          "CancelAppTask",
	"POST /v1/account/restore":                                   "RestoreAccount",
	"GET /v1/account/overage-cap":                                "GetOverageCap",    // saved monthly spend cap
	"POST /v1/account/overage-cap":                               "RaiseOverageCap",  // issue #561 spend cap
	"GET /v1/account/egress-overage":                             "GetEgressOverage", // ADR-20261104204500
	"PUT /v1/account/egress-overage":                             "SetEgressOverage",
	"POST /v1/account/mfa/disable-email":                         "PostAccountMfaDisableEmail",
	"POST /v1/account/mfa/disable-email/confirm":                 "PostAccountMfaDisableEmailConfirm",
	"POST /v1/account/mfa/disable-email-cancel":                  "PostAccountMfaDisableEmailCancel", // literal hyphen; operationId mfaDisableEmailCancel (ADR-20261115100000)
	// ADR-20261107103000 account flow routes.
	"PATCH /v1/account":                              "SetDisplayName",
	"GET /v1/account/sign-in-methods":                "SignInMethods",
	"GET /v1/account/security-activity":              "SecurityActivity",
	"DELETE /v1/account/sign-in-methods/{provider}":  "UnlinkSignInMethod",
	"POST /v1/auth/verify-email/resend":              "ResendEmailVerification",
	"POST /v1/auth/verify-email/confirm":             "ConfirmEmailVerification",
	"POST /v1/orgs/{slug}/leave":                     "LeaveOrg",
	"GET /v1/apps/{slug}/forks":                      "ListAppForks",
	"POST /v1/apps/{slug}/forks":                     "CreateAppFork",
	"GET /v1/apps/{slug}/forks/{id}":                 "GetAppFork",
	"DELETE /v1/apps/{slug}/forks/{id}":              "CancelAppFork",
	"POST /v1/apps/{slug}/forks/{id}/execs":          "CreateAppForkExec",
	"GET /v1/apps/{slug}/forks/{id}/execs":           "ListAppForkExecs",
	"GET /v1/apps/{slug}/forks/{id}/execs/{exec_id}": "GetAppForkExec",
	"GET /v1/apps/{slug}/crash-snapshots/settings":   "GetCrashSnapshotSettings",
	"PUT /v1/apps/{slug}/crash-snapshots/settings":   "PutCrashSnapshotSettings",
	"GET /v1/apps/{slug}/crash-snapshots":            "ListCrashSnapshots",
	"POST /v1/apps/{slug}/crash-snapshots":           "CreateCrashSnapshot",
	"GET /v1/apps/{slug}/crash-snapshots/{id}":       "GetCrashSnapshot",
	"POST /v1/apps/{slug}/crash-snapshots/{id}/fork": "ForkCrashSnapshot",
	// Issue #679 / PR-B / ADR-082 — per-account additive budget on
	// top of the plan's apps.egress_allowlist cap. The auto-derivation
	// would concat "Account" + "Egress_allowlist_extra" (the literal
	// underscore survives title-case), so the explicit map drops the
	// underscore and aligns with the SDK's Get*EgressAllowlistExtra
	// method names.
	"GET /v1/account/egress_allowlist_extra":                                                              "GetEgressAllowlistExtra",
	"PATCH /v1/account/egress_allowlist_extra":                                                            "SetEgressAllowlistExtra",
	"GET /v1/account/managed-postgres-usage":                                                              "GetManagedPostgresUsage",
	"GET /v1/admin/managed-postgres/accounting/{account_id}":                                              "ListManagedPostgresAccountingDiagnostics",
	"POST /v1/admin/managed-postgres/accounting/{account_id}/usage-imports/preview":                       "PreviewManagedPostgresUsageImport",
	"POST /v1/admin/managed-postgres/accounting/{account_id}/usage-imports":                               "ApplyManagedPostgresUsageImport",
	"POST /v1/admin/managed-postgres/accounting/{account_id}/reconciliations/preview":                     "PreviewManagedPostgresAccountingReconciliation",
	"POST /v1/admin/managed-postgres/accounting/{account_id}/reconciliations":                             "ApplyManagedPostgresAccountingReconciliation",
	"GET /v1/account/realtime-history-usage":                                                              "GetManagedRealtimeHistoryUsage",
	"GET /v1/account/usage":                                                                               "AccountUsage",
	"POST /v1/postgres/databases/{id}/compute-policy":                                                     "ChangeManagedPostgresComputePolicy",
	"PUT /v1/postgres/databases/{id}/suspend-timeout":                                                     "SetManagedPostgresSuspendTimeout",
	"PUT /v1/postgres/databases/{id}/wake-with-app":                                                       "SetManagedPostgresWakeWithApp",
	"GET /v1/postgres/databases/{id}/activity":                                                            "GetManagedPostgresActivity",
	"GET /v1/postgres/databases/{id}/compute-policy-changes/{change_id}":                                  "GetManagedPostgresComputePolicyChange",
	"POST /v1/postgres/databases/{id}/resize":                                                             "ResizeManagedPostgresDatabase",
	"GET /v1/postgres/databases/{id}/resizes/{resize_id}":                                                 "GetManagedPostgresResize",
	"GET /v1/postgres/capabilities":                                                                       "GetManagedPostgresCapabilities",
	"GET /v1/postgres/overage":                                                                            "GetManagedPostgresOverage",
	"PUT /v1/postgres/overage":                                                                            "SetManagedPostgresOverage",
	"GET /v1/postgres/databases":                                                                          "ListManagedPostgresDatabases",
	"POST /v1/data/connections":                                                                           "CreateDataConnection",
	"GET /v1/data/connections":                                                                            "ListDataConnections",
	"GET /v1/data/connections/{id}/check":                                                                 "GetDataConnectionCheck",
	"POST /v1/data/connections/{id}/check":                                                                "RequestDataConnectionCheck",
	"PUT /v1/data/connections/{id}":                                                                       "RotateDataConnection",
	"DELETE /v1/data/connections/{id}":                                                                    "DeleteDataConnection",
	"POST /v1/data/pipelines":                                                                             "CreateDataPipeline",
	"GET /v1/data/pipelines":                                                                              "ListDataPipelines",
	"GET /v1/data/pipelines/{id}":                                                                         "GetDataPipeline",
	"POST /v1/data/pipelines/{id}/control":                                                                "ControlDataPipeline",
	"POST /v1/data/pipelines/{id}/schema-approval":                                                        "ApproveDataPipelineSchema",
	"POST /v1/data/pipelines/{id}/operations":                                                             "ConfigureDataPipelineOperations",
	"POST /v1/data/pipelines/{id}/evolution":                                                              "EvolveDataPipeline",
	"POST /v1/data/pipelines/{id}/tenant-readers":                                                         "ChangeDataPipelineTenantReaders",
	"POST /v1/data/pipeline-setups/plan":                                                                  "PlanDataPipelineSetup",
	"POST /v1/data/pipeline-setups":                                                                       "CreateDataPipelineSetup",
	"GET /v1/data/pipeline-setups":                                                                        "ListDataPipelineSetups",
	"GET /v1/data/pipeline-setups/{id}":                                                                   "GetDataPipelineSetup",
	"POST /v1/data/pipeline-setups/{id}/control":                                                          "ControlDataPipelineSetup",
	"POST /v1/data/pipelines/{id}/freshness":                                                              "ConfigureDataPipelineFreshness",
	"POST /v1/data/pipelines/{id}/indexes":                                                                "ChangeDataPipelineIndexes",
	"POST /v1/postgres/databases":                                                                         "CreateManagedPostgresDatabase",
	"GET /v1/postgres/databases/{id}":                                                                     "GetManagedPostgresDatabase",
	"GET /v1/postgres/databases/{id}/status":                                                              "GetManagedPostgresDatabaseStatus", // ADR-20261030151810
	"POST /v1/postgres/databases/{id}/data-api-catalog-preview":                                           "PreviewDataAPICatalog",
	"POST /v1/apps/{slug}/data-api-inspections":                                                           "CreateDataAPIInspection",
	"GET /v1/apps/{slug}/data-api-inspections/{id}":                                                       "GetDataAPIInspection",
	"POST /v1/postgres/databases/{id}/query":                                                              "QueryManagedPostgresDatabase", // ADR-20261117215858
	"POST /v1/postgres/databases/{id}/tasks":                                                              "CreatePostgresDatabaseTask",   // ADR-20261204214006
	"GET /v1/postgres/databases/{id}/tasks/{task_id}":                                                     "GetPostgresDatabaseTask",
	"DELETE /v1/postgres/databases/{id}":                                                                  "DeleteManagedPostgresDatabase",
	"PUT /v1/postgres/databases/{id}/recovery-region":                                                     "SetManagedPostgresRecoveryRegion",
	"POST /v1/postgres/databases/{id}/restore":                                                            "RestoreManagedPostgresDatabase",
	"GET /v1/projects/{slug}/environments/{environment}/backup-refreshes/plan":                            "PlanProjectEnvironmentBackupBatch",
	"GET /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}":                      "GetProjectEnvironmentBackupBatch",
	"POST /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}":                     "AdvanceProjectEnvironmentBackupBatch",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/plan":        "PlanProjectEnvironmentBackupBatch",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}":  "GetProjectEnvironmentBackupBatch",
	"POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}": "AdvanceProjectEnvironmentBackupBatch",
	"GET /v1/postgres/databases/{id}/backup-refreshes/plan":                                               "PlanManagedPostgresBackupRefresh",
	"POST /v1/postgres/databases/{id}/backup-refreshes/{operation_id}":                                    "StartManagedPostgresBackupRefresh",
	"GET /v1/postgres/databases/{id}/backup-refreshes/{operation_id}":                                     "GetManagedPostgresBackupRefresh",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/plan":                           "PlanManagedPostgresBackupRefresh",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/{operation_id}":                "StartManagedPostgresBackupRefresh",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/{operation_id}":                 "GetManagedPostgresBackupRefresh",
	"POST /v1/postgres/databases/{id}/backup-verifications":                                               "StartManagedPostgresBackupVerification",
	"GET /v1/postgres/databases/{id}/backup-verifications":                                                "GetManagedPostgresBackupVerificationStatus",
	"GET /v1/postgres/databases/{id}/backup-verifications/{run_id}":                                       "GetManagedPostgresBackupVerification",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/backup-verifications":                           "StartManagedPostgresBackupVerification",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/backup-verifications":                            "GetManagedPostgresBackupVerificationStatus",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/backup-verifications/{run_id}":                   "GetManagedPostgresBackupVerification",
	"GET /v1/postgres/databases/{id}/backup-verifications/check":                                          "GetManagedPostgresBackupCheck",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/backup-verifications/check":                      "GetManagedPostgresBackupCheck",
	"POST /v1/postgres/databases/{id}/restore-drill-runs":                                                 "StartManagedPostgresRestoreDrillRun",
	"GET /v1/postgres/databases/{id}/restore-drill-runs":                                                  "ListManagedPostgresRestoreDrills",
	"GET /v1/postgres/databases/{id}/restore-drill-runs/{run_id}":                                         "GetManagedPostgresRestoreDrillRun",
	"GET /v1/postgres/databases/{id}/restore-drill-runs/check":                                            "GetManagedPostgresRestoreDrillCheck",
	"GET /v1/postgres/databases/{id}/restore-drill-runs/plan":                                             "PlanManagedPostgresRestoreDrill",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs":                             "StartManagedPostgresRestoreDrillRun",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs":                              "ListManagedPostgresRestoreDrills",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/{run_id}":                     "GetManagedPostgresRestoreDrillRun",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/check":                        "GetManagedPostgresRestoreDrillCheck",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/plan":                         "PlanManagedPostgresRestoreDrill",

	"GET /v1/postgres/databases/{id}/restore-drill-runs/schedule":                                     "GetManagedPostgresRestoreDrillSchedule",
	"PUT /v1/postgres/databases/{id}/restore-drill-runs/schedule":                                     "SetManagedPostgresRestoreDrillSchedule",
	"DELETE /v1/postgres/databases/{id}/restore-drill-runs/schedule":                                  "DisableManagedPostgresRestoreDrillSchedule",
	"PATCH /v1/postgres/databases/{id}/restore-drill-runs/schedule":                                   "UpdateManagedPostgresRestoreDrillSchedule",
	"POST /v1/postgres/databases/{id}/restore-drill-runs/schedule/preview-update":                     "PreviewManagedPostgresRestoreDrillScheduleUpdate",
	"POST /v1/postgres/databases/{id}/restore-drill-runs/schedule/run-now":                            "RunManagedPostgresRestoreDrillSchedule",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule":                 "GetManagedPostgresRestoreDrillSchedule",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule":                 "SetManagedPostgresRestoreDrillSchedule",
	"DELETE /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule":              "DisableManagedPostgresRestoreDrillSchedule",
	"PATCH /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule":               "UpdateManagedPostgresRestoreDrillSchedule",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule/preview-update": "PreviewManagedPostgresRestoreDrillScheduleUpdate",
	"POST /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule/run-now":        "RunManagedPostgresRestoreDrillSchedule",

	"POST /v1/postgres/databases/{id}/masked-branches":                  "CreateManagedPostgresMaskedBranch",
	"POST /v1/postgres/databases/{id}/migration-check":                  "CheckManagedPostgresMigration",
	"POST /v1/postgres/databases/{id}/migration":                        "StartManagedPostgresMigration",
	"POST /v1/postgres/databases/{id}/migration/stop":                   "StopManagedPostgresMigration",
	"POST /v1/postgres/databases/{id}/migration/prepare":                "PrepareManagedPostgresMigration",
	"POST /v1/postgres/databases/{id}/migration/verify":                 "VerifyManagedPostgresMigration",
	"GET /v1/postgres/databases/{id}/migration":                         "GetManagedPostgresMigration",
	"GET /v1/postgres/databases/{id}/extensions":                        "ListManagedPostgresExtensions",
	"PUT /v1/postgres/databases/{id}/extensions/{extension}":            "EnableManagedPostgresExtension",
	"GET /v1/postgres/databases/{id}/backup-schedule":                   "GetManagedPostgresBackupSchedule",
	"PUT /v1/postgres/databases/{id}/backup-schedule":                   "SetManagedPostgresBackupSchedule",
	"DELETE /v1/postgres/databases/{id}/backup-schedule":                "DeleteManagedPostgresBackupSchedule",
	"POST /v1/postgres/databases/{id}/exports":                          "StartManagedPostgresExport",
	"GET /v1/postgres/databases/{id}/exports/{export_id}":               "GetManagedPostgresExport",
	"GET /v1/postgres/databases/{id}/exports/{export_id}/download":      "DownloadManagedPostgresExport",
	"POST /v1/postgres/databases/{id}/imports/check":                    "CheckManagedPostgresImport",
	"POST /v1/postgres/databases/{id}/imports":                          "StartManagedPostgresImport",
	"POST /v1/postgres/databases/{id}/imports/{operation_id}/archive":   "UploadManagedPostgresArchive",
	"GET /v1/postgres/databases/{id}/imports/{operation_id}":            "GetManagedPostgresImport",
	"GET /v1/postgres/databases/{id}/sessions":                          "ListManagedPostgresSessions",
	"POST /v1/postgres/databases/{id}/cancel-query":                     "CancelManagedPostgresQuery",
	"GET /v1/postgres/databases/{id}/autovacuum":                        "GetManagedPostgresAutovacuum",
	"PUT /v1/postgres/databases/{id}/autovacuum":                        "SetManagedPostgresAutovacuum",
	"GET /v1/postgres/databases/{id}/errors":                            "GetManagedPostgresErrorHistory",
	"PUT /v1/postgres/databases/{id}/errors":                            "SetManagedPostgresErrorHistory",
	"GET /v1/postgres/databases/{id}/query-insights":                    "GetManagedPostgresQueryInsights",
	"PUT /v1/postgres/databases/{id}/query-insights":                    "SetManagedPostgresQueryInsights",
	"GET /v1/postgres/databases/{id}/schema":                            "GetManagedPostgresSchema",
	"GET /v1/postgres/databases/{id}/diagnostics":                       "GetManagedPostgresDiagnostics",
	"GET /v1/postgres/databases/{id}/tables":                            "GetManagedPostgresTableHealth",
	"POST /v1/postgres/databases/{id}/restore-drills":                   "StartManagedPostgresRestoreDrill",
	"POST /v1/postgres/databases/{id}/upgrade-rehearsals":               "StartManagedPostgresUpgradeRehearsal",
	"GET /v1/postgres/databases/{id}/restore-drills/{drill_id}":         "GetManagedPostgresRestoreDrill",
	"GET /v1/postgres/databases/{id}/upgrade-rehearsals/{rehearsal_id}": "GetManagedPostgresUpgradeRehearsal",
	"GET /v1/postgres/databases/{id}/restore-check":                     "CheckManagedPostgresRestore",
	"PUT /v1/postgres/databases/{id}/auto-grow":                         "SetManagedPostgresAutoGrow",
	"PUT /v1/postgres/databases/{id}/maintenance-window":                "SetManagedPostgresMaintenance",
	"POST /v1/postgres/databases/{id}/undelete":                         "UndeleteManagedPostgresDatabase",
	"GET /v1/postgres/databases/{id}/bindings":                          "ListManagedPostgresBindings",
	"GET /v1/postgres/databases/{id}/roles":                             "ListManagedPostgresCustomRoles",  // ADR-20261116213000
	"PUT /v1/postgres/databases/{id}/roles/{name}":                      "PutManagedPostgresCustomRole",    // ADR-20261116213000
	"DELETE /v1/postgres/databases/{id}/roles/{name}":                   "DeleteManagedPostgresCustomRole", // ADR-20261116213000
	"POST /v1/postgres/databases/{id}/bindings":                         "CreateManagedPostgresBinding",
	"GET /v1/postgres/bindings/{id}":                                    "GetManagedPostgresBinding",
	"DELETE /v1/postgres/bindings/{id}":                                 "DeleteManagedPostgresBinding",
	"GET /v1/postgres/bindings/{id}/timeouts":                           "GetManagedPostgresBindingTimeouts",
	"PUT /v1/postgres/bindings/{id}/timeouts":                           "SetManagedPostgresBindingTimeouts",
	"POST /v1/postgres/bindings/{id}/rotate":                            "RotateManagedPostgresBinding",
	"POST /v1/postgres/cutovers":                                        "PrepareManagedPostgresCutover",
	"GET /v1/postgres/cutovers/{id}":                                    "GetManagedPostgresCutover",
	"POST /v1/postgres/cutovers/{id}/preflight":                         "RequestManagedPostgresCutoverPreflight",
	"GET /v1/postgres/cutovers/{id}/preflight":                          "GetManagedPostgresCutoverPreflight",
	"GET /v1/postgres/databases/{id}/connection-budget":                 "GetManagedPostgresConnectionBudget",
	"GET /v1/apps/{slug}/data-api/connection-budget":                    "GetAppDataAPIConnectionBudgets",
	"GET /v1/apps/{slug}/data-api/pool-evidence/{binding}":              "GetDataAPIPoolEvidence",
	"POST /v1/apps/{slug}/postgres/rehearsals":                          "StartPostgresMigrationRehearsal",
	"GET /v1/apps/{slug}/postgres/rehearsals/{run}":                     "GetPostgresMigrationRehearsal",
	"GET /v1/apps/{slug}/postgres/rehearsals/pull-requests/{number}":    "GetPostgresMigrationPullRequest",
	"GET /v1/apps/{slug}/data-api/usage":                                "GetAppDataAPIUsage",
	"POST /v1/apps/{slug}/data-api/contract-tasks":                      "CreateDataAPIContractTask",
	"GET /v1/apps/{slug}/data-api/contract-tasks/{id}":                  "GetDataAPIContractTask",
	"GET /v1/apps/{slug}/data-api/runtime":                              "GetDataAPIRuntime",
	"GET /v1/apps/{slug}/data-api/status":                               "GetDataAPIStatus",
	"GET /v1/apps/{slug}/postgres-bindings":                             "ListAppPostgresBindings",
	"POST /v1/postgres/cutovers/{id}/verify":                            "VerifyManagedPostgresCutover",
	"POST /v1/postgres/cutovers/{id}/cancel":                            "CancelManagedPostgresCutover",
	"GET /v1/apps/{slug}/logs":                                          "StreamAppLogs",
	"GET /v1/deployments/{id}/logs":                                     "StreamDeploymentLogs",
	"GET /v1/deployments/{id}/scan":                                     "GetDeploymentScan",                    // issue #464 / ADR-055; per-deploy grype CVE drill-down
	"GET /v1/deployments/{id}/status":                                   "GetDeploymentStatus",                  // ADR-20261030151810
	"GET /v1/deployments/{id}/secret-scan":                              "GetDeploymentSecretScan",              // PR-A / ADR-101; per-deploy image-layer secret-scan audit row
	"GET /v1/deployments/{id}/runtime":                                  "GetDeploymentRuntime",                 // ADR-736
	"GET /v1/deployments/{id}/runtime/upgrade-preview":                  "PreviewRuntimeUpgrade",                // ADR-736
	"GET /v1/deployments/{id}/stages":                                   "GetDeploymentStages",                  // ADR-117 follow-on; post-stream closed-stage summary for `gregale deploys show <id>`
	"GET /v1/deployments/{id}/audit":                                    "ListDeploymentAudit",                  // issue #976 / ADR-122 SAFE-RELEASES-E.2 + production-leveling Stream A; per-deployment audit timeline drill-down
	"POST /v1/deployments/{id}/canary/advance":                          "AdvanceCanary",                        // issue #976 / ADR-122; APID-owned atomic canary CAS + traffic + audit
	"POST /v1/deployments/{id}/retry":                                   "RetryDeploymentFromStage",             // ADR-117 §Production-ready follow-on C2; per-stage retry
	"GET /v1/deployments/{id}/url":                                      "GetDeploymentURL",                     // issue #976 / ADR-122 SAFE-RELEASES-C.2; per-deployment preview URL (deploy-N.slug.gregale.dev)
	"GET /v1/apps/{slug}/deployments/{deployment}/openapi":              "GetAppsDeploymentOpenAPIDoc",          // issue #975 item #1 / ADR-122 — captured OpenAPI doc per deployment
	"GET /v1/apps/{slug}/deployments/{deployment}/route-policy":         "GetAppsDeploymentRoutePolicySnapshot", // immutable gateway policy captured with a deployment
	"PATCH /v1/apps/{slug}/deployments/{deployment}/openapi":            "PatchAppsDeploymentOpenAPIDoc",        // manual upload; same store as cold-boot capture
	"DELETE /v1/apps/{slug}/deployments/{deployment}/openapi":           "DeleteAppsDeploymentOpenAPIDoc",       // wipe the captured doc; re-captures on next cold boot
	// MCP admission evidence and independent catalog monitoring roles.
	"GET /v1/mcp/admissions/{id}":                           "GetMCPAdmissionReceipt",
	"GET /v1/deployments/{id}/mcp-admissions":               "ListMCPAdmissionHistory",
	"GET /v1/apps/{slug}/mcp-catalog-monitor":               "GetMCPCatalogMonitor",
	"PUT /v1/apps/{slug}/mcp-catalog-monitor":               "ConfigureMCPCatalogMonitor",
	"GET /v1/mcp-connection-health":                         "GetMCPConnectionHealth",
	"GET /v1/mcp-oauth-retirements":                         "ListMCPOAuthRetirements",
	"POST /v1/mcp-oauth-retirements/{id}":                   "RecoverMCPOAuthRetirement",
	"POST /v1/apps/{slug}/mcp-catalog-monitor/oauth":        "MCPCatalogOAuth",
	"POST /v1/apps/{slug}/mcp-catalog-monitor/observations": "ReportMCPCatalogObservation",
	// ADR-426: typed MCP hosting probes and task rollout operations.
	"GET /v1/apps/{slug}/deployments/{deployment}/instances/{instance}/mcp-health": "ProbeMCPInstanceHealth",
	"POST /v1/apps/{slug}/deployments/{deployment}/instances/{instance}/mcp-probe": "ProbeMCPInstanceProtocol",
	"GET /v1/apps/{slug}/mcp-task-compatibility":                                   "GetAppMCPTaskCompatibilityReport",
	"PUT /v1/apps/{slug}/mcp-task-compatibility":                                   "PutAppMCPTaskCompatibilityReport",
	"POST /v1/deployments/{id}/mcp-task-hold/retry":                                "RetryDeploymentMCPTaskHold",
	"GET /v1/apps/{slug}/image-base":                                               "GetAppImageBase",              // literal hyphen; operationId getAppImageBase (ADR-20261127120000 amendment 1)
	"GET /v1/apps/{slug}/edge-rules/waf-emergency":                                 "GetEdgeWAFEmergency",          // literal hyphens; ADR-20261202210153
	"PUT /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion":                "SetEdgeWAFEmergencyExclusion", // exclude=true
	"DELETE /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion":             "SetEdgeWAFEmergencyExclusion", // exclude=false
	"GET /v1/apps/{slug}/edge-protection":                                          "GetAppEdgeProtection",         // literal hyphen, like env-diff; follows the spec operationId `getAppEdgeProtection`.
	"GET /v1/apps/{slug}/env-diff":                                                 "GetAppEnvDiff",                // ADR-117 PR-C: env vars + secrets × scopes matrix; matches operationId `getAppEnvDiff` (auto-derivation would produce `GetAppsSlugEnv-diff` because of the literal hyphen in the path segment — the explicit map drops the slug placeholder + the hyphen for Go SDK hygiene, mirroring the `GetAppMetrics` / `GetAppSLO` / `GetAppDataUpstream` precedent above)
	"GET /v1/apps/{slug}/openapi":                                                  "GetAppOpenAPI",                // issue #975 item #2 / ADR-126 — imported or auto-generated OpenAPI doc per app
	"POST /v1/apps/{slug}/openapi":                                                 "ImportAppOpenAPI",             // manual upload (item #2 D2/D6); persists via UpsertAppOpenAPIDoc
	"DELETE /v1/apps/{slug}/openapi":                                               "DeleteAppOpenAPI",             // idempotent wipe of the imported doc (item #2 D5 emits pg_notify)
	"POST /v1/apps/{slug}/openapi/dry-run":                                         "DryRunAppOpenAPI",             // read-only edge-rule suggestions (item #2 D3)
	"GET /v1/apps/{slug}/openapi/preview":                                          "PreviewAppOpenAPIPolicy",      // read-only declared-vs-observed route-policy preview (roadmap item 11)
	"POST /v1/apps/{slug}/openapi/apply":                                           "ApplyAppOpenAPIPolicy",        // explicit plan/confirm policy apply
	"GET /v1/apps/{slug}/openapi/diff":                                             "DiffAppOpenAPIContract",       // ADR-121 production contract gate preview
	"GET /v1/apps/{slug}/github":                                                   "GetGitHubConnection",
	"GET /v1/preview/{slug}/environment":                                           "GetPreviewEnvironmentStatus", // full recorded PR workload set, not one app's latest deployment
	"POST /v1/preview/{slug}/configuration/retry":                                  "RetryPreviewConfiguration",
	"GET /v1/first-git-previews":                                                   "ListFirstGitPreviews",
	"GET /v1/release-report":                                                       "GetReleaseReport",
	"GET /v1/unfinished":                                                           "ListUnfinished",
	"POST /v1/first-git-previews/plan":                                             "PlanFirstGitPreview",
	"POST /v1/first-git-previews/apply":                                            "ApplyFirstGitPreview",
	"POST /v1/first-git-previews/status":                                           "GetFirstGitPreviewStatus",
	"POST /v1/first-git-previews/verify":                                           "ContinueFirstGitPreview",
	"POST /v1/first-git-previews/production-tracking":                              "FirstGitProductionTracking",
	"POST /v1/first-git-previews/enable-previews":                                  "EnableFirstGitPreviewAutomation",
	"POST /v1/preview/{slug}/verify":                                               "VerifyPreview",
	"POST /v1/preview/{slug}/request":                                              "RequestPreview",
	"POST /v1/apps/{slug}/preview-request":                                         "InspectPreview",
	"POST /v1/previews/request":                                                    "InspectPreviewURL",
	"GET /v1/apps/{slug}/github/deployment-policy":                                 "GetGitHubDeploymentPolicy",
	"PATCH /v1/apps/{slug}/github/deployment-policy":                               "PatchGitHubDeploymentPolicy",
	"POST /v1/apps/{slug}/github/bind":                                             "BindGitHubConnection",
	"POST /v1/apps/{slug}/github/sync":                                             "SyncGitHubConnection",
	"DELETE /v1/apps/{slug}/github":                                                "DisconnectGitHubConnection",
	"GET /v1/deployments/{id}":                                                     "GetDeployment",
	"PATCH /v1/deployments/{id}":                                                   "PatchDeployment",                     // ADR-072 / issue #557 closure; min_instances override
	"PATCH /v1/apps/{slug}/upstreams/{id}/circuit-breaker":                         "UpdateAppDataUpstreamCircuitBreaker", // ADR-201 §3: same literal-hyphen case as env-diff above — auto-derivation yields `PatchAppsSlugUpstreamsIdCircuit-breaker`, which is not a legal Go identifier. Follows the spec operationId `updateAppDataUpstreamCircuitBreaker`.
	"DELETE /v1/deployments/{id}":                                                  "ClearDeployment",                     // ADR-124 PR-A; soft-delete (status untouched)
	"GET /v1/deployments":                                                          "ListDeployments",
	"GET /v1/deployments/latest-by-app":                                            "ListLatestDeploymentsByApp",
	"POST /v1/deployments/{id}/reorder":                                            "ReorderDeployment",        // ADR-124 PR-A; priority bump on pending deploy
	"POST /v1/apps/{slug}/deployments/{id}/cancel":                                 "CancelDeployment",         // ADR-124 PR-A; status flip + cascade
	"POST /v1/apps/{slug}/deployments/clear-obsolete":                              "ClearObsoleteDeployments", // ADR-124 PR-A; bulk soft-delete terminal rows
	// ADR-202 custom application metrics. Auto-derivation would produce
	// `GetAppsSlugCustom-metrics` because of the literal hyphen in the
	// path segment, which is not a Go identifier. Same treatment as
	// env-diff above: drop the slug placeholder and the hyphen.
	"GET /v1/apps/{slug}/custom-metrics":           "GetAppCustomMetrics",
	"PUT /v1/apps/{slug}/custom-metrics/{name}":    "PutAppCustomMetric",
	"DELETE /v1/apps/{slug}/custom-metrics/{name}": "DeleteAppCustomMetric",
	"GET /v1/apps":                                                                          "ListApps",
	"POST /v1/apps":                                                                         "CreateApp",
	"GET /v1/apps/{slug}/consumers":                                                         "ListAPIConsumers",
	"POST /v1/apps/{slug}/consumers":                                                        "CreateAPIConsumer",
	"GET /v1/apps/{slug}/consumers/{consumer_id}":                                           "GetAPIConsumer",
	"GET /v1/apps/{slug}/rate-cards":                                                        "ListAPIConsumerRateCards",
	"POST /v1/apps/{slug}/rate-cards":                                                       "CreateAPIConsumerRateCard",
	"GET /v1/apps/{slug}/rate-cards/{rate_card_id}":                                         "GetAPIConsumerRateCard",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage":                                     "GetAPIConsumerUsage",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage/quote":                               "GetAPIConsumerUsageQuote",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage-completeness":                        "GetAPIConsumerUsageCompleteness",
	"GET /v1/apps/{slug}/consumer-plans":                                                    "ListAPIConsumerPlans",
	"POST /v1/apps/{slug}/consumer-plans":                                                   "CreateAPIConsumerPlan",
	"PUT /v1/apps/{slug}/consumer-plans/{plan_id}":                                          "UpdateAPIConsumerPlanLimits",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/plan-assignments":                          "ListAPIConsumerPlanAssignments",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/plan-assignments":                         "AssignAPIConsumerPlan",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/credits":                                   "ListAPIConsumerCredits",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/credits":                                  "CreateAPIConsumerCredit",
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}/credits/{credit_id}":                    "VoidAPIConsumerCredit",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/spend-cap":                                 "GetAPIConsumerSpendCap",
	"PUT /v1/apps/{slug}/consumers/{consumer_id}/spend-cap":                                 "PutAPIConsumerSpendCap",
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}/spend-cap":                              "DeleteAPIConsumerSpendCap",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/trial":                                     "GetAPIConsumerTrial",
	"PUT /v1/apps/{slug}/consumers/{consumer_id}/trial":                                     "PutAPIConsumerTrial",
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}/trial":                                  "EndAPIConsumerTrial",
	"GET /v1/apps/{slug}/consumer-billing-policy":                                           "GetAPIConsumerBillingPolicy",
	"PUT /v1/apps/{slug}/consumer-billing-policy":                                           "PutAPIConsumerBillingPolicy",
	"DELETE /v1/apps/{slug}/consumer-billing-policy":                                        "DeleteAPIConsumerBillingPolicy",
	"GET /v1/apps/{slug}/consumer-overdue-holds":                                            "ListAPIConsumerOverdueHolds",
	"GET /v1/account/platform-tenants/{id}/trial":                                           "GetPlatformTenantTrial",
	"PUT /v1/account/platform-tenants/{id}/trial":                                           "PutPlatformTenantTrial",
	"DELETE /v1/account/platform-tenants/{id}/trial":                                        "EndPlatformTenantTrial",
	"GET /v1/account/platform-tenants/{id}/credits":                                         "ListPlatformTenantCredits",
	"POST /v1/account/platform-tenants/{id}/credits":                                        "CreatePlatformTenantCredit",
	"DELETE /v1/account/platform-tenants/{id}/credits/{credit_id}":                          "VoidPlatformTenantCredit",
	"GET /v1/account/platform-tenants/{id}/spend-cap":                                       "GetPlatformTenantSpendCap",
	"PUT /v1/account/platform-tenants/{id}/spend-cap":                                       "PutPlatformTenantSpendCap",
	"DELETE /v1/account/platform-tenants/{id}/spend-cap":                                    "DeletePlatformTenantSpendCap",
	"GET /v1/account/platform-tenant-billing-policy":                                        "GetPlatformTenantBillingPolicy",
	"PUT /v1/account/platform-tenant-billing-policy":                                        "PutPlatformTenantBillingPolicy",
	"DELETE /v1/account/platform-tenant-billing-policy":                                     "DeletePlatformTenantBillingPolicy",
	"GET /v1/account/platform-tenant-overdue-holds":                                         "ListPlatformTenantOverdueHolds",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage-alerts":                              "ListAPIConsumerUsageAlerts",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements":                          "ListAPIConsumerUsageStatements",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements":                         "CreateAPIConsumerUsageStatement",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}":           "GetAPIConsumerUsageStatement",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/finalize": "FinalizeAPIConsumerUsageStatement",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/handoff":   "GetAPIConsumerUsageStatementHandoff",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/handoff":  "ClaimAPIConsumerUsageStatement",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice":   "GetAPIConsumerUsageStatementInvoice",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice":  "ExportAPIConsumerUsageStatementInvoice",
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}":                                        "RevokeAPIConsumer",
	"GET /v1/apps/{slug}/consumers/{consumer_id}/keys":                                      "ListConsumerKeys",
	"POST /v1/apps/{slug}/consumers/{consumer_id}/keys":                                     "CreateConsumerKey",
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}/keys/{key_id}":                          "RevokeConsumerKey",
	"GET /status/slo.json":                                                                  "GetStatusSLO",
	"PATCH /v1/crons/{id}":                                                                  "UpdateCron",
	"POST /v1/crons":                                                                        "CreateCron",
	"GET /v1/crons":                                                                         "ListCrons",
	"GET /v1/crons/{id}/runs":                                                               "ListCronRuns",         // issue #791 — per-cron execution history
	"GET /v1/crons/{id}/runs/{run_id}":                                                      "GetCronCommandRun",    // command-cron execution receipt
	"POST /v1/crons/{id}/runs/{run_id}/cancel":                                              "CancelCronCommandRun", // command-cron run cancellation
	"POST /v1/crons/{id}/run":                                                               "FireCron",             // issue #791 — manual fire-now (PR-C)
	"GET /v1/cron-fire-now-requests/{request_id}":                                           "GetFireCronRequest",   // issue #791 PR-D — poll fire-now terminal state (IDOR-safe byte-identical-404)
	"GET /v1/crons/{id}":                                                                    "GetCron",              // issue #791 PR-E / ADR-090 closure — backs `gregale crons info <id>`
	"GET /v1/crons/{id}/status":                                                             "GetCronStatus",        // ADR-20261030151810
	// Issue #1184 Workstream A — run-to-completion jobs. Same
	// resource-noun convention as crons + alerts + edge-rules:
	// auto-derivation produces verb+placeholder concatenation
	// ("PostJobsNameRuns" — Swagger-style); the SDK names
	// methods after the resource noun (Job / JobRun / JobTask).
	// Matches the `gregale jobs <list|add|info|update|rm|run|
	// runs|cancel|tasks|retry|logs>` CLI surface at
	// cmd/gregale/commands_jobs.go.
	"GET /v1/jobs":                                       "ListJobs",
	"POST /v1/jobs":                                      "CreateJob",
	"POST /v1/image-runs":                                "CreateImageRun",
	"GET /v1/jobs/{name}":                                "GetJob",
	"PATCH /v1/jobs/{name}":                              "UpdateJob",
	"DELETE /v1/jobs/{name}":                             "DeleteJob",
	"POST /v1/jobs/{name}/runs":                          "CreateJobRun",
	"GET /v1/jobs/{name}/runs":                           "ListJobRuns",
	"GET /v1/jobs/{name}/runs/{id}":                      "GetJobRun",
	"GET /v1/jobs/{name}/runs/{id}/status":               "GetJobRunStatus", // ADR-20261030151810
	"POST /v1/jobs/{name}/runs/{id}/cancel":              "CancelJobRun",
	"POST /v1/jobs/{name}/runs/{id}/replay-failed":       "ReplayFailedJobRun",
	"GET /v1/jobs/{name}/runs/{id}/tasks":                "ListJobRunTasks",
	"GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/attempts": "ListJobTaskAttempts",
	"GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/artifacts/{artifact}/download": "DownloadJobArtifact",
	"POST /v1/jobs/{name}/runs/{id}/tasks/{idx}/retry":                        "RetryJobTask",
	"GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/logs":                          "GetJobTaskLogs",
	"GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/logs/stream":                   "StreamJobTaskLogs",
	// ADR-081 durable workflows. The SDK uses resource verbs while the
	// paths include app and run placeholders, so keep the mapping explicit.
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-baselines":                                        "ListStoredWorkflowLiveBaselines",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}":                             "GetStoredWorkflowLiveBaseline",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/history":                     "GetStoredWorkflowLiveBaselineHistory",
	"PUT /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/promotions/{promotion_id}":   "PromoteStoredWorkflowLiveBaseline",
	"PUT /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/retirements/{retirement_id}": "RetireStoredWorkflowLiveBaseline",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/compare/{baseline_id}":          "CompareStoredWorkflowLiveSuites",

	"POST /v1/apps/{slug}/workflows/{name}/runs":                                     "RunWorkflow",
	"GET /v1/apps/{slug}/workflows/run-starts/{name}":                                "LookupWorkflowRunStart",
	"GET /v1/apps/{slug}/workflows/runs":                                             "ListWorkflowRuns",
	"POST /v1/apps/{slug}/workflows/runs:cancel-preview":                             "PreviewUnstartedWorkflowRunCancellations",
	"POST /v1/apps/{slug}/workflows/runs:cancel-queued":                              "CancelUnstartedWorkflowRuns",
	"GET /v1/apps/{slug}/workflows/stored:publish-policy":                            "GetStoredWorkflowPublishPolicy",
	"PUT /v1/apps/{slug}/workflows/stored:publish-policy":                            "SetStoredWorkflowPublishPolicy",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-verifications":                 "ListStoredWorkflowLiveVerifications",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-suites":                        "ListStoredWorkflowLiveSuites",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}":             "GetStoredWorkflowLiveSuite",
	"PUT /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}":             "SaveStoredWorkflowLiveSuite",
	"POST /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/start":      "StartStoredWorkflowLiveSuite",
	"POST /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/advance":    "AdvanceStoredWorkflowLiveSuite",
	"POST /v1/apps/{slug}/workflows/stored/{name}/live-verifications":                "StartStoredWorkflowLiveVerification",
	"GET /v1/apps/{slug}/workflows/stored/{name}/live-verifications/{run_id}":        "GetStoredWorkflowLiveVerification",
	"POST /v1/apps/{slug}/workflows/stored/{name}/live-verifications/{run_id}/check": "CheckStoredWorkflowLiveVerification",
	"PUT /v1/apps/{slug}/workflows/stored/{name}/tests":                              "SaveStoredWorkflowTestSuite",
	"POST /v1/apps/{slug}/workflows/stored/{name}/tests/run":                         "RunStoredWorkflowTests",
	"POST /v1/apps/{slug}/workflows/stored/{name}/publish-check":                     "CheckStoredWorkflowPublication",
	"GET /v1/apps/{slug}/workflows/stored/{name}/failure-policy":                     "GetStoredWorkflowFailurePolicy",
	"PUT /v1/apps/{slug}/workflows/stored/{name}/failure-policy":                     "SetStoredWorkflowFailurePolicy",
	"POST /v1/apps/{slug}/workflows/stored/{name}/failure-policy/resume":             "ResumeStoredWorkflowFailurePause",
	"GET /v1/apps/{slug}/workflows/stored":                                           "ListStoredWorkflows",
	"GET /v1/apps/{slug}/workflows/stored/{name}":                                    "GetStoredWorkflow",
	"GET /v1/apps/{slug}/workflows/stored/{name}/health":                             "GetStoredWorkflowHealth",
	"GET /v1/apps/{slug}/workflows/stored/{name}/revisions":                          "ListStoredWorkflowRevisions",
	"GET /v1/apps/{slug}/workflows/stored/{name}/revisions/{version}":                "GetStoredWorkflowRevision",
	"POST /v1/apps/{slug}/workflows/stored/{name}/revisions/{version}/restore":       "RestoreStoredWorkflowRevision",
	"PUT /v1/apps/{slug}/workflows/stored/{name}":                                    "SaveStoredWorkflowDraft",
	"DELETE /v1/apps/{slug}/workflows/stored/{name}":                                 "DeleteStoredWorkflow",
	"POST /v1/apps/{slug}/workflows/stored:simulate":                                 "SimulateStoredWorkflow",
	"POST /v1/apps/{slug}/workflows/stored:validate":                                 "ValidateStoredWorkflow",
	"POST /v1/apps/{slug}/workflows/stored/{name}/publish":                           "PublishStoredWorkflow",
	"PUT /v1/apps/{slug}/workflows/stored/{name}/enabled":                            "SetStoredWorkflowEnabled",
	"GET /v1/apps/{slug}/workflows/schedules":                                        "ListWorkflowSchedules",
	"GET /v1/apps/{slug}/workflows/schedules/{name}/preview":                         "GetWorkflowSchedulePreview",
	"GET /v1/apps/{slug}/workflows/schedules/occurrences":                            "ListWorkflowScheduleOccurrences",
	"POST /v1/apps/{slug}/workflows/schedules/occurrences:replay-preview":            "PreviewWorkflowScheduleReplays",
	"POST /v1/apps/{slug}/workflows/schedules/occurrences:replay":                    "ReplayWorkflowScheduleOccurrences",
	"POST /v1/workflows/runs/{id}/resume":                                            "ResumeWorkflowRun",
	"GET /v1/workflows/runs/{id}/resumes":                                            "ListWorkflowResumes",
	"GET /v1/workflows/runs/{id}":                                                    "GetWorkflowRun",
	"GET /v1/workflows/runs/{id}/diagnostics":                                        "GetWorkflowRunDiagnostics",
	"GET /v1/workflows/runs/{id}/steps":                                              "ListWorkflowSteps",
	"GET /v1/workflows/runs/{id}/steps/{step}/attempts":                              "ListWorkflowStepAttempts",
	"POST /v1/workflows/runs/{id}/steps/{step}/retry":                                "RetryWorkflowStep",
	"GET /v1/workflows/runs/{id}/callbacks":                                          "ListWorkflowCallbacks",
	"POST /v1/workflows/runs/{id}/callbacks/{callback_id}":                           "CompleteWorkflowCallback",
	"PUT /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding":            "PutWorkflowCallbackWebhookBinding",
	"GET /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding":            "GetWorkflowCallbackWebhookBinding",
	"DELETE /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding":         "DeleteWorkflowCallbackWebhookBinding",
	"POST /v1/workflows/runs/{id}/events":                                            "SendWorkflowEvent",
	"POST /v1/workflows/runs/{id}/cancel":                                            "CancelWorkflowRun",
	"POST /v1/apps/{slug}/events/verify-publication":                                 "VerifyAppEventPublication",
	"GET /v1/apps/{slug}/events/publish-status":                                      "GetAppEventPublishStatus",
	"POST /v1/apps/{slug}/events:publish":                                            "PublishAppEvent",
	"POST /v1/events:publish-batch":                                                  "PublishEventBatch",
	"POST /v1/events:publish":                                                        "PublishEvent",
	"POST /v1/events:preview":                                                        "PreviewEvent",
	"POST /v1/event-schemas":                                                         "RegisterEventSchema",
	"GET /v1/event-schemas":                                                          "ListEventSchemas",
	"GET /v1/usage/summary":                                                          "UsageSummary",
	"GET /v1/usage":                                                                  "GetUsage",
	"GET /v1/usage/daily":                                                            "UsageDaily",
	"GET /v1/usage/storage":                                                          "StorageUsage",
	"GET /v1/invoices":                                                               "ListInvoices",
	"GET /v1/billing/focus":                                                          "ExportFOCUSInvoices",
	"POST /v1/invoices/{id}/refresh":                                                 "RefreshInvoiceFacts",
	"POST /v1/invoices/backfill":                                                     "BackfillInvoiceHistory",
	"POST /v1/invocations/{id}/replay":                                               "ReplayInvocation", // issue #315 — re-issue a failed/dead_letter invocation
	"GET /v1/apps/{slug}/secrets":                                                    "ListSecrets",
	"GET /v1/domains":                                                                "ListDomains",
	"POST /v1/domains":                                                               "CreateDomain",

	// Issue #396 / ADR-045 PR 3 — alert rules. The auto-derivation
	// would produce names with literal hyphens for the rotate-secret
	// action ("PostAppsSlugAlertsIdRotate-secret"); the SDK verb is
	// "RotateAlertRuleSecret" so the explicit map drops the hyphen.
	// The other 5 entries exist because the SDK names them after the
	// resource noun (AlertRule) rather than the path placeholder
	// concatenation (AppsSlugAlerts) — same convention as crons.
	"GET /v1/apps/{slug}/alerts":         "ListAlertRules",
	"POST /v1/apps/{slug}/alerts":        "CreateAlertRule",
	"GET /v1/apps/{slug}/alerts/{id}":    "GetAlertRule",
	"PATCH /v1/apps/{slug}/alerts/{id}":  "UpdateAlertRule",
	"DELETE /v1/apps/{slug}/alerts/{id}": "DeleteAlertRule",
	// ADR-749 notification channels (hyphenated resource).
	"GET /v1/notification-channels":            "ListNotificationChannels",
	"POST /v1/notification-channels":           "CreateNotificationChannel",
	"GET /v1/notification-channels/{id}":       "GetNotificationChannel",
	"PATCH /v1/notification-channels/{id}":     "UpdateNotificationChannel",
	"DELETE /v1/notification-channels/{id}":    "DeleteNotificationChannel",
	"POST /v1/notification-channels/{id}/test": "TestNotificationChannel",
	// ADR-747 customer SLOs are named after the resource noun.
	"GET /v1/apps/{slug}/slos":         "ListSLOs",
	"POST /v1/apps/{slug}/slos":        "CreateSLO",
	"GET /v1/apps/{slug}/slos/{id}":    "GetSLO",
	"DELETE /v1/apps/{slug}/slos/{id}": "DeleteSLO",
	// ADR-748 synthetic checks are named after the resource noun.
	"GET /v1/apps/{slug}/protection":                 "GetAppProtection",
	"PUT /v1/apps/{slug}/protection":                 "SetAppProtection",
	"GET /v1/apps/{slug}/synthetics":                 "ListSyntheticChecks",
	"POST /v1/apps/{slug}/synthetics":                "CreateSyntheticCheck",
	"GET /v1/apps/{slug}/synthetics/{id}":            "GetSyntheticCheck",
	"PATCH /v1/apps/{slug}/synthetics/{id}":          "UpdateSyntheticCheck",
	"DELETE /v1/apps/{slug}/synthetics/{id}":         "DeleteSyntheticCheck",
	"POST /v1/apps/{slug}/alerts/{id}/rotate-secret": "RotateAlertRuleSecret",
	// ADR-123 PR-D — operator pane for one rule's recent
	// alert_deliveries rows. ?include_test=true toggles the IsTest
	// discriminator; the SDK method reflects the boolean
	// explicitly so callers don't have to hand-craft URL params.
	"GET /v1/apps/{slug}/alerts/{id}/deliveries": "ListAlertRuleDeliveries",

	// Issue #1233 / ADR-123 — alert-preset catalog. Auto-derivation
	// would produce Swagger-style names ("GetAlert-presets",
	// "PostAppsSlugAlert-presetsNameEnable") because the path uses
	// a literal hyphen; the SDK names methods after the resource
	// noun (AlertPreset) — same convention as edge-rules and
	// throttle-suggestions above.
	"GET /v1/alert-presets":                            "ListAlertPresets",
	"POST /v1/apps/{slug}/alert-presets/{name}/enable": "EnableAlertPreset",
	// Issue #1233 / ADR-123 PR-C commit 2 — test-fire an
	// instantiated alert_preset rule against the customer's
	// webhook URL. Same hyphenated-path rationale as the /enable
	// sibling: auto-derivation would produce Swagger-style
	// "PostAppsSlugAlert-presetsNameTest" instead of a noun-based
	// method name.
	"POST /v1/apps/{slug}/alert-presets/{name}/test": "TestAlertPreset",

	// Issue #975 item #4 / ADR-129 — CORS presets. Same hyphen
	// pattern as alert-presets and edge-rules: auto-derivation
	// produces Swagger-style "GetCors-presets" because the path
	// uses a literal hyphen; the SDK names methods after the
	// resource noun (CorsPreset) — same convention as the
	// three precedents above.
	"GET /v1/cors-presets":         "ListCorsPresets",
	"POST /v1/cors-presets":        "CreateCorsPreset",
	"GET /v1/cors-presets/{id}":    "GetCorsPreset",
	"PATCH /v1/cors-presets/{id}":  "UpdateCorsPreset",
	"DELETE /v1/cors-presets/{id}": "DeleteCorsPreset",

	// ADR-089 (planned) — edge rules. The auto-derivation would
	// produce Swagger-style names ("GetAppsSlugEdge-rules",
	// "GetEdge-rules", "PostAppsSlugEdge-rules") because the path
	// uses a literal hyphen; the SDK names methods after the
	// resource noun (EdgeRule) — same convention as crons and
	// alerts above.
	"GET /v1/edge-rules":              "ListEdgeRules",
	"GET /v1/apps/{slug}/edge-rules":  "ListEdgeRulesForApp",
	"POST /v1/apps/{slug}/edge-rules": "CreateEdgeRule",
	"GET /v1/edge-rules/{id}":         "GetEdgeRule",
	"PATCH /v1/edge-rules/{id}":       "UpdateEdgeRule",
	"DELETE /v1/edge-rules/{id}":      "DeleteEdgeRule",

	"POST /v1/apps/{slug}/edge-rules/{id}/cache-check":                            "CheckEdgeRuleCache",
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-inspect":                          "InspectEdgeRuleCache",
	"GET /v1/apps/{slug}/cache-saved-checks":                                      "ListCacheSavedChecks",
	"POST /v1/apps/{slug}/cache-saved-checks":                                     "CreateCacheSavedCheck",
	"POST /v1/apps/{slug}/cache-saved-checks/{check_id}/run":                      "RunCacheSavedCheck",
	"PATCH /v1/apps/{slug}/cache-saved-checks/{check_id}":                         "SetCacheSavedCheckVersion",
	"DELETE /v1/apps/{slug}/cache-saved-checks/{check_id}":                        "DeleteCacheSavedCheck",
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh":                          "CreateCacheRefresh",
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck":     "RecheckCacheRefresh",
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck-all": "RecheckAllCacheRefreshRoutes",
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/save-check":  "SaveCacheRefreshCheck",
	"GET /v1/apps/{slug}/edge-rules/{id}/cache-refresh":                           "GetCacheRefresh",
	"GET /v1/apps/{slug}/cache-refresh-plan":                                      "GetCacheDeployPlan",
	"PUT /v1/apps/{slug}/cache-refresh-plan":                                      "SetCacheDeployPlan",
	"PATCH /v1/apps/{slug}/cache-refresh-plan":                                    "SetCacheWakeRefillPause",
	"GET /v1/apps/{slug}/deployments/{deployment}/cache-refresh":                  "GetDeploymentCacheRefresh",
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-refresh":                 "RetryDeploymentCacheRefresh",
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight":               "CheckDeploymentCache",
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/start":         "StartDeploymentCacheCandidate",
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/prepare":       "PrepareDeploymentCache",
	"GET /v1/apps/{slug}/deployments/{deployment}/cache-preflight/edge-readiness": "GetDeploymentCacheStaging",
	// ADR-961 §2 — rule-set versions and rollback.
	"GET /v1/apps/{slug}/edge-rules/versions":           "ListEdgeRuleSetVersions",
	"GET /v1/apps/{slug}/edge-rules/versions/{version}": "GetEdgeRuleSetVersion",
	"POST /v1/apps/{slug}/edge-rules/rollback":          "RollbackEdgeRules",
	"GET /v1/apps/{slug}/edge-rules/stats":              "GetEdgeRuleStats",
	"GET /v1/apps/{slug}/edge-rules/suggestions":        "GetEdgeRuleRecipeSuggestions",
	"GET /v1/apps/{slug}/edge-rules/events":             "ListEdgeRuleEvents",
	"GET /v1/apps/{slug}/edge-rules/waf-review":         "GetEdgeWAFReview",
	"POST /v1/edge-rules/{id}/waf-exclusions":           "UpdateEdgeWAFExclusions",
	"GET /v1/edge-rule-lists":                           "ListEdgeRuleLists",
	"POST /v1/edge-rule-lists":                          "CreateEdgeRuleList",
	"GET /v1/edge-rule-lists/{name}":                    "GetEdgeRuleList",
	"PATCH /v1/edge-rule-lists/{name}":                  "UpdateEdgeRuleList",
	"DELETE /v1/edge-rule-lists/{name}":                 "DeleteEdgeRuleList",
	// ADR-091 D20.5 amendment / issue #881 — per-route throttle
	// recommender. Auto-derivation would produce
	// "GetAppsSlugThrottle-suggestions" (literal hyphen) due to the
	// path's webhook-model naming; the SDK verb is the noun
	// "ThrottleSuggestions" so the explicit map drops the hyphen.
	"GET /v1/apps/{slug}/throttle-suggestions": "GetAppThrottleSuggestions",

	// Issue #476 / ADR-076 — outbound webhook subscriptions. Same
	// pattern as alerts: the SDK names the methods after the resource
	// noun (AppWebhook / AppWebhookDelivery) rather than the path
	// placeholder concatenation, and the rotate-secret + retry
	// routes need explicit pinning to drop the literal hyphen that
	// the auto-derivation would preserve.
	"GET /v1/apps/{slug}/webhooks":                                                        "ListAppWebhooks",
	"POST /v1/apps/{slug}/webhooks":                                                       "CreateAppWebhook",
	"GET /v1/apps/{slug}/webhooks/{id}":                                                   "GetAppWebhook",
	"PATCH /v1/apps/{slug}/webhooks/{id}":                                                 "UpdateAppWebhook",
	"DELETE /v1/apps/{slug}/webhooks/{id}":                                                "DeleteAppWebhook",
	"POST /v1/apps/{slug}/webhooks/{id}/data-change-test":                                 "TestAppWebhookDataChange", // ADR-20261130140000 sample data_api.change delivery
	"GET /v1/apps/{slug}/data-api/mcp":                                                    "DataAPIMCPSettings",       // ADR-20261129150000 MCP data tools
	"PUT /v1/apps/{slug}/data-api/mcp":                                                    "EnableDataAPIMCP",
	"DELETE /v1/apps/{slug}/data-api/mcp":                                                 "DisableDataAPIMCP",
	"POST /v1/apps/{slug}/data-api/mcp/read":                                              "DataAPIMCP", // route picks read/write/delete
	"POST /v1/apps/{slug}/data-api/mcp/write":                                             "DataAPIMCP",
	"POST /v1/apps/{slug}/data-api/mcp/delete":                                            "DataAPIMCP",
	"GET /v1/apps/{slug}/data-api/mcp/agents":                                             "DataAPIMCPAgents", // ADR-20261205134954 agent scopes
	"PUT /v1/apps/{slug}/data-api/mcp/agents/{name}":                                      "PutDataAPIMCPAgent",
	"DELETE /v1/apps/{slug}/data-api/mcp/agents/{name}":                                   "DeleteDataAPIMCPAgent",
	"PUT /v1/apps/{slug}/data-api/mcp/agents-mode":                                        "SetDataAPIMCPAgentsMode",
	"GET /v1/apps/{slug}/environments/{environment}/data-api/mcp":                         "DataAPIMCPSettingsIn", // ADR-590 am. 2026-12-18 stage keys
	"PUT /v1/apps/{slug}/environments/{environment}/data-api/mcp":                         "EnableDataAPIMCPIn",
	"DELETE /v1/apps/{slug}/environments/{environment}/data-api/mcp":                      "DisableDataAPIMCPIn",
	"POST /v1/apps/{slug}/environments/{environment}/data-api/mcp/read":                   "DataAPIMCPIn",
	"POST /v1/apps/{slug}/environments/{environment}/data-api/mcp/write":                  "DataAPIMCPIn",
	"POST /v1/apps/{slug}/environments/{environment}/data-api/mcp/delete":                 "DataAPIMCPIn",
	"GET /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents":                  "DataAPIMCPAgentsIn",
	"PUT /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}":           "PutDataAPIMCPAgentIn",
	"DELETE /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}":        "DeleteDataAPIMCPAgentIn",
	"PUT /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents-mode":             "SetDataAPIMCPAgentsModeIn",
	"POST /v1/apps/{slug}/webhooks/{id}/rotate-secret":                                    "RotateAppWebhookSecret",
	"GET /v1/apps/{slug}/webhooks/{id}/deliveries":                                        "ListAppWebhookDeliveries",
	"POST /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/retry":                           "RetryAppWebhookDelivery",
	"POST /v1/apps/{slug}/outbox":                                                         "DeliverAppEvent",
	"GET /v1/account/release-webhooks":                                                    "ListAccountReleaseWebhooks",
	"POST /v1/account/release-webhooks":                                                   "CreateAccountReleaseWebhook",
	"GET /v1/account/release-webhooks/{id}":                                               "GetAccountReleaseWebhook",
	"PATCH /v1/account/release-webhooks/{id}":                                             "UpdateAccountReleaseWebhook",
	"DELETE /v1/account/release-webhooks/{id}":                                            "DeleteAccountReleaseWebhook",
	"POST /v1/account/release-webhooks/{id}/rotate-secret":                                "RotateAccountReleaseWebhookSecret",
	"GET /v1/account/release-webhooks/{id}/deliveries":                                    "ListAccountReleaseWebhookDeliveries",
	"POST /v1/account/release-webhooks/{id}/deliveries/{did}/retry":                       "RetryAccountReleaseWebhookDelivery",
	"GET /v1/account/platform-tenants":                                                    "ListPlatformTenants",
	"POST /v1/account/platform-tenants":                                                   "CreatePlatformTenant",
	"POST /v1/account/platform-tenants/apply":                                             "ApplyPlatformTenant",
	"POST /v1/account/platform-tenants/{id}/reconciliation-plan":                          "PlanPlatformTenantReconciliation",
	"POST /v1/account/platform-tenants/{id}/offboarding-plan":                             "PlanPlatformTenantOffboarding",
	"POST /v1/account/platform-tenants/{id}/offboarding-plan/apply":                       "ApplyPlatformTenantOffboarding",
	"GET /v1/account/platform-tenants/{id}/offboardings":                                  "ListPlatformTenantOffboardingReceipts",
	"GET /v1/account/platform-tenants/{id}/offboardings/{receipt_id}":                     "GetPlatformTenantOffboardingReceipt",
	"GET /v1/account/platform-tenants/{id}":                                               "GetPlatformTenant",
	"GET /v1/account/platform-tenants/{id}/activation":                                    "GetPlatformTenantActivation",
	"GET /v1/account/platform-tenants/{id}/request-budget":                                "GetPlatformTenantRequestBudget",
	"PUT /v1/account/platform-tenants/{id}/request-budget":                                "SetPlatformTenantRequestBudget",
	"GET /v1/account/platform-tenants/{id}/hostname-policy":                               "GetPlatformTenantHostnamePolicy",
	"PUT /v1/account/platform-tenants/{id}/hostname-policy":                               "SetPlatformTenantHostnamePolicy",
	"GET /v1/account/platform-tenants/{id}/activity":                                      "ListPlatformTenantActivity",
	"GET /v1/account/platform-tenants/{id}/rate-cards":                                    "ListPlatformTenantRateCards",
	"POST /v1/account/platform-tenants/{id}/rate-cards":                                   "CreatePlatformTenantRateCard",
	"GET /v1/account/platform-tenant-plans":                                               "ListPlatformTenantPlans",
	"POST /v1/account/platform-tenant-plans":                                              "CreatePlatformTenantPlan",
	"GET /v1/account/platform-tenant-plans/{plan_id}":                                     "GetPlatformTenantPlan",
	"PUT /v1/account/platform-tenant-plans/{plan_id}":                                     "UpdatePlatformTenantPlan",
	"GET /v1/account/platform-tenant-features":                                            "ListPlatformTenantFeatures",
	"POST /v1/account/platform-tenant-features":                                           "CreatePlatformTenantFeature",
	"PATCH /v1/account/platform-tenant-features/{key}":                                    "RenamePlatformTenantFeature",
	"DELETE /v1/account/platform-tenant-features/{key}":                                   "DeletePlatformTenantFeature",
	"GET /v1/apps/{slug}/tenant-feature-routes":                                           "ListPlatformTenantFeatureRoutes",
	"POST /v1/apps/{slug}/tenant-feature-routes":                                          "CreatePlatformTenantFeatureRoute",
	"DELETE /v1/apps/{slug}/tenant-feature-routes/{route_id}":                             "DeletePlatformTenantFeatureRoute",
	"GET /v1/account/platform-tenants/{id}/features":                                      "GetPlatformTenantFeatures",
	"PUT /v1/account/platform-tenants/{id}/feature-grants/{key}":                          "GrantPlatformTenantFeature",
	"DELETE /v1/account/platform-tenants/{id}/feature-grants/{key}":                       "RevokePlatformTenantFeature",
	"GET /v1/account/platform-tenants/{id}/plan-assignments":                              "ListPlatformTenantPlanAssignments",
	"POST /v1/account/platform-tenants/{id}/plan-assignments":                             "AssignPlatformTenantPlan",
	"POST /v1/account/platform-tenants/{id}/upgrade-link":                                 "MintPlatformTenantUpgradeLink",
	"GET /v1/platform-tenant-self/health":                                                 "GetPlatformTenantSelfHealth",
	"GET /v1/platform-tenant-self/features":                                               "GetPlatformTenantSelfFeatures",
	"GET /v1/platform-tenant-self/plan":                                                   "GetPlatformTenantSelfPlan",
	"POST /v1/platform-tenant-self/plan-changes":                                          "ChangePlatformTenantSelfPlan",
	"GET /v1/platform-tenant-upgrade/plans":                                               "GetPlatformTenantUpgrade",
	"POST /v1/platform-tenant-upgrade/plan-changes":                                       "ChangePlatformTenantUpgrade",
	"GET /v1/account/platform-tenants/{id}/credentials":                                   "ListPlatformTenantCredentials",
	"POST /v1/account/platform-tenants/{id}/credentials/apply":                            "ApplyPlatformTenantCredentials",
	"GET /v1/account/platform-tenants/{id}/credential-policy":                             "GetPlatformTenantCredentialPolicy",
	"PUT /v1/account/platform-tenants/{id}/credential-policy":                             "SetPlatformTenantCredentialPolicy",
	"GET /v1/account/platform-tenants/{id}/consumer-provisioning-policy":                  "GetPlatformTenantConsumerProvisioningPolicy",
	"PUT /v1/account/platform-tenants/{id}/consumer-provisioning-policy":                  "SetPlatformTenantConsumerProvisioningPolicy",
	"GET /v1/account/platform-tenants/{id}/access-tokens":                                 "ListPlatformTenantAccessTokens",
	"POST /v1/account/platform-tenants/{id}/access-tokens":                                "CreatePlatformTenantAccessToken",
	"DELETE /v1/account/platform-tenants/{id}/access-tokens/{token_id}":                   "RevokePlatformTenantAccessToken",
	"PATCH /v1/account/platform-tenants/{id}":                                             "SetPlatformTenantStatus",
	"POST /v1/account/platform-tenants/{id}/consumers":                                    "LinkPlatformTenantConsumer",
	"POST /v1/account/platform-tenants/{id}/surfaces":                                     "LinkPlatformTenantSurface",
	"GET /v1/account/platform-tenants/{id}/usage":                                         "GetPlatformTenantUsage",
	"POST /v1/account/platform-tenants/{tenant_id}/apps/{slug}/workflows/{name}/runs":     "CreateTenantWorkflowRun",
	"GET /v1/platform-tenant-self/activation":                                             "GetPlatformTenantSelfActivation",
	"GET /v1/platform-tenant-self/usage":                                                  "GetPlatformTenantSelfUsage",
	"GET /v1/platform-tenant-self/apps/{slug}/events/receipts/{event_id}":                 "GetPlatformTenantSelfEventReceipt",
	"GET /v1/platform-tenant-self/apps/{slug}/workflows/runs":                             "ListPlatformTenantSelfWorkflowRuns",
	"GET /v1/platform-tenant-self/apps/{slug}/workflows/schedules":                        "ListTenantWorkflowSchedules",
	"GET /v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}/preview":         "GetPlatformTenantSelfWorkflowSchedulePreview",
	"GET /v1/platform-tenant-self/workflows/runs/{id}/callbacks":                          "ListPlatformTenantSelfWorkflowCallbacks",
	"POST /v1/platform-tenant-self/apps/{slug}/events:publish":                            "PublishPlatformTenantSelfEvent",
	"POST /v1/platform-tenant-self/workflows/runs/{id}/callbacks/{callback_id}":           "CompletePlatformTenantSelfWorkflowCallback",
	"POST /v1/platform-tenant-self/workflows/runs/{id}/events":                            "SendPlatformTenantSelfWorkflowEvent",
	"PUT /v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}":                 "UpdateTenantWorkflowSchedule",
	"POST /v1/platform-tenant-self/apps/{slug}/workflows/{name}/runs":                     "CreatePlatformTenantSelfWorkflowRun",
	"GET /v1/platform-tenant-self/workflows/runs/{id}":                                    "GetPlatformTenantSelfWorkflowRun",
	"GET /v1/platform-tenant-self/workflows/runs/{id}/diagnostics":                        "GetPlatformTenantSelfWorkflowRunDiagnostics",
	"POST /v1/platform-tenant-self/workflows/runs/{id}/cancel":                            "CancelPlatformTenantSelfWorkflowRun",
	"POST /v1/platform-tenant-self/workflows/runs/{id}/resume":                            "ResumePlatformTenantSelfWorkflowRun",
	"GET /v1/platform-tenant-self/invocations/{id}":                                       "GetPlatformTenantSelfInvocation",
	"POST /v1/platform-tenant-self/invocations/{id}/cancel":                               "CancelPlatformTenantSelfInvocation",
	"POST /v1/platform-tenant-self/invocations/{id}/replay":                               "ReplayPlatformTenantSelfInvocation",
	"POST /v1/platform-tenant-self/hostnames":                                             "CreatePlatformTenantSelfHostname",
	"GET /v1/platform-tenant-self/usage-statements":                                       "ListPlatformTenantSelfStatements",
	"GET /v1/platform-tenant-self/usage-statements/{statement_id}":                        "GetPlatformTenantSelfStatement",
	"GET /v1/platform-tenant-self/consumers":                                              "ListPlatformTenantSelfConsumers",
	"POST /v1/platform-tenant-self/consumers":                                             "CreatePlatformTenantSelfConsumer",
	"POST /v1/platform-tenant-self/consumers/apply":                                       "ApplyPlatformTenantSelfConsumers",
	"POST /v1/platform-tenant-self/consumers/revoke":                                      "RevokePlatformTenantSelfConsumers",
	"GET /v1/platform-tenant-self/credentials":                                            "ListPlatformTenantSelfCredentials",
	"POST /v1/platform-tenant-self/credentials/apply":                                     "ApplyPlatformTenantSelfCredentials",
	"GET /v1/account/platform-tenants/{id}/usage-statements":                              "ListPlatformTenantStatements",
	"POST /v1/account/platform-tenants/{id}/usage-statements":                             "CreatePlatformTenantStatement",
	"GET /v1/account/platform-tenants/{id}/usage-statements/{statement_id}":               "GetPlatformTenantStatement",
	"POST /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/finalize":     "FinalizePlatformTenantStatement",
	"GET /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/handoff":       "GetPlatformTenantStatementHandoff",
	"POST /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/handoff":      "ClaimPlatformTenantStatement",
	"GET /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/invoice":       "GetPlatformTenantStatementInvoice",
	"POST /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/invoice":      "ExportPlatformTenantStatementInvoice",
	"GET /v1/account/billing-connections/{provider}":                                      "GetBillingConnection",
	"PUT /v1/account/billing-connections/{provider}":                                      "PutBillingConnection",
	"DELETE /v1/account/billing-connections/{provider}":                                   "DeleteBillingConnection",
	"POST /v1/account/billing-runs":                                                       "CreateBillingRun",
	"GET /v1/account/billing-runs":                                                        "ListBillingRuns",
	"GET /v1/account/billing-runs/{id}":                                                   "GetBillingRun",
	"GET /v1/account/billing-runs/{id}/items":                                             "ListBillingRunItems",
	"GET /v1/account/billing-run-schedule":                                                "GetBillingRunSchedule",
	"PUT /v1/account/billing-run-schedule":                                                "PutBillingRunSchedule",
	"DELETE /v1/account/billing-run-schedule":                                             "DeleteBillingRunSchedule",
	"GET /v1/account/statement-invoices":                                                  "ListStatementInvoices",
	"GET /v1/consumer-billing/{slug}":                                                     "GetConsumerBillingSummary",
	"GET /v1/consumer-billing/{slug}/usage":                                               "GetConsumerBillingUsage",
	"GET /v1/consumer-billing/{slug}/statements":                                          "ListConsumerBillingStatements",
	"GET /v1/apps/{slug}/consumer-credit-packs":                                           "GetConsumerCreditPackSettings",
	"PUT /v1/apps/{slug}/consumer-credit-packs":                                           "PutConsumerCreditPackSettings",
	"GET /v1/consumer-billing/{slug}/credit-packs":                                        "ListConsumerCreditPacks",
	"POST /v1/consumer-billing/{slug}/credit-purchases":                                   "CreateConsumerCreditPurchase",
	"GET /v1/consumer-billing/{slug}/credit-purchases/{purchase_id}":                      "GetConsumerCreditPurchase",
	"GET /v1/consumer-billing/{slug}/plans":                                               "ListConsumerBillingPlans",
	"PUT /v1/consumer-billing/{slug}/plan":                                                "ChangeConsumerBillingPlan",
	"POST /v1/consumer-billing/{slug}/portal":                                             "CreateConsumerBillingPortalSession",
	"POST /v1/consumer-billing/{slug}/close":                                              "CloseConsumerBillingAccount",
	"GET /v1/apps/{slug}/consumer-signup":                                                 "GetConsumerSignup",
	"PUT /v1/apps/{slug}/consumer-signup":                                                 "PutConsumerSignup",
	"DELETE /v1/apps/{slug}/consumer-signup":                                              "DeleteConsumerSignup",
	"GET /v1/apps/{slug}/consumer-signups":                                                "ListConsumerSignups",
	"GET /v1/apps/{slug}/mcp-stats":                                                       "GetMCPSellerStats",
	"GET /v1/apps/{slug}/consumer-email":                                                  "GetMCPConsumerEmail",
	"PUT /v1/apps/{slug}/consumer-email":                                                  "PutMCPConsumerEmail",
	"GET /v1/apps/{slug}/mcp-status":                                                      "GetMCPServerStatus",
	"GET /v1/apps/{slug}/mcp-listing":                                                     "GetMCPListing",
	"PUT /v1/apps/{slug}/mcp-listing":                                                     "PutMCPListing",
	"DELETE /v1/apps/{slug}/mcp-listing":                                                  "DeleteMCPListing",
	"GET /v1/apps/{slug}/mcp-contract":                                                    "GetMCPContract",
	"POST /v1/apps/{slug}/mcp-contract/overrides":                                         "CreateMCPContractOverride",
	"GET /v1/consumer-signup/{slug}/listing":                                              "GetPublicMCPListing",
	"GET /v1/consumer-signup/{slug}/server.json":                                          "GetMCPListingServerJSON",
	"GET /v1/apps/{slug}/consumer-identities":                                             "ListConsumerIdentities",
	"DELETE /v1/apps/{slug}/consumer-identities/{id}":                                     "DeleteConsumerIdentity",
	"GET /v1/consumer-signup/{slug}/upgrade/plans":                                        "GetConsumerUpgrade",
	"POST /v1/consumer-signup/{slug}/upgrade":                                             "StartConsumerUpgrade",
	"POST /v1/consumer-signup/{slug}/upgrade/complete":                                    "CompleteConsumerUpgrade",
	"GET /v1/consumer-signup/{slug}":                                                      "GetConsumerSignupForm",
	"POST /v1/consumer-signup/{slug}":                                                     "CreateConsumerSignup",
	"POST /v1/consumer-signup/{slug}/signups/{signup}/complete":                           "CompleteConsumerSignup",
	"GET /v1/apps/{slug}/consumer-credential-fields":                                      "ListConsumerCredentialFields",
	"PUT /v1/apps/{slug}/consumer-credential-fields/{name}":                               "PutConsumerCredentialField",
	"DELETE /v1/apps/{slug}/consumer-credential-fields/{name}":                            "DeleteConsumerCredentialField",
	"GET /v1/consumer-credentials/{slug}":                                                 "ConsumerCredentials",
	"PUT /v1/consumer-credentials/{slug}/{name}":                                          "PutConsumerCredential",
	"DELETE /v1/consumer-credentials/{slug}/{name}":                                       "DeleteConsumerCredential",
	"GET /v1/consumer-team/{slug}/members":                                                "ConsumerTeam",
	"POST /v1/consumer-team/{slug}/members":                                               "InviteConsumerTeamMember",
	"PATCH /v1/consumer-team/{slug}/members/{member_id}":                                  "UpdateConsumerTeamMember",
	"DELETE /v1/consumer-team/{slug}/members/{member_id}":                                 "RemoveConsumerTeamMember",
	"POST /v1/consumer-team/{slug}/transfer":                                              "TransferConsumerTeam",
	"GET /v1/consumer-team/{slug}/usage":                                                  "ConsumerTeamUsage",
	"POST /v1/consumer-signup/{slug}/join":                                                "JoinConsumerTeam",
	"GET /v1/consumer-signup/{slug}/credentials/state":                                    "ConsumerCredentialPageState",
	"PUT /v1/consumer-signup/{slug}/credentials/{name}":                                   "PutConsumerCredentialFromPage",
	"DELETE /v1/consumer-signup/{slug}/credentials/{name}":                                "DeleteConsumerCredentialFromPage",
	"GET /v1/account/platform-tenants/{id}/webhooks":                                      "ListPlatformTenantWebhooks",
	"POST /v1/account/platform-tenants/{id}/webhooks":                                     "CreatePlatformTenantWebhook",
	"GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}":                         "GetPlatformTenantWebhook",
	"PATCH /v1/account/platform-tenants/{id}/webhooks/{webhook_id}":                       "UpdatePlatformTenantWebhook",
	"DELETE /v1/account/platform-tenants/{id}/webhooks/{webhook_id}":                      "DeletePlatformTenantWebhook",
	"POST /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/rotate-secret":          "RotatePlatformTenantWebhookSecret",
	"GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries":              "ListPlatformTenantWebhookDeliveries",
	"POST /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries/{did}/retry": "RetryPlatformTenantWebhookDelivery",

	// Completed outbound delivery history is shared by all three webhook scopes.
	"GET /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/attempts":                           "ListAppWebhookDeliveryAttempts",
	"GET /v1/account/release-webhooks/{id}/deliveries/{did}/attempts":                       "ListAccountReleaseWebhookDeliveryAttempts",
	"GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries/{did}/attempts": "ListPlatformTenantWebhookDeliveryAttempts",
	"GET /v1/apps/{slug}/webhooks/{id}/health":                                              "GetAppWebhookDeliveryHealth",
	"GET /v1/account/release-webhooks/{id}/health":                                          "GetAccountReleaseWebhookDeliveryHealth",
	"GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/health":                    "GetPlatformTenantWebhookDeliveryHealth",

	// ADR-212 — signature-verified durable inbound webhook configuration.
	// The provider-facing /v1/hooks route is excluded above because it is not
	// a bearer-auth SDK operation.
	"PUT /v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding":             "PutWebhookWorkflowBinding",
	"GET /v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding":             "GetWebhookWorkflowBinding",
	"DELETE /v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding":          "DeleteWebhookWorkflowBinding",
	"PUT /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding":            "PutOperationWebhookBinding",
	"GET /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding":            "GetOperationWebhookBinding",
	"DELETE /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding":         "DeleteOperationWebhookBinding",
	"GET /v1/apps/{slug}/inbound-webhooks/{id}/workflow-receipts/{event_id}": "GetWebhookWorkflowReceipt",
	"GET /v1/apps/{slug}/inbound-webhooks":                                   "ListInboundWebhookEndpoints",
	"POST /v1/apps/{slug}/inbound-webhooks":                                  "CreateInboundWebhookEndpoint",
	"GET /v1/apps/{slug}/inbound-webhooks/{id}":                              "GetInboundWebhookEndpoint",
	"PATCH /v1/apps/{slug}/inbound-webhooks/{id}":                            "UpdateInboundWebhookEndpoint",
	"DELETE /v1/apps/{slug}/inbound-webhooks/{id}":                           "DeleteInboundWebhookEndpoint",

	// ADR-369 — expanded managed realtime routes use the public client names.
	// Read-progress, mutation, and pause helpers select their route via arguments.
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/reducer":                                "DeleteManagedRealtimeReducer",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages/{message_id}":         "MutateManagedRealtimeMessage",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}":                "CancelManagedRealtimeSchedule",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/snapshot":                               "DeleteManagedRealtimeChannelSnapshot",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/{message_id}":                             "MutateManagedRealtimeMessage",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/push/devices/{device}":                                     "DeleteManagedRealtimePushDevice",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/push/notifications/{message_id}":                           "CancelManagedRealtimeNotification",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/read-progress":                             "ManagedRealtimeReadProgress",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/reducer":                                   "GetManagedRealtimeReducer",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules":                                 "ListManagedRealtimeSchedules",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/history":           "GetManagedRealtimeScheduleHistory",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schemas/{event_type}/{version}":            "GetManagedRealtimeEventSchema",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/snapshot":                                  "GetManagedRealtimeChannelSnapshot",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox":                                             "ReadManagedRealtimeInbox",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/read-progress":                               "ManagedRealtimeReadProgress",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/messages/{message_id}/receipt":                     "GetManagedRealtimePrincipalReceipt",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/push/deliveries":                                              "ListManagedRealtimePushDeliveries",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/push/devices":                                                 "ListManagedRealtimePushDevices",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/push/notifications/{message_id}/timeline":                     "ListManagedRealtimeNotificationTimeline",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/push/preferences":                                             "GetManagedRealtimeNotificationPreferences",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/push/providers":                                               "ListManagedRealtimePushProviders",
	"PATCH /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages/{message_id}":          "MutateManagedRealtimeMessage",
	"PATCH /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}":                 "RescheduleManagedRealtimeSchedule",
	"PATCH /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/{message_id}":                              "MutateManagedRealtimeMessage",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/activity-scopes/{activity_scope}/signals": "PublishManagedRealtimeScopedSignal",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/publish-batch":                            "PublishManagedRealtimeChannelBatch",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/read-progress":                            "ManagedRealtimeReadProgress",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/groups/{group}/{group_action}":  "ApplyManagedRealtimeScheduleGroup",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/pause":            "SetManagedRealtimeSchedulePaused",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/resume":           "SetManagedRealtimeSchedulePaused",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/retry":            "RetryManagedRealtimeSchedule",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/signals":                                  "PublishManagedRealtimeSignal",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/read-progress":                              "ManagedRealtimeReadProgress",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/principals:send":                                             "SendManagedRealtimePrincipal",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/reducer":                                   "PutManagedRealtimeReducer",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}":                   "PutManagedRealtimeSchedule",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schemas/{event_type}/{version}":            "PutManagedRealtimeEventSchema",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/snapshot":                                  "PutManagedRealtimeChannelSnapshot",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/devices/{device}":                                        "PutManagedRealtimePushDevice",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/notifications/{message_id}":                              "RescheduleManagedRealtimeNotification",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/preferences":                                             "PutManagedRealtimeNotificationPreferences",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/providers/{provider}":                                    "PutManagedRealtimePushProvider",

	// ADR-156 — durable managed realtime endpoint configuration.
	"GET /v1/apps/{slug}/realtime/endpoints":                                                             "ListManagedRealtimeEndpoints",
	"POST /v1/apps/{slug}/realtime/endpoints":                                                            "CreateManagedRealtimeEndpoint",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}":                                                        "GetManagedRealtimeEndpoint",
	"PATCH /v1/apps/{slug}/realtime/endpoints/{id}":                                                      "UpdateManagedRealtimeEndpoint",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}":                                                     "DeleteManagedRealtimeEndpoint",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/connections":                                            "ListManagedRealtimeConnections",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/connections/drain":                                     "DrainManagedRealtimeConnections",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/connections/drain/{drain_id}":                           "GetManagedRealtimeDrainOperation",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/auth/rotate":                                           "RotateManagedRealtimeAuth",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/auth/rotate/finalize":                                  "FinalizeManagedRealtimeAuth",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/send":                      "SendManagedRealtimeConnection",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/close":                     "CloseManagedRealtimeConnection",
	"PUT /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/subscriptions/{channel}":    "SubscribeManagedRealtimeConnection",
	"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/subscriptions/{channel}": "UnsubscribeManagedRealtimeConnection",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/publish":                            "PublishManagedRealtimeChannel",
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages":                  "AppendManagedRealtimeRetainedMessage",
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages":                   "ReadManagedRealtimeRetainedMessages",

	// Issue #1398 O4 — customer runtime log destinations. Hyphenated path
	// segments need explicit noun-oriented SDK names.
	"GET /v1/apps/{slug}/log-drains":                "ListAppLogDrains",
	"POST /v1/apps/{slug}/log-drains":               "CreateAppLogDrain",
	"GET /v1/apps/{slug}/log-drains/{id}":           "GetAppLogDrain",
	"GET /v1/apps/{slug}/log-drains/{id}/health":    "GetAppLogDrainHealth",
	"GET /v1/apps/{slug}/log-drains/{id}/analytics": "GetAppLogDrainAnalytics",
	"PATCH /v1/apps/{slug}/log-drains/{id}":         "UpdateAppLogDrain",
	"DELETE /v1/apps/{slug}/log-drains/{id}":        "DeleteAppLogDrain",

	// ADR-098 §9.A — connection-aware data upstreams (PR-B hand-off).
	// The auto-derivation would produce Swagger-style names
	// ("GetAppsSlugUpstreams", "GetAppsSlugUpstreamsId", etc.) because
	// the path uses the literal "upstreams" segment; the SDK names the
	// methods after the resource noun (DataUpstream) — same convention
	// as alerts/edge-rules/webhooks above. The PUT route is the
	// upsert/create verb (the spec writes a single row per (kind, host,
	// port) tuple, with the response carrying the persisted id).
	"GET /v1/apps/{slug}/upstreams":                                                             "ListAppDataUpstreams",
	"GET /v1/apps/{slug}/upstreams/{id}":                                                        "GetAppDataUpstream",
	"GET /v1/apps/{slug}/upstreams/history":                                                     "GetAppDataUpstreamHistory",
	"PUT /v1/apps/{slug}/upstreams":                                                             "CreateAppDataUpstream",
	"DELETE /v1/apps/{slug}/upstreams/{id}":                                                     "DeleteAppDataUpstream",
	"GET /v1/keys":                                                                              "ListKeys",
	"GET /v1/apps/{slug}/buckets":                                                               "ListObjectBuckets",
	"GET /v1/apps/{slug}/upload-routes":                                                         "ListObjectUploadRoutes",
	"POST /v1/apps/{slug}/upload-routes":                                                        "CreateObjectUploadRoute",
	"DELETE /v1/apps/{slug}/upload-routes/{route}":                                              "DeleteObjectUploadRoute",
	"GET /v1/account/object-storage-usage":                                                      "GetObjectStorageUsage",
	"POST /v1/admin/object-storage/usage-reports":                                               "RecordObjectStorageUsage",
	"POST /v1/apps/{slug}/buckets":                                                              "CreateObjectBucket",
	"DELETE /v1/apps/{slug}/buckets/{bucket}":                                                   "DeleteObjectBucket",
	"GET /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}/copy-sources":             "ListObjectS3CopySources",
	"PUT /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}/copy-sources/{source}":    "SetObjectS3CopySource",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}/copy-sources/{source}": "DeleteObjectS3CopySource",
	"GET /v1/apps/{slug}/buckets/{bucket}/s3-credentials":                                       "ListObjectS3Credentials",
	"POST /v1/apps/{slug}/buckets/{bucket}/s3-credentials":                                      "CreateObjectS3Credential",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}":                       "RevokeObjectS3Credential",
	"GET /v1/apps/{slug}/buckets/{bucket}/compute-bindings":                                     "ListObjectStorageComputeBindings",
	"POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings":                                    "CreateObjectStorageComputeBinding",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}":                        "DeleteObjectStorageComputeBinding",
	"POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/rotate":                   "RotateObjectStorageComputeBinding",
	"POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/keyless":                  "ConvertObjectStorageComputeBindingToKeyless",
	"GET /v1/apps/{slug}/buckets/{bucket}/access-grants":                                        "ListObjectBucketAccessGrants",
	"PUT /v1/apps/{slug}/buckets/{bucket}/access-grants/{key}":                                  "SetObjectBucketAccessGrant",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/access-grants/{key}":                               "DeleteObjectBucketAccessGrant",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects":                                              "ListBucketObjects",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects/checksum":                                     "GetBucketObjectSyncChecksum",
	"POST /v1/apps/{slug}/buckets/{bucket}/objects/sync-head":                                   "BatchBucketObjectSyncHead",
	"POST /v1/apps/{slug}/buckets/{bucket}/download-plan":                                       "PlanBucketObjectDownload",
	"POST /v1/apps/{slug}/buckets/{bucket}/download-plan/parts":                                 "SignPlannedBucketObjectParts",
	"POST /v1/apps/{slug}/buckets/{bucket}/download-plan/parts/release":                         "ReleasePlannedBucketObjectParts",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/objects":                                           "DeleteBucketObject",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects/versions":                                     "ListObjectBucketVersions",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/objects/versions":                                  "DeleteObjectBucketVersion",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects/tags":                                         "GetObjectBucketTags",
	"PUT /v1/apps/{slug}/buckets/{bucket}/objects/tags":                                         "PutObjectBucketTags",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/objects/tags":                                      "DeleteObjectBucketTags",
	"POST /v1/apps/{slug}/buckets/{bucket}/objects/deletions":                                   "CreateObjectDeletion",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects/deletions/{deletion}":                         "GetObjectDeletion",
	"POST /v1/apps/{slug}/buckets/{bucket}/signed-url":                                          "SignBucketObject",
	"GET /v1/apps/{slug}/buckets/{bucket}/write-receipts":                                       "ListObjectWriteReceipts",
	"GET /v1/apps/{slug}/buckets/{bucket}/write-receipts/{receipt}":                             "GetObjectWriteReceipt",
	"GET /v1/apps/{slug}/buckets/{bucket}/encryption-capabilities":                              "GetObjectBucketEncryptionCapabilities",
	"GET /v1/apps/{slug}/buckets/{bucket}/object-lock-capabilities":                             "GetObjectBucketObjectLockCapabilities",
	"GET /v1/apps/{slug}/buckets/{bucket}/object-lock":                                          "GetObjectBucketObjectLock",
	"PUT /v1/apps/{slug}/buckets/{bucket}/object-lock":                                          "PutObjectBucketObjectLock",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects/protection/retention":                         "GetObjectVersionRetention",
	"PUT /v1/apps/{slug}/buckets/{bucket}/objects/protection/retention":                         "PutObjectVersionRetention",
	"GET /v1/apps/{slug}/buckets/{bucket}/objects/protection/legal-hold":                        "GetObjectVersionLegalHold",
	"PUT /v1/apps/{slug}/buckets/{bucket}/objects/protection/legal-hold":                        "PutObjectVersionLegalHold",
	"GET /v1/apps/{slug}/buckets/{bucket}/protection-operations/{operation}":                    "GetObjectVersionProtection",
	"GET /v1/apps/{slug}/buckets/{bucket}/encryption":                                           "GetObjectBucketEncryption",
	"PUT /v1/apps/{slug}/buckets/{bucket}/encryption":                                           "PutObjectBucketEncryption",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/encryption":                                        "DeleteObjectBucketEncryption",
	"GET /v1/apps/{slug}/buckets/{bucket}/notifications":                                        "GetObjectBucketNotifications",
	"PUT /v1/apps/{slug}/buckets/{bucket}/notifications":                                        "PutObjectBucketNotifications",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/notifications":                                     "DeleteObjectBucketNotifications",
	"GET /v1/apps/{slug}/buckets/{bucket}/cors":                                                 "GetObjectBucketCORS",
	"PUT /v1/apps/{slug}/buckets/{bucket}/cors":                                                 "PutObjectBucketCORS",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/cors":                                              "DeleteObjectBucketCORS",
	"GET /v1/apps/{slug}/buckets/{bucket}/derive-rules":                                         "ListObjectDeriveRules",
	"PUT /v1/apps/{slug}/buckets/{bucket}/derive-rules":                                         "PutObjectDeriveRules",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}":                               "DeleteObjectDeriveRule",
	"POST /v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}/purge":                           "PurgeObjectDeriveRule",
	"GET /v1/apps/{slug}/buckets/{bucket}/versioning":                                           "GetObjectBucketVersioning",
	"PUT /v1/apps/{slug}/buckets/{bucket}/versioning":                                           "PutObjectBucketVersioning",
	"GET /v1/apps/{slug}/buckets/{bucket}/lifecycle":                                            "GetObjectBucketLifecycle",
	"PUT /v1/apps/{slug}/buckets/{bucket}/lifecycle":                                            "PutObjectBucketLifecycle",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/lifecycle":                                         "DeleteObjectBucketLifecycle",
	"POST /v1/apps/{slug}/buckets/{bucket}/lifecycle/preview":                                   "PreviewObjectBucketLifecycle",
	"POST /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans":                                     "CreateObjectLifecycleScan",
	"GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans":                                      "ListObjectLifecycleScans",
	"GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans/{scan}":                               "GetObjectLifecycleScan",
	"GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans/{scan}/deletions":                     "ListObjectLifecycleDeletions",
	"GET /v1/apps/{slug}/buckets/{bucket}/upload-capacity":                                      "GetObjectBucketUploadCapacity",
	"POST /v1/apps/{slug}/buckets/{bucket}/capacity-reconciliations":                            "CreateObjectCapacityReconciliation",
	"GET /v1/apps/{slug}/buckets/{bucket}/capacity-reconciliations/{reconciliation}":            "GetObjectCapacityReconciliation",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/capacity-reconciliations/{reconciliation}":         "CancelObjectCapacityReconciliation",
	"GET /v1/apps/{slug}/buckets/{bucket}/multipart-uploads":                                    "ListObjectMultipartUploads",
	"POST /v1/apps/{slug}/buckets/{bucket}/multipart-uploads":                                   "CreateObjectMultipartUpload",
	"GET /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}/parts":                     "ListObjectMultipartParts",
	"GET /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}":                           "GetObjectMultipartUpload",
	"DELETE /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}":                        "AbortObjectMultipartUpload",
	"POST /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}/parts/{part}/signed-url":  "SignObjectMultipartPart",
	"POST /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}/complete":                 "CompleteObjectMultipartUpload",
	"POST /v1/keys": "CreateKey",
	// Move 2 routes — the auto-derivation produces names with literal
	// hyphens (e.g. "DeleteDelayed-tasksId") because the spec path uses
	// the k8s-style hyphen; the explicit map below drops the hyphen and
	// conforms to the SDK's flat resource naming.
	"POST /v1/apps/{slug}/invoke":                                  "InvokeApp",
	"POST /v1/apps/{slug}/deployments/{deployment}/response-check": "CheckDeploymentResponse",
	"GET /v1/deployments/response-check/capabilities":              "GetDeploymentResponseCheckCapabilities",
	"POST /v1/apps/{slug}/invoke/async":                            "InvokeAppAsync",
	"POST /v1/apps/{slug}/entities/invoke":                         "InvokeDurableEntity",
	"GET /v1/apps/{slug}/entities/inspect":                         "InspectDurableEntity",
	"POST /v1/apps/{slug}/entities/retry":                          "RetryDurableEntity",
	"GET /v1/apps/{slug}/entities/export":                          "ExportDurableEntity",
	"POST /v1/apps/{slug}/entities/restore":                        "RestoreDurableEntity",
	"GET /v1/apps/{slug}/entities/backups":                         "ListDurableEntityBackups",
	"GET /v1/apps/{slug}/entities/backups/get":                     "GetDurableEntityBackup",
	"POST /v1/apps/{slug}/entities/restore/preview":                "PreviewDurableEntityRestore",
	"POST /v1/apps/{slug}/entities/restore/validate":               "ValidateDurableEntityRestore",
	"POST /v1/apps/{slug}/inbox":                                   "SendAppMessage",
	// ADR-430: pin the hyphenated Commit routes to their typed client methods.
	"POST /v1/apps/{slug}/commit-sources":                                    "CreateCommitSource",
	"GET /v1/commit-sources/{source}/publications":                           "ListCommitPublications",
	"GET /v1/commit-sources/{source}":                                        "GetCommitSource",
	"PATCH /v1/commit-sources/{source}":                                      "SetCommitSourceEnabled",
	"PUT /v1/commit-sources/{source}/connection":                             "PutCommitSourceConnection",
	"POST /v1/commit-sources/{source}/events":                                "AcceptCommitEvent",
	"GET /v1/commit-sources/{source}/events/{event}":                         "GetCommitReceipt",
	"GET /v1/commit-sources/{source}/blocked-events":                         "ListCommitBlockedEvents",
	"POST /v1/commit-sources/{source}/events/{event}/replay":                 "ReplayCommitBlockedEvent",
	"POST /v1/apps/{slug}/queues/send":                                       "QueueSend",
	"POST /v1/apps/{slug}/queues/send-batch":                                 "QueueSendBatch",
	"POST /v1/apps/{slug}/queues/receive":                                    "QueueReceive",
	"POST /v1/apps/{slug}/queues/{id}/ack":                                   "AckQueueRow",
	"POST /v1/apps/{slug}/queues/{queue}/leases":                             "LeaseQueueMessages",
	"POST /v1/apps/{slug}/queues/{queue}/leases:ack":                         "AckQueueLeases",
	"POST /v1/apps/{slug}/queues/{queue}/leases:nack":                        "NackQueueLeases",
	"POST /v1/apps/{slug}/queues/{queue}/leases:extend":                      "ExtendQueueLeases",
	"GET /v1/apps/{slug}/queues/state":                                       "QueueState",
	"GET /v1/apps/{slug}/queues/peek":                                        "QueuePeek",
	"GET /v1/apps/{slug}/queues/dead_letter":                                 "QueueDeadLetter",
	"POST /v1/apps/{slug}/queues/dead_letter/{id}/replay":                    "QueueDeadLetterReplay",
	"POST /v1/apps/{slug}/dlq:replay_all":                                    "PostAppsSlugDlqReplayAll",
	"GET /v1/apps/{slug}/dlq":                                                "GetAppsSlugDlq",
	"GET /v1/apps/{slug}/event-subscriptions":                                "ListAppsSlugEventSubscriptions",
	"GET /v1/apps/{slug}/event-deliveries":                                   "ListAppsSlugEventDeliveries",
	"GET /v1/apps/{slug}/event-deliveries/attempts":                          "ListEventFanoutAttemptHistory",
	"GET /v1/events/receipt":                                                 "GetEventReceipt",
	"GET /v1/events/backlog":                                                 "GetEventBacklog",
	"GET /v1/events/recipient-blocker":                                       "GetEventRecipientBlocker",
	"POST /v1/events/recipient-blockers":                                     "GetEventRecipientBlockers",
	"GET /v1/events/retention":                                               "GetEventRetentionHealth",
	"GET /v1/events/storage":                                                 "GetEventStorageUsage",
	"GET /v1/events/receipt/replays":                                         "GetEventReceiptReplays",
	"GET /v1/events/receipt/attempts":                                        "GetEventReceiptAttempts",
	"POST /v1/invocations/{id}/replay-keyed":                                 "ReplayKeyedInvocation",
	"POST /v1/apps/{slug}/event-deliveries:replay-fanout-failure":            "ReplayEventFanoutFailure",
	"POST /v1/apps/{slug}/event-deliveries:replay-retryable-fanout-failures": "ReplayRetryableEventFanoutFailures",
	"DELETE /v1/apps/{slug}/dlq":                                             "DeleteAppsSlugDlq",
	"GET /v1/apps/{slug}/dlq/{id}":                                           "GetAppsSlugDlqId",
	"DELETE /v1/apps/{slug}/dlq/{id}":                                        "DeleteAppsSlugDlqId",
	"POST /v1/apps/{slug}/dlq/{id}/replay":                                   "PostAppsSlugDlqIdReplay",
	"POST /v1/account/dlq:replay_all":                                        "PostAccountDlqReplayAll",
	"GET /v1/account/dlq":                                                    "GetAccountDlq",
	"DELETE /v1/account/dlq":                                                 "DeleteAccountDlq",
	"GET /v1/account/dlq/{id}":                                               "GetAccountDlqId",
	"DELETE /v1/account/dlq/{id}":                                            "DeleteAccountDlqId",
	"POST /v1/account/dlq/{id}/replay":                                       "PostAccountDlqIdReplay",
	"POST /v1/apps/{slug}/delayed-tasks":                                     "CreateDelayedTask",
	"GET /v1/apps/{slug}/delayed-tasks":                                      "ListDelayedTasks",
	"GET /v1/delayed-tasks/{id}":                                             "GetDelayedTask",
	"DELETE /v1/delayed-tasks/{id}":                                          "CancelDelayedTask",
	"GET /v1/invocations":                                                    "ListInvocations",
	"GET /v1/invocations/{id}":                                               "GetInvocation",

	// ADR-645: historical subscription replay is a metadata-only preview.
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/replay-preview": "PreviewEventReplay",
	"POST /v1/apps/{slug}/event-subscriptions/impact-preview":                 "PreviewEventRoutingImpact",
	"GET /v1/deployments/{id}/event-recovery":                                 "PreviewReleaseEventRecovery",
	"GET /v1/deployments/{id}/event-handler-check":                            "GetReleaseEventHandlerCheck",
	"POST /v1/deployments/{id}/event-handler-check":                           "StartReleaseEventHandlerCheck",
	"POST /v1/deployments/{id}/event-recovery":                                "ApplyReleaseEventRecovery",
	"GET /v1/deployments/{id}/event-recovery/executions":                      "PreviewReleaseEventExecutionRecovery",
	"POST /v1/deployments/{id}/event-recovery/executions":                     "ApplyReleaseEventExecutionRecovery",
	"GET /v1/deployments/{id}/event-recovery/executions/{jobID}/items":        "ListReleaseEventExecutionRecoveryItems",

	// Release event-routing incidents use the explicit operation names in the Go SDK.
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/impact":                                                                     "GetReleaseEventRoutingImpact",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery":                                                                   "PreviewReleaseEventRoutingRecovery",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt":                                                           "RecheckReleaseEventRoutingReceipt",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches/{watch_id}/review":                                 "ReviewReleaseEventRoutingReceiptWatch",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches":                                                     "ListReleaseEventRoutingRetryBatches",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}":                                          "GetReleaseEventRoutingRetryBatch",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers":                           "ListReleaseEventRoutingHandlerRetrySelections",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}":            "GetReleaseEventRoutingHandlerRetrySelection",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up":  "PreviewReleaseEventRoutingHandlerFollowup",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-handlers":                                                    "ListReleaseEventRoutingIncidentHandlerRetrySelections",
	"GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/status":                                                            "GetReleaseEventRoutingRecoveryStatus",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery":                                                                  "ApplyReleaseEventRoutingRecovery",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches":                                                  "StartReleaseEventRoutingReceiptWatch",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry":                                                            "RetryReleaseEventRoutingRecoveryItem",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches":                                                    "CreateReleaseEventRoutingRetryBatch",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/cancel":                                  "CancelReleaseEventRoutingRetryBatch",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handler":                           "RetryReleaseEventRoutingBatchHandler",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers":                          "CreateReleaseEventRoutingHandlerRetrySelection",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/cancel":    "CancelReleaseEventRoutingHandlerRetrySelection",
	"POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up": "CreateReleaseEventRoutingHandlerFollowup",

	// ADR-639: historical subscription replay is a bounded durable backfill.
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/replays": "CreateEventReplayBackfill",
	"GET /v1/event-replays/{jobID}":                                     "GetEventReplayBackfill",
	"GET /v1/event-replays/{jobID}/items":                               "ListEventReplayBackfillItems",
	"POST /v1/event-replays/{jobID}/retry-failed":                       "RetryFailedEventReplayBackfill",
	"POST /v1/event-replays/{jobID}/cancel":                             "CancelEventReplayBackfill",

	// Workflow recovery policy and operator routes use the public client names.
	"GET /v1/apps/{slug}/event-recoveries/by-request/{requestID}":                                       "GetEventRecoveryByRequest",
	"GET /v1/apps/{slug}/recovery-policy":                                                               "GetWorkflowRecoveryPolicy",
	"GET /v1/apps/{slug}/recovery-policy/health":                                                        "GetWorkflowRecoveryPolicyHealth",
	"POST /v1/apps/{slug}/workflow-failures/{failureID}/recovery-reviews":                               "PrepareWorkflowInitialRecoveryReview",
	"GET /v1/apps/{slug}/initial-recovery-reviews/{reviewID}":                                           "GetWorkflowInitialRecoveryReview",
	"GET /v1/apps/{slug}/initial-recovery-reviews/{reviewID}/evidence":                                  "DiagnoseWorkflowInitialEvidence",
	"POST /v1/apps/{slug}/initial-recovery-reviews/{reviewID}/evidence/repair":                          "RepairWorkflowInitialEvidence",
	"GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence":                "DiagnoseWorkflowRetryEvidence",
	"POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence/repair":        "RepairWorkflowRetryEvidence",
	"GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence/parent":         "DiagnoseWorkflowRetryParentEvidence",
	"POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence/parent/repair": "RepairWorkflowRetryParentEvidence",
	"POST /v1/apps/{slug}/initial-recovery-reviews/{reviewID}/decision":                                 "DecideWorkflowInitialRecoveryReview",
	"GET /v1/apps/{slug}/initial-recovery-reviews":                                                      "ListWorkflowInitialRecoveryReviews",
	"GET /v1/apps/{slug}/workflow-failures":                                                             "ListWorkflowInitialFailures",
	"GET /v1/apps/{slug}/workflow-failures/{failureID}/recovery-preview":                                "PreviewWorkflowInitialRecovery",
	"GET /v1/apps/{slug}/recovery-policy/history":                                                       "GetWorkflowRecoveryHistory",
	"GET /v1/apps/{slug}/recovery-policy/queue":                                                         "GetWorkflowRecoveryAutomaticQueue",
	"GET /v1/apps/{slug}/recovery-policy/report":                                                        "GetWorkflowRecoveryReport",
	"GET /v1/apps/{slug}/recovery-policy/reviews":                                                       "ListWorkflowRecoveryPolicyReviews",
	"GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}":                                            "GetWorkflowRecoveryPolicyReview",
	"GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/status":                                     "GetWorkflowRecoveryReviewStatus",
	"GET /v1/event-recoveries/{jobID}/workflow-action-receipts/{requestID}":                             "GetWorkflowRecoveryActionReceipt",
	"POST /v1/apps/{slug}/recovery-policy/change-preview":                                               "PreviewWorkflowRecoveryPolicyChange",
	"POST /v1/apps/{slug}/recovery-policy/control":                                                      "ControlWorkflowRecoveryPolicy",
	"POST /v1/apps/{slug}/recovery-policy/evaluate":                                                     "EvaluateWorkflowRecoveryPolicy",
	"POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/suppress":               "SuppressWorkflowRecoveryAutomaticAction",
	"POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/decision":                                  "DecideWorkflowRecoveryPolicyReview",
	"POST /v1/event-recoveries/{jobID}/workflow-cancel":                                                 "CancelWorkflowRecoveryExecution",
	"POST /v1/event-recoveries/{jobID}/workflow-cancellation-preview":                                   "PreviewWorkflowRecoveryCancellation",
	"PUT /v1/apps/{slug}/recovery-policy":                                                               "SetWorkflowRecoveryPolicy",

	// Events delivery controls and durable recovery use descriptive SDK verbs.
	"GET /v1/apps/{slug}/workflow-event-replay-preview":                                                         "PreviewWorkflowEventReplay",
	"POST /v1/apps/{slug}/workflow-event-replays":                                                               "CreateWorkflowEventReplayBackfill",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control":                                 "GetEventSubscriptionDeliveryControl",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/pause":                          "PauseEventSubscription",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/resume":                         "ResumeEventSubscription",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/capacity/commands":               "ListEventSubscriptionCapacityCommands",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/capacity/commands/{commandID}":   "GetEventSubscriptionCapacityCommand",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-history/pages":                     "ListEventAcknowledgmentHistoryPage",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-history":                           "ListEventAcknowledgmentHistory",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-policy":                            "GetEventAcknowledgmentPolicy",
	"PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-policy":                            "SetEventAcknowledgmentPolicy",
	"GET /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment":                                        "GetEventAcknowledgment",
	"POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/renew":                                 "RenewEventAcknowledgment",
	"POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/complete":                              "CompleteEventAcknowledgment",
	"POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/retry":                                 "RetryEventAcknowledgment",
	"POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/dead-letter":                           "DeadLetterEventAcknowledgment",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit/preview":             "PreviewEventSubscriptionRateLimit",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/pending-summary":                 "GetEventSubscriptionPendingSummary",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/deadline-window":                 "GetEventSubscriptionDeadlineWindow",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/deadlines":                       "ListEventSubscriptionDeadlines",
	"PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit":                      "SetEventSubscriptionRateLimit",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit/commands":             "ListEventSubscriptionRateCommands",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit/commands/{commandID}": "GetEventSubscriptionRateCommand",
	"PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/capacity":                        "SetEventSubscriptionCapacity",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/health":                                           "GetEventConsumerHealth",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-health":                                  "GetEventConsumerDeliveryHealth",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-preview":           "PreviewEventExecutionLineageRetries",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs":              "ListEventExecutionLineageRetryJobs",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs":             "CreateEventExecutionLineageRetryJob",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}":  "GetEventExecutionLineageRetryJob",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/cases":                   "ListEventExecutionLineageCases",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/cases/{outboxID}/retry": "RetryEventExecutionLineageCase",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation":                         "GetEventExecutionReconciliation",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation":                        "RequestEventExecutionReconciliation",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-health":                                 "GetEventConsumerExecutionHealth",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/retry-policy":                                     "GetEventSubscriptionRetryPolicy",
	"PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/retry-policy":                                     "SetEventSubscriptionRetryPolicy",
	"DELETE /v1/apps/{slug}/event-subscriptions/{subscriptionID}/retry-policy":                                  "ResetEventSubscriptionRetryPolicy",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker":                                  "GetEventCircuitBreaker",
	"PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker":                                  "SetEventCircuitBreaker",
	"DELETE /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker":                               "DisableEventCircuitBreaker",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker/reset":                           "ResetEventCircuitBreaker",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/schema-versions":                                  "GetEventSubscriptionSchemaVersions",
	"PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/schema-versions":                                  "SetEventSubscriptionSchemaVersions",
	"DELETE /v1/apps/{slug}/event-subscriptions/{subscriptionID}/schema-versions":                               "ResetEventSubscriptionSchemaVersions",
	"POST /v1/event-schemas:preview-rollout":                                                                    "PreviewEventSchemaRollout",
	"GET /v1/apps/{slug}/event-recoveries":                                                                      "ListEventRecoveries",
	"POST /v1/apps/{slug}/event-recoveries":                                                                     "CreateEventRecovery",
	"GET /v1/apps/{slug}/event-recoveries/health":                                                               "GetEventRecoveryHealth",
	"POST /v1/apps/{slug}/event-recoveries/preview":                                                             "PreviewEventRecovery",
	"GET /v1/event-recoveries/{jobID}":                                                                          "GetEventRecovery",
	"GET /v1/event-recoveries/{jobID}/items":                                                                    "ListEventRecoveryItems",
	"GET /v1/event-recoveries/{jobID}/notifications":                                                            "GetEventRecoveryNotifications",
	"GET /v1/event-recoveries/{jobID}/notifications/retry-preview":                                              "PreviewEventRecoveryNotificationRetry",
	"POST /v1/event-recoveries/{jobID}/notifications/retry":                                                     "RetryEventRecoveryNotifications",
	"GET /v1/apps/{slug}/event-recoveries/notification-retry-backlog":                                           "ListEventRecoveryNotificationRetryBacklog",
	"GET /v1/event-recoveries/{jobID}/notification-retry-decisions":                                             "ListEventRecoveryNotificationRetryHistory",
	"GET /v1/event-recoveries/{jobID}/notification-retry-decisions/{requestID}":                                 "GetEventRecoveryNotificationRetryDecision",
	"GET /v1/event-recoveries/{jobID}/history":                                                                  "ListEventRecoveryHistory",
	"GET /v1/event-recoveries/{jobID}/preflight":                                                                "GetEventRecoveryPreflight",
	"POST /v1/event-recoveries/{jobID}/cancel":                                                                  "CancelEventRecovery",
	"POST /v1/event-recoveries/{jobID}/pause":                                                                   "PauseEventRecovery",
	"POST /v1/event-recoveries/{jobID}/resume":                                                                  "ResumeEventRecovery",
	"PUT /v1/event-recoveries/{jobID}/rate":                                                                     "SetEventRecoveryRate",

	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/controls":   "ListEventExecutionLineageRetryJobControls",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/pause":     "PauseEventExecutionLineageRetryJob",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/resume":    "ResumeEventExecutionLineageRetryJob",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/cancel":    "CancelEventExecutionLineageRetryJob",
	"GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill":                     "GetEventExecutionLineageCaseBackfill",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill":                    "RequestEventExecutionLineageCaseBackfill",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill/{requestID}/pause":  "PauseEventExecutionLineageCaseBackfill",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill/{requestID}/resume": "ResumeEventExecutionLineageCaseBackfill",
	"POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill/{requestID}/cancel": "CancelEventExecutionLineageCaseBackfill",

	// Issue #279 — operator credits. The auto-derivation produces
	// "PostAdminAccountsIdCredits" which reads as a Swagger-style
	// artifact; the SDK verb is "issue" (the operator's mental
	// model) so the explicit map takes precedence.
	"POST /v1/admin/accounts/{id}/credits": "IssueAccountCredit",
	// Operator refunds use a local invoice binding and the provider's
	// idempotency key; the SDK follows the operator mental model rather than
	// the generated PostAdminAccountsIdRefunds name.
	"POST /v1/admin/accounts/{id}/refunds": "RefundAccount",
	// ADR-371 egress flow log lookup; the hyphenated path follows the
	// operationId listEgressFlows.
	"GET /v1/admin/egress-flows":       "ListEgressFlows",
	"GET /v1/admin/accounts/{id}/risk": "GetAccountRisk",
	"GET /v1/admin/held-links":         "ListHeldLinks",
	"GET /v1/admin/docs-feedback":      "ListDocsFeedback",
	"POST /v1/docs/feedback":           "SubmitDocsFeedback",
	"GET /v1/admin/app-names/report":   "GetAppNameReport",
	// ADR-361 account abuse hold. The literal hyphen in "abuse-hold" makes
	// the auto-derived name an illegal Go identifier; the SDK follows the
	// spec operationIds placeAccountAbuseHold / releaseAccountAbuseHold.
	"POST /v1/admin/accounts/{id}/abuse-hold":             "PlaceAccountAbuseHold",
	"DELETE /v1/admin/accounts/{id}/abuse-hold":           "ReleaseAccountAbuseHold",
	"POST /v1/admin/accounts/{id}/sandbox-sessions/close": "CloseAccountSandboxSessions",
	// PR-D / ADR-012 §7 amendment — per-tenant webhook secret
	// rotation. Auto-derivation produces
	// "PostAdminGithub-webhook-secrets" (literal hyphen); the SDK
	// verb is "set" (operator's mental model) so the explicit map
	// takes precedence.
	"POST /v1/admin/github-webhook-secrets": "SetGithubWebhookSecret",
	// Issue #279 PR-C — credit consumption reducer. Auto-derivation
	// produces "PostInvoicesIdConsume-credits" (literal hyphen); the
	// SDK verb is "ConsumeInvoiceCredits" so the explicit map drops
	// the hyphen.
	"POST /v1/invoices/{id}/consume-credits": "ConsumeInvoiceCredits",

	// IAM-4 (ADR-035) audit log surface. The auto-derivation would
	// otherwise produce names with literal hyphens ("GetAudit-events",
	// "GetAudit-eventsId") because the spec path uses an unhyphenated
	// root resource; the explicit map drops the hyphen and conforms to
	// the SDK's flat resource naming.
	"GET /v1/audit-events":      "ListAuditEvents",
	"GET /v1/audit-events/{id}": "GetAuditEvent",

	// Issue #755 / PR-6 — audit_log dashboard surface. Reads the
	// FK-free audit_log table (migrations/00163_audit_log.sql);
	// distinct from /v1/audit-events which reads the live events
	// table. Two routes by audience (customer-scoped / operator).
	"GET /v1/audit-log":     "ListAuditLog",
	"GET /v1/audit-log/all": "ListAuditLogAll",

	// Issue #517 / PR-C / ADR-064 — wake timeline. The route is a
	// sub-resource of /v1/apps/{slug}/wakes/{wake_id}/timeline; the
	// auto-derivation would produce "GetAppsSlugWakesWake-idTimeline"
	// (literal hyphens preserved in the path segment). The explicit
	// map drops the path-separator noise and conforms to the SDK's
	// flat verb naming.
	"GET /v1/apps/{slug}/wakes/{wake_id}/timeline":         "ListWakeTimeline",
	"GET /v1/apps/{slug}/sidecars/{sidecar_name}/timeline": "ListSidecarTimeline",

	// ADR-050 Phase 3 — repo decomposition. The two routes take
	// multipart bodies so the SDK verb is named after the action
	// (scan / apply) rather than the resource noun. The auto-
	// derivation would produce "PostProjects" for both, which is
	// indistinguishable in the SDK. Apply must hit POST /v1/projects
	// (not /v1/projects/scan) — the SDK enforces this in
	// ApplyProjectPlan via url.QueryEscape(plan_token).
	"POST /v1/projects/scan":            "ScanProject",
	"POST /v1/projects/scan/source-ref": "ScanProjectSourceRef",
	"POST /v1/projects/apply-plan":      "ApplyCachedProjectPlan",
	"POST /v1/projects/create":          "CreateProject",
	"POST /v1/projects":                 "ApplyProjectPlan",
	"GET /v1/projects/{slug}/environments/{environment}/promotion-preview": "GetProjectEnvironmentPromotionPreview",

	// Deployment intent and promotion helpers use action names rather than
	// names derived from hyphenated route segments.
	"GET /v1/apps/{slug}/deployment-cron-staging":                                                                                  "GetDeploymentCronStagingSnapshot",
	"GET /v1/apps/{slug}/deployment-staging":                                                                                       "GetDeploymentStagingSnapshot",
	"GET /v1/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}":                                           "GetEnvironmentPromotionReceipt",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}":                       "GetOrgEnvironmentPromotionReceipt",
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}":                     "GetEnvironmentRollbackReceipt",
	"GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}": "GetOrgEnvironmentRollbackReceipt",
	"GET /v1/apps/{slug}/service-aborts/{attempt_id}":                                                                              "GetServiceAbortReceipt",
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}":                                                                       "GetDeploymentPromotionReceipt",
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair":                                                                "GetPromotionRepairDraft",
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission":                                                     "GetPromotionRepairSubmission",
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission":                                                     "SavePromotionRepairSubmission",
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/apply":                                              "ApplyPromotionRepairSubmission",
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/recover":                                            "RecoverPromotionRepairSubmission",
	"GET /v1/releases/rebuild-lookup":                                                                                              "ResolveReleaseRebuild",
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair":                                                                "RegisterPromotionRepairDraft",
	"GET /v1/apps/{slug}/deployment-submissions/{attempt_id}":                                                                      "GetDeploymentSubmission",
	"GET /v1/project-submissions/{attempt_id}":                                                                                     "GetProjectSubmission",
	"POST /v1/apps/{slug}/deployment-cron-staging":                                                                                 "ApplyDeploymentCronStaging",
	"POST /v1/apps/{slug}/deployment-staging":                                                                                      "ApplyDeploymentStaging",
	"POST /v1/project-submissions/{attempt_id}/{action}":                                                                           "ControlProjectRelease",
	"POST /v1/projects/safe-deploy":                                                                                                "ApplyProjectPlan",
	"POST /v1/projects/{slug}/deployment-readiness":                                                                                "CheckProjectDeployment",
	"POST /v1/projects/{slug}/environments/{environment}/promotion-preview":                                                        "PreviewProjectEnvironmentPromotionSecrets",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/resume":                                            "ResumeProjectEnvironmentPromotion",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/abort":                                             "ControlProjectEnvironmentPromotion",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/recover":                                           "ControlProjectEnvironmentPromotion",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/recover-migration":                                 "RecoverProjectEnvironmentPromotionMigration",
	"POST /v1/projects/{slug}/release-secrets":                                                                                     "StageProjectReleaseSecrets",

	// ADR-124 follow-up #3 — persistent --exclude history. The
	// auto-derivation would produce "DeleteProjectsSlugExclusionsSlug2"
	// (Swagger-style with both path placeholders preserved); the SDK
	// names it after the resource noun (DeploymentScopeExclusion)
	// so the explicit map drops both slug placeholders — same
	// convention as the edge-rules / app-webhooks / alert-rules
	// clusters above. The delete path is the operator-undo escape
	// hatch when a persisted slug is blocking deploys.
	"DELETE /v1/projects/{slug}/exclusions/{slug2}": "DeleteDeploymentScopeExclusion",

	// Issue #311 — gregale signup split from login (PR #786). The
	// programmatic-auth surface is JSON-only and orthogonal to the
	// cookie-auth /login /signup dashboard routes (which are
	// pin-mapped to PasswordLogin / PasswordSignup further up).
	// The auto-derivation would produce PostAuthSignup / PostAuthLogin
	// (matches the SDK) but a literal-hyphen
	// "PostAuthSignupMagic-link" for the magic-link route — Go method
	// names can't carry hyphens, so the SDK normalises it to
	// PostAuthSignupMagicLink. Pin all three so the gate stays the
	// SDK's source of truth on verb choice (same convention as the
	// audit-events / registry-credentials / paddle-catalog patterns
	// above).
	"POST /v1/auth/signup":            "PostAuthSignup",
	"POST /v1/auth/login":             "PostAuthLogin",
	"POST /v1/auth/signup/magic-link": "PostAuthSignupMagicLink",

	// PR-P3 — operator billing surface (issue #279 / ADR-049 + ADR-050).
	// The auto-derivation produces names with literal hyphens
	// (e.g. "GetAdminBilling-paddle-catalog") because the spec paths
	// carry the k8s-style hyphen; the SDK verbs follow the operationId
	// (ListPaddleCatalog, ResetPaddleCatalog, SyncPaddleCatalog,
	// ReconcileAccount) so the explicit map drops the path-separator
	// noise and keeps the SDK surface cohesive with the CLI
	// (`faas billing status|price-catalog ...`).
	"GET /v1/admin/billing-paddle-catalog":           "ListPaddleCatalog",
	"DELETE /v1/admin/billing-paddle-catalog":        "ResetPaddleCatalog",
	"POST /v1/admin/billing-paddle-catalog/sync":     "SyncPaddleCatalog",
	"POST /v1/admin/billing-reconcile/{id}":          "ReconcileAccount",
	"GET /v1/admin/billing-paddle-overage/preflight": "GetBillingPaddleOveragePreflight",

	// ADR-089 PR-C — background re-seal progress. The auto-derivation
	// would produce "GetAdminSecretsRekey-progress" (the dash survives
	// titleCase), which is awkward in Go. Pin the name to match the
	// Go SDK; the method lives in pkg/api/client.go next to the
	// PR-P3 admin billing surface.
	"GET /v1/admin/secrets/rekey-progress": "GetRekeyProgress",

	// Issue #273 / ADR-042 — per-app metrics. The auto-derivation
	// would produce GetAppsSlugMetrics (Swagger-style); the SDK
	// names it GetAppMetrics to match the existing per-app methods
	// (GetApp, ListApps) — drop the slug placeholder from the verb.
	"GET /v1/apps/{slug}/health":                "GetAppHealth",
	"GET /v1/apps/{slug}/status":                "GetAppStatus",
	"PATCH /v1/apps/{slug}/labels":              "UpdateAppLabels",
	"PATCH /v1/postgres/databases/{id}/labels":  "UpdateDatabaseLabels",
	"PATCH /v1/crons/{id}/labels":               "UpdateCronLabels",
	"PATCH /v1/jobs/{name}/labels":              "UpdateJobLabels",
	"GET /v1/apps/{slug}/health/history":        "ListAppHealthHistory",
	"GET /v1/apps/{slug}/metrics":               "GetAppMetrics",
	"GET /v1/apps/{slug}/pre-auth-observations": "GetAppPreAuthObservations",
	"GET /v1/apps/{slug}/debug/dependencies":    "GetAppDebugDependencyLatency",
	"POST /v1/apps/{slug}/prewarm":              "CreatePrewarm",
	"GET /v1/apps/{slug}/prewarms":              "ListPrewarms",
	"DELETE /v1/apps/{slug}/prewarms/{id}":      "CancelPrewarm",

	// Per-app observability backend PR series (PR #1097). The
	// wake-timeline path uses a literal hyphen (matching the
	// dashboard route); the auto-derivation would produce
	// GetAppsSlugWake-timeline (Swagger-style with the hyphen
	// preserved). The usage path auto-derives to
	// GetAppsSlugUsage — drop the slug placeholder from the verb
	// to match the sibling per-app family (GetAppMetrics,
	// GetAppSLO, GetAppRoutes) and use the DTO type name
	// (AppUsageSummary) for the noun.
	"GET /v1/apps/{slug}/wake-timeline":                    "GetAppWakeTimeline",
	"GET /v1/apps/{slug}/usage":                            "GetAppUsageSummary",
	"GET /v1/apps/{slug}/analytics":                        "GetAppRequestAnalytics",
	"GET /v1/analytics/route-regressions":                  "ListWorkspaceRouteRegressions",
	"GET /v1/analytics/slow-routes":                        "GetSlowRoutes",
	"GET /v1/apps/{slug}/analytics/execution-paths":        "GetAppRequestExecutionPaths",
	"GET /v1/apps/{slug}/analytics/execution-path-history": "GetAppExecutionPathHistory",
	"GET /v1/apps/{slug}/analytics/timeseries":             "GetAppRequestAnalyticsTimeseries",
	"GET /v1/apps/{slug}/analytics/route-customers":        "GetAppRouteCustomerUsage",
	"GET /v1/apps/{slug}/analytics/route-resources":        "GetAppRouteResources",
	"GET /v1/apps/{slug}/mcp-tool-insights":                "GetMCPToolInsights",
	"POST /v1/apps/{slug}/route-splits":                    "CreateAppRouteSplit",
	"GET /v1/apps/{slug}/route-splits":                     "ListAppRouteSplits",
	"GET /v1/apps/{slug}/route-splits/{id}":                "GetAppRouteSplit",
	"DELETE /v1/apps/{slug}/route-splits/{id}":             "UndoAppRouteSplit",

	// ADR-127 / PR-A — production debugger data plane. The
	// auto-derivation would produce GetAppsSlugDebugRequests
	// (Swagger-style); the SDK names it ListAppDebugRequests to
	// match the operationId on the spec side and the per-resource
	// list family (ListAlertRules, ListEdgeRules, ListAppWebhooks)
	// — drop the slug placeholder from the verb.
	"GET /v1/apps/{slug}/debug/requests":                      "ListAppDebugRequests",
	"GET /v1/apps/{slug}/debug/requests/export":               "ExportAppDebugRequests",
	"GET /v1/apps/{slug}/debug/requests/route-discovery":      "GetAppDebugRouteDiscovery",
	"GET /v1/apps/{slug}/debug/requests/route-recovery":       "GetAppDebugRouteRecovery",
	"GET /v1/apps/{slug}/debug/requests/{req_id}":             "GetAppDebugRequest",
	"GET /v1/apps/{slug}/debug/requests/{req_id}/evidence":    "GetAppDebugRequestEvidence",
	"GET /v1/apps/{slug}/debug/preview-requests/{request_id}": "GetPreviewRequestEvidence",
	"GET /v1/previews/request-evidence":                       "GetPreviewRequestEvidenceByURL",
	"GET /v1/previews/request-comparison":                     "GetPreviewRouteComparison",
	"POST /v1/previews/request-comparison":                    "VerifyPreviewRoute",
	"POST /v1/previews/request-comparison/staged":             "CheckStagedPreviewRoute",
	"GET /v1/apps/{slug}/debug/coverage":                      "GetAppDebugCoverage",
	"GET /v1/apps/{slug}/debug/running":                       "GetAppDebugRunning",
	"GET /v1/apps/{slug}/debug/critical-paths":                "GetAppDebugCriticalPaths",
	"GET /v1/apps/{slug}/debug/rollout":                       "GetAppDebugRollout",
	"GET /v1/apps/{slug}/debug/status":                        "GetAppDebugStatus",

	// ADR-127 / PR-B — production debugger consumer surface.
	// Same rationale as the PR-A request list: drop the slug from
	// the verb so the per-resource list family stays consistent
	// (ListAppDebugRegressions reads as a sibling of
	// ListAppDebugRequests).
	"POST /v1/apps/{slug}/debug/regressions/actions":      "ApplyAppDebugRegressionAction",
	"GET /v1/apps/{slug}/debug/regressions/review":        "GetAppDebugRegressionReview",
	"GET /v1/apps/{slug}/debug/regressions":               "ListAppDebugRegressions",
	"POST /v1/apps/{slug}/debug/compare":                  "CompareAppDebugDeployments",
	"POST /v1/apps/{slug}/debug/requests/{req_id}/replay": "ReplayAppDebugRequest",

	"GET /v1/apps/{slug}/release-performance-snapshots":      "ListAppReleasePerformanceSnapshots",
	"GET /v1/apps/{slug}/release-performance-snapshots/{id}": "GetAppReleasePerformanceSnapshot",
	"POST /v1/apps/{slug}/release-performance-snapshots":     "SaveAppReleasePerformanceSnapshot",

	// Issue #393 — account-scoped list endpoints. Distinct from the
	// per-app counterparts (ListInstances / ListSecrets / GetAppMetrics)
	// which take a slug; the aggregate route has no slug, so the SDK
	// uses Get<Resource> to flag the account-scoped contract (one call
	// replaces N per-app calls — see ADR-045).
	"GET /v1/instances":    "GetInstances",
	"GET /v1/secrets":      "GetSecrets",
	"GET /v1/apps/metrics": "GetAppsMetrics",

	// Issue #696 / ADR-082 — customer-facing SLO surface.
	// Closed-set windowed panel (1h | 24h | 7d) — distinct from
	// the /metrics entry above which is the 5m dashboard panel.
	// Per-app pattern mirrors GetAppMetrics; account-scoped
	// mirrors GetAccountUsage (the usage account-scoped family).
	"GET /v1/apps/{slug}/slo":                         "GetAppSLO",
	"GET /v1/account/slo":                             "GetAccountSLO",
	"GET /v1/account/rate-limits":                     "GetAccountRateLimits",
	"GET /v1/account/traces/{trace_id}":               "GetAccountTrace",
	"GET /v1/account/traces/{trace_id}/selected-apps": "GetSelectedAppTrace",

	// ADR-093 — per-route observability inside an app. The
	// auto-derivation would produce GetAppsSlugRoutes
	// (Swagger-style); the SDK names it GetAppRoutes to match the
	// sibling per-app family (GetAppMetrics, GetAppSLO, GetApp,
	// ListApps) — drop the slug placeholder from the verb.
	"GET /v1/apps/{slug}/routes":                               "GetAppRoutes",
	"GET /v1/apps/{slug}/routes/traffic":                       "GetAppRouteTraffic",
	"GET /v1/apps/{slug}/routes/releases":                      "GetAppRouteReleases",
	"POST /v1/apps/{slug}/routes/verdicts":                     "SaveAppRouteReleaseVerdict",
	"GET /v1/apps/{slug}/deployments/{id}/route-verdicts":      "ListAppRouteReleaseVerdicts",
	"GET /v1/apps/{slug}/deployments/{id}/route-review":        "GetAppRouteReleaseReview",
	"POST /v1/apps/{slug}/deployments/{id}/route-review":       "SaveAppRouteReleaseReview",
	"GET /v1/apps/{slug}/deployments/{id}/route-reviews":       "ListAppRouteReleaseReviews",
	"GET /v1/apps/{slug}/deployments/{id}/route-review-window": "GetAppRouteReleaseReviewWindow",
	// ADR-270: the hyphenated endpoint needs an explicit legal Go method name.
	"GET /v1/apps/{slug}/discovered-routes": "GetAppsSlugDiscoveredRoutes",

	// ADR-102 D6 — per-app streaming classification probe. The
	// auto-derivation would produce GetAppsSlugStreaming-cap
	// (Swagger-style with literal hyphen); the SDK names it
	// GetAppStreamingStatus to match the sibling per-app family
	// (GetAppRoutes, GetAppMetrics, GetAppSLO) — drop the slug
	// placeholder from the verb and use the SDK type name
	// (AppStreamingStatus) for the noun.
	"GET /v1/apps/{slug}/streaming-cap": "GetAppStreamingStatus",

	// ADR-096 / PR-B — customer-facing automatic error grouping.
	// SDK names are pinned to the per-app family (GetAppErrorsSummary,
	// ListAppErrorRequests, GetAppErrorSample) — auto-derivation would
	// produce GetAppsSlugErrorsSummary / GetAppsSlugErrorsFingerprintFirst
	// (Swagger-style) which breaks the navigability match.
	"GET /v1/apps/{slug}/errors/summary":             "GetAppErrorsSummary",
	"GET /v1/apps/{slug}/errors/{fingerprint}":       "ListAppErrorRequests",
	"GET /v1/apps/{slug}/errors/{fingerprint}/first": "GetAppErrorSample",

	// Dashboard auth (issue #165 PR #2, ADR-032). The auto-derivation
	// picks Verb+Resource (e.g. "PostLogin" for POST /login) but the
	// SDK named these methods deliberately after the user-facing action
	// (PasswordLogin vs PostLogin, etc.) — pin them so the gate stays
	// the spec's source of truth.
	"POST /login":                          "PasswordLogin",
	"POST /signup":                         "PasswordSignup",
	"POST /login/forgot":                   "RequestPasswordReset",
	"POST /auth/reset":                     "ConfirmPasswordReset",
	"POST /dashboard/account/set-password": "SetPassword",

	// IAM-3 (ADR-039) dashboard session surface. The auto-derivation
	// strips /v1/ and title-cases each segment, so POST /v1/auth/logout
	// becomes "PostAuthLogout". The SDK named this method after the
	// account-scoped noun (Post*Account*) to mirror the
	// Get/Post/Patch/Delete pattern used elsewhere; pin it.
	//
	// GET /v1/auth/sessions, DELETE /v1/auth/sessions/{id}, and
	// POST /v1/auth/sessions/revoke_all are intentionally not
	// exposed: those handlers read sessionFrom(r), which is
	// cookie-only (pkg/auth/middleware/context.go:141), so they
	// reject bearer-key callers with 401. Same reasoning drops
	// GET /v1/auth/capabilities (sessionAuth at server.go:1085).
	"POST /v1/auth/logout": "PostAccountLogout",

	// Issue #472 / ADR-054 — cosign signature-enforcement surface. The
	// auto-derivation would produce names with literal underscores
	// ("GetAppsSlugTrusted_signers", "DeleteAppsSlugTrusted_signersName",
	// "PutAppsSlugTrusted_signersName") because the spec path uses an
	// underscore; the SDK verb drops the placeholder + underscore
	// segment and conforms to the flat resource naming (same pattern
	// as alerts). PATCH /v1/apps/{slug}/security would auto-derive to
	// "PatchAppsSlugSecurity" — pin it explicitly so the gate stays
	// the SDK's source of truth on verb choice. The read-only posture
	// sibling also needs an explicit mapping: auto-derivation would
	// include the `{slug}` placeholder in the method name.
	"GET /v1/apps/{slug}/trusted_signers":           "ListAppTrustedSigners",
	"PUT /v1/apps/{slug}/trusted_signers/{name}":    "PutAppTrustedSigner",
	"DELETE /v1/apps/{slug}/trusted_signers/{name}": "DeleteAppTrustedSigner",
	"GET /v1/apps/{slug}/security":                  "GetAppSecurity",
	"PATCH /v1/apps/{slug}/security":                "UpdateAppSecurity",
	"POST /v1/apps/{slug}/security/recover":         "RecoverAppSecurityQuarantine",
	// Per-app private-registry Basic Auth (issue #461 / ADR-062). The
	// SDK natural verb auto-derives to "GetAppsSlugRegistry-credentials"
	// (dash, not the safer "RegistryCredentials") because the spec path
	// uses a hyphen. Pin the verb here so the gate stays the SDK's
	// source of truth on verb choice, matching the trusted_signers
	// pattern above.
	"GET /v1/apps/{slug}/registry-credentials":    "ListAppRegistryCredentials",
	"PUT /v1/apps/{slug}/registry-credentials":    "SetAppRegistryCredential",
	"DELETE /v1/apps/{slug}/registry-credentials": "DeleteAppRegistryCredential",
	// Per-job private-registry Basic Auth mirrors the app-scoped surface.
	"GET /v1/jobs/{name}/registry-credentials":    "ListJobRegistryCredentials",
	"PUT /v1/jobs/{name}/registry-credentials":    "SetJobRegistryCredential",
	"DELETE /v1/jobs/{name}/registry-credentials": "DeleteJobRegistryCredential",
	// Per-project credentials for Compose image services (ADR-20261205140000).
	"GET /v1/projects/{slug}/registry-credentials":    "ListProjectRegistryCredentials",
	"PUT /v1/projects/{slug}/registry-credentials":    "SetProjectRegistryCredential",
	"DELETE /v1/projects/{slug}/registry-credentials": "DeleteProjectRegistryCredential",

	// Issue #190 / IAM-6 / ADR-061 PR 5 — /v1/orgs/{slug}/... customer
	// surface. The auto-derivation would produce names with the
	// `{slug}` / `{user_id}` / `{token}` placeholders preserved as
	// title-cased path segments ("GetOrgsSlug", "DeleteOrgsSlug"),
	// matching the failure log we hit on the first PR 5 push. The
	// explicit map below drops the path-segment noise and conforms
	// to the SDK's flat resource-verb naming — same convention as
	// the crons / alerts / keys clusters above. Account-scoped
	// list + create skip the X-Active-Org hint, path-scoped routes
	// require it (apid loadOrg middleware stamps the membership).
	"GET /v1/orgs":                               "ListOrgs",
	"POST /v1/orgs":                              "CreateOrg",
	"GET /v1/orgs/{slug}":                        "GetOrg",
	"GET /v1/orgs/{slug}/activity":               "ListOrgActivity",
	"GET /v1/orgs/{slug}/apps":                   "ListOrgApps",
	"POST /v1/orgs/{slug}/apps":                  "CreateOrgApp",
	"PATCH /v1/orgs/{slug}":                      "PatchOrg",
	"DELETE /v1/orgs/{slug}":                     "DeleteOrg",
	"GET /v1/orgs/{slug}/members":                "ListOrgMembers",
	"POST /v1/orgs/{slug}/members":               "InviteOrgMember",
	"PATCH /v1/orgs/{slug}/members/{user_id}":    "ChangeOrgMemberRole",
	"DELETE /v1/orgs/{slug}/members/{user_id}":   "RemoveOrgMember",
	"POST /v1/orgs/{slug}/transfer_ownership":    "TransferOrgOwnership",
	"POST /v1/orgs/{slug}/moves":                 "MoveIntoOrg",
	"POST /v1/orgs/{slug}/owners":                "AddOrgOwner",
	"POST /v1/orgs/{slug}/convert":               "ConvertOrgToPersonal",
	"GET /v1/orgs/{slug}/security-policy":        "GetOrgSecurityPolicy", // literal hyphen; follows operationId getOrgSecurityPolicy (ADR-20261114170352)
	"PUT /v1/orgs/{slug}/security-policy":        "PutOrgSecurityPolicy", // follows operationId putOrgSecurityPolicy
	"GET /v1/invitations/{token}":                "PeekInvitation",
	"POST /v1/invitations/{token}/accept":        "AcceptInvitation",
	"DELETE /v1/orgs/{slug}/invitations/{token}": "RevokeInvitation",
	// Postgres change workers (ADR-20261112140000): literal hyphen; the SDK
	// verbs follow the operationIds.
	"GET /v1/apps/{slug}/postgres-changes":            "GetPostgresChanges",
	"PUT /v1/apps/{slug}/postgres-changes":            "PutPostgresChanges",
	"DELETE /v1/apps/{slug}/postgres-changes":         "DeletePostgresChanges",
	"PUT /v1/apps/{slug}/postgres-changes/connection": "PutPostgresChangesConnection",
	// PR-8 §2 — cursor-paginated list of every invitation minted on
	// the org (pending/consumed/revoked/expired). Auto-derivation
	// yields "GetOrgsSlugInvitations" which reads as a singleton
	// fetch; the explicit map entry pins the List<Collection> verb
	// the §2 surface uses. (ListOrgInvitationsAll is the cursor
	// walker — it has no spec route, so sdk-coverage logs it as
	// "warn" and the gate stays green.)
	"GET /v1/orgs/{slug}/invitations": "ListOrgInvitations",
	"GET /v1/orgs/{slug}/seat_usage":  "GetOrgSeatUsage",

	// PR 6 (issue #190 / IAM-6 / ADR-061) — org-scoped API key
	// surface. The auto-derivation would produce
	// "GetOrgsSlugKeys" / "PostOrgsSlugKeys" etc., which read as
	// Swagger-style artefacts and don't match the SDK's
	// Resource-noun convention (ListOrgAPIKeys / CreateOrgAPIKey).
	// Five routes share the keys sub-namespace on an arbitrary
	// org slug; pin them so the gate stays the SDK's source of
	// truth on verb choice, matching the trusted_signers /
	// registry-credentials pattern above.
	"GET /v1/orgs/{slug}/keys":                       "ListOrgAPIKeys",
	"POST /v1/orgs/{slug}/keys":                      "CreateOrgAPIKey",
	"GET /v1/orgs/{slug}/keys/{id}":                  "GetOrgAPIKey",
	"DELETE /v1/orgs/{slug}/keys/{id}":               "RevokeOrgAPIKey",
	"POST /v1/orgs/{slug}/keys/{id}/rotate":          "RotateOrgAPIKey",
	"GET /v1/apps/{slug}/deploy-tokens":              "ListDeployTokens",
	"POST /v1/apps/{slug}/deploy-tokens":             "CreateDeployToken",
	"DELETE /v1/apps/{slug}/deploy-tokens/{id}":      "RevokeDeployToken",
	"POST /v1/apps/{slug}/deploy-tokens/{id}/rotate": "RotateDeployToken",

	// Issue #757 / ADR-100 — unified Trigger primitive. Pin every
	// trigger route; auto-derivation reads either "Triggers" or
	// "TriggersId<Segment>" depending on whether the path carries
	// hyphens, and we want the SDK verb surface to be uniform.
	// The two colon-suffixed routes use the colon-stripped Go name
	// (Go identifiers can't carry `:` so the SDK normalises the
	// path component to the next segment word).
	"POST /v1/triggers":                          "PostTriggers",
	"GET /v1/triggers":                           "GetTriggers",
	"POST /v1/triggers:batch_create":             "PostTriggersBatchCreate",
	"GET /v1/triggers/{id}":                      "GetTriggersId",
	"PATCH /v1/triggers/{id}":                    "PatchTriggersId",
	"DELETE /v1/triggers/{id}":                   "DeleteTriggersId",
	"POST /v1/triggers/{id}/pause":               "PostTriggersIdPause",
	"POST /v1/triggers/{id}/resume":              "PostTriggersIdResume",
	"GET /v1/triggers/{id}/records":              "GetTriggersIdRecords",
	"POST /v1/triggers/{id}/records/{rid}/retry": "PostTriggersIdRecordsRidRetry",
	"POST /v1/triggers/{id}/records/{rid}/drop":  "PostTriggersIdRecordsRidDrop",
	"GET /v1/triggers/{id}/dlq":                  "GetTriggersIdDlq",
	"GET /v1/triggers/{id}/metrics":              "GetTriggersIdMetrics",
	// Internal — schedd posts the batch envelope to the gateway.
	// The SDK surface is optional; the handler is registered on
	// the gateway synth plane.
	"POST /v1/invocations:dispatch_batch": "PostInvocationsDispatchBatch",
	// Issue #879 / ADR-100 PR-C — tenant surfaces. The auto-derivation
	// produces names with literal hyphens (the path carries the
	// "tenant-surfaces" segment); the SDK verbs follow the operationId
	// (ListTenantSurfaces, CreateTenantSurface, etc.) so the
	// explicit map drops the path-separator noise and keeps the SDK
	// surface cohesive with the CLI (`gregale tenant-surfaces ...`).
	"GET /v1/apps/{slug}/tenant-surfaces":                              "ListTenantSurfaces",
	"POST /v1/apps/{slug}/tenant-surfaces":                             "CreateTenantSurface",
	"GET /v1/apps/{slug}/tenant-surfaces/{id}":                         "GetTenantSurface",
	"DELETE /v1/apps/{slug}/tenant-surfaces/{id}":                      "DeleteTenantSurface",
	"POST /v1/apps/{slug}/tenant-surfaces/{id}/hostnames":              "AddTenantHostname",
	"DELETE /v1/apps/{slug}/tenant-surfaces/{id}/hostnames/{hostname}": "RemoveTenantHostname",

	// ADR-119 — per-app static egress IP. Same shape as tenant-surfaces:
	// the auto-derivation strips the {slug} placeholder but leaves the
	// hyphen in "static-egress-ip", producing
	// "GetAppsSlugStatic-egress-ip" which doesn't match the SDK verbs
	// (GetAppStaticEgressIP, SetAppStaticEgressIP, ClearAppStaticEgressIP).
	// The explicit map drops the path-separator noise and matches the
	// spec operationId for each verb.
	"GET /v1/apps/{slug}/static-egress-ip":    "GetAppStaticEgressIP",
	"PUT /v1/apps/{slug}/static-egress-ip":    "SetAppStaticEgressIP",
	"DELETE /v1/apps/{slug}/static-egress-ip": "ClearAppStaticEgressIP",
	// Provider-neutral private-network attachment intent. Keep the explicit
	// operation names aligned with the Go client helpers; auto-derivation would
	// retain the `network/private` path separators and produce awkward names.
	"GET /v1/apps/{slug}/network/private":         "GetAppPrivateNetworkAttachment",
	"PUT /v1/apps/{slug}/network/private":         "SetAppPrivateNetworkAttachment",
	"DELETE /v1/apps/{slug}/network/private":      "ClearAppPrivateNetworkAttachment",
	"GET /v1/apps/{slug}/egress/blocked":          "GetAppBlockedEgress",
	"GET /v1/networks":                            "ListPrivateNetworks",
	"POST /v1/networks":                           "CreatePrivateNetwork",
	"GET /v1/networks/{id}":                       "GetPrivateNetwork",
	"GET /v1/networks/{id}/members":               "ListPrivateNetworkMembers",
	"PUT /v1/networks/{id}/policy":                "UpdatePrivateNetworkPolicy",
	"DELETE /v1/networks/{id}":                    "DeletePrivateNetwork",
	"GET /v1/networks/{id}/peerings":              "ListPrivateNetworkPeerings",
	"POST /v1/networks/{id}/peerings":             "CreatePrivateNetworkPeering",
	"GET /v1/networks/{id}/peerings/{peer_id}":    "GetPrivateNetworkPeering",
	"DELETE /v1/networks/{id}/peerings/{peer_id}": "DeletePrivateNetworkPeering",

	// Issue #961 / Mega-A PR-A — zero-config deploy + domains surface.
	// The auto-derivation produces names with literal hyphens for the
	// source-tarball route ("PostAppsSlugDeploymentsSource-tarball")
	// because the path segment carries a hyphen; the SDK verb is
	// "DeployFromSourceTarball" to mirror DeployFromSourceRef (PR #937).
	// GET /v1/domains/{domain} auto-derives to "GetDomainsDomain" (Swagger
	// placeholder noise); the SDK verb drops it, matching the per-app
	// family (GetApp, GetDeployment, GetUsage).
	"POST /v1/apps/{slug}/deployments/source-tarball": "DeployFromSourceTarball",
	"GET /v1/domains/{domain}":                        "GetDomain",
	"POST /v1/domains/plan":                           "PlanDomains",
	"POST /v1/domains/apply":                          "ApplyDomains",
	"GET /v1/domains/{domain}/status":                 "GetDomainStatus", // ADR-20261030151810
	"POST /v1/domains/{domain}/verify":                "VerifyDomain",
	"GET /v1/domains/{domain}/doctor":                 "DomainDoctor",
	"GET /v1/domains/{domain}/hosts":                  "GetDomainHosts",   // ADR-520 amendment 2
	"PUT /v1/domains/{domain}/hosts":                  "SetDomainHosts",   // ADR-520 amendment 2
	"DELETE /v1/domains/{domain}/hosts":               "ClearDomainHosts", // ADR-520 amendment 2

	"POST /v1/apps/{slug}/github/activity/retry":                                                    "RetryGitHubActivity",
	"PATCH /v1/apps/{slug}/workflow-readiness/subscriptions/{id}/notifications/{sequence}":          "UpdateAccountWorkflowReadinessNotification",
	"GET /v1/apps/{slug}/workflow-readiness/subscriptions/{id}/notifications/{sequence}":            "CheckAccountWorkflowReadinessNotification",
	"PATCH /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}/notifications/{sequence}": "UpdatePlatformTenantSelfWorkflowReadinessNotification",
	"GET /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}/notifications/{sequence}":   "CheckPlatformTenantSelfWorkflowReadinessNotification",

	"GET /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-status":         "GetNativeIssueTrackerStatus",
	"POST /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-status":        "UpdateNativeIssueTrackerStatus",
	"GET /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-linear-status":  "GetNativeLinearIssueTrackerStatus",
	"POST /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-linear-status": "UpdateNativeLinearIssueTrackerStatus",
	"POST /v1/apps/{slug}/issues/{issue_id}/native-linear-tickets":                        "CreateNativeLinearIssueTicket",
	"GET /v1/apps/{slug}/issue-tracker-linear-connection":                                 "GetIssueTrackerLinearConnection",
	"PUT /v1/apps/{slug}/issue-tracker-linear-connection":                                 "UpdateIssueTrackerLinearConnection",
	"GET /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/auto-sync":             "GetIssueTrackerAutoSync",
	"PUT /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/auto-sync":             "UpdateIssueTrackerAutoSync",
	"POST /v1/apps/{slug}/issues/{issue_id}/native-tickets":                               "CreateNativeIssueTicket",

	// ADR-20261021220456: attack mode; literal hyphens, so the names follow
	// the spec operationIds.
	"GET /v1/apps/{slug}/edge-protection/attack-mode":    "GetAppEdgeAttackMode",
	"PUT /v1/apps/{slug}/edge-protection/attack-mode":    "EnableAppEdgeAttackMode",
	"DELETE /v1/apps/{slug}/edge-protection/attack-mode": "DisableAppEdgeAttackMode",

	"POST /v1/execution-files/{id}/agent-grants":                                   "CreateAgentExecutionFileGrant",
	"POST /v1/apps/{slug}/run-artifact-deliveries/{route}":                         "DeliverRunArtifact",
	"GET /v1/apps/{slug}/run-artifact-deliveries/{route}/{delivery}":               "GetRunArtifactDelivery",
	"POST /v1/apps/{slug}/run-artifact-deliveries/{route}/{delivery}/download-url": "SignRunArtifactDelivery",

	// Literal hyphen; follows operationIds issueDevPostgresLocalLogin and
	// revokeDevPostgresLocalLogin (ADR-20261203140817).
	"POST /v1/dev/sessions/{project}/postgres/local-logins":                                  "IssueDevPostgresLocalLogin",
	"DELETE /v1/dev/sessions/{project}/postgres/local-logins/{id}":                           "RevokeDevPostgresLocalLogin",
	"GET /v1/postgres/recovery":                                                              "GetManagedPostgresRecoveryReport",
	"GET /v1/orgs/{organization}/postgres/recovery":                                          "GetManagedPostgresRecoveryReport",
	"GET /v1/postgres/databases/{id}/restore-drill-runs/recovery-status":                     "GetManagedPostgresRecoveryStatus",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/recovery-status": "GetManagedPostgresRecoveryStatus",
	"GET /v1/postgres/databases/{id}/restore-drill-runs/alerts":                              "GetManagedPostgresRecoveryAlerts",
	"PUT /v1/postgres/databases/{id}/restore-drill-runs/alerts":                              "SetManagedPostgresRecoveryAlerts",
	"DELETE /v1/postgres/databases/{id}/restore-drill-runs/alerts":                           "DisableManagedPostgresRecoveryAlerts",
	"GET /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts":          "GetManagedPostgresRecoveryAlerts",
	"PUT /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts":          "SetManagedPostgresRecoveryAlerts",
	"DELETE /v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts":       "DisableManagedPostgresRecoveryAlerts",

	// ADR-20261230093736: source maps of the scripts a deployment serves.
	"PUT /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps":    "PublishIssueBrowserSourceMaps",
	"GET /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps":    "ListIssueBrowserSourceMaps",
	"DELETE /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps": "DeleteIssueBrowserSourceMaps",
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "sdk-coverage: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := findRepoRoot()
	if err != nil {
		return err
	}
	spec, err := loadSpec(filepath.Join(root, specRelPath))
	if err != nil {
		return err
	}
	methods, err := loadClientMethods(filepath.Join(root, sdkRelPath))
	if err != nil {
		return err
	}
	report := analyze(spec, methods)
	report.print()
	if !report.ok() {
		os.Exit(1)
	}
	return nil
}

// report collects the drift findings.
type reportT struct {
	missing []string // spec routes without an SDK method
	warn    []string // SDK methods without a spec route (soft)
}

func (r reportT) ok() bool { return len(r.missing) == 0 }
func (r *reportT) print() {
	if len(r.missing) == 0 && len(r.warn) == 0 {
		fmt.Println("sdk-coverage: PASS — every spec route has a typed SDK method")
		return
	}
	if len(r.missing) > 0 {
		fmt.Println("sdk-coverage: FAIL — these spec routes have no SDK method:")
		for _, m := range r.missing {
			fmt.Printf("  - %s\n", m)
		}
	}
	if len(r.warn) > 0 {
		fmt.Println("sdk-coverage: warn — these SDK methods have no matching spec route (usually helpers like List*All):")
		for _, w := range r.warn {
			fmt.Printf("  - %s\n", w)
		}
	}
}

// Convenience aliases share a route with its checked path-shaped method.
// An alias is accounted for only while that route still exists in the spec.
var methodAliasRoutes = map[string]string{
	"PatchDeploymentTrafficReviewedWithPreviewRoute": "PATCH /v1/deployments/{id}/traffic",
	"DeleteSecretGroupValuePurgingHistory":           "DELETE /v1/secret-groups/{name}/values/{key}",
	"ResumeProjectRollback":                          "POST /v1/projects/{slug}/rollbacks/{operation}/resume",
	"StreamExecutionPipeline":                        "GET /v1/execution-pipelines/{id}/events",
	"WatchExecutionPipeline":                         "GET /v1/execution-pipelines/{id}/events",
	"CancelDelegatedToolInvocation":                  "POST /v1/delegated-tool-invocations/{id}/{action}",
	"FinishDelegatedToolInvocation":                  "POST /v1/delegated-tool-invocations/{id}/{action}",
	"CancelToolInvocation":                           "POST /v1/tool-invocations/{id}/{action}",
	"FinishToolInvocation":                           "POST /v1/tool-invocations/{id}/{action}",
	"UpsertDevSession":                               "PUT /v1/dev/sessions/{project}",
	"ListAppsSelected":                               "GET /v1/apps",
	"ListManagedPostgresDatabasesSelected":           "GET /v1/postgres/databases",
	"ListCronsSelected":                              "GET /v1/crons",
	"ListJobsSelected":                               "GET /v1/jobs",
}

func analyze(spec map[string]map[string]any, methods map[string]bool) reportT {
	r := reportT{}
	methodUsage := map[string]bool{} // SDK methods touched by a route
	routeUsage := map[string]bool{}
	for path, ops := range spec {
		for method := range ops {
			key := strings.ToUpper(method) + " " + path
			if routeExclude[key] {
				continue
			}
			sdkName := methodRouteMap[key]
			if sdkName == "" {
				sdkName = deriveMethodName(method, path)
			}
			if !methods[sdkName] {
				r.missing = append(r.missing, fmt.Sprintf("%s → SDK method %q", key, sdkName))
			}
			methodUsage[sdkName] = true
			routeUsage[key] = true
		}
	}
	for m := range methods {
		if sdkMethodExclude[m] || methodUsage[m] || routeUsage[methodAliasRoutes[m]] {
			continue
		}
		r.warn = append(r.warn, m+" (no spec route)")
	}
	sort.Strings(r.missing)
	sort.Strings(r.warn)
	return r
}

// deriveMethodName produces a best-effort SDK method name from a
// path + method. Falls back to "<Method>_<path-sanitized>" so the
// failure message is descriptive even when the auto-derivation
// misses the mark. The map in methodRouteMap overrides this when
// the natural verb differs (e.g. POST …/deployments → Deploy).
//
// Today every spec route is in methodRouteMap, so this function is
// unreachable at runtime. It exists only as a fallback so a future
// route that ships without a map entry produces a descriptive error
// (the developer sees "POST /v1/apps/{slug}/x → SDK method PostAppsSlugX"
// instead of "unknown"). Not authoritative; methodRouteMap is.
func deriveMethodName(method, path string) string {
	method = titleCase(strings.ToLower(method))
	// Strip /v1/ prefix and {} placeholders; title-case each segment.
	cleaned := strings.TrimPrefix(path, "/v1/")
	cleaned = strings.ReplaceAll(cleaned, "{", "")
	cleaned = strings.ReplaceAll(cleaned, "}", "")
	segments := strings.Split(cleaned, "/")
	for i, s := range segments {
		segments[i] = titleCase(s)
	}
	res := strings.Join(segments, "")
	return method + res
}

// titleCase upper-cases the first byte and leaves the rest unchanged.
// Avoids importing golang.org/x/text/cases for a fallback-only helper
// that the drift gate never reaches at runtime (every spec route is
// in methodRouteMap).
func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 16; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
	return "", fmt.Errorf("go.mod not found (walked up 16 levels)")
}

// loadSpec reads api/openapi.yaml and returns path -> method -> true.
// Same string-keyed view as cmd/apid/spec_compliance_test.go.
func loadSpec(path string) (map[string]map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	root := yaml.Node{}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return nil, fmt.Errorf("unexpected spec yaml shape")
	}
	spec := root.Content[0]
	// OpenAPI is a flat mapping; walk top-level Content (alternating
	// key/value nodes) rather than depending on a ContentMap helper.
	var paths *yaml.Node
	for i := 0; i+1 < len(spec.Content); i += 2 {
		if spec.Content[i].Value == "paths" {
			paths = spec.Content[i+1]
			break
		}
	}
	if paths == nil {
		return out, nil
	}
	for i := 0; i+1 < len(paths.Content); i += 2 {
		pn := paths.Content[i]   // path key
		on := paths.Content[i+1] // operation mapping
		if on.Kind != yaml.MappingNode {
			continue
		}
		methods := map[string]any{}
		for j := 0; j+1 < len(on.Content); j += 2 {
			m := on.Content[j].Value
			switch m {
			case "get", "post", "put", "patch", "delete":
				if monetizationConsoleRoutes[strings.ToUpper(m)+" "+pn.Value] {
					var operation struct {
						Internal bool `yaml:"x-internal"`
					}
					if err := on.Content[j+1].Decode(&operation); err == nil && operation.Internal {
						continue
					}
				}
				methods[m] = true
			}
		}
		if len(methods) > 0 {
			out[pn.Value] = methods
		}
	}
	return out, nil
}

// loadClientMethods walks pkg/api/*.go and returns the set of method
// names declared on *Client (the public SDK surface).
func loadClientMethods(dir string) (map[string]bool, error) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files, packages, err := parseClientSourceFiles(fset, dir, entries)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("package %q not found in %s (found %d packages)", sdkPackageName, dir, len(packages))
	}
	out := map[string]bool{}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			fd, ok := n.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || !fd.Name.IsExported() {
				return true
			}
			// Filter to methods on *Client only.
			if !isClientRecv(fd.Recv) {
				return true
			}
			out[fd.Name.Name] = true
			return true
		})
	}
	return out, nil
}

// Inspect every Go source file, including build-tagged sources, for SDK parity.
func parseClientSourceFiles(fset *token.FileSet, dir string, entries []os.DirEntry) ([]*ast.File, map[string]bool, error) {
	var files []*ast.File
	packages := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.ParseComments)
		if err != nil {
			return nil, nil, err
		}
		packages[file.Name.Name] = true
		if file.Name.Name == sdkPackageName {
			files = append(files, file)
		}
	}
	return files, packages, nil
}

func isClientRecv(recv *ast.FieldList) bool {
	if recv == nil || len(recv.List) == 0 {
		return false
	}
	t, ok := recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := t.X.(*ast.Ident)
	if !ok {
		return false
	}
	return id.Name == "Client"
}

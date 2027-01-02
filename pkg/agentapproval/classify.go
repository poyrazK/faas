// Package agentapproval decides which requests of an agent key need a
// person's approval (ADR-20261104140058). It classifies routes by their
// ServeMux pattern; apid's authentication middleware applies it.
package agentapproval

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Target says what a production request addresses, so the gate can tell a
// production app from a preview.
type Target int

const (
	// TargetNone: the category applies whatever the request addresses.
	TargetNone Target = iota
	// TargetApp: production only when the {slug} app is a production app.
	TargetApp
	// TargetDeployment: production only when the {id} deployment's app is.
	TargetDeployment
	// TargetEdgeRule: production only when the {id} edge rule's app is.
	TargetEdgeRule
	// TargetAppConfig: production only when the {slug} app is a production
	// app and the write targets its production scope (?scope= or
	// ?environment= empty, default or production).
	TargetAppConfig
	// TargetIssue: gated whatever the app, but only when the {issue_id}
	// issue of the {slug} app exists; a missing one is the handler's 404,
	// not a request for a person to approve (Issues hunt r127).
	TargetIssue
)

// Rule is the classification of one route.
type Rule struct {
	// Required asks for approval independently of configurable categories.
	Required bool
	Category string
	Target   Target
	// Window, when positive, lets one approval cover the key's same request
	// for this long after its first use (ADR-20261111150000); zero allows
	// exactly one request.
	Window time.Duration
	// Connect says the Connect consent covers the route
	// (ADR-20261127160000 §3): a hosted MCP connection that holds the grant
	// needs no per-request approval for it (ConnectApproves).
	Connect bool
}

var wildcard = regexp.MustCompile(`\{[^}]*\}`)

// Normalize turns a ServeMux or OpenAPI pattern ("POST /v1/apps/{slug}") into
// the form the tables use, with every wildcard written "{}", so the names a
// route registration and the spec give a parameter do not matter.
func Normalize(pattern string) string {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		return pattern
	}
	path = strings.TrimSuffix(wildcard.ReplaceAllString(path, "{}"), "{$}")
	return method + " " + path
}

// exempt DELETE routes undo nothing a person relies on: an agent
// disconnecting itself, aborting its own upload, its developer sandboxes,
// and cancelling a scheduled release. Revoking agent connections needs an
// admin credential, which an agent key never holds: the route refuses the
// agent, so asking a person first would only lead to that refusal.
var exempt = map[string]bool{
	"DELETE /v1/agent-connections/self":       true,
	"DELETE /v1/uploads/{}":                   true,
	"DELETE /v1/deployments/{}/schedule":      true,
	"DELETE /v1/agent-connections/{}":         true,
	"DELETE /v1/orgs/{}/agent-connections/{}": true,
	// A plan mandate is a person's to clear; an agent is refused.
	"DELETE /v1/agent-connections/{}/plan-mandate": true,
}

// exemptPrefixes are developer sandboxes (gregale dev) an agent creates and
// throws away as it works.
var exemptPrefixes = []string{"/v1/dev/"}

// destructivePosts destroy data through POST.
var destructivePosts = map[string]bool{
	"POST /v1/preview/{}/destroy":                 true,
	"POST /v1/apps/{}/deployments/clear-obsolete": true,
	"POST /v1/triggers/{}/records/{}/drop":        true,
	// MCP data tool deletes (ADR-20261129150000) remove customer rows.
	"POST /v1/apps/{}/data-api/mcp/delete": true,
	// An object deletion batch and a purge destroy data (prod hunt r84,
	// r86); a registry cleanup or retirement removes entities.
	"POST /v1/apps/{}/buckets/{}/objects/deletions":    true,
	"POST /v1/deleted-apps/{}/purge":                   true,
	"POST /v1/apps/{}/entities/registry/cleanup/start": true,
	"POST /v1/apps/{}/entities/retirement/start":       true,
}

// production routes deploy, roll back, restart or move traffic. Edge-rule
// writes are here too (ADR-091 amendment 2026-11-07): a route, redirect,
// maintenance, rewrite or async rule moves or stops a production app's
// traffic as surely as a rollback, and a gate edit opens or closes it.
var production = map[string]Target{
	"POST /v1/apps/{}/deployment-promotions/{}/repair-submission/apply": TargetApp,
	// A tenant hostname exposes traffic, under a prefix Safe passes.
	"POST /v1/platform-tenant-self/hostnames":              TargetNone,
	"POST /v1/apps/{}/deployments":                         TargetApp,
	"POST /v1/apps/{}/deployments/source-ref":              TargetApp,
	"POST /v1/apps/{}/deployments/source-tarball":          TargetApp,
	"POST /v1/apps/{}/deployments/dev-source":              TargetApp,
	"POST /v1/apps/{}/rollback":                            TargetApp,
	"POST /v1/apps/{}/config/rollback":                     TargetApp,
	"POST /v1/apps/{}/rollouts/recover":                    TargetApp,
	"POST /v1/apps/{}/restart":                             TargetApp,
	"POST /v1/apps/{}/edge-rules/rollback":                 TargetApp,
	"POST /v1/apps/{}/edge-rules":                          TargetApp,
	"PATCH /v1/edge-rules/{}":                              TargetEdgeRule,
	"POST /v1/edge-rules/{}/waf-exclusions":                TargetEdgeRule,
	"PUT /v1/apps/{}/edge-protection/attack-mode":          TargetApp,
	"POST /v1/apps/{}/openapi/apply":                       TargetApp,
	"POST /v1/apps/{}/route-policy/apply":                  TargetApp,
	"POST /v1/apps/{}/routes/insights/{}/fix":              TargetApp,
	"PATCH /v1/deployments/{}/traffic":                     TargetDeployment,
	"POST /v1/deployments/{}/promote":                      TargetDeployment,
	"POST /v1/deployments/{}/promote-with-application-ack": TargetDeployment,
	"POST /v1/deployments/{}/canary/advance":               TargetDeployment,
	"POST /v1/deployments/{}/retry":                        TargetDeployment,
	"POST /v1/deployments/{}/approvals":                    TargetDeployment,

	// Project deploys, environment promotions, release sets and GitOps
	// sources deploy or move traffic for every app of an environment
	// (deploy review 2026-11-10, D3). An environment records no production
	// flag, so these ask on every environment (TargetNone); protected
	// environments keep their own approval token on top.
	// MCP data tool writes (ADR-20261129150000) change customer rows on
	// any app, production or not, so every one asks.
	"POST /v1/apps/{}/data-api/mcp/write": TargetNone,

	"POST /v1/projects/apply-plan":                                                 TargetNone,
	"POST /v1/projects/safe-deploy":                                                TargetNone,
	"POST /v1/projects/{}/environments/{}/promote":                                 TargetNone,
	"POST /v1/projects/{}/environments/{}/promotions/{}/rollback":                  TargetNone,
	"POST /v1/projects/{}/environments/{}/promotions/{}/recover-migration":         TargetNone,
	"POST /v1/projects/{}/environments/{}/release-sets":                            TargetNone,
	"POST /v1/projects/{}/environments/{}/release-sets/activate":                   TargetNone,
	"POST /v1/projects/{}/environments/{}/release-sets/deactivate":                 TargetNone,
	"POST /v1/projects/{}/environments/{}/release-sets/rollback":                   TargetNone,
	"POST /v1/projects/{}/environments/{}/gitops/source":                           TargetNone,
	"PATCH /v1/projects/{}/environments/{}/gitops/source":                          TargetNone,
	"POST /v1/projects/{}/environments/{}/gitops/source/rebind":                    TargetNone,
	"POST /v1/projects/{}/environments/{}/gitops/adopt":                            TargetNone,
	"POST /v1/projects/{}/environments/{}/gitops/overrides":                        TargetNone,
	"POST /v1/projects/{}/environments/{}/gitops/revisions/approve":                TargetNone,
	"POST /v1/orgs/{}/projects/{}/deploy":                                          TargetNone,
	"POST /v1/orgs/{}/projects/{}/environments/{}/promote":                         TargetNone,
	"POST /v1/orgs/{}/projects/{}/environments/{}/promotions/{}/rollback":          TargetNone,
	"POST /v1/orgs/{}/projects/{}/environments/{}/promotions/{}/recover-migration": TargetNone,
	"POST /v1/orgs/{}/projects/{}/environments/{}/release-sets":                    TargetNone,

	// Configuration reaches production at the next wake like a release, so a
	// production variable, secret or app setting asks as a restart and a
	// config rollback already did (apps/projects review 2026-11-10, P10).
	// Deletes ask as the delete category.
	"PUT /v1/apps/{}/env/{}":                                            TargetAppConfig,
	"POST /v1/apps/{}/env/batch":                                        TargetAppConfig,
	"PUT /v1/apps/{}/secrets/{}":                                        TargetAppConfig,
	"PUT /v1/apps/{}/secret-references/{}":                              TargetAppConfig,
	"PATCH /v1/apps/{}":                                                 TargetApp,
	"PUT /v1/projects/{}/environments/{}/config":                        TargetNone,
	"PUT /v1/projects/{}/environments/{}/secrets/{}":                    TargetNone,
	"PUT /v1/orgs/{}/projects/{}/environments/{}/config":                TargetNone,
	"PUT /v1/projects/{}/environments/{}/workloads/{}/policies":         TargetNone,
	"PUT /v1/orgs/{}/projects/{}/environments/{}/workloads/{}/policies": TargetNone,

	// A command runs with the live deployment's credentials and can change
	// production data like a migration (ADR-20261117215858 §1).
	"POST /v1/apps/{}/tasks": TargetApp,

	// A replay runs the app's code again on old input, and workflow
	// recovery re-runs or stops its steps (ADR-20261117232109). The run
	// routes name only the run, so they ask on every environment.
	"POST /v1/apps/{}/dlq/{}/replay":                TargetApp,
	"POST /v1/apps/{}/dlq:replay_all":               TargetApp,
	"POST /v1/apps/{}/queues/dead_letter/{}/replay": TargetApp,
	"POST /v1/apps/{}/workflows/runs:cancel-queued": TargetApp,
	"POST /v1/workflows/runs/{}/cancel":             TargetNone,
	"POST /v1/workflows/runs/{}/resume":             TargetNone,
	"POST /v1/workflows/runs/{}/steps/{}/retry":     TargetNone,

	// Pausing a subscription stops event processing, and a recovery
	// replays matched events through the app's code (ADR-20261118161500).
	"POST /v1/apps/{}/event-subscriptions/{}/delivery-control/pause": TargetApp,
	"POST /v1/apps/{}/event-recoveries":                              TargetApp,

	// ADR-20261119190000: starting or shipping an experiment changes what a
	// flag serves; publishing a saved workflow changes what runs; schema
	// versions decide which events a subscription takes. Registering a
	// schema is account-wide, so it asks on every account.
	"POST /v1/projects/{}/environments/{}/experiments/{}/start": TargetNone,
	"POST /v1/projects/{}/environments/{}/experiments/{}/ship":  TargetNone,
	"POST /v1/apps/{}/workflows/stored/{}/publish":              TargetApp,
	"PUT /v1/apps/{}/event-subscriptions/{}/schema-versions":    TargetApp,
	"POST /v1/event-schemas":                                    TargetNone,

	// Flag publishes change what an environment's code does at its next
	// request (ADR-20261117215858 §3). The kill route stays ungated: it
	// only makes the app serve the fallback its own code chose.
	"PUT /v1/projects/{}/environments/{}/flags":                     TargetNone,
	"POST /v1/projects/{}/environments/{}/flags/rollback":           TargetNone,
	"POST /v1/projects/{}/environments/{}/flags/{}/rollout/promote": TargetNone,
}

// productionRouteOnly are production routes whose ServeMux pattern differs
// from api/openapi.yaml: the promotion action route the spec writes as /abort
// and /recover. The gate classifies the ServeMux pattern, so these are listed
// as registered.
var productionRouteOnly = map[string]Target{
	"POST /v1/orgs/{}/projects/{}/environments/{}/promotions/{}/{}": TargetNone,
	"POST /v1/projects/{}/environments/{}/promotions/{}/{}":         TargetNone,
}

// credentials mint keys and tokens; every POST ending in /rotate or
// /rotate-secret is one too.
var credentials = map[string]bool{
	"POST /v1/keys":                                                            true,
	"POST /v1/orgs/{}/keys":                                                    true,
	"PATCH /v1/account/keys/grace_window_days":                                 true,
	"POST /v1/apps/{}/deploy-tokens":                                           true,
	"POST /v1/apps/{}/ai-access-tokens":                                        true,
	"POST /v1/apps/{}/ai-development/tokens":                                   true,
	"POST /v1/apps/{}/issue-ingest-tokens":                                     true,
	"POST /v1/apps/{}/consumers/{}/keys":                                       true,
	"POST /v1/account/platform-tenants/{}/access-tokens":                       true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/groups/{}/credentials": true,
	"POST /v1/apps/{}/realtime/endpoints/{}/auth/rotate/finalize":              true,
	// Hands apid a Data API server key for MCP data tools (ADR-20261129150000).
	"PUT /v1/apps/{}/data-api/mcp": true,
	// Under prefixes Safe otherwise passes: these mint a credential or a
	// grant (code review of the r84 default-deny gate).
	"POST /v1/platform-tenant-self/credentials/apply": true,
	"POST /v1/platform-tenant-self/consumers":         true,
	"POST /v1/platform-tenant-self/consumers/apply":   true,
	"POST /v1/execution-files/{}/agent-grants":        true,
	"POST /v1/executions/{}/artifact-grants":          true,
	// The hosted page seals a consumer's upstream credential
	// (ADR-20261206150000).
	"PUT /v1/consumer-signup/{}/credentials/{}": true,
}

// billing routes change plans, subscriptions, payment and spending settings.
var billing = map[string]bool{
	"PATCH /v1/account/plan":                                true,
	"PATCH /v1/orgs/{}/plan":                                true,
	"POST /v1/account/platform-tenants/{}/plan-assignments": true,
	"POST /v1/apps/{}/consumers/{}/plan-assignments":        true,
	"PUT /v1/apps/{}/consumer-billing-policy":               true,
	// A consumer spend cap is a spending setting (ADR-20261118161500).
	"PUT /v1/apps/{}/consumers/{}/spend-cap": true,
}

// billingRouteOnly are billing routes api/openapi.yaml does not carry yet,
// listed as registered. A sandbox tool grant lets another account run
// sessions its owner pays for, and a tool's spend cap bounds them
// (ADR-20261218142233 amendments 3 and 4).
var billingRouteOnly = map[string]bool{
	"POST /v1/sandbox-tools/{}/grants":                  true,
	"PUT /v1/sandbox-tools/{}/spend-cap":                true,
	"DELETE /v1/sandbox-tools/{}/spend-cap":             true,
	"DELETE /v1/sandbox-tool-statements/billing-policy": true,
}

var billingPath = regexp.MustCompile(`(^|/)(billing|consumer-billing)(/|$)|/billing-[a-z-]+(/|$)|^/v1/billing/`)

// budgetRoutes change an app's standing capacity, so their handlers charge
// the agent's budget (ADR-20261111114059 slices 1 to 3).
var budgetRoutes = map[string]bool{
	"PATCH /v1/apps/{}":                             true,
	"POST /v1/apps/{}/scaling":                      true,
	"POST /v1/apps/{}/prewarm":                      true,
	"POST /v1/apps":                                 true,
	"PATCH /v1/deployments/{}":                      true,
	"POST /v1/postgres/databases":                   true,
	"POST /v1/postgres/databases/{}/compute-policy": true,
	"POST /v1/postgres/databases/{}/resize":         true,
	"POST /v1/postgres/databases/{}/restore":        true,
	"POST /v1/projects/{}/environments":             true,
	"POST /v1/projects/{}/environment-clones":       true,
	"POST /v1/projects/{}/environments/{}/branches": true,
	// Source deploys apply gregale.yaml's deployment settings.
	"POST /v1/apps/{}/deployments":                true,
	"POST /v1/apps/{}/deployments/source-ref":     true,
	"POST /v1/apps/{}/deployments/source-tarball": true,
	"POST /v1/uploads/{}/commit":                  true,
	// A cron wakes its app on schedule, so one that fires more often than
	// the app idles keeps it running (cost-control review 2026-11-19, N3).
	"POST /v1/crons":     true,
	"PATCH /v1/crons/{}": true,
}

// ChargesBudget reports whether a route's handler charges the agent's
// budget, so the request must be bound before the handler reads its body.
func ChargesBudget(pattern string) bool {
	return budgetRoutes[Normalize(pattern)]
}

// previewRoutes accept the budget preview header (ADR-20261111114059,
// amendment 2026-11-13): their handlers price every request they accept
// before any write, so answering at the price writes nothing
// (TestAgentBudgetPreviewWritesNothing). A route joins only with that
// test.
var previewRoutes = map[string]bool{
	"PATCH /v1/apps/{}":                             true,
	"POST /v1/apps/{}/scaling":                      true,
	"POST /v1/apps/{}/prewarm":                      true,
	"POST /v1/apps":                                 true,
	"PATCH /v1/deployments/{}":                      true,
	"POST /v1/postgres/databases":                   true,
	"POST /v1/postgres/databases/{}/compute-policy": true,
	"POST /v1/postgres/databases/{}/resize":         true,
	"POST /v1/postgres/databases/{}/restore":        true,
	"POST /v1/projects/{}/environments":             true,
	"POST /v1/projects/{}/environment-clones":       true,
	"POST /v1/projects/{}/environments/{}/branches": true,
	// The handler fetches and checks the repository, then answers at
	// the price of its gregale.yaml before preparing the rollout.
	"POST /v1/apps/{}/deployments/source-ref": true,
}

// Previewable reports whether a route accepts the budget preview header.
func Previewable(pattern string) bool {
	return previewRoutes[Normalize(pattern)]
}

// PreviewRoutes lists the previewable route patterns, for tests.
func PreviewRoutes() []string {
	out := make([]string, 0, len(previewRoutes))
	for p := range previewRoutes {
		out = append(out, p)
	}
	return out
}

// contextLiveRoutes change which version of a context package agents get:
// what every agent that uses it is told. A person approves that whatever
// categories the connection chose (ADR-20261218233807 amendment 17).
// Packages are internal, so api/openapi.yaml does not carry them yet.
var contextLiveRoutes = map[string]bool{
	"POST /v1/agent-context-packages/{}/proposals/{}/promote": true,
	"PUT /v1/agent-context-packages/{}/live":                  true,
	"POST /v1/agent-context-packages/{}/rollback":             true,
	"PUT /v1/agent-context-packages/{}/canary":                true,
	// A followed branch makes what it holds live.
	"PUT /v1/agent-context-packages/{}/git": true,
}

// ContextLiveRule is the rule of contextLiveRoutes, and of a push that goes
// live at once, which its handler gates: the query tells it from a draft's.
var ContextLiveRule = Rule{Category: api.AgentApprovalProduction, Required: true}

// gatedReads are reads that hand an agent something a person should agree
// to: the developer debugger tunnel evaluates code in, and reads the
// environment of, a running app (ADR-20261111150000). A debugger opens one
// tunnel per connection, so one approval covers the tunnel for a window.
var gatedReads = map[string]Rule{
	"GET /v1/apps/{}/debug": {Category: api.AgentApprovalCredentials, Window: api.DevDebugApprovalWindow},
}

// RecordedRead reports whether an agent key's read of the route is written
// to the agent activity log like a write is.
func RecordedRead(pattern string) bool {
	_, ok := gatedReads[Normalize(pattern)]
	return ok
}

// connectRoutes are what the Connect screen's deploy consent names
// (ADR-20261127160000 §3): reviewed deployments, production promotion,
// checked rollback, restarts, domain and cron removal, configuration (the
// env:write choice) and undo of the agent's own changes. An upload commit
// is gated by its handler with UploadCommitRule. Widening this set needs
// the owner's decision and an amendment of that ADR.
var connectRoutes = map[string]bool{
	"POST /v1/first-git-previews/apply":                    true,
	"POST /v1/first-git-previews/enable-previews":          true,
	"POST /v1/apps/{}/deployments":                         true,
	"POST /v1/apps/{}/deployments/source-ref":              true,
	"POST /v1/apps/{}/deployments/source-tarball":          true,
	"POST /v1/deployments/{}/retry":                        true,
	"PATCH /v1/apps/{}":                                    true,
	"PATCH /v1/deployments/{}/traffic":                     true,
	"POST /v1/deployments/{}/promote":                      true,
	"POST /v1/deployments/{}/promote-with-application-ack": true,
	"POST /v1/deployments/{}/canary/advance":               true,
	"POST /v1/apps/{}/rollback":                            true,
	"POST /v1/apps/{}/restart":                             true,
	"DELETE /v1/domains/{}":                                true,
	"DELETE /v1/domains/{}/hosts":                          true,
	"DELETE /v1/crons/{}":                                  true,
	"PUT /v1/apps/{}/env/{}":                               true,
	"POST /v1/apps/{}/env/batch":                           true,
	"POST /v1/apps/{}/config/rollback":                     true,
	"POST /v1/agent-connections/self/undo":                 true,
}

// UploadCommitRule is the rule of an upload commit to a production app,
// which deploys like POST /v1/apps/{slug}/deployments.
var UploadCommitRule = Rule{Category: api.AgentApprovalProduction, Connect: true}

// PlanUpgradeRule is the rule of an agent's plan upgrade, which its handler
// gates once it knows no plan mandate covers it (ADR-20261225143614 §2).
var PlanUpgradeRule = Rule{Category: api.AgentApprovalBilling, Required: true}

// ConnectApproves reports whether a Connect grant stands in for a person's
// approval of a request under rule (ADR-20261127160000 §4): only for a
// covered route, only while the key has not chosen its own categories, and
// never for a category in the organization's floor (with production or
// delete in the floor, undo asks too). chosen is the key's own choice: the
// grant outranks an account default (ADR-20261104140058 amendment
// 2026-12-06).
func ConnectApproves(rule Rule, chosen bool, floor []string) bool {
	if !rule.Connect || chosen || slices.Contains(floor, rule.Category) {
		return false
	}
	return rule.Category != api.AgentApprovalUndo ||
		(!slices.Contains(floor, api.AgentApprovalProduction) && !slices.Contains(floor, api.AgentApprovalDelete))
}

// Classify returns the rule for a request's route pattern, and false when
// the request needs no approval.
func Classify(pattern string) (Rule, bool) {
	rule, ok := classify(pattern)
	rule.Connect = ok && connectRoutes[Normalize(pattern)]
	return rule, ok
}

func classify(pattern string) (Rule, bool) {
	key := Normalize(pattern)
	if rule, ok := gatedReads[key]; ok {
		return rule, true
	}
	method, path, ok := strings.Cut(key, " ")
	if !ok || method == "GET" || method == "HEAD" || method == "OPTIONS" || exempt[key] || strings.HasPrefix(path, "/v1/admin/") {
		return Rule{}, false
	}
	for _, prefix := range exemptPrefixes {
		if strings.HasPrefix(path, prefix) {
			return Rule{}, false
		}
	}
	switch {
	case contextLiveRoutes[key]:
		return ContextLiveRule, true
	case undoRoutes[key]:
		return Rule{Category: api.AgentApprovalUndo}, true
	case key == "DELETE /v1/apps/{}/issues/{}":
		return Rule{Category: api.AgentApprovalDelete, Target: TargetIssue}, true
	case billingRouteOnly[key]:
		// Before the DELETE rule: removing a spend cap lets calls cost more.
		return Rule{Category: api.AgentApprovalBilling}, true
	case method == "DELETE" || destructivePosts[key]:
		return Rule{Category: api.AgentApprovalDelete}, true
	case billing[key] || (billingPath.MatchString(path) && !strings.HasSuffix(path, "/preview") && !strings.HasSuffix(path, "/portal")):
		return Rule{Category: api.AgentApprovalBilling}, true
	case credentials[key] || (method == "POST" && (strings.HasSuffix(path, "/rotate") || strings.HasSuffix(path, "/rotate-secret"))):
		return Rule{Category: api.AgentApprovalCredentials}, true
	}
	if target, ok := production[key]; ok {
		return Rule{Category: api.AgentApprovalProduction, Target: target}, true
	}
	if target, ok := productionRouteOnly[key]; ok {
		return Rule{Category: api.AgentApprovalProduction, Target: target}, true
	}
	if Safe(key) {
		return Rule{}, false
	}
	return Rule{Category: api.AgentApprovalProduction, Target: defaultTarget(path)}, true
}

// Settings are the inputs of a key's effective approval categories: its own
// set and whether it chose one, its account's default and whether the
// account set one, and its organization's floor.
type Settings struct {
	Own, AccountDefault, Floor []string
	Chosen, AccountChosen      bool
}

// Effective is the set of categories a key must have approved: its own set,
// or when it chose none its account's default, or when the account set none
// api.DefaultAgentApprovalCategories; plus its organization's floor, which
// nothing loosens (ADR-20261104140058 amendment 2026-12-06).
func Effective(s Settings) map[string]bool {
	base := s.Own
	switch {
	case s.Chosen:
	case s.AccountChosen:
		base = s.AccountDefault
	default:
		base = api.DefaultAgentApprovalCategories
	}
	out := map[string]bool{}
	for _, category := range base {
		out[category] = true
	}
	for _, category := range s.Floor {
		out[category] = true
	}
	return out
}

// Asks reports whether a request of rule's category needs a person's
// approval under the effective categories. An agent's own undo asks under
// undo, production or delete: it may change a production app, and it
// deletes what the agent created.
func Asks(categories map[string]bool, rule Rule) bool {
	if rule.Required {
		return true
	}
	if rule.Category == api.AgentApprovalUndo {
		return categories[api.AgentApprovalUndo] || categories[api.AgentApprovalProduction] || categories[api.AgentApprovalDelete]
	}
	return categories[rule.Category]
}

// undoRoutes apply an agent's undo of its own changes.
var undoRoutes = map[string]bool{
	"POST /v1/agent-connections/self/undo": true,
}

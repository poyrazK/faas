package agentapproval

import "strings"

// Default-deny (prod hunt r84, 2026-11-29; ADR-20261104140058 amendment
// 2026-11-29): a write no table names asks as a production change, so a
// route added later fails closed. Safe lists the writes that stay ungated.

// defaultTarget is the production target of an unlisted write, read from
// the first segment that names a resource: an app, deployment or edge-rule
// route asks only when it addresses production.
func defaultTarget(path string) Target {
	switch {
	case strings.HasPrefix(path, "/v1/apps/{}"):
		return TargetApp
	case strings.HasPrefix(path, "/v1/deployments/{}"):
		return TargetDeployment
	case strings.HasPrefix(path, "/v1/edge-rules/{}"):
		return TargetEdgeRule
	}
	return TargetNone
}

// Safe reports whether an unlisted write (a normalized pattern) is one an
// agent makes without a person's approval: a read spelled as a POST (plans,
// previews, checks, dry runs), a data-plane or runtime call another
// credential makes, or an additive change inside the account that neither
// moves or exposes traffic, sends data out of the account, mints a
// credential nor destroys anything. Every other unlisted write asks.
func Safe(key string) bool {
	if safe[key] || safeRouteOnly[key] {
		return true
	}
	_, path, _ := strings.Cut(key, " ")
	for _, prefix := range safePrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	for _, suffix := range safeSuffixes {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

// safeSuffixes end routes that compute an answer and change nothing.
var safeSuffixes = []string{
	"/plan", "/preview", "-preview", ":preview", "/dry-run", ":simulate",
	"/check", "-check", "/validate", ":validate", "/inspect", "/compare",
	"/diff", "/evaluate", "/scan", "/lookup", "/list", "/portal",
	"/insights/funnel", "/insights/retention",
	"/release-sets/prepare", "/release-sets/prepare-deactivation", "/release-sets/prepare-rollback",
}

// safePrefixes are surfaces an agent key does not drive: workload runtime
// callbacks, sign-in, inbound hooks, telemetry ingest, tenant self-service,
// data-plane workers with their own credentials, support and sandboxes run
// for partners or the agent's own code. /v1/sales/ is not here: payouts,
// credits and codes move money, so its writes ask by default.
var safePrefixes = []string{
	"/v1/runtime/", "/v1/auth/", "/v1/anonymous/", "/v1/hooks/", "/v1/otel/",
	"/v1/consumer-signup/", "/v1/platform-tenant-self/", "/v1/workload/",
	"/v1/realtime/workers/", "/v1/realtime/publishers/",
	"/v1/support/", "/v1/referrals/",
	"/v1/api-sandbox-runs/", "/v1/api-sandboxes/",
	"/v1/tool-invocations/", "/v1/delegated-tool-invocations/",
	"/v1/executions", "/v1/execution-",
}

// safe lists additive writes an agent makes while it builds: creating apps,
// projects, environments, buckets and their uploads, jobs, crons and runs;
// queue, realtime, invoke and event traffic its own app serves; and
// observability it adds or annotates. Exposure (domains, webhooks, log
// drains, realtime endpoints, listeners, network and auth policy), renames,
// parking and waking, scaling, members and secrets are not here: they ask.
var safe = map[string]bool{
	"POST /v1/first-git-previews/status":                 true,
	"POST /v1/first-git-previews/verify":                 true,
	"POST /v1/apps":                                      true,
	"POST /v1/orgs/{}/apps":                              true,
	"POST /v1/projects":                                  true,
	"POST /v1/orgs/{}/projects":                          true,
	"POST /v1/uploads":                                   true,
	"PATCH /v1/uploads/{}":                               true,
	"POST /v1/apps/{}/previews":                          true,
	"POST /v1/apps/{}/prewarm":                           true,
	"PATCH /v1/apps/{}/labels":                           true,
	"POST /v1/apps/{}/secret-requests":                   true,
	"POST /v1/apps/{}/secret-requests/status":            true,
	"POST /v1/projects/{}/environments":                  true,
	"POST /v1/orgs/{}/projects/{}/environments":          true,
	"POST /v1/projects/{}/environment-clones":            true,
	"POST /v1/projects/{}/environments/{}/branches":      true,
	"POST /v1/projects/{}/environments/{}/branch/extend": true,
	"POST /v1/projects/{}/deployment-readiness":          true,
	// The kill only makes the app serve the fallback its own code chose.
	"POST /v1/projects/{}/environments/{}/flags/{}/kill":    true,
	"POST /v1/projects/{}/environments/{}/insights/saved":   true,
	"PUT /v1/projects/{}/environments/{}/insights/saved/{}": true,
	// Freezes, cancels and revocations stop things; they never start them.
	"POST /v1/freezes":                      true,
	"POST /v1/orgs/{}/freezes":              true,
	"POST /v1/apps/{}/freezes":              true,
	"POST /v1/agent-connections/revoke_all": true,
	// An agent names its own client; it changes only its own label.
	"PUT /v1/agent-connections/self": true,
	// The handler asks, unless a person's plan mandate covers the upgrade
	// (PlanUpgradeRule); a mandate itself is refused to agents outright.
	"POST /v1/agent-connections/self/plan-upgrade": true,
	"PUT /v1/agent-connections/{}/plan-mandate":    true,
	// A docs report touches nothing the customer owns (ADR-20261223190000).
	"POST /v1/docs/feedback": true,
	// The handler refuses agent keys outright (403), so the gate passes it
	// through to that clearer refusal.
	"PUT /v1/agent-approvals/channels":                       true,
	"POST /v1/orgs/{}/agent-connections/revoke_all":          true,
	"POST /v1/apps/{}/deployments/{}/cancel":                 true,
	"POST /v1/apps/{}/deployments/{}/instances/{}/mcp-probe": true,

	// Buckets: create, upload and scan; not credentials, grants, CORS,
	// notifications, object lock, versioning or deletions.
	"POST /v1/apps/{}/buckets":                                             true,
	"POST /v1/orgs/{}/apps/{}/buckets":                                     true,
	"POST /v1/apps/{}/buckets/{}/signed-url":                               true,
	"POST /v1/apps/{}/buckets/{}/multipart-uploads":                        true,
	"POST /v1/apps/{}/buckets/{}/multipart-uploads/{}/complete":            true,
	"POST /v1/apps/{}/buckets/{}/multipart-uploads/{}/parts/{}/signed-url": true,
	"POST /v1/apps/{}/buckets/{}/lifecycle/scans":                          true,
	"POST /v1/apps/{}/buckets/{}/capacity-reconciliations":                 true,
	"PUT /v1/apps/{}/buckets/{}/objects/tags":                              true,

	// Jobs, crons, operations and workflow runs the agent starts or stops.
	// A cron or job create charges the agent's budget.
	"POST /v1/jobs":                           true,
	"PATCH /v1/jobs/{}":                       true,
	"PATCH /v1/jobs/{}/labels":                true,
	"POST /v1/jobs/{}/runs":                   true,
	"POST /v1/jobs/{}/operations":             true,
	"POST /v1/jobs/{}/runs/{}/cancel":         true,
	"POST /v1/jobs/{}/runs/{}/replay-failed":  true,
	"POST /v1/jobs/{}/runs/{}/tasks/{}/retry": true,
	"POST /v1/crons":                          true,
	"PATCH /v1/crons/{}":                      true,
	"PATCH /v1/crons/{}/labels":               true,
	"POST /v1/crons/{}/run":                   true,
	"POST /v1/crons/{}/runs/{}/cancel":        true,
	"POST /v1/operations/{}/cancel":           true,
	"POST /v1/apps/{}/operations":             true,
	"POST /v1/apps/{}/operations/tasks":       true,
	"POST /v1/apps/{}/operations/{}/cancel":   true,
	"POST /v1/apps/{}/operations/{}/signals":  true,
	"POST /v1/apps/{}/operation-signals":      true,
	"POST /v1/apps/{}/delayed-tasks":          true,
	"POST /v1/apps/{}/workflows/{}/runs":      true,
	"POST /v1/workflows/runs/{}/events":       true,
	"POST /v1/workflows/runs/{}/callbacks/{}": true,
	"POST /v1/run-tasks":                      true,
	"POST /v1/run-tasks/invoke":               true,
	"POST /v1/image-runs":                     true,

	// Traffic the app itself serves: queue, realtime, invoke and events.
	"POST /v1/apps/{}/invoke":                                                          true,
	"POST /v1/apps/{}/invoke/async":                                                    true,
	"POST /v1/apps/{}/entities/invoke":                                                 true,
	"POST /v1/apps/{}/events:publish":                                                  true,
	"POST /v1/events:publish":                                                          true,
	"POST /v1/events:publish-batch":                                                    true,
	"POST /v1/apps/{}/inbox":                                                           true,
	"POST /v1/apps/{}/queues/send":                                                     true,
	"POST /v1/apps/{}/queues/send-batch":                                               true,
	"POST /v1/apps/{}/queues/receive":                                                  true,
	"POST /v1/apps/{}/queues/{}/ack":                                                   true,
	"POST /v1/apps/{}/queues/{}/leases":                                                true,
	"POST /v1/apps/{}/queues/{}/leases:ack":                                            true,
	"POST /v1/apps/{}/queues/{}/leases:extend":                                         true,
	"POST /v1/apps/{}/queues/{}/leases:nack":                                           true,
	"POST /v1/orgs/{}/apps/{}/queues/send":                                             true,
	"POST /v1/orgs/{}/apps/{}/queues/send-batch":                                       true,
	"POST /v1/orgs/{}/apps/{}/queues/receive":                                          true,
	"POST /v1/orgs/{}/apps/{}/queues/{}/ack":                                           true,
	"POST /v1/orgs/{}/apps/{}/queues/{}/leases":                                        true,
	"POST /v1/orgs/{}/apps/{}/queues/{}/leases:ack":                                    true,
	"POST /v1/orgs/{}/apps/{}/queues/{}/leases:extend":                                 true,
	"POST /v1/orgs/{}/apps/{}/queues/{}/leases:nack":                                   true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/publish":                       true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/publish-batch":                 true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/read-progress":                 true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/signals":                       true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/groups/{}/claims":              true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/groups/{}/claims/batch":        true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/groups/{}/claims/settle":       true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/groups/{}/claims/settle/batch": true,
	"POST /v1/apps/{}/realtime/endpoints/{}/channels/{}/groups/{}/heartbeats":          true,
	"POST /v1/apps/{}/realtime/endpoints/{}/principals/inbox/read-progress":            true,

	// Observability the agent adds or annotates.
	"POST /v1/apps/{}/alerts":                          true,
	"PATCH /v1/apps/{}/alerts/{}":                      true,
	"POST /v1/apps/{}/slos":                            true,
	"POST /v1/apps/{}/synthetics":                      true,
	"PATCH /v1/apps/{}/synthetics/{}":                  true,
	"PUT /v1/apps/{}/log-searches/{}":                  true,
	"PUT /v1/apps/{}/custom-metrics/{}":                true,
	"PUT /v1/apps/{}/issue-saved-views/{}":             true,
	"POST /v1/apps/{}/issues/{}/actions":               true,
	"POST /v1/apps/{}/issues/bulk-actions":             true,
	"POST /v1/apps/{}/issue-events":                    true,
	"POST /v1/apps/{}/issue-events/otlp/{}":            true,
	"POST /v1/apps/{}/otlp/v1/metrics":                 true,
	"POST /v1/apps/{}/crash-snapshots":                 true,
	"POST /v1/apps/{}/profiles/captures":               true,
	"POST /v1/apps/{}/profiles/investigations":         true,
	"PUT /v1/apps/{}/profiles/investigations/{}":       true,
	"POST /v1/apps/{}/debug/regressions/actions":       true,
	"PATCH /v1/apps/{}/debug/regressions":              true,
	"POST /v1/dashboards":                              true,
	"PUT /v1/dashboards/{}":                            true,
	"POST /v1/incidents/{}/acknowledge":                true,
	"POST /v1/incidents/{}/notes":                      true,
	"POST /v1/orgs/{}/support/tickets":                 true,
	"POST /v1/orgs/{}/support/tickets/{}/messages":     true,
	"POST /v1/orgs/{}/support/tickets/{}/close":        true,
	"POST /v1/orgs/{}/support/tickets/{}/read":         true,
	"POST /v1/orgs/{}/support/tickets/{}/reopen":       true,
	"POST /v1/orgs/{}/support/tickets/{}/satisfaction": true,

	// Postgres: create (budget-charged), labels, queries (writes need the
	// migration grant), cancels, and rehearsals and verifications that
	// leave the database as it was.
	"POST /v1/postgres/databases":                               true,
	"POST /v1/orgs/{}/postgres/databases":                       true,
	"PATCH /v1/postgres/databases/{}/labels":                    true,
	"POST /v1/postgres/databases/{}/query":                      true,
	"POST /v1/postgres/databases/{}/cancel-query":               true,
	"POST /v1/orgs/{}/postgres/databases/{}/cancel-query":       true,
	"POST /v1/postgres/databases/{}/restore-drills":             true,
	"POST /v1/orgs/{}/postgres/databases/{}/restore-drills":     true,
	"POST /v1/postgres/databases/{}/upgrade-rehearsals":         true,
	"POST /v1/orgs/{}/postgres/databases/{}/upgrade-rehearsals": true,
	"POST /v1/postgres/cutovers/{}/preflight":                   true,
	"POST /v1/postgres/cutovers/{}/verify":                      true,
	"POST /v1/postgres/databases/{}/migration/verify":           true,
	"POST /v1/orgs/{}/postgres/databases/{}/migration/verify":   true,

	// Verifications and test runs that change nothing a person relies on.
	"POST /v1/domains/{}/verify":                              true,
	"POST /v1/domains/{}/retry":                               true,
	"POST /v1/apps/{}/events/verify-publication":              true,
	"POST /v1/apps/{}/workflows/stored/{}/tests/run":          true,
	"POST /v1/apps/{}/route-requirements/checks/{}/refresh":   true,
	"POST /v1/projects/{}/environments/{}/cohorts/{}/refresh": true,
	// Data API MCP reads (rows, schema, function calls the API serves as
	// GET, signed file links) are reads spelled as a POST; the Data API's
	// own RLS and the agent's scope decide what they return
	// (ADR-20261129150000). Writes and deletes stay gated.
	"POST /v1/apps/{}/data-api/mcp/read": true,
}

// safeRouteOnly are safe writes api/openapi.yaml does not carry yet, listed
// as registered. Agent context packages: searches, what an agent says about
// its own run, and drafts, which reach no agent until a person lets them
// live. A push that goes live asks in its handler (ContextLiveRule).
var safeRouteOnly = map[string]bool{
	"POST /v1/agent-context-packages/{}/versions":             true,
	"POST /v1/agent-context-packages/{}/versions/{}/resolve":  true,
	"POST /v1/agent-context-packages/{}/versions/{}/search":   true,
	"POST /v1/agent-context-resolutions/{}/search":            true,
	"POST /v1/agent-context-runs/{}/outcome":                  true,
	"POST /v1/agent-context-runs/{}/needs":                    true,
	"POST /v1/agent-context-needs/answer":                     true,
	"POST /v1/agent-context-packages/{}/proposals":            true,
	"POST /v1/agent-context-packages/{}/proposals/{}/discard": true,
}

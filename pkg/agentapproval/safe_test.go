package agentapproval

import (
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r84 (2026-11-29): writes no table names ask as production
// changes, so an agent key cannot rename a live app, point a webhook at an
// outside host, add a domain or park the app without a person.
func TestUnlistedWritesAsk(t *testing.T) {
	cases := []struct {
		pattern string
		target  Target
	}{
		{"POST /v1/apps/{slug}/rename", TargetApp},
		{"POST /v1/apps/{slug}/webhooks", TargetApp},
		{"POST /v1/apps/{slug}/park", TargetApp},
		{"POST /v1/apps/{slug}/wake", TargetApp},
		{"POST /v1/apps/{slug}/realtime/endpoints", TargetApp},
		{"POST /v1/apps/{slug}/log-drains", TargetApp},
		{"POST /v1/apps/{slug}/scaling", TargetApp},
		{"POST /v1/domains", TargetNone},
		{"PATCH /v1/account/egress_allowlist_extra", TargetNone},
		{"POST /v1/orgs/{slug}/members", TargetNone},
		{"POST /v1/deployments/{id}/reorder", TargetDeployment},
		{"POST /v1/some/future/route", TargetNone},
	}
	for _, c := range cases {
		rule, ok := Classify(c.pattern)
		if !ok || rule.Category != api.AgentApprovalProduction || rule.Target != c.target {
			t.Errorf("Classify(%q) = %+v, %v; want production/%d", c.pattern, rule, ok, c.target)
		}
	}
	for _, pattern := range []string{"POST /v1/apps/{slug}/buckets/{bucket}/objects/deletions", "POST /v1/deleted-apps/{slug}/purge"} {
		if rule, ok := Classify(pattern); !ok || rule.Category != api.AgentApprovalDelete {
			t.Errorf("Classify(%q) = %+v, %v; want delete", pattern, rule, ok)
		}
	}
	for _, pattern := range []string{"POST /v1/apps/{slug}/data-api/mcp/write", "POST /v1/apps/{slug}/data-api/mcp/delete"} {
		if _, ok := Classify(pattern); !ok {
			t.Errorf("Classify(%q) needs no approval; Data API MCP changes must ask", pattern)
		}
	}
	for _, pattern := range []string{"POST /v1/apps/{slug}/buckets", "POST /v1/jobs", "POST /v1/docs/feedback", "POST /v1/apps/{slug}/queues/send", "POST /v1/runtime/flags/events", "POST /v1/apps/{slug}/data-api/mcp/read"} {
		if rule, ok := Classify(pattern); ok {
			t.Errorf("Classify(%q) = %+v; want no approval", pattern, rule)
		}
	}
}

// Every safe entry names an operation of the spec, so a rename cannot leave
// a stale entry behind, and none overlaps a gated table.
func TestSafeListNamesSpecOperations(t *testing.T) {
	ops := map[string]bool{}
	for _, op := range specMutations(t) {
		ops[op] = true
	}
	for pattern := range safe {
		if !ops[pattern] {
			t.Errorf("safe lists %s, which is not an operation of api/openapi.yaml", pattern)
		}
		if _, ok := production[pattern]; ok || credentials[pattern] || billing[pattern] || destructivePosts[pattern] {
			t.Errorf("%s is both safe and gated", pattern)
		}
	}
}

// Code review of r84: Safe's prefixes passed routes that mint credentials or
// grants, expose a hostname or move money. Every such route under a safe
// prefix is gated, and a new one fails here until it is classified.
func TestSafePrefixesDoNotPassCredentialsGrantsOrMoney(t *testing.T) {
	for _, pattern := range []string{
		"POST /v1/platform-tenant-self/credentials/apply",
		"POST /v1/platform-tenant-self/consumers/apply",
		"POST /v1/execution-files/{id}/agent-grants",
		"POST /v1/executions/{id}/artifact-grants",
		"POST /v1/platform-tenant-self/hostnames",
		"POST /v1/sales/customers/{account}/payouts",
		"POST /v1/sales/payouts/{payout}/void",
		"PUT /v1/sales/customers/{account}/credit",
		"POST /v1/sales/codes",
	} {
		if _, ok := Classify(pattern); !ok {
			t.Errorf("Classify(%q) passed ungated", pattern)
		}
	}
	risky := regexp.MustCompile(`grant|credential|token|/keys|payout|credit|hostname|domain|secret`)
	for _, op := range specMutations(t) {
		method, path, _ := strings.Cut(op, " ")
		// Workload and runtime callbacks carry the workload's own identity,
		// and sign-in issues the caller's own session; no agent key drives them.
		if method == "DELETE" || !risky.MatchString(path) || strings.HasPrefix(path, "/v1/workload/") ||
			strings.HasPrefix(path, "/v1/runtime/") || strings.HasPrefix(path, "/v1/auth/") {
			continue
		}
		under := false
		for _, prefix := range safePrefixes {
			under = under || strings.HasPrefix(path, prefix)
		}
		if !under {
			continue
		}
		if _, ok := Classify(op); !ok {
			t.Errorf("%s sits under a safe prefix and passes ungated; classify it", op)
		}
	}
}

// ADR-20261218233807 amendment 17: a person approves what agents are told,
// whatever the connection chose; drafts, searches and reports pass.
func TestContextPackagesAskOnlyToGoLive(t *testing.T) {
	const base = "/v1/agent-context-packages/{name}"
	for _, pattern := range []string{"POST " + base + "/proposals/{id}/promote", "PUT " + base + "/live", "POST " + base + "/rollback",
		"PUT " + base + "/canary", "PUT " + base + "/git"} {
		rule, ok := Classify(pattern)
		if !ok || !Asks(map[string]bool{}, rule) || ConnectApproves(rule, false, nil) {
			t.Errorf("Classify(%q) = %+v, %v; want an approval from every agent", pattern, rule, ok)
		}
	}
	for _, pattern := range []string{"POST " + base + "/versions", "POST " + base + "/versions/{version}/search", "POST " + base + "/proposals",
		"POST " + base + "/proposals/{id}/discard", "POST " + base + "/suggestions/preview", "POST /v1/agent-context-runs/{key}/needs",
		"POST /v1/agent-context-needs/answer"} {
		if rule, ok := Classify(pattern); ok {
			t.Errorf("Classify(%q) = %+v; want no approval", pattern, rule)
		}
	}
	// What spends on a model asks only when the connection chose it.
	if rule, ok := Classify("POST " + base + "/suggestions"); !ok || Asks(map[string]bool{}, rule) || !Asks(map[string]bool{api.AgentApprovalProduction: true}, rule) {
		t.Errorf("suggestions = %+v, %v", rule, ok)
	}
}

// An entry the spec carries belongs in safe or production, where the spec
// guards it against renames.
func TestRouteOnlyContextEntriesAreNotInTheSpec(t *testing.T) {
	for _, op := range specMutations(t) {
		if safeRouteOnly[op] || contextLiveRoutes[op] {
			t.Errorf("%s is an operation of api/openapi.yaml; list it in the spec's tables", op)
		}
	}
}

package main

// `gregale edge-rules <list|trace|create|get|update|rm> ...` —
// customer-facing CLI for the Edge Rules resource (ADR-089, issue #561).
// PR 1 of the rollout shipped the schema, state, apid CRUD, SDK, and
// OpenAPI surface (PR #799). PR 2 (this file) ships the CLI wrapper
// around the same SDK methods so customers (and the e2e tests in
// PR 9) can drive the surface from a shell.
//
// Mirrors `commands_alerts.go` for the dispatcher shape and
// `commands_crons_runs.go` for the test idiom (httptest server +
// osStdout swap). Verb-name constants come from commands2.go so
// the `--quiet` short-flag dispatch and zsh completion see the
// same name space. All per-kind action validation is delegated
// to the server-side `Validate() *Problem` methods on the PR 1
// DTO structs in pkg/api — the CLI reuses them client-side to
// surface a malformed action locally instead of round-tripping
// a 422.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// edgeRuleKindVocab mirrors the closed `kind` set in
// migrations/00192_edge_rules.sql's CHECK constraint (extended by
// migrations/00214 for validate, 00219 for limit, 00229 for geo,
// 00236 for maintenance, 00244 for throttle, and 00244 for budget
// (post-merge the budget migration renumbered to the same slot as
// the throttle migration — see ADR-091 D20.5 amendment, issue #881
// + ADR-093). Surfacing a typo locally avoids a 400 round-trip on
// every `edge-rules create` call (same posture as webhookClosedVocab
// in commands_webhooks.go).
var edgeRuleKindVocab = []string{
	"route", "rewrite", "redirect", "headers", "cors", "jwt", "ip",
	"validate", "limit", "geo", "maintenance", "throttle", "budget",
	"cache", "respond", "retry", "circuit_breaker", "waf",
	"async", "challenge",
}

// edgeRuleJWTAlgVocab is the closed `algorithm` set for kind=jwt.
// Mirrors pkg/api.EdgeRuleJWTAction.Validate() so the typo case
// fails fast. HS* is intentionally excluded (ADR-091 D11); HS*
// over JWKS would mean a symmetric key served from a public
// endpoint, where anyone with the URL can forge tokens. If a future
// ADR introduces a `secret_ref` action shape for HMAC-signed JWTs,
// HS* would return here alongside a sibling secret.alg vocabulary.
var edgeRuleJWTAlgVocab = []string{
	"RS256", "RS384", "RS512",
	"ES256", "ES384", "ES512",
}

// isEdgeRuleKind reports whether k is in the closed kind vocabulary.
// Used by every leaf's local pre-validation step.
func isEdgeRuleKind(k string) bool {
	for _, v := range edgeRuleKindVocab {
		if v == k {
			return true
		}
	}
	return false
}

// cmdEdgeRules dispatches `gregale edge-rules <sub>` to the right
// leaf. Mirrors the `cmdWebhooks` / `cmdAlerts` shape: parent
// validates there's at least one subcommand, looks up the cliCommand
// for `suggestSubcommand`, then hands off to the leaf.
func cmdEdgeRules(args []string) int {
	parent, _ := lookupCliCommand("edge-rules")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale edge rule <list|summary|attack-mode|trace|recipes|recipe|suggest|create|get|update|rm|history|rollback|stats|review|events|waf-review|waf-exclude|waf-emergency|waf-emergency-exclude|waf-emergency-include> [args]", "edge-rules")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdEdgeRulesList(args[1:])
	case "summary":
		return cmdEdgeRulesSummary(args[1:])
	case "attack-mode":
		return cmdEdgeRulesAttackMode(args[1:])
	case "history":
		return cmdEdgeRulesHistory(args[1:])
	case "rollback":
		return cmdEdgeRulesRollback(args[1:])
	case "stats":
		return cmdEdgeRulesStats(args[1:])
	case "review":
		return cmdEdgeRulesReview(args[1:])
	case "events":
		return cmdEdgeRulesEvents(args[1:])
	case "waf-review":
		return cmdEdgeRulesWAFReview(args[1:])
	case "waf-exclude":
		return cmdEdgeRulesWAFExclude(args[1:])
	case "waf-emergency":
		return cmdEdgeRulesWAFEmergency(args[1:])
	case "waf-emergency-exclude":
		return cmdEdgeRulesWAFEmergencyExclusion(args[1:], true)
	case "waf-emergency-include":
		return cmdEdgeRulesWAFEmergencyExclusion(args[1:], false)
	case "trace":
		return cmdEdgeRulesTrace(args[1:])
	case "recipes":
		return cmdEdgeRulesRecipes(args[1:])
	case "recipe":
		return cmdEdgeRulesRecipe(args[1:])
	case "suggest":
		return cmdEdgeRulesSuggest(args[1:])
	case subCreate:
		return cmdEdgeRulesCreate(args[1:])
	case subGet:
		return cmdEdgeRulesGet(args[1:])
	case subUpdate:
		return cmdEdgeRulesUpdate(args[1:])
	case subRm:
		return cmdEdgeRulesRm(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown edge-rules subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "edge-rules", parent, args[0])
}

// cmdEdgeRulesList lists edge rules for the current account or for
// a specific app (when --app is provided). Without --app it hits the
// account-wide endpoint; with --app it hits the per-app endpoint.
// Both produce the same DTO shape; the JSON envelope is identical.
func cmdEdgeRulesList(args []string) int {
	fs := newFlagSet("edge-rules list", flag.ContinueOnError)
	slug := fs.String("app", "", "filter to a single app slug")
	kind := fs.String("kind", "", "filter to a single kind (route|rewrite|redirect|headers|cors|jwt|ip|validate|limit|geo|throttle|budget|cache|respond|retry|circuit_breaker|async|waf|challenge)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *kind != "" && !isEdgeRuleKind(*kind) {
		return printErr("Invalid --kind", fmt.Errorf("must be one of %s; got %q", strings.Join(edgeRuleKindVocab, ", "), *kind))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var items []api.EdgeRuleResponse
	if *slug != "" {
		items, err = client.ListEdgeRulesForApp(context.Background(), *slug)
	} else {
		items, err = client.ListEdgeRules(context.Background())
	}
	if err != nil {
		return printErr("List failed", err)
	}
	if *kind != "" {
		filtered := items[:0]
		for _, it := range items {
			if it.Kind == *kind {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(items))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no edge rules)")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-36s %-12s %-9s %-32s %s\n", "ID", "KIND", "PRIORITY", "MATCH HOST", "MATCH PATH")
	for _, it := range items {
		enabled := secretScanOn
		if !it.Enabled {
			enabled = secretScanOff
		}
		if it.Expired {
			enabled = "expired"
		} else if it.Mode == api.EdgeRuleModeLog && it.Enabled {
			enabled = "log"
		}
		label := ""
		if it.Name != "" {
			label = "  " + terminalSafe(truncate(it.Name, 40))
		}
		// ADR-20261023113721: the edge does not enforce unreleased features.
		if len(it.UnreleasedFeatures) > 0 {
			label += "  (not enforced, not yet available: " + strings.Join(it.UnreleasedFeatures, ", ") + ")"
		}
		_, _ = fmt.Fprintf(osStdout, "%-36s %-12s %-9d %-32s %s  [%s]%s\n",
			it.ID, it.Kind, it.Priority, terminalSafe(truncate(it.MatchHost, 32)), terminalSafe(it.MatchPath), enabled, label)
	}
	warnTemplatedEdgeRulePaths(osStderr, items)
	warnUnenforceableEdgeRules(osStderr, items)
	return 0
}

// warnUnenforceableEdgeRules flags rules the gateway cannot enforce: it
// refuses every request to the hosts they cover with HTTP 503 naming the
// rule (ADR-091 amendment 2026-11-03, review round 9).
func warnUnenforceableEdgeRules(w io.Writer, items []api.EdgeRuleResponse) {
	for _, it := range items {
		if problem := api.EdgeRuleEnforcementProblem(it.Kind, it.Enabled, it.Action); problem != "" {
			_, _ = fmt.Fprintf(w, "warning: edge rule %s cannot be enforced (%s); the gateway refuses its hosts' requests until you fix or delete it\n", it.ID, terminalSafe(problem))
		}
	}
}

// warnTemplatedEdgeRulePaths flags rules whose match path holds an OpenAPI
// {param} placeholder. Edge-rule paths are globs, so such a rule only matches
// the literal braces and never runs; older OpenAPI policy applies created them.
func warnTemplatedEdgeRulePaths(w io.Writer, items []api.EdgeRuleResponse) {
	for _, it := range items {
		if glob, templated := api.EdgeRuleTemplatedPath(it.MatchPath); templated {
			_, _ = fmt.Fprintf(w, "warning: rule %s never matches: %q is an OpenAPI template, not a glob. Fix: gregale edge rule update %s --match-path '%s'\n",
				it.ID, it.MatchPath, it.ID, glob)
		}
	}
}

// cmdEdgeRulesCreate builds a CreateEdgeRuleRequest from the per-kind
// flags, validates the action shape locally via the PR 1 Validate()
// methods, then POSTs to /v1/apps/{slug}/edge-rules. Each per-kind
// flag set is declared up-front; only the set matching --kind is
// marshaled into the action struct. Reject mismatched-kind flags
// before the round-trip (e.g. --rewrite-from passed with
// --kind=cors).
func cmdEdgeRulesCreate(args []string) int {
	fs := newFlagSet("edge-rules create", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	kind := fs.String("kind", "", "rule kind: route|rewrite|redirect|headers|cors|jwt|ip|validate|limit|geo|throttle|budget|cache|respond|retry|circuit_breaker|async|waf|challenge (required)")
	matchHost := fs.String("match-host", "", "host to match (required; @app covers every host the app serves)")
	matchPath := fs.String("match-path", "/", "path glob to match (default / covers only the root, except /** for waf and challenge; /** covers every path)")
	var matchMethods multiFlag
	fs.Var(&matchMethods, "match-method", "HTTP method (repeat for multiple)")
	var matchHeaders multiFlag
	fs.Var(&matchHeaders, "match-header", "exact request header selector (Name=Value; repeat)")
	priority := fs.Int("priority", 100, "match priority (lower wins; default 100)")
	enabled := fs.Bool("enabled", true, "whether the rule is enabled (default true)")
	ruleName := fs.String("name", "", "operator-facing rule name (<=100 chars)")
	ruleDescription := fs.String("description", "", "operator-facing description (<=1000 chars)")
	expiresIn := fs.Duration("expires-in", 0, "stop applying the rule after this duration (e.g. 2h)")
	expiresAt := fs.String("expires-at", "", "stop applying the rule at this RFC 3339 time")
	matchCondition := fs.String("match", "", "match condition (ADR-962 JSON, @file, or -)")
	ruleMode := fs.String("mode", "", "enforce (default) or log: a log-mode rule only counts matches (ADR-960)")
	penaltyFor := fs.Duration("penalty-for", 0, "kind=ip|geo|throttle|waf (block): block a client this rule keeps refusing from the whole app for this long, 1m to 24h (ADR-20261022105846)")
	penaltyAfter := fs.Int("penalty-after", 0, "with --penalty-for: refusals that box the client (default 1)")
	penaltyWithin := fs.Duration("penalty-within", 0, "with --penalty-for: window the refusals count in (default 1m)")

	// route
	routeTarget := fs.String("route-target-slug", "", "kind=route: target app slug (required)")
	onSuccessWebhook := fs.String("on-success-webhook", "", "kind=async: app webhook subscription ID for successful invocations")
	onFailureWebhook := fs.String("on-failure-webhook", "", "kind=async: app webhook subscription ID for failed invocations")
	asyncMaxAttempts := fs.Int("async-max-attempts", 0, "kind=async: total delivery attempts (0=plan default; capped by plan)")
	asyncRetryBaseSeconds := fs.Float64("async-retry-base-seconds", 0, "kind=async: base retry delay in seconds")
	asyncRetryMaxSeconds := fs.Float64("async-retry-max-seconds", 0, "kind=async: maximum retry delay in seconds")
	asyncRetryJitterSeconds := fs.Float64("async-retry-jitter-seconds", 0, "kind=async: retry jitter fraction (0..1)")
	asyncMaxAgeSeconds := fs.Int("async-max-age-seconds", 0, "kind=async: invocation lifetime from acceptance in seconds (0=plan default)")

	// rewrite
	rewriteFrom := fs.String("rewrite-from", "", "kind=rewrite: from path (required)")
	rewriteTo := fs.String("rewrite-to", "", "kind=rewrite: to path (required)")

	// redirect
	redirectStatus := fs.Int("redirect-status", 0, "kind=redirect: status code (301|302|307|308; required)")
	redirectTo := fs.String("redirect-to", "", "kind=redirect: Location URL (required)")
	var redirectHeaders multiFlag
	fs.Var(&redirectHeaders, "redirect-header", "kind=redirect: extra header (Name:Value; repeat)")
	actionTemplate := fs.Bool("template", false, "kind=redirect|headers: expand ${name} request values in the target and header values (ADR-968)")

	// headers
	var headersReqAdd, headersReqSet multiFlag
	var headersReqRm multiFlag
	var headersResAdd, headersResSet multiFlag
	var headersResRm multiFlag
	fs.Var(&headersReqAdd, "headers-request-add", "kind=headers: request header to add (Name:Value; repeat)")
	fs.Var(&headersReqSet, "headers-request-set", "kind=headers: request header to set (Name:Value; repeat)")
	fs.Var(&headersReqRm, "headers-request-remove", "kind=headers: request header to remove (Name; repeat)")
	fs.Var(&headersResAdd, "headers-response-add", "kind=headers: response header to add (Name:Value; repeat)")
	fs.Var(&headersResSet, "headers-response-set", "kind=headers: response header to set (Name:Value; repeat)")
	fs.Var(&headersResRm, "headers-response-remove", "kind=headers: response header to remove (Name; repeat)")

	// cors
	var corsOrigins, corsMethods, corsHeaders, corsExpose multiFlag
	fs.Var(&corsOrigins, "cors-allow-origin", "kind=cors: allowed origin (repeat)")
	fs.Var(&corsMethods, "cors-allow-method", "kind=cors: allowed method (repeat)")
	fs.Var(&corsHeaders, "cors-allow-header", "kind=cors: allowed header (repeat)")
	fs.Var(&corsExpose, "cors-expose-header", "kind=cors: exposed header (repeat)")
	corsCreds := fs.Bool("cors-allow-credentials", false, "kind=cors: allow credentials")
	corsMaxAge := fs.Int("cors-max-age-seconds", 0, "kind=cors: preflight max age (default 0)")

	// jwt
	jwtIssuer := fs.String("jwt-issuer", "", "kind=jwt: token issuer (required)")
	jwtJWKS := fs.String("jwt-jwks-url", "", "kind=jwt: JWKS URL (required; must be https://)")
	var jwtAudience, jwtAlgorithms multiFlag
	fs.Var(&jwtAudience, "jwt-audience", "kind=jwt: required audience (repeat)")
	fs.Var(&jwtAlgorithms, "jwt-algorithm", "kind=jwt: allowed algorithm (RS256|RS384|RS512|ES256|ES384|ES512; repeat). HS* excluded (ADR-091 D11).")
	var jwtClaims multiFlag
	fs.Var(&jwtClaims, "jwt-required-claim", "kind=jwt: required claim (Name=Value; repeat)")
	jwtTenantExternalRefClaim := fs.String("jwt-platform-tenant-external-ref-claim", "", "kind=jwt: verified custom claim containing the platform tenant external_ref")
	jwtTenantUnresolved := fs.String("jwt-platform-tenant-unresolved", "", "kind=jwt: reject (default) or pass a verified token whose customer claim is absent or names no tenant; pass lets it through unattributed")
	jwtRequireExp := fs.Bool("jwt-require-exp", true, "kind=jwt: reject tokens without an exp claim (default true; =false accepts them)")
	jwtAuth := unreleasedStringFlag(fs, "jwt-auth", "kind=jwt: Auth app whose tokens to require (sets issuer, JWKS URL, audience, ES256 and exp)")
	customers := unreleasedStringFlag(fs, "customers", "with --jwt-auth: auth-orgs attributes requests to the active organization's platform tenant; tokens with no linked organization pass unattributed")

	// ip
	var ipAllow, ipDeny multiFlag
	fs.Var(&ipAllow, "ip-allow", "kind=ip: allow CIDR (repeat)")
	fs.Var(&ipDeny, "ip-deny", "kind=ip: deny CIDR (repeat)")

	// limit (ADR-091 D24). Standalone per-route body cap — the
	// primitive for "POST /upload ≤ 5 MB" without a JSON Schema.
	// Both flags are required-as-a-pair at the action-struct
	// level: --limit-max-body-bytes must be > 0 (otherwise
	// apid-Validate returns 422). --limit-max-body-bytes-streaming
	// is optional (0 = no streaming carve-out, falls back to the
	// buffered cap). Clamps are enforced server-side by
	// pkg/api.EdgeRuleLimitAction.Validate().
	limitMaxBodyBytes := fs.Int("limit-max-body-bytes", 0, "kind=limit: required buffered body cap in bytes (>0, <=25MiB)")
	limitMaxBodyBytesStreaming := fs.Int("limit-max-body-bytes-streaming", 0, "kind=limit: optional streaming body cap in bytes (0=inherit buffered; <=100MiB)")
	// geo (ADR-091 D21). ISO 3166-1 alpha-2 country codes; the
	// validator in pkg/api/dto.go enforces the closed vocab.
	var geoAllow, geoDeny multiFlag
	fs.Var(&geoAllow, "geo-allow", "kind=geo: allow country code (ISO 3166-1 alpha-2; repeat)")
	fs.Var(&geoDeny, "geo-deny", "kind=geo: deny country code (ISO 3166-1 alpha-2; repeat)")

	// throttle (ADR-091 D20.5 amendment, issue #881). Per-route
	// token-bucket cap. rps is required-as-positive (the apid
	// validator rejects 0 / negative with 422 to prevent a
	// permanently unevictable bucket under the LRU invariant —
	// see pkg/gateway/ratelimit.go::NewLimiterWithLRU). burst is
	// required-as-positive for the same reason. Sub-plan ceiling
	// check happens server-side (the CLI is HTTP-only and doesn't
	// have the plan row; the apid sub-plan validator against
	// acct.Plan is the authoritative gate).
	throttleRPS := fs.Float64("throttle-requests-per-second", 0, "kind=throttle: refill rate (req/s; >0; <=plan.RateLimitRPS)")
	throttleBurst := fs.Int("throttle-burst", 0, "kind=throttle: token-bucket burst (>0; <=plan.RateLimitBurst)")
	throttleKeyBy := fs.String("throttle-key-by", "", "kind=throttle: bucket key (none|api_key|consumer_id|jwt_subject|jwt_claim|country|ip|composite)")
	throttleJWTClaim := fs.String("throttle-jwt-claim", "", "kind=throttle: JWT claim name when --throttle-key-by=jwt_claim")
	throttleMaxKeys := fs.Int("throttle-max-keys-per-rule", 0, "kind=throttle: maximum distinct consumer buckets (0=plan default)")
	throttleMissingKeyPolicy := fs.String("throttle-missing-key-policy", "", "kind=throttle: missing identity behavior (shared|reject; default shared)")
	var throttleKeyFields, throttleCountStatuses multiFlag
	fs.Var(&throttleKeyFields, "throttle-key-field", "kind=throttle: composite key field with --throttle-key-by composite (ip|country|api_key|consumer_id|jwt_subject|jwt_claim|method|path|header:<name>; repeat)")
	fs.Var(&throttleCountStatuses, "throttle-count-status", "kind=throttle: charge the bucket only for responses with this status (repeat)")

	// cache (ADR-122 §Decision). Per-route TTL primitive.
	// max-age-seconds is the fresh window (default 60); stale-
	// if-error-seconds is the post-fresh window where stale
	// entries may serve on origin failure (default 300; 0
	// disables it). apid stores 0 as "disabled" rather than
	// defaulting it, so the default lives in the flag: absent
	// sends 300, an explicit 0 disables. Both are server-capped (3600 and 300 respectively — see
	// pkg/api.ResponseCacheMaxAgeMaxSeconds /
	// ResponseCacheStaleIfErrorMaxSeconds); the CLI does the
	// structural checks so the user gets the same error locally.
	var cacheVaryOn, cacheMethods multiFlag
	cacheMaxAge := fs.Int("cache-max-age-seconds", 0, "kind=cache: fresh window in seconds (default 60; max 3600)")
	cacheStaleWhileRevalidate := fs.Int("cache-stale-while-revalidate-seconds", 0, "kind=cache: serve stale while a background refresh runs (default 0; max 300)")
	cacheRefreshOnlyWhenAwake := fs.Bool("cache-refresh-only-when-awake", false, "kind=cache: refresh only on a running instance; requires stale-while-revalidate and stale-if-error 0")
	cacheStaleIfError := fs.Int("cache-stale-if-error-seconds", api.ResponseCacheDefaultStaleIfErrorSeconds, "kind=cache: stale-on-error window in seconds (default 300; 0 disables; max 300)")
	fs.Var(&cacheVaryOn, "cache-vary-on", "kind=cache: header to vary on (Accept-Language|Accept-Encoding; repeat)")
	fs.Var(&cacheMethods, "cache-methods", "kind=cache: cacheable method (GET|HEAD; repeat; default GET,HEAD)")

	// budget (ADR-093 §Decision). Per-request wall-clock deadline.
	// budget-ms is required-as-positive: the server rejects 0 because
	// a kind=budget rule with no budget is a silent no-op. The
	// override header defaults to api.RequestBudgetDefaultOverrideHeader
	// server-side when left empty.
	budgetMs := fs.Int("budget-ms", 0, "kind=budget: execution budget in ms (>0; at most the plan ceiling)")
	totalDeadlineMs := fs.Int("total-deadline-ms", 0, "kind=budget: optional total deadline from public ingress in ms (includes upload, wake and queue)")
	budgetOverrideHeader := fs.String("budget-allow-override-header", "", "kind=budget: header that may override budget-ms per request (default x-faas-budget-ms)")

	// retry (ADR-201 §1). Replay a request that died in transport
	// against a different healthy instance. Only a TRANSPORT failure
	// arms a replay — a guest that answered 5xx has served the
	// request — so there is deliberately no "retry on status" flag.
	retryMaxAttempts := fs.Int("retry-max-attempts", 0, "kind=retry: total attempts, NOT retries (2 = original + one replay; default 2; max 3)")
	retryAllowNonIdempotent := fs.Bool("retry-allow-non-idempotent", false, "kind=retry: allow POST/PATCH replay only with Idempotency-Key; your handler MUST honor that key")
	retryMinRemainingMs := fs.Int("retry-min-remaining-ms", 0, "kind=retry: skip the replay below this much remaining request budget (default 250; max 30000)")
	retryBackoffMs := fs.Int("retry-backoff-ms", 0, "kind=retry: delay before a replay in ms (default 0; max 1000)")
	retryBudgetPercent := fs.Int("retry-budget-percent", 0, "kind=retry: aggregate retries as percent of originals per window (default 10; max 100)")
	retryBudgetMin := fs.Int("retry-budget-min-retries", 0, "kind=retry: low-traffic retries allowed per window (default 1; max 32)")

	// circuit_breaker (ADR-201 §2). Tunes a breaker that already runs
	// for every app on every plan; a rule only moves the thresholds.
	circuitFailureThreshold := fs.Float64("circuit-failure-threshold", 0, "kind=circuit_breaker: failure RATIO that opens a closed breaker (default 0.5; (0,1])")
	circuitMinRequests := fs.Int("circuit-min-requests", 0, "kind=circuit_breaker: observations needed before the ratio is consulted (default 5; at 1 a single blip opens the circuit)")
	circuitWindowSeconds := fs.Int("circuit-window-seconds", 0, "kind=circuit_breaker: rolling failure window in seconds (default 10; max 300)")
	circuitOpenSeconds := fs.Int("circuit-open-seconds", 0, "kind=circuit_breaker: first open interval before a half-open probe (default 5; max 3600)")
	circuitMaxOpenSeconds := fs.Int("circuit-max-open-seconds", 0, "kind=circuit_breaker: ceiling the backoff grows toward (default 60; must be >= open-seconds)")
	wafFlags := addEdgeRuleWAFFlags(fs)
	challengeFlags := addEdgeRuleChallengeFlags(fs)

	// maintenance (ADR-091 D20 / issue #881). Per-route 503 with a
	// Retry-After. Both fields are optional — a bare maintenance rule
	// is a valid "hard down, no hint" shape.
	maintenanceRetryAfter := fs.Int("maintenance-retry-after-seconds", 0, "kind=maintenance: Retry-After hint in seconds (>=0; max 86400)")
	maintenanceMessage := fs.String("maintenance-message", "", "kind=maintenance: operator message surfaced to callers (<=512 bytes)")
	respondStatus := fs.Int("respond-status", 200, "kind=respond: response status code (200..599)")
	respondBody := fs.String("respond-body", "", "kind=respond: JSON response body (max 64 KiB)")

	// validate (issue #2768). The schema flag accepts inline JSON,
	// @path for a file, or - for stdin. Mode lives at the top level
	// of CreateEdgeRuleRequest per ADR-128; the other flags build the
	// EdgeRuleValidateAction DTO.
	validateSchema := fs.String("validate-schema", "", "kind=validate: JSON Schema (inline JSON, @file, or - for stdin; max 64 KiB)")
	validateMode := fs.String("validate-mode", api.ValidateModeBlock, "kind=validate: invalid-request behavior (block|observe|warn; default block)")
	var validateContentTypes multiFlag
	fs.Var(&validateContentTypes, "validate-content-type", "kind=validate: accepted application media type (repeat; e.g. application/json)")
	validateMaxBodyBytes := fs.Int("validate-max-body-bytes", 0, "kind=validate: optional request body cap in bytes (0=25 MiB or the plan cap, whichever is lower)")
	validateApplyWhileStreaming := fs.Bool("validate-apply-while-streaming", false, "kind=validate: also validate streaming requests")
	validateRejectUnknownFields := fs.Bool("validate-reject-unknown-fields", false, "kind=validate: reject fields not declared by the schema")
	validateParams := addValidateParamFlags(fs)

	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	asyncRetryPolicySet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "async-max-attempts" || strings.HasPrefix(f.Name, "async-retry-") {
			asyncRetryPolicySet = true
		}
	})
	if *slug == "" || *kind == "" || *matchHost == "" {
		PrintUsage(os.Stderr, "usage: gregale edge rule create --app <slug> --kind <K> --match-host <H> [--match-path <P>] [--match-method M]... [--match-header Name=Value]... [--priority N] [--enabled] <kind-specific flags>", "edge-rules")
		return 1
	}
	if !isEdgeRuleKind(*kind) {
		return printErr("Invalid --kind", fmt.Errorf("must be one of %s; got %q", strings.Join(edgeRuleKindVocab, ", "), *kind))
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if *kind != "validate" && edgeRuleValidateFlagsVisited(visited) {
		return printErr("Invalid flags", fmt.Errorf("--validate-* flags require --kind=validate"))
	}
	var validateSchemaJSON json.RawMessage
	if visited["validate-schema"] {
		var schemaErr error
		validateSchemaJSON, schemaErr = resolveEdgeRuleValidateSchema(*validateSchema)
		if schemaErr != nil {
			return printErr("Invalid --validate-schema", schemaErr)
		}
	}
	validateParameters, paramErr := validateParams.resolve(visited)
	if paramErr != nil {
		return printErr("Invalid validate parameter flags", paramErr)
	}
	if *kind == "validate" {
		if err := validateEdgeRuleValidateMode(*validateMode); err != nil {
			return printErr("Invalid --validate-mode", err)
		}
	}
	matchHeaderMap, err := parseEdgeRuleMatchHeaders(matchHeaders)
	if err != nil {
		return printErr("Invalid --match-header", err)
	}
	if *jwtAuth != "" {
		if *kind != "jwt" || *jwtIssuer != "" || *jwtJWKS != "" || len(jwtAudience) > 0 {
			return printErr("Invalid flags", errors.New("--jwt-auth requires --kind=jwt and replaces --jwt-issuer, --jwt-jwks-url and --jwt-audience"))
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		resolved, err := resolveAuthIssuer(context.Background(), client, *jwtAuth)
		if err != nil {
			return printErr("Could not resolve the Auth app", err)
		}
		*jwtIssuer, *jwtJWKS, jwtAudience, *jwtRequireExp = resolved.Issuer, resolved.JWKSURL, multiFlag{resolved.Audience}, true
		if len(jwtAlgorithms) == 0 {
			jwtAlgorithms = multiFlag{"ES256"}
		}
	}
	if err := applyEdgeRuleCustomers(*customers, *jwtAuth, jwtTenantExternalRefClaim, jwtTenantUnresolved); err != nil {
		return printErr("Invalid flags", err)
	}
	actionBytes, err := buildEdgeRuleAction(*kind, edgeRuleActionInputs{
		RouteTarget:                       *routeTarget,
		RewriteFrom:                       *rewriteFrom,
		RewriteTo:                         *rewriteTo,
		RedirectStatus:                    *redirectStatus,
		RedirectTo:                        *redirectTo,
		ActionTemplate:                    *actionTemplate,
		RedirectHeaders:                   redirectHeaders,
		HeadersReqAdd:                     headersReqAdd,
		HeadersReqSet:                     headersReqSet,
		HeadersReqRm:                      headersReqRm,
		HeadersResAdd:                     headersResAdd,
		HeadersResSet:                     headersResSet,
		HeadersResRm:                      headersResRm,
		CORSOrigins:                       corsOrigins,
		CORSMethods:                       corsMethods,
		CORSHeaders:                       corsHeaders,
		CORSExpose:                        corsExpose,
		CORSCreds:                         *corsCreds,
		CORSMaxAge:                        *corsMaxAge,
		JWTIssuer:                         *jwtIssuer,
		JWTJWKS:                           *jwtJWKS,
		JWTAudience:                       jwtAudience,
		JWTAlgorithms:                     jwtAlgorithms,
		JWTClaims:                         jwtClaims,
		JWTPlatformTenantExternalRefClaim: *jwtTenantExternalRefClaim,
		JWTPlatformTenantUnresolved:       *jwtTenantUnresolved,
		JWTRequireExp:                     *jwtRequireExp,
		IPAllow:                           ipAllow,
		IPDeny:                            ipDeny,
		LimitMaxBodyBytes:                 *limitMaxBodyBytes,
		LimitMaxBodyBytesStreaming:        *limitMaxBodyBytesStreaming,
		GeoAllow:                          geoAllow,
		GeoDeny:                           geoDeny,
		ThrottleRPS:                       *throttleRPS,
		ThrottleBurst:                     *throttleBurst,
		ThrottleKeyBy:                     *throttleKeyBy,
		ThrottleJWTClaim:                  *throttleJWTClaim,
		ThrottleMaxKeys:                   *throttleMaxKeys,
		ThrottleMissingKeyPolicy:          *throttleMissingKeyPolicy,
		ThrottleKeyFields:                 []string(throttleKeyFields),
		ThrottleCountStatuses:             []string(throttleCountStatuses),
		CacheMaxAgeSeconds:                *cacheMaxAge,
		CacheStaleWhileRevalidateSeconds:  *cacheStaleWhileRevalidate,
		CacheRefreshOnlyWhenAwake:         *cacheRefreshOnlyWhenAwake,
		CacheStaleIfErrorSeconds:          *cacheStaleIfError,
		CacheVaryOn:                       cacheVaryOn,
		CacheMethods:                      cacheMethods,
		BudgetMs:                          *budgetMs,
		TotalDeadlineMs:                   *totalDeadlineMs,
		BudgetOverrideHeader:              *budgetOverrideHeader,
		RetryMaxAttempts:                  *retryMaxAttempts,
		RetryAllowNonIdempotent:           *retryAllowNonIdempotent,
		RetryMinRemainingMs:               *retryMinRemainingMs,
		RetryBackoffMs:                    *retryBackoffMs,
		RetryBudgetPercent:                *retryBudgetPercent,
		RetryBudgetMinRetries:             *retryBudgetMin,
		CircuitFailureThreshold:           *circuitFailureThreshold,
		CircuitMinRequests:                *circuitMinRequests,
		CircuitWindowSeconds:              *circuitWindowSeconds,
		CircuitOpenSeconds:                *circuitOpenSeconds,
		CircuitMaxOpenSeconds:             *circuitMaxOpenSeconds,
		WAFMode:                           *wafFlags.mode,
		WAFParanoiaLevel:                  *wafFlags.paranoiaLevel,
		WAFAnomalyThreshold:               *wafFlags.anomalyThreshold,
		WAFExcludeRules:                   *wafFlags.excludeRules,
		WAFGraphQLPaths:                   *wafFlags.graphqlPaths,
		WAFInspectBodyBytes:               *wafFlags.inspectBodyBytes,
		ChallengeDifficulty:               *challengeFlags.difficulty,
		ChallengePassTTLSeconds:           *challengeFlags.passTTLSeconds,
		ChallengeMaxDifficulty:            *challengeFlags.maxDifficulty,
		MaintenanceRetryAfter:             *maintenanceRetryAfter,
		MaintenanceMessage:                *maintenanceMessage,
		RespondStatus:                     *respondStatus,
		RespondBody:                       *respondBody,
		AsyncOnSuccess:                    *onSuccessWebhook,
		AsyncOnFailure:                    *onFailureWebhook,
		AsyncRetryPolicy: api.RetryPolicyDTO{
			MaxAttempts: *asyncMaxAttempts, BaseSeconds: *asyncRetryBaseSeconds,
			MaxSeconds: *asyncRetryMaxSeconds, JitterSeconds: *asyncRetryJitterSeconds,
		},
		AsyncRetryPolicySet:         asyncRetryPolicySet,
		AsyncMaxAgeSeconds:          *asyncMaxAgeSeconds,
		ValidateSchema:              validateSchemaJSON,
		ValidateContentTypes:        validateContentTypes,
		ValidateMaxBodyBytes:        *validateMaxBodyBytes,
		ValidateApplyWhileStreaming: *validateApplyWhileStreaming,
		ValidateRejectUnknownFields: *validateRejectUnknownFields,
		ValidateParameters:          validateParameters,
	})
	if err != nil {
		return printErr("Invalid flags for --kind="+*kind, err)
	}
	rulePath := defaultEdgeRuleMatchPath(*kind, *matchPath, visited["match-path"])
	req := api.CreateEdgeRuleRequest{
		MatchHost:    *matchHost,
		MatchPath:    rulePath,
		MatchMethods: matchMethods,
		MatchHeaders: matchHeaderMap,
		Priority:     priority,
		Enabled:      enabled,
		Kind:         *kind,
		Action:       actionBytes,
		Name:         *ruleName,
		Description:  *ruleDescription,
	}
	if *kind == "validate" {
		req.ValidateMode = *validateMode
	}
	expiry, expiryErr := parseEdgeRuleExpiry(*expiresIn, *expiresAt, time.Now())
	if expiryErr != nil {
		return printErr("Invalid expiry", expiryErr)
	}
	req.ExpiresAt = expiry
	condition, conditionErr := parseEdgeRuleMatchFlag(*matchCondition)
	if conditionErr != nil {
		return printErr("Invalid --match", conditionErr)
	}
	req.Match = condition
	if prob := api.ValidateEdgeRuleMode(*ruleMode); prob != nil {
		return printErr("Invalid --mode", fmt.Errorf("%s", prob.Detail))
	}
	req.Mode = *ruleMode
	penalty, penaltyErr := edgeRulePenaltyFromFlags(*penaltyFor, *penaltyAfter, *penaltyWithin)
	if penaltyErr != nil {
		return printErr("Invalid penalty", penaltyErr)
	}
	req.Penalty = penalty
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.CreateEdgeRule(context.Background(), *slug, req)
	if err != nil {
		return printErr("Could not create edge rule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Edge rule %s created for app %s (kind=%s, priority=%d).", out.ID, *slug, out.Kind, out.Priority)
	warnRootOnlyProtectiveRule(*kind, visited["match-path"])
	warnRedirectLoop(req)
	warnUnknownRouteTarget(context.Background(), client, *kind, *routeTarget)
	if singleHostProtectiveRule(*kind, *matchHost) {
		warnSingleHostProtectiveRule(*kind, *matchHost, *slug, appPlatformHost(context.Background(), client, *slug))
	}
	warnClientScopedProtectiveRule(*kind, matchHeaderMap, condition)
	return 0
}

// warnUnknownRouteTarget flags a route to an app this login cannot see. The
// API accepts the rule without saying so, because refusing would reveal which
// slugs exist, and the gateway then never applies it (prod hunt r207).
func warnUnknownRouteTarget(ctx context.Context, client *Client, kind, target string) {
	if kind != "route" || target == "" {
		return
	}
	if _, err := client.GetApp(ctx, target); apiErrorStatus(err) == 404 {
		PrintWarn(osStderr, "You have no app named %q, so this rule routes nothing until one exists. Check --route-target-slug.", target)
	}
}

// warnClientScopedProtectiveRule flags a gate scoped by request headers,
// cookies or query parameters. The client chooses those, so a rule that
// applies only when one is present (or absent, or has some value) is skipped
// by a client that sends otherwise (ADR-091 amendment 2026-11-02, later).
func warnClientScopedProtectiveRule(kind string, matchHeaders map[string]string, condition *api.EdgeRuleMatchExpr) {
	if !api.EdgeRuleKindUsesProtectivePathMatch(kind) {
		return
	}
	fields := make([]string, 0, len(matchHeaders))
	for name := range matchHeaders {
		fields = append(fields, "header "+name)
	}
	fields = append(fields, clientChosenMatchFields(condition)...)
	if len(fields) == 0 {
		return
	}
	slices.Sort(fields)
	fields = slices.Compact(fields)
	PrintWarn(osStderr, "This %s rule is scoped by %s, which the client chooses: a client that sends different values is not checked. Scope it by path, method, client_ip, country or asn instead.", kind, strings.Join(fields, ", "))
}

// clientChosenMatchFields lists the header:, cookie: and query: fields a
// match condition reads.
func clientChosenMatchFields(e *api.EdgeRuleMatchExpr) []string {
	if e == nil {
		return nil
	}
	var out []string
	if prefix, name, ok := strings.Cut(e.Field, ":"); ok && (prefix == "header" || prefix == "cookie" || prefix == "query") {
		out = append(out, prefix+" "+name)
	}
	for i := range e.All {
		out = append(out, clientChosenMatchFields(&e.All[i])...)
	}
	for i := range e.Any {
		out = append(out, clientChosenMatchFields(&e.Any[i])...)
	}
	return append(out, clientChosenMatchFields(e.Not)...)
}

// warnRedirectLoop flags a redirect that sends a path to itself: every
// request it matches is redirected again (prod hunt r191).
func warnRedirectLoop(req api.CreateEdgeRuleRequest) {
	if req.Kind != "redirect" || strings.ContainsAny(req.MatchPath, "*?") {
		return
	}
	var action struct {
		To       string `json:"to"`
		Template bool   `json:"template"`
	}
	if json.Unmarshal(req.Action, &action) != nil || action.Template {
		return
	}
	target, err := url.Parse(action.To)
	if err != nil || target.Path != req.MatchPath || target.Host != "" && !strings.EqualFold(target.Host, req.MatchHost) {
		return
	}
	PrintWarn(osStderr, "This rule redirects %s to itself, so every request it matches loops. Change its target or its match path.", req.MatchPath)
}

func singleHostProtectiveRule(kind, matchHost string) bool {
	host := strings.TrimSpace(matchHost)
	return api.EdgeRuleKindUsesProtectivePathMatch(kind) && !api.IsEdgeRuleAppHosts(host) && !strings.ContainsAny(host, "*?")
}

// appPlatformHost is the app's own platform hostname as the server reports
// it, or "" when the app cannot be read. The CLI's own default suffix is not
// where the public installation serves apps (prod hunt r188).
func appPlatformHost(ctx context.Context, client *Client, slug string) string {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return ""
	}
	parsed, err := url.Parse(app.URL)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// warnSingleHostProtectiveRule flags a gate written for one exact host. An
// app is always served at its own platform hostname as well as its custom
// domains (and companion hostnames), and a rule naming one of them leaves the
// others open (ADR-091 amendment 2026-11-02).
func warnSingleHostProtectiveRule(kind, matchHost, slug, platformHost string) {
	host := strings.TrimSpace(matchHost)
	if !singleHostProtectiveRule(kind, matchHost) {
		return
	}
	others := "its own platform hostname and any other domains"
	if platformHost != "" && strings.EqualFold(host, platformHost) {
		// The rule names that platform hostname (Hunt 33 H33-19).
		others = "any custom domains and companion hostnames"
	}
	PrintWarn(osStderr, "This %s rule covers only %s. App %s is also served at %s; pass --match-host @app to cover every host it serves.", kind, host, slug, others)
}

// defaultEdgeRuleMatchPath picks the path for a rule created without
// --match-path. A waf or challenge rule protects the whole app, the way attack
// mode does, so it defaults to every path: a WAF created from the obvious
// command used to inspect only / and leave every other path open. Other kinds
// keep the / default and the root-only warning below.
func defaultEdgeRuleMatchPath(kind, matchPath string, pathGiven bool) string {
	if pathGiven {
		return matchPath
	}
	switch kind {
	case "waf", "challenge":
		return "/**"
	}
	return matchPath
}

// warnRootOnlyProtectiveRule flags a gate created without --match-path. The
// default "/" is an exact glob that covers only the root path, so a jwt, ip,
// or maintenance rule written without a path leaves every other path open.
func warnRootOnlyProtectiveRule(kind string, pathGiven bool) {
	if pathGiven || !api.EdgeRuleKindUsesProtectivePathMatch(kind) || defaultEdgeRuleMatchPath(kind, "/", false) != "/" {
		return
	}
	PrintWarn(osStderr, "This %s rule covers only the root path /. Pass --match-path '/**' to cover every path.", kind)
}

// cmdEdgeRulesGet fetches a single edge rule by ID.
func cmdEdgeRulesGet(args []string) int {
	fs := newFlagSet("edge-rules get", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale edge rule get <id>", "edge-rules")
		return 1
	}
	id := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.GetEdgeRule(context.Background(), id)
	if err != nil {
		return printErr("Get failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "ID:          %s\n", out.ID)
	_, _ = fmt.Fprintf(osStdout, "Account:     %s\n", out.AccountID)
	_, _ = fmt.Fprintf(osStdout, "App:         %s\n", out.AppID)
	_, _ = fmt.Fprintf(osStdout, "Match host:  %s\n", terminalSafe(out.MatchHost))
	_, _ = fmt.Fprintf(osStdout, "Match path:  %s\n", terminalSafe(out.MatchPath))
	if len(out.MatchMethods) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Methods:     %s\n", strings.Join(out.MatchMethods, ", "))
	}
	if len(out.MatchHeaders) > 0 {
		matchHeaders, _ := json.Marshal(out.MatchHeaders)
		_, _ = fmt.Fprintf(osStdout, "Headers:     %s\n", matchHeaders)
	}
	_, _ = fmt.Fprintf(osStdout, "Priority:    %d\n", out.Priority)
	_, _ = fmt.Fprintf(osStdout, "Enabled:     %t\n", out.Enabled)
	_, _ = fmt.Fprintf(osStdout, "Kind:        %s\n", out.Kind)
	if out.Name != "" {
		_, _ = fmt.Fprintf(osStdout, "Name:        %s\n", terminalSafe(out.Name))
	}
	if out.Description != "" {
		_, _ = fmt.Fprintf(osStdout, "Description: %s\n", terminalSafe(out.Description))
	}
	if out.ExpiresAt != nil {
		state := "active until"
		if out.Expired {
			state = "expired at"
		}
		_, _ = fmt.Fprintf(osStdout, "Expires:     %s %s\n", state, out.ExpiresAt.Format("2006-01-02 15:04:05 MST"))
	}
	if out.Match != nil {
		condition, _ := json.Marshal(out.Match)
		_, _ = fmt.Fprintf(osStdout, "Match:       %s\n", condition)
	}
	_, _ = fmt.Fprintf(osStdout, "Action:      %s\n", string(out.Action))
	_, _ = fmt.Fprintf(osStdout, "Created:     %s\n", out.CreatedAt.Format("2006-01-02 15:04:05 MST"))
	_, _ = fmt.Fprintf(osStdout, "Updated:     %s\n", out.UpdatedAt.Format("2006-01-02 15:04:05 MST"))
	return 0
}

// cmdEdgeRulesUpdate sends a partial PATCH. Uses fs.Visit to
// distinguish "flag not passed" (omit from request) from "flag
// passed with empty value" (send zero value). The triple-state
// enabled flag is tracked via an enabledSet boolean.
func cmdEdgeRulesUpdate(args []string) int {
	flags, positional := splitArgsForFlags(args, "enable", "disable", "clear-match-headers", "cors-allow-credentials", "validate-apply-while-streaming", "validate-reject-unknown-fields", "retry-allow-non-idempotent", "cache-refresh-only-when-awake", "jwt-require-exp", "clear-expiry", "clear-match", "clear-penalty", "template")
	args = append(flags, positional...)
	fs := newFlagSet("edge-rules update", flag.ContinueOnError)
	// --app is accepted like on create; the rule id alone selects the rule,
	// so the app is checked before the update (Hunt 32 H32-15).
	ruleApp := fs.String("app", "", "app the rule belongs to (optional; checked before updating)")
	matchHost := fs.String("match-host", "", "new host to match")
	matchPath := fs.String("match-path", "", "new path to match")
	var matchMethods multiFlag
	fs.Var(&matchMethods, "match-method", "new method set (repeat)")
	var matchHeaders multiFlag
	fs.Var(&matchHeaders, "match-header", "exact request header selector (Name=Value; repeat; replaces the set)")
	clearMatchHeaders := fs.Bool("clear-match-headers", false, "remove all request header selectors")
	priority := fs.Int("priority", 0, "new priority (0 = unset)")
	enable := fs.Bool("enable", false, "enable the rule")
	disable := fs.Bool("disable", false, "disable the rule")
	ruleName := fs.String("name", "", "operator-facing rule name (<=100 chars)")
	ruleDescription := fs.String("description", "", "operator-facing description (<=1000 chars)")
	expiresIn := fs.Duration("expires-in", 0, "stop applying the rule after this duration (e.g. 2h)")
	expiresAt := fs.String("expires-at", "", "stop applying the rule at this RFC 3339 time")
	matchCondition := fs.String("match", "", "match condition (ADR-962 JSON, @file, or -)")
	ruleMode := fs.String("mode", "", "enforce (default) or log: a log-mode rule only counts matches (ADR-960)")
	penaltyFor := fs.Duration("penalty-for", 0, "kind=ip|geo|throttle|waf (block): block a client this rule keeps refusing from the whole app for this long, 1m to 24h (ADR-20261022105846)")
	penaltyAfter := fs.Int("penalty-after", 0, "with --penalty-for: refusals that box the client (default 1)")
	penaltyWithin := fs.Duration("penalty-within", 0, "with --penalty-for: window the refusals count in (default 1m)")
	clearPenalty := fs.Bool("clear-penalty", false, "remove the rule's penalty box, releasing the clients it holds")
	clearExpiry := fs.Bool("clear-expiry", false, "remove the rule's expiry")
	clearMatch := fs.Bool("clear-match", false, "remove the rule's match condition")
	// Per-kind action re-marshaling on PATCH. PATCHing the action
	// requires the full new action shape — no partial sub-keys.
	kind := fs.String("kind", "", "rule kind (required when patching --*-action flags)")
	routeTarget := fs.String("route-target-slug", "", "kind=route: target app slug")
	onSuccessWebhook := fs.String("on-success-webhook", "", "kind=async: app webhook subscription ID for successful invocations")
	onFailureWebhook := fs.String("on-failure-webhook", "", "kind=async: app webhook subscription ID for failed invocations")
	asyncMaxAttempts := fs.Int("async-max-attempts", 0, "kind=async: total delivery attempts (0=plan default; capped by plan)")
	asyncRetryBaseSeconds := fs.Float64("async-retry-base-seconds", 0, "kind=async: base retry delay in seconds")
	asyncRetryMaxSeconds := fs.Float64("async-retry-max-seconds", 0, "kind=async: maximum retry delay in seconds")
	asyncRetryJitterSeconds := fs.Float64("async-retry-jitter-seconds", 0, "kind=async: retry jitter fraction (0..1)")
	asyncMaxAgeSeconds := fs.Int("async-max-age-seconds", 0, "kind=async: invocation lifetime from acceptance in seconds (0=plan default)")
	rewriteFrom := fs.String("rewrite-from", "", "kind=rewrite: from path")
	rewriteTo := fs.String("rewrite-to", "", "kind=rewrite: to path")
	redirectStatus := fs.Int("redirect-status", 0, "kind=redirect: status code")
	redirectTo := fs.String("redirect-to", "", "kind=redirect: Location URL")
	var redirectHeaders multiFlag
	fs.Var(&redirectHeaders, "redirect-header", "kind=redirect: extra header (Name:Value; repeat)")
	actionTemplate := fs.Bool("template", false, "kind=redirect|headers: expand ${name} request values in the target and header values (ADR-968)")
	var headersReqAdd, headersReqSet, headersReqRm multiFlag
	var headersResAdd, headersResSet, headersResRm multiFlag
	fs.Var(&headersReqAdd, "headers-request-add", "kind=headers: request header to add")
	fs.Var(&headersReqSet, "headers-request-set", "kind=headers: request header to set")
	fs.Var(&headersReqRm, "headers-request-remove", "kind=headers: request header to remove")
	fs.Var(&headersResAdd, "headers-response-add", "kind=headers: response header to add")
	fs.Var(&headersResSet, "headers-response-set", "kind=headers: response header to set")
	fs.Var(&headersResRm, "headers-response-remove", "kind=headers: response header to remove")
	var corsOrigins, corsMethods, corsHeaders, corsExpose multiFlag
	fs.Var(&corsOrigins, "cors-allow-origin", "kind=cors: allowed origin")
	fs.Var(&corsMethods, "cors-allow-method", "kind=cors: allowed method")
	fs.Var(&corsHeaders, "cors-allow-header", "kind=cors: allowed header")
	fs.Var(&corsExpose, "cors-expose-header", "kind=cors: exposed header")
	corsCreds := fs.Bool("cors-allow-credentials", false, "kind=cors: allow credentials")
	corsMaxAge := fs.Int("cors-max-age-seconds", 0, "kind=cors: preflight max age")
	jwtIssuer := fs.String("jwt-issuer", "", "kind=jwt: token issuer")
	jwtJWKS := fs.String("jwt-jwks-url", "", "kind=jwt: JWKS URL")
	var jwtAudience, jwtAlgorithms multiFlag
	fs.Var(&jwtAudience, "jwt-audience", "kind=jwt: required audience")
	fs.Var(&jwtAlgorithms, "jwt-algorithm", "kind=jwt: allowed algorithm")
	var jwtClaims multiFlag
	fs.Var(&jwtClaims, "jwt-required-claim", "kind=jwt: required claim")
	jwtTenantExternalRefClaim := fs.String("jwt-platform-tenant-external-ref-claim", "", "kind=jwt: verified custom claim containing the platform tenant external_ref")
	jwtTenantUnresolved := fs.String("jwt-platform-tenant-unresolved", "", "kind=jwt: reject (default) or pass a verified token whose customer claim is absent or names no tenant; pass lets it through unattributed")
	jwtRequireExp := fs.Bool("jwt-require-exp", true, "kind=jwt: reject tokens without an exp claim (default true; =false accepts them)")
	var ipAllow, ipDeny multiFlag
	fs.Var(&ipAllow, "ip-allow", "kind=ip: allow CIDR")
	fs.Var(&ipDeny, "ip-deny", "kind=ip: deny CIDR")
	var geoAllow, geoDeny multiFlag
	fs.Var(&geoAllow, "geo-allow", "kind=geo: allow country code (ISO 3166-1 alpha-2)")
	fs.Var(&geoDeny, "geo-deny", "kind=geo: deny country code (ISO 3166-1 alpha-2)")

	// limit (ADR-091 D24). Same flags as Create; either flag
	// present flips anyKindFlagVisited() true so the action jsonb
	// gets re-marshaled and shipped in the PATCH body.
	limitMaxBodyBytes := fs.Int("limit-max-body-bytes", 0, "kind=limit: buffered body cap in bytes")
	limitMaxBodyBytesStreaming := fs.Int("limit-max-body-bytes-streaming", 0, "kind=limit: streaming body cap in bytes (0=inherit buffered)")

	// throttle (ADR-091 D20.5 amendment, issue #881). Mirror of
	// the create-side flags. Both flags carry a "0 means save-as-
	// is platform default" semantics — but for throttle, 0 is a
	// 422 from the apid validator (a 0-rps rule is a leak under
	// the LRU invariant), so the CLI explicitly rejects 0/negative
	// here AND the validator rejects it server-side.
	throttleRPS := fs.Float64("throttle-requests-per-second", 0, "kind=throttle: new refill rate (req/s; >0; <=plan.RateLimitRPS)")
	throttleBurst := fs.Int("throttle-burst", 0, "kind=throttle: new token-bucket burst (>0; <=plan.RateLimitBurst)")
	throttleKeyBy := fs.String("throttle-key-by", "", "kind=throttle: new bucket key (none|api_key|consumer_id|jwt_subject|jwt_claim|country|ip|composite)")
	throttleJWTClaim := fs.String("throttle-jwt-claim", "", "kind=throttle: new JWT claim name when --throttle-key-by=jwt_claim")
	throttleMaxKeys := fs.Int("throttle-max-keys-per-rule", 0, "kind=throttle: new maximum distinct consumer buckets (0=plan default)")
	throttleMissingKeyPolicy := fs.String("throttle-missing-key-policy", "", "kind=throttle: new missing identity behavior (shared|reject)")
	var throttleKeyFields, throttleCountStatuses multiFlag
	fs.Var(&throttleKeyFields, "throttle-key-field", "kind=throttle: new composite key field (repeat)")
	fs.Var(&throttleCountStatuses, "throttle-count-status", "kind=throttle: new counted response status (repeat)")

	// cache (ADR-122 §Decision). Mirror of the create-side
	// flags. Same closed-set + cap semantics — the CLI does
	// structural checks, the server enforces the ceiling. Any
	// cache flag rebuilds the whole action, so stale-if-error
	// defaults to 300 here too; 0 would silently disable it.
	var cacheVaryOn, cacheMethods multiFlag
	cacheMaxAge := fs.Int("cache-max-age-seconds", 0, "kind=cache: new fresh window in seconds (max 3600)")
	cacheStaleWhileRevalidate := fs.Int("cache-stale-while-revalidate-seconds", 0, "kind=cache: new stale-while-revalidate window in seconds (max 300)")
	cacheRefreshOnlyWhenAwake := fs.Bool("cache-refresh-only-when-awake", false, "kind=cache: refresh only on a running instance; requires stale-while-revalidate and stale-if-error 0")
	cacheStaleIfError := fs.Int("cache-stale-if-error-seconds", api.ResponseCacheDefaultStaleIfErrorSeconds, "kind=cache: new stale-on-error window in seconds (default 300; 0 disables; max 300)")
	fs.Var(&cacheVaryOn, "cache-vary-on", "kind=cache: header to vary on (Accept-Language|Accept-Encoding; repeat)")
	fs.Var(&cacheMethods, "cache-methods", "kind=cache: cacheable method (GET|HEAD; repeat)")

	// budget + maintenance (ADR-093 / ADR-091 D20). Mirror of the
	// create-side flags; same structural checks run in
	// buildEdgeRuleAction for both paths.
	budgetMs := fs.Int("budget-ms", 0, "kind=budget: new execution budget in ms (>0; at most the plan ceiling)")
	totalDeadlineMs := fs.Int("total-deadline-ms", 0, "kind=budget: optional total deadline from public ingress in ms (includes upload, wake and queue)")
	budgetOverrideHeader := fs.String("budget-allow-override-header", "", "kind=budget: header that may override budget-ms per request (default x-faas-budget-ms)")

	// retry (ADR-201 §1). Replay a request that died in transport
	// against a different healthy instance. Only a TRANSPORT failure
	// arms a replay — a guest that answered 5xx has served the
	// request — so there is deliberately no "retry on status" flag.
	retryMaxAttempts := fs.Int("retry-max-attempts", 0, "kind=retry: total attempts, NOT retries (2 = original + one replay; default 2; max 3)")
	retryAllowNonIdempotent := fs.Bool("retry-allow-non-idempotent", false, "kind=retry: allow POST/PATCH replay only with Idempotency-Key; your handler MUST honor that key")
	retryMinRemainingMs := fs.Int("retry-min-remaining-ms", 0, "kind=retry: skip the replay below this much remaining request budget (default 250; max 30000)")
	retryBackoffMs := fs.Int("retry-backoff-ms", 0, "kind=retry: delay before a replay in ms (default 0; max 1000)")
	retryBudgetPercent := fs.Int("retry-budget-percent", 0, "kind=retry: aggregate retries as percent of originals per window (default 10; max 100)")
	retryBudgetMin := fs.Int("retry-budget-min-retries", 0, "kind=retry: low-traffic retries allowed per window (default 1; max 32)")

	// circuit_breaker (ADR-201 §2). Tunes a breaker that already runs
	// for every app on every plan; a rule only moves the thresholds.
	circuitFailureThreshold := fs.Float64("circuit-failure-threshold", 0, "kind=circuit_breaker: failure RATIO that opens a closed breaker (default 0.5; (0,1])")
	circuitMinRequests := fs.Int("circuit-min-requests", 0, "kind=circuit_breaker: observations needed before the ratio is consulted (default 5; at 1 a single blip opens the circuit)")
	circuitWindowSeconds := fs.Int("circuit-window-seconds", 0, "kind=circuit_breaker: rolling failure window in seconds (default 10; max 300)")
	circuitOpenSeconds := fs.Int("circuit-open-seconds", 0, "kind=circuit_breaker: first open interval before a half-open probe (default 5; max 3600)")
	circuitMaxOpenSeconds := fs.Int("circuit-max-open-seconds", 0, "kind=circuit_breaker: ceiling the backoff grows toward (default 60; must be >= open-seconds)")
	wafFlags := addEdgeRuleWAFFlags(fs)
	challengeFlags := addEdgeRuleChallengeFlags(fs)

	maintenanceRetryAfter := fs.Int("maintenance-retry-after-seconds", 0, "kind=maintenance: new Retry-After hint in seconds (>=0; max 86400)")
	maintenanceMessage := fs.String("maintenance-message", "", "kind=maintenance: new operator message (<=512 bytes)")
	respondStatus := fs.Int("respond-status", 0, "kind=respond: new response status code (200..599)")
	respondBody := fs.String("respond-body", "", "kind=respond: new JSON response body (max 64 KiB)")
	validateSchema := fs.String("validate-schema", "", "kind=validate: replacement body JSON Schema (an action update replaces the body schema and all --validate-*-schema parameters together; inline JSON, @file, or -; max 64 KiB)")
	validateMode := fs.String("validate-mode", "", "kind=validate: invalid-request behavior (block|observe|warn)")
	var validateContentTypes multiFlag
	fs.Var(&validateContentTypes, "validate-content-type", "kind=validate: accepted application media type (repeat; e.g. application/json)")
	validateMaxBodyBytes := fs.Int("validate-max-body-bytes", 0, "kind=validate: request body cap in bytes (0=25 MiB or the plan cap, whichever is lower)")
	validateApplyWhileStreaming := fs.Bool("validate-apply-while-streaming", false, "kind=validate: also validate streaming requests")
	validateRejectUnknownFields := fs.Bool("validate-reject-unknown-fields", false, "kind=validate: reject fields not declared by the schema")
	validateParams := addValidateParamFlags(fs)

	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale edge rule update <id> [--match-host H] [--match-path P] [--match-method M]... [--match-header Name=Value]... [--clear-match-headers] [--priority N] [--enable|--disable] [kind-specific flags]", "edge-rules")
		return 1
	}
	if *enable && *disable {
		return printErr("Invalid flags", fmt.Errorf("--enable and --disable are mutually exclusive"))
	}
	if *clearMatchHeaders && len(matchHeaders) > 0 {
		return printErr("Invalid flags", fmt.Errorf("--clear-match-headers and --match-header are mutually exclusive"))
	}

	id := fs.Arg(0)
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if edgeRuleValidateFlagsVisited(visited) && *kind != "validate" {
		return printErr("Invalid flags", fmt.Errorf("--validate-* flags require --kind=validate"))
	}
	var validateSchemaJSON json.RawMessage
	if visited["validate-schema"] {
		var schemaErr error
		validateSchemaJSON, schemaErr = resolveEdgeRuleValidateSchema(*validateSchema)
		if schemaErr != nil {
			return printErr("Invalid --validate-schema", schemaErr)
		}
	}
	validateParameters, paramErr := validateParams.resolve(visited)
	if paramErr != nil {
		return printErr("Invalid validate parameter flags", paramErr)
	}

	req := api.UpdateEdgeRuleRequest{}
	if visited["name"] {
		name := *ruleName
		req.Name = &name
	}
	if visited["description"] {
		description := *ruleDescription
		req.Description = &description
	}
	expiry, expiryErr := parseEdgeRuleExpiry(*expiresIn, *expiresAt, time.Now())
	if expiryErr != nil {
		return printErr("Invalid expiry", expiryErr)
	}
	if expiry != nil && *clearExpiry {
		return printErr("Invalid flags", fmt.Errorf("--clear-expiry cannot be combined with --expires-in / --expires-at"))
	}
	req.ExpiresAt = expiry
	req.ClearExpiresAt = *clearExpiry
	condition, conditionErr := parseEdgeRuleMatchFlag(*matchCondition)
	if conditionErr != nil {
		return printErr("Invalid --match", conditionErr)
	}
	if condition != nil && *clearMatch {
		return printErr("Invalid flags", fmt.Errorf("--clear-match cannot be combined with --match"))
	}
	req.Match = condition
	req.ClearMatch = *clearMatch
	if visited["mode"] {
		if prob := api.ValidateEdgeRuleMode(*ruleMode); prob != nil {
			return printErr("Invalid --mode", fmt.Errorf("%s", prob.Detail))
		}
		mode := *ruleMode
		req.Mode = &mode
	}
	penalty, perr := edgeRulePenaltyFromFlags(*penaltyFor, *penaltyAfter, *penaltyWithin)
	if perr != nil {
		return printErr("Invalid penalty", perr)
	}
	if penalty != nil && *clearPenalty {
		return printErr("Invalid flags", fmt.Errorf("--clear-penalty cannot be combined with --penalty-for"))
	}
	req.Penalty, req.ClearPenalty = penalty, *clearPenalty
	if visited["validate-mode"] {
		if err := validateEdgeRuleValidateMode(*validateMode); err != nil {
			return printErr("Invalid --validate-mode", err)
		}
		mode := *validateMode
		req.ValidateMode = &mode
	}
	if visited["match-host"] {
		s := *matchHost
		req.MatchHost = &s
	}
	if visited["match-path"] {
		s := *matchPath
		req.MatchPath = &s
	}
	if visited["match-method"] {
		m := []string(matchMethods)
		req.MatchMethods = &m
	}
	if visited["match-header"] || *clearMatchHeaders {
		var values map[string]string
		if !*clearMatchHeaders {
			var err error
			values, err = parseEdgeRuleMatchHeaders(matchHeaders)
			if err != nil {
				return printErr("Invalid --match-header", err)
			}
		}
		if values == nil {
			values = map[string]string{}
		}
		req.MatchHeaders = &values
	}
	if visited["priority"] {
		// Send even when the user passed --priority 0; 0 is a legal
		// priority (DB CHECK `BETWEEN 0 AND 10000` per
		// migrations/00192_edge_rules.sql:46, "lower wins"), so the
		// previous `&& *priority != 0` guard silently dropped a
		// legitimate highest-precedence update.
		p := *priority
		req.Priority = &p
	}
	if *enable {
		t := true
		req.Enabled = &t
	} else if *disable {
		f := false
		req.Enabled = &f
	}

	// Per-kind action re-marshal. Only attempt if at least one
	// per-kind flag was visited; otherwise leave req.Action nil so
	// the server preserves the existing jsonb.
	if anyKindFlagVisited(visited) {
		if *kind == "" {
			return printErr("Invalid flags", fmt.Errorf("--kind is required when patching action fields"))
		}
		if !isEdgeRuleKind(*kind) {
			return printErr("Invalid --kind", fmt.Errorf("must be one of %s; got %q", strings.Join(edgeRuleKindVocab, ", "), *kind))
		}
		actionBytes, err := buildEdgeRuleAction(*kind, edgeRuleActionInputs{
			RouteTarget:                       *routeTarget,
			RewriteFrom:                       *rewriteFrom,
			RewriteTo:                         *rewriteTo,
			RedirectStatus:                    *redirectStatus,
			RedirectTo:                        *redirectTo,
			ActionTemplate:                    *actionTemplate,
			RedirectHeaders:                   redirectHeaders,
			HeadersReqAdd:                     headersReqAdd,
			HeadersReqSet:                     headersReqSet,
			HeadersReqRm:                      headersReqRm,
			HeadersResAdd:                     headersResAdd,
			HeadersResSet:                     headersResSet,
			HeadersResRm:                      headersResRm,
			CORSOrigins:                       corsOrigins,
			CORSMethods:                       corsMethods,
			CORSHeaders:                       corsHeaders,
			CORSExpose:                        corsExpose,
			CORSCreds:                         *corsCreds,
			CORSMaxAge:                        *corsMaxAge,
			JWTIssuer:                         *jwtIssuer,
			JWTJWKS:                           *jwtJWKS,
			JWTAudience:                       jwtAudience,
			JWTAlgorithms:                     jwtAlgorithms,
			JWTClaims:                         jwtClaims,
			JWTPlatformTenantExternalRefClaim: *jwtTenantExternalRefClaim,
			JWTPlatformTenantUnresolved:       *jwtTenantUnresolved,
			JWTRequireExp:                     *jwtRequireExp,
			IPAllow:                           ipAllow,
			IPDeny:                            ipDeny,
			LimitMaxBodyBytes:                 *limitMaxBodyBytes,
			LimitMaxBodyBytesStreaming:        *limitMaxBodyBytesStreaming,
			GeoAllow:                          geoAllow,
			GeoDeny:                           geoDeny,
			ThrottleRPS:                       *throttleRPS,
			ThrottleBurst:                     *throttleBurst,
			ThrottleKeyBy:                     *throttleKeyBy,
			ThrottleJWTClaim:                  *throttleJWTClaim,
			ThrottleMaxKeys:                   *throttleMaxKeys,
			ThrottleMissingKeyPolicy:          *throttleMissingKeyPolicy,
			ThrottleKeyFields:                 []string(throttleKeyFields),
			ThrottleCountStatuses:             []string(throttleCountStatuses),
			CacheMaxAgeSeconds:                *cacheMaxAge,
			CacheStaleWhileRevalidateSeconds:  *cacheStaleWhileRevalidate,
			CacheRefreshOnlyWhenAwake:         *cacheRefreshOnlyWhenAwake,
			CacheStaleIfErrorSeconds:          *cacheStaleIfError,
			CacheVaryOn:                       cacheVaryOn,
			CacheMethods:                      cacheMethods,
			BudgetMs:                          *budgetMs,
			TotalDeadlineMs:                   *totalDeadlineMs,
			BudgetOverrideHeader:              *budgetOverrideHeader,
			RetryMaxAttempts:                  *retryMaxAttempts,
			RetryAllowNonIdempotent:           *retryAllowNonIdempotent,
			RetryMinRemainingMs:               *retryMinRemainingMs,
			RetryBackoffMs:                    *retryBackoffMs,
			RetryBudgetPercent:                *retryBudgetPercent,
			RetryBudgetMinRetries:             *retryBudgetMin,
			CircuitFailureThreshold:           *circuitFailureThreshold,
			CircuitMinRequests:                *circuitMinRequests,
			CircuitWindowSeconds:              *circuitWindowSeconds,
			CircuitOpenSeconds:                *circuitOpenSeconds,
			CircuitMaxOpenSeconds:             *circuitMaxOpenSeconds,
			WAFMode:                           *wafFlags.mode,
			WAFParanoiaLevel:                  *wafFlags.paranoiaLevel,
			WAFAnomalyThreshold:               *wafFlags.anomalyThreshold,
			WAFExcludeRules:                   *wafFlags.excludeRules,
			WAFGraphQLPaths:                   *wafFlags.graphqlPaths,
			WAFInspectBodyBytes:               *wafFlags.inspectBodyBytes,
			ChallengeDifficulty:               *challengeFlags.difficulty,
			ChallengePassTTLSeconds:           *challengeFlags.passTTLSeconds,
			ChallengeMaxDifficulty:            *challengeFlags.maxDifficulty,
			MaintenanceRetryAfter:             *maintenanceRetryAfter,
			MaintenanceMessage:                *maintenanceMessage,
			RespondStatus:                     *respondStatus,
			RespondBody:                       *respondBody,
			AsyncOnSuccess:                    *onSuccessWebhook,
			AsyncOnFailure:                    *onFailureWebhook,
			AsyncRetryPolicy: api.RetryPolicyDTO{
				MaxAttempts: *asyncMaxAttempts, BaseSeconds: *asyncRetryBaseSeconds,
				MaxSeconds: *asyncRetryMaxSeconds, JitterSeconds: *asyncRetryJitterSeconds,
			},
			AsyncRetryPolicySet:         visited["async-max-attempts"] || visited["async-retry-base-seconds"] || visited["async-retry-max-seconds"] || visited["async-retry-jitter-seconds"],
			AsyncMaxAgeSeconds:          *asyncMaxAgeSeconds,
			ValidateSchema:              validateSchemaJSON,
			ValidateContentTypes:        validateContentTypes,
			ValidateMaxBodyBytes:        *validateMaxBodyBytes,
			ValidateApplyWhileStreaming: *validateApplyWhileStreaming,
			ValidateRejectUnknownFields: *validateRejectUnknownFields,
			ValidateParameters:          validateParameters,
		})
		if err != nil {
			return printErr("Invalid flags for --kind="+*kind, err)
		}
		req.Action = &actionBytes
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var rule *api.EdgeRuleResponse
	if *ruleApp != "" {
		r, err := checkEdgeRuleApp(context.Background(), client, id, *ruleApp)
		if err != nil {
			return printErr("Could not update edge rule", err)
		}
		rule = &r
	}
	var out api.EdgeRuleResponse
	if req.Action != nil && *kind == "waf" {
		// The other WAF settings are kept: merge the flags given into the
		// stored action rather than rebuild it from defaults.
		wafInputs := edgeRuleActionInputs{
			WAFMode:             *wafFlags.mode,
			WAFParanoiaLevel:    *wafFlags.paranoiaLevel,
			WAFAnomalyThreshold: *wafFlags.anomalyThreshold,
			WAFExcludeRules:     *wafFlags.excludeRules,
			WAFGraphQLPaths:     *wafFlags.graphqlPaths,
			WAFInspectBodyBytes: *wafFlags.inspectBodyBytes,
		}
		var code int
		out, code = updateEdgeRuleWAFMerged(client, id, req, rule, wafInputs, visited)
		if code != 0 {
			return code
		}
	} else {
		var err error
		out, err = client.UpdateEdgeRule(context.Background(), id, req)
		if err != nil {
			return printErr("Could not update edge rule", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Edge rule %s updated.", out.ID)
	return 0
}

// edgeRuleWAFMergeAttempts bounds the re-reads when another change lands
// between reading a WAF rule and writing the merged action.
const edgeRuleWAFMergeAttempts = 3

// updateEdgeRuleWAFMerged merges the WAF flags into the stored action and
// PATCHes it with If-Match (ADR-961) on the rule-set version it read. A
// change made in between (a dashboard Exclude, another update of the app's
// rules) refuses the write; the rule is then re-read and merged again, so
// that change is kept rather than overwritten. rule is the rule already
// read for --app, or nil. It returns the updated rule, or a non-zero exit
// code after printing the error.
func updateEdgeRuleWAFMerged(client *Client, id string, req api.UpdateEdgeRuleRequest, rule *api.EdgeRuleResponse, in edgeRuleActionInputs, visited map[string]bool) (api.EdgeRuleResponse, int) {
	ctx := context.Background()
	for attempt := 1; ; attempt++ {
		if rule == nil {
			r, err := client.GetEdgeRule(ctx, id)
			if err != nil {
				return r, printErr("Could not update edge rule", err)
			}
			rule = &r
		}
		if rule.Kind != "waf" {
			return *rule, printErr("Invalid --kind", fmt.Errorf("edge rule %s is kind=%s; --kind waf cannot change a rule's kind", id, rule.Kind))
		}
		merged, err := mergeEdgeRuleWAFAction(rule.Action, in, visited)
		if err != nil {
			return *rule, printErr("Invalid flags for --kind=waf", err)
		}
		req.Action = &merged
		out, err := client.UpdateEdgeRuleIfMatch(ctx, id, req, rule.SetETag)
		if err == nil {
			return out, 0
		}
		if !edgeRulesChanged(err) || attempt == edgeRuleWAFMergeAttempts {
			return out, printErr("Could not update edge rule", err)
		}
		rule = nil
	}
}

// edgeRulesChanged reports an If-Match refusal: the app's edge rules
// changed after they were read.
func edgeRulesChanged(err error) bool {
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeEdgeRulesVersionMismatch
}

// cmdEdgeRulesRm deletes an edge rule by ID. Requires interactive
// typed confirmation ("delete edge rule") unless --quiet is passed
// for CI/scripted paths (issue #312 pattern). Returns 1 if the
// user cancels (per requireTyped semantics).
func cmdEdgeRulesRm(args []string) int {
	flags, positional := splitArgsForFlags(args, "quiet", "yes")
	args = append(flags, positional...)
	fs := newFlagSet("edge-rules rm", flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "skip the typed confirmation (for scripts)")
	fs.BoolVar(quiet, "yes", false, "confirm deletion without prompting")
	// list requires --app, and `gregale cache` rules are only removable here,
	// so `rm <id> --app <slug>` failed with "unknown flag --app" (H10-131).
	// The id is account-scoped; --app only checks the rule's owner.
	app := fs.String("app", "", "require the rule to belong to this app")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale edge rule delete <id> [--app <slug>] [--yes]", "edge-rules")
		return 1
	}
	if code := requireConfirmationFlag(*quiet, "--yes", "edge rule deletion"); code != 0 {
		return code
	}
	id := fs.Arg(0)
	if !*quiet {
		_, _ = fmt.Fprintf(osStderr, "About to delete edge rule %s.\n", id)
		if !requireTyped("delete edge rule") {
			return 1
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *app != "" {
		if code := requireEdgeRuleOwner(client, id, *app); code != 0 {
			return code
		}
	}
	if err := client.DeleteEdgeRule(context.Background(), id); err != nil {
		return printErr("Could not delete edge rule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]string{"id": id, "status": "deleted"}))
	}
	PrintOK(osStdout, "Edge rule %s deleted.", id)
	return 0
}

// requireEdgeRuleOwner refuses to touch a rule that belongs to another app.
func requireEdgeRuleOwner(client *Client, id, slug string) int {
	ctx := context.Background()
	rule, err := client.GetEdgeRule(ctx, id)
	if err != nil {
		return printErr("Could not fetch edge rule", err)
	}
	owner, err := client.GetApp(ctx, slug)
	if err != nil {
		return printErr("Could not fetch app", err)
	}
	if rule.AppID != owner.ID {
		return printErr("Edge rule not found", fmt.Errorf("edge rule %s does not belong to app %q", id, slug))
	}
	return 0
}

// edgeRuleActionInputs bundles the per-kind flag values passed by
// the caller. Every leaf passes the same struct so buildEdgeRuleAction
// has a single signature and the per-kind switch is the only source
// of branching.
type edgeRuleActionInputs struct {
	// route
	RouteTarget string
	// async
	AsyncOnSuccess, AsyncOnFailure string
	AsyncRetryPolicy               api.RetryPolicyDTO
	AsyncRetryPolicySet            bool
	AsyncMaxAgeSeconds             int
	// waf (ADR-831 step 1). All optional; WAFExcludeRules is the raw
	// comma-separated flag value, parsed by buildEdgeRuleWAFAction.
	WAFMode             string
	WAFParanoiaLevel    int
	WAFAnomalyThreshold int
	WAFExcludeRules     string
	WAFGraphQLPaths     string
	WAFInspectBodyBytes int
	// challenge (ADR-831 amendments 7 and 8). All optional; zero applies
	// the default (a fixed difficulty for ChallengeMaxDifficulty).
	ChallengeDifficulty     int
	ChallengePassTTLSeconds int
	ChallengeMaxDifficulty  int
	// rewrite
	RewriteFrom, RewriteTo string
	// redirect
	RedirectStatus  int
	RedirectTo      string
	ActionTemplate  bool // ADR-968
	RedirectHeaders []string
	// headers
	HeadersReqAdd, HeadersReqSet []string
	HeadersReqRm                 []string
	HeadersResAdd, HeadersResSet []string
	HeadersResRm                 []string
	// cors
	CORSOrigins, CORSMethods []string
	CORSHeaders, CORSExpose  []string
	CORSCreds                bool
	CORSMaxAge               int
	// jwt
	JWTIssuer                         string
	JWTJWKS                           string
	JWTAudience, JWTAlgorithms        []string
	JWTClaims                         []string
	JWTPlatformTenantExternalRefClaim string
	JWTPlatformTenantUnresolved       string
	JWTRequireExp                     bool
	// ip
	IPAllow, IPDeny []string
	// limit (ADR-091 D24). Both fields are int — pointer types
	// would force a "was-it-passed" triple-state distinction
	// that's already handled by anyKindFlagVisited(). A literal
	// 0 from a missed flag is harmless because kind=limit without
	// a buffered cap is rejected by apid-Validate (422), so the
	// server-side guard catches the omission cleanly.
	LimitMaxBodyBytes          int
	LimitMaxBodyBytesStreaming int
	// geo (ADR-091 D21). ISO 3166-1 alpha-2 country codes;
	// uppercased + space-stripped before the validator runs.
	GeoAllow, GeoDeny []string
	// throttle (ADR-091 D20.5 amendment, issue #881). Per-route
	// token-bucket. Float64 for rps so the recommendation
	// endpoint's ceil(observed_rps * 2) hands over a non-integer
	// without coercing the customer's intent. The apid sub-plan
	// validator (PlanMaxRPS / PlanMaxBurst) is the authoritative
	// ceiling check — the CLI does the structural checks only
	// (positive rps, positive burst) so the local error mirrors
	// the server's "0-rps is a leak" message.
	ThrottleRPS              float64
	ThrottleBurst            int
	ThrottleKeyBy            string
	ThrottleJWTClaim         string
	ThrottleMaxKeys          int
	ThrottleMissingKeyPolicy string
	ThrottleKeyFields        []string
	ThrottleCountStatuses    []string
	// cache (ADR-122 §Decision). Per-route TTL primitive.
	// MaxAgeSeconds defaults to 60 server-side when 0 is passed
	// (the apid validator applies the default in
	// pkg/api.EdgeRuleCacheAction.Validate). The CLI does the
	// structural checks (positive, ≤ ResponseCacheMaxAgeMaxSeconds)
	// so the local error mirrors the server's.
	CacheMaxAgeSeconds               int
	CacheRefreshOnlyWhenAwake        bool
	CacheStaleWhileRevalidateSeconds int
	CacheStaleIfErrorSeconds         int
	CacheVaryOn                      []string
	CacheMethods                     []string
	// budget (ADR-093 §Decision). Per-request wall-clock deadline.
	// BudgetMs is required-as-positive: pkg/api.EdgeRuleBudgetAction
	// .Validate rejects 0 because a kind=budget rule with no budget
	// is a silent no-op — the worst shape for a safety primitive.
	// BudgetOverrideHeader is optional; empty means the runtime uses
	// api.RequestBudgetDefaultOverrideHeader (`x-faas-budget-ms`).
	TotalDeadlineMs      int
	BudgetMs             int
	BudgetOverrideHeader string
	// maintenance (ADR-091 D20). Per-route 503 + Retry-After. Both
	// fields are optional — a bare maintenance rule is the valid
	// "hard down, no hint" shape, so neither is checked for
	// presence, only for range.
	MaintenanceRetryAfter int
	MaintenanceMessage    string
	// respond (preview-only fixed JSON response)
	RespondStatus int
	RespondBody   string
	// retry (ADR-201 §1). Replay against a different healthy instance.
	// Every field is optional — a bare `--kind retry` rule is the valid
	// "platform defaults" shape — so none is checked for presence.
	RetryMaxAttempts        int
	RetryAllowNonIdempotent bool
	RetryMinRemainingMs     int
	RetryBackoffMs          int
	RetryBudgetPercent      int
	RetryBudgetMinRetries   int
	// circuit_breaker (ADR-201 §2). Instance health thresholds. Also all
	// optional: the breaker runs with platform defaults whether or not a
	// rule exists, so a bare rule is a no-op rather than an error.
	CircuitFailureThreshold float64
	CircuitMinRequests      int
	CircuitWindowSeconds    int
	CircuitOpenSeconds      int
	CircuitMaxOpenSeconds   int
	// validate (issue #2768). ValidateMode is intentionally not an
	// action field: ADR-128 moved it to the top-level rule DTO.
	ValidateSchema              json.RawMessage
	ValidateContentTypes        []string
	ValidateMaxBodyBytes        int
	ValidateApplyWhileStreaming bool
	ValidateRejectUnknownFields bool
	ValidateParameters          *api.EdgeRuleValidateParameters
}

// buildEdgeRuleAction marshals the per-kind inputs into the matching
// PR 1 action struct (or returns a validation error before the
// round-trip). Every kind has a closed shape; closed-set and
// structural validation runs against the same predicates as
// pkg/api.*Action.Validate() so the user gets the same error
// locally that the server would return over the wire.
func buildEdgeRuleAction(kind string, in edgeRuleActionInputs) (json.RawMessage, error) {
	switch kind {
	case "route":
		a := api.EdgeRuleRouteAction{TargetAppSlug: in.RouteTarget}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "rewrite":
		a := api.EdgeRuleRewriteAction{From: in.RewriteFrom, To: in.RewriteTo}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "redirect":
		headers, err := parseKVList(in.RedirectHeaders, "redirect-header")
		if err != nil {
			return nil, err
		}
		a := api.EdgeRuleRedirectAction{StatusCode: in.RedirectStatus, To: in.RedirectTo, Headers: headers, Template: in.ActionTemplate}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "headers":
		req, err := parseHeaderOps(in.HeadersReqAdd, in.HeadersReqSet, in.HeadersReqRm, "request")
		if err != nil {
			return nil, err
		}
		res, err := parseHeaderOps(in.HeadersResAdd, in.HeadersResSet, in.HeadersResRm, "response")
		if err != nil {
			return nil, err
		}
		if in.ActionTemplate {
			for _, ops := range [][]api.EdgeRuleHeaderOp{req, res} {
				for i := range ops {
					ops[i].Template = ops[i].Action != "remove"
				}
			}
		}
		a := api.EdgeRuleHeadersAction{RequestHeaders: req, ResponseHeaders: res}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "cors":
		a := api.EdgeRuleCORSAction{
			AllowOrigins:     in.CORSOrigins,
			AllowMethods:     in.CORSMethods,
			AllowHeaders:     in.CORSHeaders,
			ExposeHeaders:    in.CORSExpose,
			AllowCredentials: in.CORSCreds,
			MaxAgeSeconds:    in.CORSMaxAge,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "jwt":
		for _, alg := range in.JWTAlgorithms {
			if !strInSlice(alg, edgeRuleJWTAlgVocab) {
				return nil, fmt.Errorf("jwt algorithm %q must be one of %s", alg, strings.Join(edgeRuleJWTAlgVocab, ","))
			}
		}
		claims, err := parseKVList(in.JWTClaims, "jwt-required-claim")
		if err != nil {
			return nil, err
		}
		a := api.EdgeRuleJWTAction{
			Issuer:                         in.JWTIssuer,
			Audience:                       in.JWTAudience,
			JWKSURL:                        in.JWTJWKS,
			Algorithms:                     in.JWTAlgorithms,
			RequiredClaims:                 claims,
			PlatformTenantExternalRefClaim: in.JWTPlatformTenantExternalRefClaim,
			PlatformTenantUnresolved:       in.JWTPlatformTenantUnresolved,
			RequireExp:                     &in.JWTRequireExp,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "ip":
		for _, cidr := range in.IPAllow {
			if _, _, err := net.ParseCIDR(cidr); err != nil {
				return nil, fmt.Errorf("ip-allow %q: not a valid CIDR (%w)", cidr, err)
			}
		}
		for _, cidr := range in.IPDeny {
			if _, _, err := net.ParseCIDR(cidr); err != nil {
				return nil, fmt.Errorf("ip-deny %q: not a valid CIDR (%w)", cidr, err)
			}
		}
		a := api.EdgeRuleIPAction{Allow: in.IPAllow, Deny: in.IPDeny}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "limit":
		// Standalone per-route body cap. The Validate() call runs
		// the same closed-set predicates as the apid-side action
		// (0 → 422, negative streaming → 422, streaming-tighter-
		// than-buffered → 422, over-cap → 422) so a CLI user gets
		// the same error message they'd get over the wire. No
		// regex/CIDR parse here; the only check is the cap range.
		a := api.EdgeRuleLimitAction{
			MaxBodyBytes:          in.LimitMaxBodyBytes,
			MaxBodyBytesStreaming: in.LimitMaxBodyBytesStreaming,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "geo":
		// ISO 3166-1 alpha-2 country codes. The validator in
		// pkg/api/dto.go enforces the closed vocab + the 50-entry
		// cardinality cap + the no-dupes invariant; the CLI just
		// uppercases here so the wire shape is consistent regardless
		// of how the customer typed the flag.
		allow := upperCountryCodes(in.GeoAllow)
		deny := upperCountryCodes(in.GeoDeny)
		a := api.EdgeRuleGeoAction{Allow: allow, Deny: deny}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "throttle":
		// ADR-091 D20.5 amendment / issue #881. Per-route
		// token-bucket cap. The CLI does the structural checks
		// (positive rps, positive burst) so the user gets the
		// same error locally as the server would return.
		//
		// The CLI does NOT take a plan row (HTTP-only per
		// memory/cli-is-http-only-not-direct-db) so the
		// sub-plan ceiling check is performed server-side by the
		// apid validator against acct.Plan. A "0" or "negative"
		// rps is rejected here because the server would 422 with
		// the same rationale — surfacing it locally saves a
		// round-trip.
		if in.ThrottleRPS <= 0 {
			return nil, fmt.Errorf("throttle action: requests_per_second must be > 0 (got %g) — a 0-rps rule is a silent no-op AND would create a permanently unevictable bucket", in.ThrottleRPS)
		}
		if in.ThrottleBurst <= 0 {
			return nil, fmt.Errorf("throttle action: burst must be > 0 (got %d) — same rationale as a 0-rps rule", in.ThrottleBurst)
		}
		a := api.EdgeRuleThrottleAction{
			RequestsPerSecond: in.ThrottleRPS,
			Burst:             in.ThrottleBurst,
			KeyBy:             in.ThrottleKeyBy,
			JWTClaimName:      in.ThrottleJWTClaim,
			MaxKeysPerRule:    in.ThrottleMaxKeys,
			MissingKeyPolicy:  in.ThrottleMissingKeyPolicy,
			KeyFields:         in.ThrottleKeyFields,
		}
		for _, raw := range in.ThrottleCountStatuses {
			code, err := strconv.Atoi(raw)
			if err != nil {
				return nil, fmt.Errorf("--throttle-count-status %q is not an HTTP status code", raw)
			}
			a.CountStatuses = append(a.CountStatuses, code)
		}
		// The server's EdgeRuleThrottleAction.Validate takes a
		// ThrottleValidationContext (per-plan ceiling). The CLI has
		// no account plan row, so it leaves the RPS/burst ceilings
		// unset and uses the platform maximum only for the optional
		// per-consumer cardinality shape check. The account's actual
		// plan ceilings remain authoritative in apid.
		validationContext := api.ThrottleValidationContext{}
		if api.ThrottleKeyByIsPerConsumer(a.KeyBy) {
			// The CLI has no plan row, so use the platform maximum for
			// structural validation. The account's actual plan ceiling
			// remains authoritative in apid.
			validationContext.PlanMaxKeysPerRule = api.ThrottleMaxKeysPerRuleDefault * 10
		}
		if err := a.Validate(validationContext); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "cache":
		// ADR-122 §Decision. Per-route TTL primitive.
		// Structural checks mirror pkg/api.EdgeRuleCacheAction.Validate:
		//
		//   - max_age_seconds: server default 60 when 0;
		//     ceiling 3600
		//   - stale_if_error_seconds: 0 disables stale-on-error
		//     (the server does not default it; the flags do);
		//     ceiling 300
		//   - vary_on: closed subset of {Accept-Language,
		//     Accept-Encoding}; empty list = no vary
		//   - methods: closed subset of {GET, HEAD}; empty
		//     list = any method
		//
		// The CLI does the cap + closed-set checks so the
		// user gets the same error locally as the server.
		if in.CacheMaxAgeSeconds < 0 || in.CacheMaxAgeSeconds > api.ResponseCacheMaxAgeMaxSeconds {
			return nil, fmt.Errorf("cache action: max_age_seconds must be in [0, %d] (0 = use default 60); got %d", api.ResponseCacheMaxAgeMaxSeconds, in.CacheMaxAgeSeconds)
		}
		if in.CacheStaleIfErrorSeconds < 0 || in.CacheStaleIfErrorSeconds > api.ResponseCacheStaleIfErrorMaxSeconds {
			return nil, fmt.Errorf("cache action: stale_if_error_seconds must be in [0, %d] (0 disables stale-on-error); got %d", api.ResponseCacheStaleIfErrorMaxSeconds, in.CacheStaleIfErrorSeconds)
		}
		if in.CacheStaleWhileRevalidateSeconds < 0 || in.CacheStaleWhileRevalidateSeconds > api.ResponseCacheStaleWhileRevalidateMaxSeconds {
			return nil, fmt.Errorf("cache action: stale_while_revalidate_seconds must be in [0, %d]; got %d", api.ResponseCacheStaleWhileRevalidateMaxSeconds, in.CacheStaleWhileRevalidateSeconds)
		}
		for _, v := range in.CacheVaryOn {
			if !isCacheVaryOnVocab(v) {
				return nil, fmt.Errorf("cache action: vary_on %q not in closed vocabulary (Accept-Language|Accept-Encoding)", v)
			}
		}
		for _, m := range in.CacheMethods {
			if !isCacheMethodVocab(m) {
				return nil, fmt.Errorf("cache action: methods %q not in closed vocabulary (GET|HEAD)", m)
			}
		}
		a := api.EdgeRuleCacheAction{
			MaxAgeSeconds:               in.CacheMaxAgeSeconds,
			StaleWhileRevalidateSeconds: in.CacheStaleWhileRevalidateSeconds,
			RefreshOnlyWhenAwake:        in.CacheRefreshOnlyWhenAwake,
			StaleIfErrorSeconds:         in.CacheStaleIfErrorSeconds,
			VaryOn:                      in.CacheVaryOn,
			Methods:                     in.CacheMethods,
		}
		if problem := a.Validate(); problem != nil {
			return nil, errToError(problem)
		}
		return marshalAction(a)
	case "budget":
		// ADR-093 §Decision. Per-request wall-clock deadline.
		// budget_ms is checked here as well as server-side because
		// omitting --budget-ms is the overwhelmingly likely mistake
		// and the local message can name the flag; the server's
		// Validate only knows the wire field name.
		//
		// No CLI-side default: unlike kind=cache, a zero budget has
		// no defensible meaning (it would expire every request
		// immediately), so there is nothing to default TO. Rejecting
		// is the only correct move and matches
		// pkg/api.EdgeRuleBudgetAction.Validate.
		if in.BudgetMs <= 0 {
			return nil, fmt.Errorf("budget action: --budget-ms must be > 0 (got %d) — a kind=budget rule with no budget is a silent no-op; drop the rule if you want the platform default (%s) to apply", in.BudgetMs, api.RequestBudgetDefault)
		}
		a := api.EdgeRuleBudgetAction{
			BudgetMs:            in.BudgetMs,
			TotalDeadlineMs:     in.TotalDeadlineMs,
			AllowOverrideHeader: in.BudgetOverrideHeader,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "retry":
		// ADR-201 §1. Every field is optional and the server applies
		// defaults, so unlike kind=budget there is nothing to reject
		// locally for absence — a bare rule means "platform defaults".
		a := api.EdgeRuleRetryAction{
			MaxAttempts:        in.RetryMaxAttempts,
			AllowNonIdempotent: in.RetryAllowNonIdempotent,
			MinRemainingMs:     in.RetryMinRemainingMs,
			BackoffMs:          in.RetryBackoffMs,
			BudgetPercent:      in.RetryBudgetPercent,
			BudgetMinRetries:   in.RetryBudgetMinRetries,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "circuit_breaker":
		// ADR-201 §2.
		a := api.EdgeRuleCircuitBreakerAction{
			FailureThreshold: in.CircuitFailureThreshold,
			MinRequests:      in.CircuitMinRequests,
			WindowSeconds:    in.CircuitWindowSeconds,
			OpenSeconds:      in.CircuitOpenSeconds,
			MaxOpenSeconds:   in.CircuitMaxOpenSeconds,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "maintenance":
		// ADR-091 D20. Per-route 503 + Retry-After. Both fields are
		// optional, so there is no presence check — only the range
		// checks the server would run, surfaced locally.
		a := api.EdgeRuleMaintenanceAction{
			RetryAfterSeconds: in.MaintenanceRetryAfter,
			Message:           in.MaintenanceMessage,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "respond":
		a := api.EdgeRuleRespondAction{
			StatusCode: in.RespondStatus,
			Body:       json.RawMessage(in.RespondBody),
		}
		if in.RespondBody == "" {
			a.Body = nil
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "async":
		a := api.EdgeRuleAsyncAction{
			OnSuccess: in.AsyncOnSuccess, OnFailure: in.AsyncOnFailure,
			MaxAgeSeconds: in.AsyncMaxAgeSeconds,
		}
		if in.AsyncRetryPolicySet {
			retryPolicy := in.AsyncRetryPolicy
			a.RetryPolicy = &retryPolicy
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	case "waf":
		return buildEdgeRuleWAFAction(in)
	case "challenge":
		return buildEdgeRuleChallengeAction(in)
	case "validate":
		a := api.EdgeRuleValidateAction{
			Schema:                in.ValidateSchema,
			ContentTypes:          in.ValidateContentTypes,
			ApplyWhileStreaming:   in.ValidateApplyWhileStreaming,
			RejectOnUnknownFields: in.ValidateRejectUnknownFields,
			MaxBodyBytes:          in.ValidateMaxBodyBytes,
			Parameters:            in.ValidateParameters,
		}
		if err := a.Validate(); err != nil {
			return nil, errToError(err)
		}
		return marshalAction(a)
	}
	return nil, fmt.Errorf("unknown kind %q", kind)
}

// resolveEdgeRuleValidateSchema accepts the CLI's usual JSON input forms:
// inline JSON, @path for a local file, and - for stdin. The read limit is
// enforced before decoding so an oversized schema never reaches the API.
func resolveEdgeRuleValidateSchema(value string) (json.RawMessage, error) {
	limit := int64(api.MaxEdgeRuleValidateSchemaBytes) + 1
	var raw []byte
	var err error
	switch {
	case value == "-":
		raw, err = io.ReadAll(io.LimitReader(osStdin, limit))
	case strings.HasPrefix(value, "@"):
		path := value[1:]
		if path == "" {
			return nil, fmt.Errorf("@file input requires a path")
		}
		var file *os.File
		file, err = openCustomerFile(path)
		if err == nil {
			defer func() { _ = file.Close() }()
			raw, err = io.ReadAll(io.LimitReader(file, limit))
		}
	default:
		raw = []byte(value)
	}
	if err != nil {
		return nil, fmt.Errorf("could not read schema input: %w", err)
	}
	if len(raw) > api.MaxEdgeRuleValidateSchemaBytes {
		return nil, fmt.Errorf("schema exceeds %d bytes", api.MaxEdgeRuleValidateSchemaBytes)
	}
	return json.RawMessage(raw), nil
}

func validateEdgeRuleValidateMode(mode string) error {
	if mode != api.ValidateModeBlock && mode != api.ValidateModeObserve && mode != api.ValidateModeWarn {
		return fmt.Errorf("must be one of %q, %q, %q; got %q",
			api.ValidateModeBlock, api.ValidateModeObserve, api.ValidateModeWarn, mode)
	}
	return nil
}

// validateParamFlags are the kind=validate request-parameter flags shared by
// edge-rules create and update.
type validateParamFlags struct {
	pathTemplate, path, query, headers *string
}

func addValidateParamFlags(fs *flag.FlagSet) validateParamFlags {
	return validateParamFlags{
		pathTemplate: fs.String("validate-path-template", "", "kind=validate: OpenAPI path template for --validate-path-schema (e.g. /users/{id}; --match-path must be /users/?*)"),
		path:         fs.String("validate-path-schema", "", "kind=validate: object JSON Schema for path parameters (inline JSON, @file, or -)"),
		query:        fs.String("validate-query-schema", "", "kind=validate: object JSON Schema for query parameters (inline JSON, @file, or -)"),
		headers:      fs.String("validate-headers-schema", "", "kind=validate: object JSON Schema for request headers, lowercase names (inline JSON, @file, or -)"),
	}
}

// resolve reads the visited parameter flags; nil means none were given.
func (f validateParamFlags) resolve(visited map[string]bool) (*api.EdgeRuleValidateParameters, error) {
	out := &api.EdgeRuleValidateParameters{PathTemplate: *f.pathTemplate}
	for _, flagSchema := range []struct {
		name string
		raw  *string
		into *json.RawMessage
	}{
		{"validate-path-schema", f.path, &out.Path},
		{"validate-query-schema", f.query, &out.Query},
		{"validate-headers-schema", f.headers, &out.Headers},
	} {
		if !visited[flagSchema.name] {
			continue
		}
		schema, err := resolveEdgeRuleValidateSchema(*flagSchema.raw)
		if err != nil {
			return nil, fmt.Errorf("--%s: %w", flagSchema.name, err)
		}
		*flagSchema.into = schema
	}
	if out.Empty() && out.PathTemplate == "" {
		return nil, nil
	}
	return out, nil
}

func edgeRuleValidateFlagsVisited(visited map[string]bool) bool {
	for _, name := range []string{
		"validate-schema", "validate-mode", "validate-content-type",
		"validate-max-body-bytes", "validate-apply-while-streaming",
		"validate-reject-unknown-fields", "validate-path-template",
		"validate-path-schema", "validate-query-schema", "validate-headers-schema",
	} {
		if visited[name] {
			return true
		}
	}
	return false
}

// isCacheVaryOnVocab reports whether v is in the closed cache
// vary_on vocabulary. Mirrors pkg/api.edgeRuleCacheVaryOnVocab
// so the CLI surfaces a typo locally.
func isCacheVaryOnVocab(v string) bool {
	for _, x := range []string{"Accept-Language", "Accept-Encoding"} {
		if v == x {
			return true
		}
	}
	return false
}

// isCacheMethodVocab reports whether m is in the closed cache
// method vocabulary. Mirrors pkg/api.edgeRuleCacheMethodVocab.
func isCacheMethodVocab(m string) bool {
	for _, x := range []string{"GET", "HEAD"} {
		if m == x {
			return true
		}
	}
	return false
}

// marshalAction encodes a into json.RawMessage. Errors are
// returned to the caller; only json.TypeError is expected (e.g.
// unmarshalable types), and the action structs are all simple
// value types so the call cannot fail in practice.
func marshalAction(a interface{}) (json.RawMessage, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

// errToError extracts a Go error from a *api.Problem's Detail field.
// The PR 1 Validate() methods return *Problem (a struct, not error);
// unwrap the Detail so it surfaces through printErr with the same
// wording the server would emit.
func errToError(p *api.Problem) error {
	if p == nil {
		return nil
	}
	return fmt.Errorf("%s", p.Detail)
}

// upperCountryCodes (ADR-091 D21) uppercases + trims each
// ISO 3166-1 alpha-2 country code so the wire shape is consistent
// regardless of how the customer typed the flag ("de" → "DE").
// Empty / whitespace-only entries are dropped. The closed-vocab
// check lives in pkg/api.EdgeRuleGeoAction.Validate (the
// 2-letter rule + the reserved-code set).
func upperCountryCodes(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, c := range in {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			continue
		}
		out = append(out, strings.ToUpper(trimmed))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseKVList splits each entry on the first `:` into Name/Value.
// Used by --redirect-header (map[string]string) and
// --jwt-required-claim (map[string]string). Returns nil map for
// empty input.
func parseKVList(items []string, flagName string) (map[string]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(items))
	for _, raw := range items {
		idx := strings.IndexByte(raw, ':')
		if idx < 0 {
			return nil, fmt.Errorf("%s %q: expected Name:Value (no ':' found)", flagName, raw)
		}
		name := raw[:idx]
		value := raw[idx+1:]
		if name == "" {
			return nil, fmt.Errorf("%s %q: Name is empty", flagName, raw)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("%s: duplicate name %q", flagName, name)
		}
		out[name] = value
	}
	return out, nil
}

func parseEdgeRuleMatchHeaders(items []string) (map[string]string, error) {
	values := make(map[string]string, len(items))
	for _, raw := range items {
		index := strings.IndexByte(raw, '=')
		if index < 1 {
			return nil, fmt.Errorf("%q: expected Name=Value", raw)
		}
		name, value := raw[:index], raw[index+1:]
		canonical := strings.ToLower(name)
		if _, exists := values[canonical]; exists {
			return nil, fmt.Errorf("duplicate header name %q (header names are case-insensitive)", name)
		}
		values[name] = value
	}
	return api.NormalizeEdgeRuleMatchHeaders(values)
}

// parseHeaderOps converts the three flag sets (add H:V, set H:V,
// remove H) into []EdgeRuleHeaderOp. Validates each op against
// pkg/api.EdgeRuleHeaderOp.Validate() so the user gets the same
// forbidden-header error locally.
func parseHeaderOps(add, set, rm []string, dir string) ([]api.EdgeRuleHeaderOp, error) {
	var out []api.EdgeRuleHeaderOp
	seen := map[string]string{} // name → action ("add"|"set"|"remove")
	check := func(action, raw string) (api.EdgeRuleHeaderOp, error) {
		var op api.EdgeRuleHeaderOp
		op.Action = action
		if action == "remove" {
			op.Name = raw
		} else {
			idx := strings.IndexByte(raw, ':')
			if idx < 0 {
				return op, fmt.Errorf("headers-%s-%s %q: expected Name:Value (no ':' found)", dir, action, raw)
			}
			op.Name = raw[:idx]
			op.Value = raw[idx+1:]
			if op.Name == "" {
				return op, fmt.Errorf("headers-%s-%s %q: Name is empty", dir, action, raw)
			}
		}
		if prev, dup := seen[op.Name]; dup {
			return op, fmt.Errorf("headers-%s: %q specified for both %s and %s", dir, op.Name, prev, action)
		}
		seen[op.Name] = action
		if err := op.Validate(); err != nil {
			return op, fmt.Errorf("headers-%s: %w", dir, errToError(err))
		}
		return op, nil
	}
	for _, raw := range add {
		op, err := check("add", raw)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	for _, raw := range set {
		op, err := check("set", raw)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	for _, raw := range rm {
		op, err := check("remove", raw)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

// anyKindFlagVisited returns true if at least one per-kind action
// flag was passed to the update command. Used to decide whether
// the action jsonb should be re-marshaled or left untouched.
func anyKindFlagVisited(visited map[string]bool) bool {
	kindFlagNames := []string{
		"route-target-slug",
		"on-success-webhook", "on-failure-webhook",
		"async-max-attempts", "async-retry-base-seconds", "async-retry-max-seconds",
		"async-retry-jitter-seconds", "async-max-age-seconds",
		"waf-mode", "waf-paranoia-level", "waf-anomaly-threshold", "waf-exclude-rules", "waf-inspect-body-bytes", "waf-graphql-paths",
		"challenge-difficulty", "challenge-pass-ttl", "challenge-max-difficulty",
		"rewrite-from", "rewrite-to",
		"redirect-status", "redirect-to", "redirect-header", "template",
		"headers-request-add", "headers-request-set", "headers-request-remove",
		"headers-response-add", "headers-response-set", "headers-response-remove",
		"cors-allow-origin", "cors-allow-method", "cors-allow-header", "cors-expose-header",
		"cors-allow-credentials", "cors-max-age-seconds",
		"jwt-issuer", "jwt-jwks-url", "jwt-audience", "jwt-algorithm", "jwt-required-claim", "jwt-platform-tenant-external-ref-claim", "jwt-platform-tenant-unresolved", "jwt-require-exp",
		"ip-allow", "ip-deny",
		"limit-max-body-bytes", "limit-max-body-bytes-streaming",
		"throttle-requests-per-second", "throttle-burst",
		"throttle-key-by", "throttle-jwt-claim", "throttle-max-keys-per-rule", "throttle-missing-key-policy",
		"throttle-key-field", "throttle-count-status",
		// geo + cache were added to the create/update flag sets but
		// never to this list, so `edge-rules update <id> --geo-allow X`
		// silently skipped the action rebuild and sent a metadata-only
		// PATCH. Kept alongside the budget/maintenance entries below.
		"geo-allow", "geo-deny",
		"cache-max-age-seconds", "cache-stale-while-revalidate-seconds", "cache-stale-if-error-seconds", "cache-refresh-only-when-awake",
		"cache-vary-on", "cache-methods",
		"budget-ms", "total-deadline-ms", "budget-allow-override-header",
		"retry-max-attempts", "retry-allow-non-idempotent", "retry-min-remaining-ms", "retry-backoff-ms",
		"retry-budget-percent", "retry-budget-min-retries",
		"maintenance-retry-after-seconds", "maintenance-message",
		"respond-status", "respond-body",
		"validate-schema", "validate-content-type", "validate-max-body-bytes",
		"validate-apply-while-streaming", "validate-reject-unknown-fields",
	}
	for _, name := range kindFlagNames {
		if visited[name] {
			return true
		}
	}
	return false
}

// truncate is implemented in commands_webhooks.go:420 — re-used here
// so the edge-rules list table column widths line up with the
// webhooks table.

// parseEdgeRuleExpiry turns --expires-in / --expires-at into an absolute
// expiry. At most one may be set; neither means "no expiry".
func parseEdgeRuleExpiry(in time.Duration, at string, now time.Time) (*time.Time, error) {
	switch {
	case in != 0 && at != "":
		return nil, fmt.Errorf("use only one of --expires-in and --expires-at")
	case in < 0:
		return nil, fmt.Errorf("--expires-in must be positive")
	case in > 0:
		t := now.Add(in).UTC()
		return &t, nil
	case at != "":
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			return nil, fmt.Errorf("--expires-at: %w", err)
		}
		t = t.UTC()
		return &t, nil
	}
	return nil, nil
}

// edgeRulePenaltyFromFlags builds a rule's penalty box from --penalty-for,
// --penalty-after and --penalty-within (ADR-20261022105846), or nil when
// --penalty-for is unset. The server applies the defaults and bounds.
func edgeRulePenaltyFromFlags(forDur time.Duration, after int, within time.Duration) (*api.EdgeRulePenalty, error) {
	if forDur == 0 {
		if after != 0 || within != 0 {
			return nil, fmt.Errorf("--penalty-after and --penalty-within need --penalty-for")
		}
		return nil, nil
	}
	if forDur%time.Second != 0 || within%time.Second != 0 {
		return nil, fmt.Errorf("--penalty-for and --penalty-within must be whole seconds")
	}
	p := &api.EdgeRulePenalty{Seconds: int(forDur / time.Second), After: after, WithinSeconds: int(within / time.Second)}
	if prob := p.Validate(); prob != nil {
		return nil, fmt.Errorf("%s", prob.Detail)
	}
	return p, nil
}

// checkEdgeRuleApp refuses an update whose --app is not the app that owns
// rule id.
func checkEdgeRuleApp(ctx context.Context, client *Client, id, slug string) (api.EdgeRuleResponse, error) {
	rule, err := client.GetEdgeRule(ctx, id)
	if err != nil {
		return rule, err
	}
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return rule, err
	}
	if rule.AppID != app.ID {
		return rule, fmt.Errorf("edge rule %s does not belong to app %s", id, slug)
	}
	return rule, nil
}

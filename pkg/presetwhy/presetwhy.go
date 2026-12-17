// Package presetwhy is the central explanation catalog for the
// dashboard's "What does this alert mean?" panel (issue #1233 /
// ADR-123 PR-C commit 3). Each entry maps a stable catalog preset
// name to the customer-facing Title/Hint/Why/Fix prose that the
// dashboard's per-card <details> panel renders, plus an optional
// docs URL override and an optional per-preset threshold-templated
// renderer.
//
// Why a central package: the prose is the load-bearing UX for
// retention; it must be reviewable in one place, table-driven tested,
// and tripwire-protected. Detection sites (the dashboard's preset
// grid) attach Title/Hint/Why/Fix via Decorate from the With chain —
// but the prose body lives here so the wording is consistent across
// every card.
//
// Modelled on pkg/whycopy (the error-explanations analog). Whycopy
// is keyed by RFC 7807 stable code; alert preset names are domain
// catalog entries, not error codes. Splitting into a sibling package
// keeps the tripwire domains separate — the catalog is the single
// source of truth for the alert_preset grid, just like whycopy is the
// single source of truth for the problem Documents.
//
// Decorate is the single entry point; it copies the catalog row into
// a fresh *Explanation and returns it. Detection sites should call
// Decorate right after fetching the catalog row so the dashboard
// receives the full Title/Hint/Why/Fix block on every card.
package presetwhy

import (
	"fmt"
	"sort"
)

// Explanation is one row of the catalog. The fields are the
// customer-facing prose for one alert preset; Decorate returns a
// fresh *Explanation populated from the catalog row.
type Explanation struct {
	// Title is the one-line summary shown bold at the top of the
	// <details> panel. Mirrors whycopy.Render.Title — short,
	// declarative, no period.
	Title string
	// Hint is the single short next-action line shown immediately
	// under Title. Mirrors SecretHint's shape — one line.
	Hint string
	// Why is the human-readable cause (≤ 512 bytes; CLI tripwire
	// enforces). May be multi-line.
	Why string
	// Fix is the prescriptive remediation (1-3 lines, ≤ 512 bytes).
	Fix string
	// DocsURL is the runbook URL the <a href> in the panel links
	// to. Empty = no link rendered.
	DocsURL string
}

// ObservedRenderer, when non-nil for a row, returns the (why, fix)
// pair templated with the observed value at dashboard-render time.
// The renderer is called by Decorate when the caller supplies an
// observed value; nil = use the static Why/Fix verbatim. The renderer
// must not mutate the catalog, so it returns strings, not *Explanation.
type ObservedRenderer func(observed float64) (why, fix string)

// row is the catalog's internal row. It pairs the public fields
// with an optional Observed renderer.
type row struct {
	Explanation
	Observed ObservedRenderer
}

// catalog is the static explanation table. Order does not matter;
// lookup is map-based. Adding a new preset name → add a row here.
// Tripwire: TestEveryPresetHasPresetwhyEntry in
// cmd/gregale/lint_tripwires_test.go pins membership against the
// customer-facing catalog rows in the alert-preset seed migrations.
var catalog = map[string]row{
	// ─── Originally enabled (3) — surface their prose for parity ────
	"error_rate_2pct": {
		Explanation: Explanation{
			Title:   "Error rate exceeds 2%",
			Hint:    "your app is failing >2% of requests over the last 15 minutes",
			Why:     "the gateway has counted non-2xx responses (4xx + 5xx) for your app over a rolling 15-minute window; the percentage crossed the 2% threshold",
			Fix:     "• check `gregale logs <slug>` for the recent 5xx spike\n• if the failures are 5xx, the upstream service is the most common cause (DB, third-party API, cache)\n• if 4xx, a client integration broke — check the most common 4xx code in the gateway dashboard",
			DocsURL: "/docs/alerts/error-rate",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("the gateway counted non-2xx responses for your app over a rolling 15-minute window; the rate landed at %.2f%%, past the 2%% threshold", observed),
				fmt.Sprintf("• check `gregale logs <slug>` for the recent 5xx spike (%.2f%% is well past the threshold)\n• if the failures are 5xx, the upstream service is the most common cause (DB, third-party API, cache)\n• if 4xx, a client integration broke — check the most common 4xx code in the gateway dashboard", observed)
		},
	},
	"p95_latency_1s": {
		Explanation: Explanation{
			Title:   "P95 latency exceeds 1 second",
			Hint:    "your slowest 5% of requests are slower than 1 second over the last 15 minutes",
			Why:     "the gateway measured the 95th-percentile response time for your app over a rolling 15-minute window; the p95 latency crossed the 1000 ms threshold",
			Fix:     "• check the latency breakdown in the gateway dashboard — most apps have 1-2 slow paths\n• common culprits: cold-start on a parked instance, a downstream HTTP call without a timeout, a sync DB query on a hot path\n• if you can't trim the latency, raise the threshold via a custom rule (PR-D: per-preset override)",
			DocsURL: "/docs/alerts/latency",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("the gateway measured the 95th-percentile response time for your app over a rolling 15-minute window; the p95 latency landed at %.0f ms, past the 1000 ms threshold", observed),
				fmt.Sprintf("• check the latency breakdown in the gateway dashboard — your p95 is %.0f ms, well past the threshold\n• common culprits: cold-start on a parked instance, a downstream HTTP call without a timeout, a sync DB query on a hot path\n• if you can't trim the latency, raise the threshold via a custom rule (PR-D: per-preset override)", observed)
		},
	},
	"cold_start_10pct": {
		Explanation: Explanation{
			Title:   "Cold starts exceed 10% of traffic",
			Hint:    "more than 10% of your requests needed a cold boot in the last hour",
			Why:     "the gateway counted requests that needed a cold boot (no usable snapshot) versus total requests for your app over a rolling 1-hour window; the cold-start rate crossed the 10% threshold. A cold boot takes far longer than a snapshot wake",
			Fix:     "• if traffic is bursty by design (cron, batch), this is expected — consider warming with a low-frequency probe\n• if traffic is steady but under your plan's idle timeout, raise the timeout (api.IdleTimeoutSeconds in pkg/api/limits.go) — but you'll pay for the resident RAM\n• if traffic is steady AND under the timeout, your idle window is too aggressive",
			DocsURL: "/docs/alerts/cold-starts",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("the gateway counted requests that needed a cold boot (no usable snapshot) versus total requests for your app over a rolling 1-hour window; the cold-start rate landed at %.1f%%, past the 10%% threshold. A cold boot takes far longer than a snapshot wake", observed),
				fmt.Sprintf("• if traffic is bursty by design (cron, batch), this is expected — consider warming with a low-frequency probe\n• if traffic is steady but under your plan's idle timeout, raise the timeout (api.IdleTimeoutSeconds in pkg/api/limits.go) — but you'll pay for the resident RAM\n• if traffic is steady AND under the timeout, your idle window is too aggressive (you saw %.1f%% cold starts — that's a wake-vs-resident imbalance)", observed)
		},
	},
	// ─── Newly enabled signals (5, ADR-123 PR-B + PR-C commit 1) ────
	"api_down": {
		Explanation: Explanation{
			Title:   "API is down",
			Hint:    "the meterd probe could not reach your app over the last 5 minutes",
			Why:     "meterd runs a lightweight reachability probe (HEAD /healthz or a synthetic GET) against each live instance every 30 s; the probe recorded < 1.0 (i.e. unreachable) for at least one instance in the last 5 minutes",
			Fix:     "• check `gregale logs <slug>` for the boot or runtime errors\n• if the VM booted but /healthz is failing, see CodeAppHealthzUnauthorized / CodeAppStartupTimeout in the error-explanations catalog\n• if the VM never reached RUNNING, check the recent deploy (`gregale deploys status <id>`) — a failed deploy is the most common cause",
			DocsURL: "/docs/runbooks/FaasApiDown",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("meterd ran the reachability probe and recorded %.2f (below the 1.0 reachable threshold) for at least one instance in the last 5 minutes", observed),
				"• check `gregale logs <slug>` for the boot or runtime errors\n• if the VM booted but /healthz is failing, see CodeAppHealthzUnauthorized / CodeAppStartupTimeout in the error-explanations catalog\n• if the VM never reached RUNNING, check the recent deploy (`gregale deploys status <id>`) — a failed deploy is the most common cause"
		},
	},
	"spend_eur_20": {
		Explanation: Explanation{
			Title:   "Monthly spend exceeds $20",
			Hint:    "your account's month-to-date charges beyond its plan crossed the $20 threshold",
			Why:     "meterd sums this month's charges beyond your plan: compute overage (plan RAM + 8 MB per running second past the included GB-hours, §4.7, NOT sampled RSS), elected egress overage and object storage; the total crossed the $20 threshold",
			Fix:     "• if the spend is unexpected, check the instances panel — a runaway loop or ungraceful crash can keep waking instances\n• consider raising idle timeout to park instances faster\n• for predictable workloads, the Scale plan's GB-h pool is the cheapest path (3000 GB-h included)",
			DocsURL: "/docs/runbooks/FaasSpendEur20",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("meterd summed this month's compute, egress and object-storage charges beyond your plan; the total landed at $%.2f, past the $20 threshold", observed),
				fmt.Sprintf("• if the spend is unexpected ($%.2f is unusual for this app shape), check the instances panel — a runaway loop or ungraceful crash can keep waking instances\n• consider raising idle timeout to park instances faster\n• for predictable workloads, the Scale plan's GB-h pool is the cheapest path (3000 GB-h included)", observed)
		},
	},
	"deploy_failed": {
		Explanation: Explanation{
			Title:   "Recent deployment failed",
			Hint:    "at least one deployment to this app failed in the last hour",
			Why:     "apid stamps apid_deployment_failed_total{service=\"deploy\"} every time a deployment reaches the failed terminal state; the counter went non-zero over the rolling 1-hour window. The most common causes are build failures (CodeStageImageBuildTimeout, CodeStageImageBuildOOM, CodeDepInstallFailed) and runtime failures during the readiness probe",
			Fix:     "• check the latest deployment: `gregale deploys status <id>` shows the failing stage + error code\n• if it's a build failure, the error-explanations catalog entry for that Code… has the remediation\n• if it's a readiness failure, the boot log is in `gregale logs <slug>`",
			DocsURL: "/docs/runbooks/FaasDeployFailed",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("apid stamped apid_deployment_failed_total and the counter landed at %.0f failed deploys in the rolling 1-hour window", observed),
				"• check the latest deployment: `gregale deploys status <id>` shows the failing stage + error code\n• if it's a build failure, the error-explanations catalog entry for that Code… has the remediation\n• if it's a readiness failure, the boot log is in `gregale logs <slug>`"
		},
	},
	"boot_failing": {
		Explanation: Explanation{
			Title:   "App is failing to start",
			Hint:    "the app failed to boot 3 or more times in the last 15 minutes",
			Why:     "every wake that cannot start an instance records a failed boot with its reason; the app recorded at least 3 within the rolling 15-minute window. An app that crashes on start can still answer some requests between attempts, so availability alerts may stay quiet",
			Fix:     "• check `gregale logs <slug>` for the crash at startup (missing secret, bad config, failed migration)\n• if the last deploy introduced it, roll back with `gregale rollback <slug>`\n• an app killed for memory while starting also fails to boot; if `oom_kills` fires too, raise the app's RAM",
			DocsURL: "/docs/alerts#boot-and-job-failures",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("every wake that cannot start an instance records a failed boot with its reason; the app recorded %.0f within the rolling 15-minute window, at or past the threshold of 3", observed),
				"• check `gregale logs <slug>` for the crash at startup (missing secret, bad config, failed migration)\n• if the last deploy introduced it, roll back with `gregale rollback <slug>`\n• an app killed for memory while starting also fails to boot; if `oom_kills` fires too, raise the app's RAM"
		},
	},
	"cron_missed": {
		Explanation: Explanation{
			Title:   "A cron stopped succeeding",
			Hint:    "a cron of this app has not succeeded for 3 or more of its scheduled times",
			Why:     "each scheduled time of an enabled cron should end in a successful run; one cron of this app reached 3 or more scheduled times since its last success. Its runs may be failing, or not starting at all: Gregale pauses a cron whose runs keep failing, and holds crons while the app has no live deployment",
			Fix:     "• `gregale cron status` shows whether the cron is paused and why\n• `gregale cron runs <cron-id>` lists its recent runs and their errors\n• a cron paused after failing runs resumes when you update it or deploy",
			DocsURL: "/docs/alerts#missed-cron-runs",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("each scheduled time of an enabled cron should end in a successful run; one cron of this app has gone %.0f scheduled times without one, at or past the threshold of 3. Its runs may be failing, or not starting at all", observed),
				"• `gregale cron status` shows whether the cron is paused and why\n• `gregale cron runs <cron-id>` lists its recent runs and their errors\n• a cron paused after failing runs resumes when you update it or deploy"
		},
	},
	"job_failures": {
		Explanation: Explanation{
			Title:   "Job runs are failing",
			Hint:    "a job run in this account finished failed or dead-lettered in the last hour",
			Why:     "each job run records its final status; at least one run of a job in this account finished failed or dead-lettered within the rolling 1-hour window. The alert counts every job in the account, not only jobs related to this app",
			Fix:     "• `gregale job runs <job>` lists recent runs and their status\n• `gregale job logs <job> <run> <task>` shows why a task failed\n• retry a run with `gregale job retry <job> <run> <task>` once the cause is fixed",
			DocsURL: "/docs/alerts#boot-and-job-failures",
		},
		Observed: func(observed float64) (why, fix string) {
			runs := "job runs"
			if observed == 1 {
				runs = "job run"
			}
			return fmt.Sprintf("each job run records its final status; %.0f %s in this account finished failed or dead-lettered within the rolling 1-hour window", observed, runs),
				"• `gregale job runs <job>` lists recent runs and their status\n• `gregale job logs <job> <run> <task>` shows why a task failed\n• retry a run with `gregale job retry <job> <run> <task>` once the cause is fixed"
		},
	},
	"cache_reset": {
		Explanation: Explanation{
			Title:   "Cache restarted empty",
			Hint:    "the cache came back without its data in the last hour",
			Why:     "the gateway samples the cache's server id while apps use it; the id changed on the same deployment within the rolling 1-hour window, so the cache started fresh instead of resuming from its snapshot and every key was lost. A resize or update starts a new deployment and does not count",
			Fix:     "• treat the cache as disposable: apps must rebuild keys on a miss\n• `gregale redis get <name>` shows uptime and memory; a cache that keeps resetting near its memory limit may be killed for memory, so raise `--memory` with `gregale redis resize`",
			DocsURL: "/docs/redis#usage-and-alerts",
		},
		Observed: func(observed float64) (why, fix string) {
			times := "times"
			if observed == 1 {
				times = "time"
			}
			return fmt.Sprintf("the gateway samples the cache's server id while apps use it; it changed %.0f %s on the same deployment within the rolling 1-hour window, so the cache started empty", observed, times),
				"• treat the cache as disposable: apps must rebuild keys on a miss\n• `gregale redis get <name>` shows uptime and memory; a cache that keeps resetting near its memory limit may be killed for memory, so raise `--memory` with `gregale redis resize`"
		},
	},
	"cache_memory_high": {
		Explanation: Explanation{
			Title:   "Cache memory nearly full",
			Hint:    "the cache used 90% or more of its memory in the last 15 minutes",
			Why:     "the gateway samples the cache's memory while apps use it; a sample within the rolling 15-minute window reached 90% of maxmemory. Past the limit the cache evicts keys under its eviction policy, or refuses writes under noeviction",
			Fix:     "• `gregale redis get <name>` shows memory used, keys and evictions\n• give keys a TTL so old ones expire\n• raise the limit with `gregale redis resize <name> --memory <MB>`",
			DocsURL: "/docs/redis#usage-and-alerts",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("the gateway samples the cache's memory while apps use it; the highest sample within the rolling 15-minute window was %.1f%% of maxmemory, at or past the threshold of 90%%", observed),
				"• `gregale redis get <name>` shows memory used, keys and evictions\n• give keys a TTL so old ones expire\n• raise the limit with `gregale redis resize <name> --memory <MB>`"
		},
	},
	"mcp_error_spike": {
		Explanation: Explanation{
			Title:   "MCP server error spike",
			Hint:    "more than 5% of the MCP server's calls failed over the last 15 minutes",
			Why:     "vmmd counts every MCP call the server handles by outcome; JSON-RPC, tool, authorization, internal and timeout errors made up more than 5% of calls in the rolling 15-minute window, with at least 20 calls, for 10 minutes in a row",
			Fix:     "• `gregale mcp server insights --app <slug>` shows calls and failures per tool\n• `gregale mcp server uptime --app <slug>` shows availability and latency your customers saw\n• `gregale logs <slug>` shows the errors; roll back with `gregale rollback <slug>` if a release caused them",
			DocsURL: "/docs/api-monetization#server-status",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("vmmd counts every MCP call the server handles by outcome; %.1f%% of calls in the rolling 15-minute window failed, above the 5%% threshold for 10 minutes in a row", observed),
				"• `gregale mcp server insights --app <slug>` shows calls and failures per tool\n• `gregale mcp server uptime --app <slug>` shows availability and latency your customers saw\n• `gregale logs <slug>` shows the errors; roll back with `gregale rollback <slug>` if a release caused them"
		},
	},
	"cert_expiring_14d": {
		Explanation: Explanation{
			Title:   "TLS certificate expires within 14 days",
			Hint:    "your custom-domain certificate will expire in less than 14 days",
			Why:     "apid inspects the certificate on every custom-domain renewal scan; the notAfter timestamp is less than 14 days (1209600 seconds) away. Renewals normally run automatically via the cert engine (ADR-099) — this alert fires when auto-renew failed for 7+ days",
			Fix:     "• check the certificate: `gregale domain status <hostname>` shows its Ready, Verified and CertificateReady conditions\n• if the ACME challenge is failing, the most common cause is a CAA record blocking issuance or a DNS propagation delay\n• if renewal is genuinely blocked, `gregale domain doctor <hostname>` names the failing check; fix it and run `gregale domain verify <hostname> --wait`",
			DocsURL: "/docs/runbooks/FaasTLSCertExpiryPage",
		},
		Observed: func(observed float64) (why, fix string) {
			days := observed / 86400
			return fmt.Sprintf("apid inspected the certificate and the notAfter timestamp is %.0f seconds (%.1f days) away, under the 14-day threshold", observed, days),
				fmt.Sprintf("• check the certificate: `gregale domain status <hostname>` shows its Ready, Verified and CertificateReady conditions (cert has %.1f days left)\n• if the ACME challenge is failing, the most common cause is a CAA record blocking issuance or a DNS propagation delay\n• if renewal is genuinely blocked, `gregale domain doctor <hostname>` names the failing check; fix it and run `gregale domain verify <hostname> --wait`", days)
		},
	},
	"queue_backlog_growing": {
		Explanation: Explanation{
			Title:   "Gateway wake queue is backlogged",
			Hint:    "the gateway wake queue depth exceeded 50 for this app over the last 15 minutes",
			Why:     "gatewayd-internal stamps gateway_queue_depth{app=...} every time it accepts a wake request before a live instance is available; the depth stayed above 50 for at least 3 consecutive scrapes (15-minute window at 30 s scrape interval). Note: this metric does NOT carry an account_id label, so it does NOT contribute to the FaasAlertPresetAnyFiringAccount correlation rollup — operators see it under the queue_backlog_growing family only",
			Fix:     "• if the queue is rising steadily, your max_concurrency(plan) is the ceiling — each pending wake blocks until an instance frees up\n• if traffic is bursty, the wake queue caps at 512/30 s — requests beyond that get 503\n• consider lowering the idle timeout to free instances faster (trade-off: more cold starts)",
			DocsURL: "/docs/runbooks/FaasGatewayQueueBacklogGrowing",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("gatewayd-internal stamped gateway_queue_depth and the depth landed at %.0f, past the 50 threshold (and stayed there for at least 3 consecutive scrapes)", observed),
				fmt.Sprintf("• if the queue is rising steadily (you saw %.0f pending wakes), your max_concurrency(plan) is the ceiling — each pending wake blocks until an instance frees up\n• if traffic is bursty, the wake queue caps at 512/30 s — requests beyond that get 503\n• consider lowering the idle timeout to free instances faster (trade-off: more cold starts)", observed)
		},
	},
	"slo_burn_rate": {
		Explanation: Explanation{
			Title:   "SLO burn rate is high",
			Hint:    "your app is consuming its API-availability error budget too quickly",
			Why:     "the app's non-2xx request rate exceeded the ADR-082 99.5% availability error budget at both Google SRE alert windows: 14.4x over 1 hour and 6x over 6 hours",
			Fix:     "• check `gregale logs <slug>` and the error-rate breakdown for the failing status codes\n• correlate the start time with the latest deployment or dependency incident\n• roll back the deployment if the errors began immediately after release",
			DocsURL: "/docs/runbooks/FaasSLOBurnRateHigh",
		},
		Observed: func(observed float64) (why, fix string) {
			return fmt.Sprintf("the effective API-availability burn rate landed at %.1fx; both the 1-hour and 6-hour Google SRE windows are over budget", observed),
				"• check `gregale logs <slug>` and the error-rate breakdown for the failing status codes\n• correlate the start time with the latest deployment or dependency incident\n• roll back the deployment if the errors began immediately after release"
		},
	},
	"login_target_pressure": {
		Explanation: Explanation{
			Title:   "Repeated login target failures",
			Hint:    "several login targets crossed the configured failure threshold",
			Why:     "the gateway observed repeated selected login failures for app-supplied opaque target digests during the alert window. Target counters use bounded shards, so collisions can create false signals. No account identifier or digest enters this alert",
			Fix:     "• inspect the app's pre-auth observations for this window\n• compare the alert with your login logs before changing the route policy\n• keep account-level lockout decisions in your application",
			DocsURL: "/docs/security#optional-pre-auth-source-limit",
		},
	},
	"pre_auth_pressure": {
		Explanation: Explanation{
			Title:   "Pre-auth source limit pressure",
			Hint:    "many requests exceeded the per-source pre-auth limit",
			Why:     "the pre-auth source limit blocked, or in observe mode would have blocked, more requests than the threshold during the alert window. A burst from few sources usually means credential stuffing or scraping; steady traffic from a shared address (an office NAT or a server-side caller) can also trip it",
			Fix:     "• inspect the app's pre-auth observations for this window\n• if the traffic is legitimate, raise --pre-auth-rps or --pre-auth-burst before enforcing\n• if it is abusive and the guard is still observing, switch to enforce with `gregale app <slug> --pre-auth enforce`",
			DocsURL: "/docs/security#optional-pre-auth-source-limit",
		},
	},
	"edge_validation_failures": {
		Explanation: Explanation{
			Title:   "Edge validation failures",
			Hint:    "many requests failed a kind=validate edge rule",
			Why:     "kind=validate rules recorded more schema mismatches than the threshold during the alert window, in any validate mode. A sudden rise usually means a client release sending a new shape or someone probing the API; a constant level often means a schema that is stricter than the real contract",
			Fix:     "• check which rule and field fail in the gateway_validate_failures_total metric or the edge_rule.validate_failed audit events\n• compare with recent client releases before tightening or relaxing the schema\n• rules in observe or warn mode still pass the traffic through; switch to block only once the failures are understood",
			DocsURL: "/docs/alerts",
		},
	},
	"edge_rejection_pressure": {
		Explanation: Explanation{
			Title:   "Edge rejection pressure",
			Hint:    "edge rules rejected many requests before they reached the app",
			Why:     "JWT, IP, geo, ingress allowlist, body-limit, or throttle edge gates rejected more requests than the threshold during the alert window. A sudden rise usually means scanning, credential guessing, or a client that lost its credentials; a constant level often means a rule that is stricter than intended",
			Fix:     "• see which gate rejects the traffic with `gregale edge-rules summary --app <slug>` or the Edge protection panel\n• use `gregale edge-rules trace` on a sample request to see which rule rejects it\n• tighten the source with a throttle or ip rule if the traffic is abusive, or relax the rule if it rejects legitimate clients\n• for a flood from too many sources, `gregale edge-rules attack-mode on --app <slug>` challenges every visitor for an hour",
			DocsURL: "/docs/alerts",
		},
	},
	"edge_waf_detections": {
		Explanation: Explanation{
			Title:   "Edge WAF detections",
			Hint:    "kind=waf rules detected likely attacks",
			Why:     "the OWASP Core Rule Set scored more requests at or above a kind=waf rule's anomaly threshold than the alert threshold during the alert window. Detections in request bodies and under observe or warn rules reached the app; block rules answered header and URL detections with 403. A burst usually means a scanner or an injection attempt; a constant level from normal clients usually means a false positive",
			Fix:     "• see detections by category and the top CRS rule IDs with `gregale edge-rules summary --app <slug>` or the Edge protection panel\n• if one rule fires on legitimate traffic, add its ID to the rule's exclude_rule_ids with `gregale edge-rules update <id> --kind waf --waf-exclude-rules <ids>`\n• once detections are understood, switch a rule to --waf-mode block to stop header and URL attacks, and use a throttle or ip edge rule for abusive sources",
			DocsURL: "/docs/alerts",
		},
	},
	"login_target_signal_health": {
		Explanation: Explanation{
			Title:   "Login target signal coverage is low",
			Hint:    "selected login failures are missing a usable target digest",
			Why:     "on at least one observed login route with 20 or more selected failures in the alert window, the missing-or-invalid target digest percentage crossed the configured threshold. The alert reports only an aggregate percentage",
			Fix:     "• inspect the missing and invalid digest counts in pre-auth protection\n• ensure every selected failed response sets the reserved header exactly once, including for unknown accounts\n• use the same normalization and HMAC key across application replicas",
			DocsURL: "/docs/security#optional-pre-auth-source-limit",
		},
	},
}

// Decorate copies the catalog row for name into a fresh *Explanation.
// When observed is non-zero and the catalog row has an Observed
// renderer, the Why/Fix fields are templated with the observed value;
// otherwise the static Why/Fix is used verbatim. Returns nil when
// name has no catalog row — the dashboard template uses `with` to
// skip the panel cleanly when the function returns nil.
//
// Decorate is the single entry point; the catalog is the single
// source of truth for customer-facing prose. A future preset name
// added to migrations/00418_alert_presets_seed.sql without a row
// here is caught by TestEveryPresetHasPresetwhyEntry in
// cmd/gregale/lint_tripwires_test.go.
func Decorate(name string, observed float64) *Explanation {
	row, ok := catalog[name]
	if !ok {
		return nil
	}
	out := &Explanation{
		Title:   row.Title,
		Hint:    row.Hint,
		Why:     row.Why,
		Fix:     row.Fix,
		DocsURL: row.DocsURL,
	}
	if observed != 0 && row.Observed != nil {
		why, fix := row.Observed(observed)
		if why != "" {
			out.Why = why
		}
		if fix != "" {
			out.Fix = fix
		}
	}
	return out
}

// Codes returns the sorted list of preset names that have a catalog
// row. Used by TestEveryPresetHasPresetwhyEntry to assert 1:1
// membership with the catalog seed in
// the alert-preset seed migrations.
func Codes() []string {
	out := make([]string, 0, len(catalog))
	for name := range catalog {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Lookup returns the catalog row for name (used by tests). Returns
// (Explanation{}, false) when the name has no row.
func Lookup(name string) (Explanation, bool) {
	r, ok := catalog[name]
	return r.Explanation, ok
}

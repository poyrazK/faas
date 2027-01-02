package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofrs/flock"
	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/simpleapp"
	"github.com/onebox-faas/faas/pkg/statefuldenylist"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// Subcommand names — lifted to constants so goconst stops flagging the
// repeated "list"/"add"/"rm" string literals in the dispatch tables below.
const (
	subList    = "list"
	subAdd     = "add"
	subUpdate  = "update"
	subRm      = "rm"
	subRestore = "restore"
	subRuns    = "runs"
	// subRotate is reused across every resource's `… rotate …`
	// subcommand literal (host-age, keys, pki, secrets, sign-keys,
	// node-key, etc.) so goconst stops flagging the repeated
	// "rotate" string in the cli_meta.go manifest + the dispatch
	// switches in commands2/3.go. Per-resource dispatch sites that
	// want stronger typing keep their own name-spaced const
	// (subHostAgeRotate / subPKIRotate / etc.).
	subRotate  = "rotate"
	subSummary = "summary"
	// subLogsTail is the inner-subcommand name for `gregale logs
	// tail <slug>` (issue #315 / tier-2 DX). Lifted from the
	// inline literal at commands2.go:1719 + main.go:252 so goconst
	// stops flagging the three occurrences (two source +
	// PrintUsage doc line).
	subLogsTail = "tail"
	subInfo     = "info"
	subGet      = "get"
	subCreate   = "create"
	subExec     = "exec"
	// Issue #961 / Mega-A PR-3: domains surface verbs. Lifted from
	// inline literals so goconst stops flagging the "verify" /
	// "show" / "set-default" strings in cli_meta.go + the dispatch
	// switch in commands2.go:cmdDomains.
	subDomainsSetDefault = "set-default"
	subDomainsVerify     = "verify"
	subDomainsShow       = "show"
	subDomainsStatus     = "status"
	subDomainsDoctor     = "doctor"
	subDomainsHost       = "host"

	statusPending  = "pending"
	statusVerified = "verified"

	// doctor check status tokens (ADR-120). Mirrors the stable
	// `name` enum on pkg/api.DomainDoctorCheck so the CLI's
	// filter / branch logic doesn't inline raw literals (goconst).
	doctorCheckOK   = "ok"
	doctorCheckFail = "fail"
	doctorCheckPend = "pending"
	doctorCheckNA   = "na"

	// service names reused across cmdConnect + the usage hint
	// (commands2.go) so goconst stops flagging them.
	svcGithub = "github"
	// svcRepo is the new Mega-B PR-1 `connect repo` subcommand
	// selector. Lives alongside svcGithub so the dispatcher's
	// error message can list both options, and so goconst stops
	// flagging the "repo" string at the dispatch + the new
	// commands_connect_repo.go handler.
	svcRepo = "repo"

	// defaultTemplateHandler is the `handler.handler` value the
	// function-* templates force into `--handler` (the wire field
	// carries the customer's tarball stem, not the in-VM filename;
	// imaged's function-layer manifest rewrites it to /app/node*.js
	// or /app/handler.py at deploy time). Reused across node22,
	// node24, python312, python313 so goconst doesn't trip.
	defaultTemplateHandler = "handler.handler"

	// appSlugFallback is the placeholder slug sanitizeSlugForURL
	// returns when the input is entirely garbage (all stripped).
	// Lifted out of the literal so goconst stops flagging the
	// repeated "app" string across cmd/gregale (main.go dispatch,
	// subcommand FlagSet names, fallback slug).
	appSlugFallback = "app"

	// Lifted out so goconst stops flagging the repeated "status"
	// string across the run() dispatch (main.go), account
	// subcommand dispatch (commands4.go), the FlagSet name
	// (commands5.go), and the SSE stream-decoder struct tag.
	statusLiteral = "status"

	// Lifted out so goconst stops flagging the repeated "live"
	// string across the SSE decoder, the recovery poll, and the
	// terminalExitForDeployment branch.
	statusLive = "live"

	// Build status enum values from /v1/builds/{id} (DEPLOY-PROV-6
	// / ADR-089, issue #741). 4-state enum per schema.sql CHECK
	// constraint — matches BuildStatus constants in pkg/state.
	// Lifted out so the SSE polling fallback in streamDeployLogs +
	// terminalExitForBuild don't trip goconst when the same
	// string appears 3+ times across the file.
	buildStatusSucceeded = "succeeded"
	buildStatusFailed    = "failed"
	buildStatusCancelled = "cancelled"

	// Deployment status enum value (DEPLOY-PROV-6 sibling).
	// Lifted out so the SSE decoder branch + pollDeploymentFinal
	// + terminalExitForDeployment don't trip goconst once
	// buildStatusFailed exists — goconst cross-file matching is
	// by literal value, so we need two name-spaced constants even
	// though they're the same string semantically. (The build
	// status enum is a different 4-state set with `succeeded`/`failed`
	// vs deployment's `live`/`failed`.)
	deploymentStatusFailed     = "failed"
	deploymentStatusCancelled  = "cancelled"
	deploymentStatusSuperseded = "superseded"
	// deploymentStatusBuilt ends a build-only deployment: a Compose base image
	// other services build from, which nothing runs (ADR-20261209221722).
	deploymentStatusBuilt = "built"

	// streamEventError is the SSE event name emitted by the build
	// log stream when the upstream closes (5xx mid-stream, network
	// reset, etc.). Mirrors the `event:` field of the build-log
	// endpoint; see pkg/api streaming bridge for the producer.
	streamEventError = "error"

	// cmdNames reused across the run() dispatch table (main.go) so
	// goconst stops flagging the repeated "apps" / "status" / etc.
	// literals. Tests intentionally keep the literal form.
	dispatchApps = "apps"

	// Plural deployments list (mirrors dispatchApps shape). User runs
	// `gregale deployments` to list; pagination flags live on the handler.
	dispatchDeployments = "deployments"

	// Managed PostgreSQL is a customer-facing resource backed by the
	// provider-neutral API. Keep the noun in one place so the dispatcher,
	// completion metadata, and tests cannot drift.
	dispatchPostgres = "postgres"

	// Singular deployment-get. Lifted so the dispatch literal stays
	// constant-named (goconst); the constant does NOT route through
	// appSlugFallback — the dispatch table places it before the
	// "app" case so `gregale deployment <id>` is never read as an app slug.
	dispatchDeployment = "deployment"

	// Read-only operator verb (issue #952). Routes to cmdInspect
	// (commands_inspect.go), which owns the verb-level FlagSet +
	// slug validation and dispatches to the per-leaf file
	// (commands_inspect_upstreams.go for v1).
	dispatchInspect = "inspect"

	// Read-only post-stream drill-down verb (ADR-117 companion).
	// Distinct from dispatchDeployment (which is the singular GET
	// with --show-scan / --show-secret-scan drill-downs and
	// set-min-instances) and dispatchDeployments (which is the
	// paginated list). `deploys` is the noun-form cluster — today
	// it has two subcommands, `show <id>` and `status <id>`, which
	// read the closed 6-stage state column via GET
	// /v1/deployments/{id}/stages (and, for status, GET
	// /v1/deployments/{id} for the footer timestamp).
	dispatchDeploys = "deploys"

	// Error-explanations cluster (spec §6.4 amendment 1):
	// customer preflight that scans the local cwd for the 8
	// source-side failure modes the cluster's runtime detectors
	// catch post-deploy (commit 7-13). No auth required. Routes
	// to commands_doctor.go::cmdDoctor.
	dispatchDoctor = "doctor"
)

// cmdApp implements `gregale app <slug>` (GET /v1/apps/{slug}), `gregale app <slug>
// --ram N`, and `gregale apps -q <slug>` (DELETE) — UX §2.4.
//
// `--min N` (Pro/Scale only) sets the per-app cold-wake floor
// (ux_spec §6.5): N instances stay RUNNING regardless of idle
// timeout. 0 = scale to zero (default).
//
// `--warm-snapshot` / `--no-warm-snapshot` (issue #470 / PR C / ADR-074)
// opt the app into the warm tier: Park captures a warm-row snapshot
// alongside the init row, and the wake path prefers warm → init
// → cold-boot. `--warm-snapshot-min-requests N` and
// `--warm-snapshot-min-ms N` override the per-app gate thresholds
// (PR #525 defaults: 5 / 2000). The plan gate is still enforced at
// the API — Free/Hobby PATCHes return 403 even if the flag is set.
//
// UpdateAppRequest uses *int pointers on the wire so callers can distinguish
// "unset" from "explicit zero." We use fs.Visit to detect which flags the
// user actually passed — comparing flag values to sentinels (0 / -1) would
// silently drop valid inputs like `--ram 0` or `--idle -1`.
func cmdApp(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale app <slug> [--env SLUG] [--visibility public|internal] [--size micro|small|medium|large|xlarge] [--ram N] [--cpu-millicores 250|500|1000] [--max-concurrency N] [--spare-instances N] [--concurrency-overflow queue|drop] [--max-queue-depth N] [--max-queue-wait DURATION|--max-queue-wait-ms N] [--wake-max-queue-depth N] [--wake-max-queue-wait-seconds N] [--idle SEC] [--request-timeout SEC] [--function-concurrency N] [--revision-pin-ttl DURATION] [--old-tab-protection[=true|false]] [--migration-check warn|block] [--api-change-check warn|block] [--min N] [--warm-pool-size N] [--autoscale-target-rps N] [--autoscale-target-cpu-pct N] [--warm-snapshot] [--no-warm-snapshot] [--warm-snapshot-min-requests N] [--warm-snapshot-min-ms N] [--concurrency] [--require-authn] [--no-require-authn] [--maintenance] [--no-maintenance] [--streaming-enabled] [--no-streaming-enabled] [--websocket-enabled] [--no-websocket] [--route-metrics] [--no-route-metrics] [--consumer-auth-mode optional|required] [--platform-tenant-required|--no-platform-tenant-required] [--head-wakes[=true|false]] [--crawler-policy wake|cached|block] [--release-policy safe|fast|immediate] [--release-probe-paths PATH,PATH] [--pre-auth off|observe|enforce] [--pre-auth-rps N] [--pre-auth-burst N] [--health-path PATH] [--health-path-wakes] [--no-health-path-wakes] [--public-auth open|bearer|basic|ip_allowlist|internal_only] [--ip-allowlist CIDR (repeatable)] [--basic-user USER --basic-pass PASS] [--app-protocol http1|http2|grpc]", "apps")
		return 1
	}
	slug := args[0]
	fs := newFlagSet("app", flag.ContinueOnError)
	environment := fs.String("environment", "", "read or edit this project environment's workload settings")
	workloadRevision := int64(-1)
	visibility := fs.String("visibility", "", "set public edge exposure: public|internal (Pro/Scale only for internal)")
	ram := fs.Int("ram", 0, "update RAM (MB)")
	cpuMillicores := fs.Int("cpu-millicores", 0, "cap CPU at 250 or 500 millicores; 1000 leaves it uncapped")
	profile := new(string)
	resourceSizeFlag(fs, profile, "update named resource size: micro|small|medium|large|xlarge")
	conc := fs.Int("max-concurrency", 0, "update the maximum instances (replicas) the app scales to")
	concurrencyOverflow := fs.String("concurrency-overflow", "", "saturated concurrency behavior: queue|drop")
	maxQueueDepth := fs.Int("max-queue-depth", 0, "maximum queued requests at warm saturation (0 = plan default)")
	maxQueueWait := fs.Duration("max-queue-wait", 0, "maximum warm-saturation wait as a duration, for example 750ms or 2s (0 = plan default)")
	maxQueueWaitMS := fs.Int("max-queue-wait-ms", 0, "maximum queued concurrency wait in milliseconds (0 = plan default)")
	wakeMaxQueueDepth := fs.Int("wake-max-queue-depth", 0, "per-app cold-wake waiter cap (0 = plan default)")
	wakeMaxQueueWaitSeconds := fs.Int("wake-max-queue-wait-seconds", 0, "per-app cold-wake wait budget in seconds (0 = plan default, max 60)")
	// ADR-20261022203523 dark launch: a hidden flag. It parses, but stays
	// out of help, completions, man pages and the generated reference until
	// FAAS_PER_INSTANCE_CONCURRENCY_ACCOUNTS admits every account; apid
	// answers an unlisted account as for an unknown field.
	perInstanceConcurrency := fs.Int("per-instance-concurrency", 0, "requests one instance serves at once; the next request scales out (0 = the platform default)")
	spareInstances := fs.Int("spare-instances", 0, "ready instances to keep above current demand while the app is serving; billed as running (Pro and Scale)")
	idle := fs.Int("idle", 0, "update idle timeout (seconds)")
	revisionPinTTL := fs.Duration("revision-pin-ttl", 0, "revision pin lifetime (0 disables; whole seconds, maximum 168h)")
	migrationCheck := fs.String("migration-check", "", "preview: what a deploy does about SQL migrations that break the serving release: warn or block")
	apiChangeCheck := fs.String("api-change-check", "", "preview: what a deploy does about API changes that break clients: warn or block")
	oldTabProtection := fs.Bool("old-tab-protection", false, "preview: browser tabs opened before a deploy keep loading their release's files for 24h, or --revision-pin-ttl")
	requestTimeout := fs.Int("request-timeout", 0, "per-app request timeout in seconds (0 = plan default, max 30)")
	functionConcurrency := fs.Int("function-concurrency", 0, "requests one Node/Python function worker serves at once (0 = one; applies from the next deploy)")
	// --min sets the per-app cold-wake floor (ux_spec §6.5).
	// Pro/Scale only — the API rejects Hobby/Free with 403
	// plan_min_instances_not_allowed, which surfaces here as a
	// "Could not update app" error with the API's problem code.
	min := fs.Int("min", 0, "min instances kept warm (Pro/Scale only; 0 = scale to zero)")
	// Issue #169 / #172: per-app reactive scale-up trigger targets.
	// --autoscale-target-rps sets the per-instance RPS target
	// (Hobby/Pro/Scale; Free rejects with 403). --autoscale-target-cpu-pct
	// sets the per-instance CPU% target in [1,100] (Pro/Scale only).
	// Both use Visit-flag detection so the explicit "0 = disable" form
	// round-trips correctly (a sentinel compare would swallow a valid
	// --autoscale-target-rps=0).
	rps := fs.Int("autoscale-target-rps", 0, "per-instance RPS target for reactive scale-up (Hobby+/0 = disable)")
	cpu := fs.Int("autoscale-target-cpu-pct", 0, "per-instance CPU%% target for reactive scale-up (Pro+ only; 1-100; 0 = disable)")
	// Issue #470 / PR C / ADR-074: warm-snapshot opt-in flags. The
	// pair is mutually exclusive — passing both is a usage error
	// rather than a silent last-one-wins. Visit-flag detection lets
	// the user distinguish "unset" (no patch) from explicit true/false.
	warm := fs.Bool("warm-snapshot", false, "enable warm-snapshot tier (Pro/Scale only)")
	noWarm := fs.Bool("no-warm-snapshot", false, "disable warm-snapshot tier (4th audit kind: app.warm_snapshot_disabled)")
	warmMinReq := fs.Int("warm-snapshot-min-requests", 0, "warm-snapshot min-request gate (1..100; 0 = use server default)")
	warmMinMs := fs.Int("warm-snapshot-min-ms", 0, "warm-snapshot min-ms-since-ready gate (100..60000; 0 = use server default)")
	warmPool := fs.Int("warm-pool-size", 0, "paused warm-pool size (Hobby+; 0 = disable)")
	// Issue #559: --concurrency is a read-only fast path. When set
	// (with no other flags), the CLI prints just the plan's
	// per-VM concurrency bound instead of the full app info block.
	// Skips the UpdateAppRequest branch — purely informational, no
	// PATCH. This is the CLI surface the issue requested
	// (`faas apps info --concurrency`); we wire it as a flag on the
	// existing `gregale app <slug>` command so a customer doesn't
	// need a second command tree for a one-line query.
	concurrencyOnly := fs.Bool("concurrency", false, "print only the per-VM concurrency bound for the app's plan")
	// Issue #475: per-app eviction tier. The CLI uses a single
	// string flag rather than the warm-snapshot's boolean pair
	// because the closed enum has only two values
	// ('best_effort' | 'reserved'); a --eviction-priority=reserved
	// flip-down to 'best_effort' is just `...=best_effort` with no
	// separate opt-out flag. The plan gate (Free + reserved = 402)
	// and the per-account cap (Hobby 1, Pro 2, Scale 4) are
	// enforced server-side.
	evictPriority := fs.String("eviction-priority", "", "per-app eviction tier: 'best_effort' (default) or 'reserved' (Free rejected; Hobby 1, Pro 2, Scale 4 apps per account)")
	// Issue #560: per-deployment token gate. The flag pair is
	// mutually exclusive — passing both is a usage error rather than
	// a silent last-one-wins. Visit-flag detection lets the user
	// distinguish "unset" (no patch) from explicit true/false, so
	// `gregale app <slug>` with neither flag still falls through to
	// the info-block print path. Pro/Scale only — the API rejects
	// Free/Hobby with 403 plan_require_authn_not_allowed, which
	// surfaces here as a "Could not update app" error with the API's
	// problem code.
	requireAuthn := fs.Bool("require-authn", false, "require Authorization: Bearer <token> on every request (Pro/Scale only)")
	noRequireAuthn := fs.Bool("no-require-authn", false, "drop the token requirement; a bearer-protected public URL opens, an IP allowlist, basic auth or internal_only setting stays")
	// Published app policy controls (issue #2723). Positive/negative flag
	// pairs preserve PATCH tri-state semantics: an omitted pair leaves the
	// stored setting untouched, while either member sends one explicit bool.
	maintenance := fs.Bool("maintenance", false, "return 503 for every request to this app")
	noMaintenance := fs.Bool("no-maintenance", false, "resume normal request handling for this app")
	streamingEnabled := fs.Bool("streaming-enabled", false, "enable streamed responses (plan gates remain server-side)")
	noStreamingEnabled := fs.Bool("no-streaming-enabled", false, "use buffered responses")
	websocketEnabled := fs.Bool("websocket-enabled", false, "allow WebSocket upgrade forwarding (plan gates remain server-side)")
	noWebsocket := fs.Bool("no-websocket", false, "reject WebSocket upgrade requests")
	routeMetrics := fs.Bool("route-metrics", false, "enable per-route gateway metrics (plan gates remain server-side)")
	noRouteMetrics := fs.Bool("no-route-metrics", false, "disable per-route gateway metrics")
	consumerAuthMode := fs.String("consumer-auth-mode", "", "end-customer API-key policy: optional|required")
	platformTenantRequired := fs.Bool("platform-tenant-required", false, "require verified platform tenant identity on app traffic")
	noPlatformTenantRequired := fs.Bool("no-platform-tenant-required", false, "allow app traffic without platform tenant identity")
	// Only-allow-declared-routes is a plan-agnostic pre-wake gate. The
	// positive/negative pair mirrors require-authn: explicit false is useful
	// when temporarily rolling back a contract without deleting the document.
	onlyDeclaredRoutes := fs.Bool("only-declared-routes", false, "reject paths not declared by the OpenAPI document (or explicit route list) before wake")
	noOnlyDeclaredRoutes := fs.Bool("no-only-declared-routes", false, "disable the declared-route pre-wake gate")
	headWakes := fs.Bool("head-wakes", false, "wake a parked app for HEAD / instead of using the cached edge answer")
	portsFlag := fs.String("ports", "", "TCP/UDP listeners: comma-separated [NAME=]tcp|udp:PORT[:internal], or none to clear")
	crawlerPolicy := fs.String("crawler-policy", "", "known monitor/crawler policy: wake|cached|block")
	preAuthMode := fs.String("pre-auth", "", "pre-auth source limit mode: off|observe|enforce")
	preAuthRPS := fs.Int("pre-auth-rps", 0, "pre-auth requests per second per source")
	preAuthBurst := fs.Int("pre-auth-burst", 0, "pre-auth burst per source")
	releasePolicy := fs.String("release-policy", "", "default rollout for production releases: safe|fast|immediate")
	sandboxCallers := fs.String("sandbox-callers", "", "environments whose deployments accept private calls from sandbox sessions, such as production,staging, or none")
	agentCallers := fs.String("agent-callers", "", "environments whose deployments accept private calls from hosted agents that name this app, such as production,staging, or none")
	tenantSandboxCallers := fs.String("tenant-sandbox-callers", "", "environments whose deployments accept private calls from platform tenants' sandbox sessions, or none")
	sandboxTargets := fs.String("sandbox-targets", "", "environments whose code may connect to sandbox sessions that name the app with --private-caller, or none")
	releaseProbePaths := fs.String("release-probe-paths", "", "comma-separated GET paths (at most 3) the default rollout probe checks instead of /; empty restores /")
	healthPath := fs.String("health-path", "", "monitor-facing health path (default /healthz)")
	healthPathWakes := fs.Bool("health-path-wakes", false, "allow health probes to wake the app (Pro/Scale only)")
	noHealthPathWakes := fs.Bool("no-health-path-wakes", false, "answer health probes at the edge without waking")
	settingFlags := registerAppSettingFlags(fs)
	// ADR-124: per-app wire-protocol selector. Single string
	// flag (closed set {http1, http2, grpc}) — empty value
	// means "use the per-plan default" (http1 universal). The
	// server validates the closed set + the per-plan gate
	// (Free + grpc = 403 plan_app_protocol_grpc_not_allowed).
	// No positive/negative pair because the closed set is
	// already a sentinel-friendly enum (unlike the bool pair
	// for require_authn).
	appProtocol := fs.String("app-protocol", "", "wire-protocol selector: http1|http2|grpc (omit to use server default)")
	// Issue #477 / ADR-079 and ADR-118: per-app public-URL auth
	// mode. The CLI uses a single string flag plus mode-specific
	// basic credentials or repeatable CIDRs for ip_allowlist.
	// The apid seal step encrypts
	// them under the APP_BASIC_AUTH secretbox namespace
	// before persistence. The CLI never sees the sealed
	// blob — the customer supplies plaintext at PATCH
	// time. Basic auth lands as basic_user + basic_pass
	// in the JSON body (the apid side handles the seal).
	//
	// Plan-gate (server-side, surfaces as a
	// "Could not update app" error with the API's problem
	// code): Free PATCH 'bearer' = 402
	// plan_public_auth_bearer_not_allowed; Free/Hobby
	// PATCH 'basic' or 'ip_allowlist' = 402.
	publicAuth := fs.String("public-auth", "", "per-app public-URL auth: open|bearer|basic|ip_allowlist|internal_only (basic and ip_allowlist are Pro+)")
	basicUser := fs.String("basic-user", "", "basic-auth username (RFC 7617 §2); required when --public-auth=basic")
	basicPass := fs.String("basic-pass", "", "basic-auth password (RFC 7617 §2); required when --public-auth=basic")
	var ipAllowlist stringListFlag
	fs.Var(&ipAllowlist, "ip-allowlist", "CIDR allowed through the public URL; repeat with --public-auth=ip_allowlist (Pro+)")
	// Tier A10 / ADR-088: per-app overflow_node preference.
	// The CLI takes the operator-supplied compute_nodes.name
	// (the human-readable label) — apid resolves to UUID
	// server-side. Empty string = clear the preference; non-
	// empty = set. fs.Visit (below) distinguishes "flag not
	// passed" (don't touch the column) from "flag passed with
	// empty value" (explicit clear). The mirror on the wire is
	// the `req.OverflowNode *string` pointer — same tri-state
	// contract as EvictionPriority.
	overflowNode := fs.String("overflow-node", "", "preferred overflow compute_node name (Tier A10; server resolves to UUID; '' clears)")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	// The suggestion keeps every word after the command, flags included
	// (`app inspect --environment prod shop`), not just the positionals.
	if fs.NArg() > 0 && appWordIsCommand(slug, args[1:]) {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *warm && *noWarm {
		return printErr("Invalid flags", fmt.Errorf("--warm-snapshot and --no-warm-snapshot are mutually exclusive"))
	}
	// Issue #560: mutual exclusion check for the require-authn pair.
	// Mirrors the --warm-snapshot / --no-warm-snapshot guard above —
	// symmetric flag pairs intentionally use a usage error (not a
	// silent last-one-wins) so the customer sees the conflict instead
	// of an unexpected PATCH. The plan gate runs server-side; the
	// CLI's job is to keep the flag pair consistent.
	if *requireAuthn && *noRequireAuthn {
		return printErr("Invalid flags", fmt.Errorf("--require-authn and --no-require-authn are mutually exclusive"))
	}
	if *maintenance && *noMaintenance {
		return printErr("Invalid flags", fmt.Errorf("--maintenance and --no-maintenance are mutually exclusive"))
	}
	if *streamingEnabled && *noStreamingEnabled {
		return printErr("Invalid flags", fmt.Errorf("--streaming-enabled and --no-streaming-enabled are mutually exclusive"))
	}
	if *websocketEnabled && *noWebsocket {
		return printErr("Invalid flags", fmt.Errorf("--websocket-enabled and --no-websocket are mutually exclusive"))
	}
	if *routeMetrics && *noRouteMetrics {
		return printErr("Invalid flags", fmt.Errorf("--route-metrics and --no-route-metrics are mutually exclusive"))
	}
	if *onlyDeclaredRoutes && *noOnlyDeclaredRoutes {
		return printErr("Invalid flags", fmt.Errorf("--only-declared-routes and --no-only-declared-routes are mutually exclusive"))
	}
	// Issue #559: --concurrency fast path. Refuse to mix with
	// update flags (mixing a read-only query with a write would
	// surprise the customer) and refuse with --json (the bound
	// is one integer; --json would be heavier than the text).
	if *concurrencyOnly {
		// --concurrency is purely informational. Reject mixing
		// with any other flag — fs.Visit only fires for
		// explicitly-passed flags, and we reject every flag
		// except `--concurrency` itself. Inverted-positive-list:
		// any future write flag added to this command will be
		// rejected here automatically, without a manual
		// allow-list to keep in sync.
		var conflict string
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "concurrency" && f.Name != "environment" && conflict == "" {
				conflict = f.Name
			}
		})
		if conflict != "" {
			return printErr("Invalid flags",
				fmt.Errorf("--concurrency cannot be combined with --%s (read-only fast path)", conflict))
		}
		if jsonOutput {
			return printErr("Invalid flags",
				fmt.Errorf("--concurrency is a one-line text output; --json is not meaningful"))
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		a, err := (environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}).GetApp(context.Background(), slug)
		if err != nil {
			return printErr("Could not fetch app", err)
		}
		fmt.Println(a.ConcurrencyPerVMBound)
		return 0
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	revisionPinSeconds, ttlErr := cliRevisionPinTTLSeconds(*revisionPinTTL)
	if ttlErr != nil {
		return printErr("Invalid --revision-pin-ttl", ttlErr)
	}

	// Build the partial-update payload from explicit flags only.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	queueWaitMS, setQueueWait, err := cliQueueWaitMilliseconds(*maxQueueWaitMS, *maxQueueWait, explicit["max-queue-wait-ms"], explicit["max-queue-wait"])
	if err != nil {
		return printErr("Invalid concurrency policy", err)
	}
	var req api.UpdateAppRequest
	if explicit["revision-pin-ttl"] {
		req.RevisionPinTTLSeconds = &revisionPinSeconds
	}
	if explicit["migration-check"] {
		if *migrationCheck == "" || !api.ValidMigrationCheckPolicy(*migrationCheck) {
			return printErr("Invalid --migration-check", fmt.Errorf("must be warn or block; got %q", *migrationCheck))
		}
		req.MigrationCheck = migrationCheck
	}
	if explicit["api-change-check"] {
		if *apiChangeCheck == "" || !api.ValidAPIChangePolicy(*apiChangeCheck) {
			return printErr("Invalid --api-change-check", fmt.Errorf("must be warn or block; got %q", *apiChangeCheck))
		}
		req.APIChangeCheck = apiChangeCheck
	}
	if explicit["old-tab-protection"] {
		req.OldTabProtection = oldTabProtection
	}
	if explicit["ram"] {
		if *ram <= 0 {
			return printErr("Invalid --ram", fmt.Errorf("must be greater than zero; got %d", *ram))
		}
		v := *ram
		req.RAMMB = &v
	}
	if explicit["visibility"] {
		v := *visibility
		if !api.AppVisibility(v).Valid() {
			return printErr("Invalid --visibility", fmt.Errorf("must be 'public' or 'internal'; got %q", v))
		}
		req.Visibility = &v
	}
	if explicit["cpu-millicores"] {
		v := *cpuMillicores
		req.CPUMillicores = &v
	}
	if resourceSizeSet(explicit) {
		req.ResourceProfile = profile
	}
	if explicit["max-concurrency"] {
		v := *conc
		req.MaxConcurrency = &v
	}
	if explicit["concurrency-overflow"] || explicit["max-queue-depth"] || setQueueWait || explicit["wake-max-queue-depth"] || explicit["wake-max-queue-wait-seconds"] || explicit["per-instance-concurrency"] || explicit["spare-instances"] {
		if explicit["per-instance-concurrency"] && *perInstanceConcurrency < 0 {
			return printErr("Invalid concurrency policy", errNegativePerInstanceConcurrency(*perInstanceConcurrency))
		}
		policy, err := cliScalingPolicyPatchWithQueues(ctx, environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}, slug, *concurrencyOverflow, queueWaitMS, *maxQueueDepth, explicit["concurrency-overflow"], setQueueWait, explicit["max-queue-depth"], *wakeMaxQueueDepth, *wakeMaxQueueWaitSeconds, explicit["wake-max-queue-depth"], explicit["wake-max-queue-wait-seconds"])
		if err != nil {
			return printErr("Invalid concurrency policy", err)
		}
		if explicit["per-instance-concurrency"] {
			policy.PerInstanceConcurrency = *perInstanceConcurrency
		}
		if explicit["spare-instances"] {
			policy.SpareInstances = *spareInstances
		}
		if explicit["min"] {
			// The policy was copied from the app, so it holds the old floor.
			policy.MinInstances = *min
		}
		req.ScalingPolicy = policy
	}
	if explicit["idle"] {
		v := *idle
		req.IdleTimeoutS = &v
	}
	if explicit["request-timeout"] {
		v := *requestTimeout
		req.RequestTimeoutS = &v
	}
	if explicit["function-concurrency"] {
		v := *functionConcurrency
		req.FunctionConcurrency = &v
	}
	if explicit["min"] {
		v := *min
		req.MinInstances = &v
	}
	if explicit["autoscale-target-rps"] {
		v := *rps
		req.AutoscaleTargetRPS = &v
	}
	if explicit["autoscale-target-cpu-pct"] {
		v := *cpu
		req.AutoscaleTargetCPUPct = &v
	}
	// Warm-snapshot fields. The boolean pair coalesces to a single
	// *bool on the wire so the apid side sees one canonical field.
	if explicit["warm-snapshot"] {
		v := true
		req.WarmSnapshotEnabled = &v
	}
	if explicit["no-warm-snapshot"] {
		v := false
		req.WarmSnapshotEnabled = &v
	}
	if explicit["warm-snapshot-min-requests"] {
		v := *warmMinReq
		req.WarmSnapshotMinRequests = &v
	}
	if explicit["warm-snapshot-min-ms"] {
		v := *warmMinMs
		req.WarmSnapshotMinMs = &v
	}
	if explicit["warm-pool-size"] {
		v := *warmPool
		req.WarmPoolSize = &v
	}
	// Issue #475: per-app eviction tier. The CLI uses a single
	// string flag — the closed enum is 'best_effort' | 'reserved'
	// (and any other value gets a clean 422 from the apid bounds
	// check). We validate the value locally too so a CLI typo
	// surfaces as a usage error before the round-trip.
	if explicit["eviction-priority"] {
		v := *evictPriority
		if v != "best_effort" && v != "reserved" {
			return printErr("Invalid --eviction-priority", fmt.Errorf("must be 'best_effort' or 'reserved'; got %q", v))
		}
		req.EvictionPriority = &v
	}
	// Issue #560: require-authn pair coalesces to a single *bool on
	// the wire so the apid side sees one canonical field. Each flag
	// of the pair sets an explicit value; the no-op guard below
	// checks `req.RequireAuthn == nil` to keep the bare
	// `gregale app <slug>` invocation on the info-block print path.
	if explicit["require-authn"] {
		v := true
		req.RequireAuthn = &v
	}
	if explicit["no-require-authn"] {
		v := false
		req.RequireAuthn = &v
		// Secure-by-default paid plans also default public_auth to
		// bearer. Disabling only require_authn would therefore leave the
		// public URL returning 401, despite this flag promising a public
		// app. Keep an explicitly selected --public-auth mode authoritative.
		if !explicit["public-auth"] {
			current, err := (environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}).GetApp(ctx, slug)
			if err != nil {
				return printErr("Could not fetch app", err)
			}
			req.PublicAuth = openPublicAuthAfterTokenRemoval(current)
			if req.PublicAuth == nil && current.PublicAuth.Mode != api.AppPublicAuthModeOpen {
				fmt.Fprintf(os.Stderr, "Public URL access stays %s; pass --public-auth open to remove it.\n", current.PublicAuth.Mode)
			}
		}
	}
	if explicit["maintenance"] {
		v := true
		req.MaintenanceMode = &v
	}
	if explicit["no-maintenance"] {
		v := false
		req.MaintenanceMode = &v
	}
	if explicit["streaming-enabled"] {
		v := true
		req.StreamingEnabled = &v
	}
	if explicit["no-streaming-enabled"] {
		v := false
		req.StreamingEnabled = &v
	}
	if explicit["websocket-enabled"] {
		v := true
		req.WebSocketEnabled = &v
	}
	if explicit["no-websocket"] {
		v := false
		req.WebSocketEnabled = &v
	}
	if explicit["route-metrics"] {
		v := true
		req.RouteMetricsEnabled = &v
	}
	if explicit["no-route-metrics"] {
		v := false
		req.RouteMetricsEnabled = &v
	}
	if explicit["consumer-auth-mode"] {
		v := *consumerAuthMode
		if v != api.ConsumerAuthModeOptional && v != api.ConsumerAuthModeRequired {
			return printErr("Invalid --consumer-auth-mode", fmt.Errorf("must be 'optional' or 'required'; got %q", v))
		}
		req.ConsumerAuthMode = &v
	}
	if explicit["platform-tenant-required"] && explicit["no-platform-tenant-required"] {
		return printErr("Invalid flags", fmt.Errorf("--platform-tenant-required and --no-platform-tenant-required are mutually exclusive"))
	}
	if explicit["platform-tenant-required"] {
		req.PlatformTenantRequired = platformTenantRequired
	}
	if explicit["no-platform-tenant-required"] {
		v := !*noPlatformTenantRequired
		req.PlatformTenantRequired = &v
	}
	if explicit["only-declared-routes"] {
		v := true
		req.OnlyAllowDeclaredRoutes = &v
	}
	if explicit["no-only-declared-routes"] {
		v := false
		req.OnlyAllowDeclaredRoutes = &v
	}
	if explicit["head-wakes"] {
		v := *headWakes
		req.HeadWakes = &v
	}
	if explicit["ports"] {
		ports, err := parseAppPortsFlag(*portsFlag)
		if err != nil {
			return printErr("Invalid --ports", err)
		}
		req.Ports = &ports
	}
	if explicit["crawler-policy"] {
		v := *crawlerPolicy
		switch v {
		case api.CrawlerPolicyWake, api.CrawlerPolicyCached, api.CrawlerPolicyBlock:
		default:
			return printErr("Invalid --crawler-policy", fmt.Errorf("must be 'wake', 'cached', or 'block'; got %q", v))
		}
		req.CrawlerPolicy = &v
	}
	if explicit["pre-auth"] || explicit["pre-auth-rps"] || explicit["pre-auth-burst"] {
		current, err := (environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}).GetApp(ctx, slug)
		if err != nil {
			return printErr("Could not fetch app", err)
		}
		config, err := cliPreAuthPatch(current.Manifest.PreAuthRateLimit, *preAuthMode, *preAuthRPS, *preAuthBurst,
			explicit["pre-auth"], explicit["pre-auth-rps"], explicit["pre-auth-burst"])
		if err != nil {
			return printErr("Invalid pre-auth flags", err)
		}
		if config.Mode == api.PreAuthRateLimitEnforce && *environment == "" {
			printPreAuthEnforceAdvice(ctx, client, slug, osStderr)
		}
		req.PreAuthRateLimit = config
	}
	if explicit["release-policy"] {
		v := *releasePolicy
		if v == "" || !api.ValidReleasePolicy(v) {
			return printErr("Invalid --release-policy", fmt.Errorf("must be 'safe', 'fast' or 'immediate'; got %q", v))
		}
		req.ReleasePolicy = &v
	}
	for _, list := range []struct {
		flag, value, field string
		set                **[]string
	}{
		{"sandbox-callers", *sandboxCallers, "sandbox_caller_environments", &req.SandboxCallerEnvironments},
		{"tenant-sandbox-callers", *tenantSandboxCallers, "tenant_sandbox_caller_environments", &req.TenantSandboxCallerEnvironments},
		{"agent-callers", *agentCallers, "agent_caller_environments", &req.AgentCallerEnvironments},
		{"sandbox-targets", *sandboxTargets, "sandbox_target_environments", &req.SandboxTargetEnvironments},
	} {
		if !explicit[list.flag] {
			continue
		}
		environments, err := sandboxEnvironmentsFlag(list.field, list.value)
		if err != nil {
			return printErr("Invalid --"+list.flag, err)
		}
		*list.set = environments
	}
	if explicit["release-probe-paths"] {
		paths := []string{}
		for _, p := range strings.Split(*releaseProbePaths, ",") {
			if p = strings.TrimSpace(p); p != "" {
				paths = append(paths, p)
			}
		}
		if err := api.ValidateReleaseProbePaths(paths); err != nil {
			return printErr("Invalid --release-probe-paths", err)
		}
		req.ReleaseProbePaths = &paths
	}
	if *healthPathWakes && *noHealthPathWakes {
		return printErr("Invalid flags", fmt.Errorf("--health-path-wakes and --no-health-path-wakes are mutually exclusive"))
	}
	if explicit["health-path"] {
		v := *healthPath
		req.HealthPath = &v
		warnRootHealthPath(v)
	}
	if explicit["health-path-wakes"] {
		v := true
		req.HealthPathWakes = &v
	}
	if explicit["no-health-path-wakes"] {
		v := false
		req.HealthPathWakes = &v
	}
	// ADR-124: per-app wire-protocol selector. Validate the
	// closed set locally so a typo surfaces as a usage error
	// before the round-trip (the apid side returns the same
	// 400 app_protocol_invalid but with less context). Empty
	// value = "use server default" (omits the field so the
	// per-plan default applies).
	if explicit["app-protocol"] {
		v := *appProtocol
		if !api.IsValidAppProtocol(v) {
			return printErr("Invalid --app-protocol",
				fmt.Errorf("must be 'http1', 'http2', or 'grpc'; got %q", v))
		}
		req.AppProtocol = &v
	}
	// Issue #477 / ADR-079 + ADR-118: public-auth block. The CLI
	// validates the mode locally (so a typo surfaces
	// before the round-trip) and forwards the
	// basic_user + basic_pass as plaintext — the apid
	// seal step encrypts them under the APP_BASIC_AUTH
	// secretbox namespace before persistence. The
	// CLI never sees the sealed blob.
	if explicit["public-auth"] {
		v := *publicAuth
		switch v {
		case api.AppPublicAuthModeOpen, api.AppPublicAuthModeBearer, api.AppPublicAuthModeBasic, api.AppPublicAuthModeIPAllowlist, api.AppPublicAuthModeInternalOnly:
		default:
			return printErr("Invalid --public-auth",
				fmt.Errorf("must be 'open', 'bearer', 'basic', 'ip_allowlist', or 'internal_only'; got %q", v))
		}
		if explicit["ip-allowlist"] && v != api.AppPublicAuthModeIPAllowlist {
			return printErr("Invalid --ip-allowlist",
				fmt.Errorf("--ip-allowlist requires --public-auth=ip_allowlist"))
		}
		block := &api.PublicAuthBlock{Mode: v}
		if v == api.AppPublicAuthModeBasic {
			bu := strings.TrimSpace(*basicUser)
			bp := strings.TrimSpace(*basicPass)
			if bu == "" {
				return printErr("Invalid --basic-user",
					fmt.Errorf("--basic-user is required when --public-auth=basic"))
			}
			if bp == "" {
				return printErr("Invalid --basic-pass",
					fmt.Errorf("--basic-pass is required when --public-auth=basic"))
			}
			block.BasicUser = bu
			block.BasicPass = bp
		}
		if v == api.AppPublicAuthModeIPAllowlist {
			if len(ipAllowlist) == 0 {
				return printErr("Invalid --ip-allowlist",
					fmt.Errorf("at least one --ip-allowlist CIDR is required when --public-auth=ip_allowlist"))
			}
			for _, raw := range ipAllowlist {
				prefix, err := netip.ParsePrefix(raw)
				if err != nil {
					return printErr("Invalid --ip-allowlist", fmt.Errorf("%q is not a valid CIDR: %w", raw, err))
				}
				if prefix.Bits() == 0 {
					return printErr("Invalid --ip-allowlist", fmt.Errorf("%q cannot be a default route (/0)", raw))
				}
				if prefix.Addr().Is4In6() {
					return printErr("Invalid --ip-allowlist", fmt.Errorf("%q is IPv4-mapped IPv6; use the IPv4 CIDR form", raw))
				}
			}
			block.IPAllowlist = append([]string(nil), ipAllowlist...)
		}
		req.PublicAuth = block
	} else if explicit["ip-allowlist"] {
		return printErr("Invalid --ip-allowlist",
			fmt.Errorf("--ip-allowlist requires --public-auth=ip_allowlist"))
	}
	// Tier A10 / ADR-088: per-app overflow_node preference.
	// The fs.Visit branch distinguishes "flag not passed" (nil
	// pointer → don't touch the column) from "flag passed with
	// empty value" (pointer to "" → explicit clear) from
	// "flag passed with a value" (pointer to name → resolve
	// server-side). The empty-string form is a deliberate
	// CLI affordance — operators drain a node by deleting the
	// preference rather than waiting for the FK ON DELETE
	// SET NULL to land on the row.
	if explicit["overflow-node"] {
		v := *overflowNode
		req.OverflowNode = &v
	}
	if err := settingFlags.apply(explicit, &req); err != nil {
		return printErr("Invalid flags", err)
	}

	// Any update flag sets a field of req; none means a read. Listing fields
	// by hand here missed --release-policy and --release-probe-paths, which
	// then printed the settings and changed nothing.
	if reflect.ValueOf(req).IsZero() {
		a, err := (environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}).GetApp(ctx, slug)
		if err != nil {
			return printErr("Could not fetch app", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(a))
		}
		printAppReadContext(slug, *environment)
		fmt.Printf("%-30s %s\n", "slug:", a.Slug)
		fmt.Printf("%-30s %s\n", "url:", appGetURL(a))
		printAppProtectionLine(ctx, client, slug, *environment)
		fmt.Printf("%-30s %s\n", "visibility:", api.NormalizeAppVisibility(api.AppVisibility(a.Visibility)))
		fmt.Printf("%-30s %d MB\n", "ram:", a.RAMMB)
		fmt.Printf("%-30s %d\n", "guest vcpu:", a.VCPU)
		fmt.Printf("%-30s %d mCPU\n", "cpu:", a.CPUMillicores)
		if a.ResourceProfile != "" {
			fmt.Printf("%-30s %s\n", "resource profile:", a.ResourceProfile)
		}
		fmt.Printf("%-30s %d\n", "max concurrency:", a.MaxConcurrency)
		if a.ScalingPolicy == nil || a.ScalingPolicy.ConcurrencyOverflow == "" {
			fmt.Printf("%-30s %s\n", "concurrency overflow:", api.ConcurrencyOverflowQueue)
		} else {
			fmt.Printf("%-30s %s\n", "concurrency overflow:", a.ScalingPolicy.ConcurrencyOverflow)
		}
		fmt.Printf("%-30s %d\n", "max queue depth:", a.EffectiveLimits.ConcurrencyQueueDepth)
		fmt.Printf("%-30s %d ms\n", "max queue wait:", a.EffectiveLimits.ConcurrencyQueueWaitMS)
		// Issue #559: surface the platform-advertised per-VM
		// concurrency bound for the app's plan. Distinct from
		// `max concurrency` above (the per-app instance cap).
		// 0 is the fail-closed value for an unknown plan — render
		// as "—" so a customer reading the info block knows the
		// platform is unable to confirm the bound rather than
		// that the bound is zero.
		if a.ConcurrencyPerVMBound == 0 {
			fmt.Printf("%-30s %s\n", "concurrency per vm:", "—")
		} else {
			fmt.Printf("%-30s %d\n", "concurrency per vm:", a.ConcurrencyPerVMBound)
		}
		// ADR-20261022203523: the app's own per-instance limit, which the
		// gateway enforces and scales out past. Shown only when declared.
		if a.ScalingPolicy != nil && a.ScalingPolicy.PerInstanceConcurrency > 0 {
			fmt.Printf("%-30s %d\n", "requests per instance:", a.EffectiveLimits.ConcurrencyPerInstance)
		}
		if a.ScalingPolicy != nil && a.ScalingPolicy.SpareInstances > 0 {
			fmt.Printf("%-30s %d\n", "spare instances:", a.ScalingPolicy.SpareInstances)
		}
		// An unset idle timeout is stored as NULL and the type default
		// applies (600 s for apps on Scale, 30 s for functions — ADR-974);
		// printing "0s" read as "parks at once".
		if a.IdleTimeoutS == 0 && a.Type == "function" {
			fmt.Printf("%-30s %s\n", "idle timeout:", fmt.Sprintf("function default (%ds)", api.FunctionIdleTimeoutDefaultSeconds))
		} else if a.IdleTimeoutS == 0 {
			fmt.Printf("%-30s %s\n", "idle timeout:", "plan default")
		} else {
			fmt.Printf("%-30s %ds\n", "idle timeout:", a.IdleTimeoutS)
		}
		if a.RequestTimeoutS == 0 {
			fmt.Printf("%-30s %s\n", "request timeout:", "plan default")
		} else {
			fmt.Printf("%-30s %ds\n", "request timeout:", a.RequestTimeoutS)
		}
		if a.FunctionConcurrency > 1 {
			fmt.Printf("%-30s %d\n", "function concurrency:", a.FunctionConcurrency)
		}
		// ux_spec §6.5: show the cold-wake floor alongside the
		// other knobs so the customer sees why an instance is
		// always resident. "scale to zero" rendering for 0 is
		// more legible than a bare "0".
		if a.MinInstances == 0 {
			fmt.Printf("%-30s %s\n", "min instances:", "scale to zero")
		} else {
			fmt.Printf("%-30s %d\n", "min instances:", a.MinInstances)
		}
		if l := a.EffectiveLimits; l.MemoryLimitMB > 0 {
			fmt.Printf("%-30s %d MB (plan max %d MB)\n", "effective memory:", l.MemoryLimitMB, l.PlanMemoryMaxMB)
			fmt.Printf("%-30s %d visible, %dm sustained\n", "effective cpu:", l.GuestVCPUs, l.CPULimitMillicores)
			fmt.Printf("%-30s %d\n", "cpu scheduling weight:", l.CPUWeight)
			fmt.Printf("%-30s %d instances × %d requests\n", "effective scaling:", l.MaxInstances, l.ConcurrencyPerInstance)
			fmt.Printf("%-30s %d rps (burst %d)\n", "app request rate:", l.AppRequestRateRPS, l.AppRequestBurst)
			fmt.Printf("%-30s %d rpm across apps\n", "account request rate:", l.AccountRequestRateRPM)
			fmt.Printf("%-30s %dms default, %dms max\n", "request budget:", l.RequestBudgetMS, l.RequestBudgetMaxMS)
			fmt.Printf("%-30s %ds\n", "response write timeout:", l.ResponseWriteTimeoutS)
			if l.RequestBodyMaxBytes > 0 {
				fmt.Printf("%-30s %d bytes (%d MiB)\n", "request body cap:", l.RequestBodyMaxBytes, l.RequestBodyMaxBytes/(1024*1024))
			}
		}
		// ADR-031 + ADR-032: surface the per-app outbound CIDR
		// allowlist in the text-mode `gregale app <slug>` output so a
		// customer can verify their PATCH round-tripped without
		// dropping into --json. Print only when non-empty — empty
		// is the Free/Hobby default and "no row" output is
		// misleading.
		if len(a.EgressAllowlist) > 0 {
			fmt.Printf("%-30s %s\n", "egress allowlist:",
				strings.Join(a.EgressAllowlist, ", "))
		}
		// Issue #169 / #172: surface the per-app autoscale targets
		// so a customer can verify their PATCH round-tripped. 0
		// renders as "disabled" — same UX rule as min instances.
		if a.AutoscaleTargetRPS > 0 {
			fmt.Printf("%-30s %d\n", "autoscale target rps:", a.AutoscaleTargetRPS)
		} else {
			fmt.Printf("%-30s %s\n", "autoscale target rps:", "disabled")
		}
		if a.AutoscaleTargetCPUPct > 0 {
			fmt.Printf("%-30s %d%%\n", "autoscale target cpu:", a.AutoscaleTargetCPUPct)
		} else {
			fmt.Printf("%-30s %s\n", "autoscale target cpu:", "disabled")
		}
		// Issue #470 / PR C / ADR-074: warm-snapshot state. Mirror
		// the autoscale rendering: enabled/disabled for the toggle,
		// bare value for the gating thresholds.
		if a.WarmSnapshotEnabled {
			fmt.Printf("%-30s %s\n", "warm snapshot:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "warm snapshot:", "disabled")
		}
		fmt.Printf("%-30s %d\n", "warm snapshot min requests:", a.WarmSnapshotMinRequests)
		fmt.Printf("%-30s %d ms\n", "warm snapshot min ms:", a.WarmSnapshotMinMs)
		fmt.Printf("%-30s %d\n", "warm pool size:", a.WarmPoolSize)
		// Issue #475: surface the per-app eviction tier so the
		// customer can verify their PATCH round-tripped. The
		// empty-string fallback matches the historical default
		// ('best_effort') for pre-#475 rows — the column was
		// added with a NOT NULL DEFAULT 'best_effort', so any
		// pre-PR row will surface as 'best_effort' after the
		// migration applies.
		if a.EvictionPriority == "" {
			fmt.Printf("%-30s %s\n", "eviction priority:", "best_effort")
		} else {
			fmt.Printf("%-30s %s\n", "eviction priority:", a.EvictionPriority)
		}
		// Issue #560: surface the per-app token gate flag so the
		// customer can verify their PATCH round-tripped without
		// dropping into --json. Mirrors the warm-snapshot
		// enabled/disabled rendering above (a single on/off, no
		// extra gating threshold).
		if a.RequireAuthn {
			fmt.Printf("%-30s %s\n", "require authn:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "require authn:", "disabled")
		}
		if a.MaintenanceMode {
			fmt.Printf("%-30s %s\n", "maintenance mode:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "maintenance mode:", "disabled")
		}
		if a.StreamingEnabled {
			fmt.Printf("%-30s %s\n", "streaming:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "streaming:", "disabled")
		}
		if a.WebSocketEnabled {
			fmt.Printf("%-30s %s\n", "websocket:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "websocket:", "disabled")
		}
		if a.RouteMetricsEnabled {
			fmt.Printf("%-30s %s\n", "route metrics:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "route metrics:", "disabled")
		}
		consumerAuth := a.ConsumerAuthMode
		if consumerAuth == "" {
			consumerAuth = api.ConsumerAuthModeOptional
		}
		fmt.Printf("%-30s %s\n", "consumer auth mode:", consumerAuth)
		fmt.Printf("%-30s %t\n", "platform tenant required:", a.PlatformTenantRequired)
		fmt.Printf("%-30s %s\n", "crawler policy:", a.Manifest.EffectiveCrawlerPolicy())
		fmt.Printf("%-30s %s\n", "pre-auth limit:", preAuthSummary(a.Manifest.PreAuthRateLimit))
		if a.ReleasePolicy != "" {
			fmt.Printf("%-30s %s\n", "release policy:", a.ReleasePolicy)
		}
		fmt.Printf("%-30s %s\n", "health path:", a.Manifest.HealthPath)
		fmt.Printf("%-30s %t\n", "health path wakes:", a.Manifest.HealthPathWakes)
		if a.OnlyAllowDeclaredRoutes {
			fmt.Printf("%-30s %s\n", "only declared routes:", "enabled")
		} else {
			fmt.Printf("%-30s %s\n", "only declared routes:", "disabled")
		}
		// Tier A10 / ADR-088: surface the resolved overflow_node
		// preference (the UUID apid returns) so the customer can
		// verify their PATCH round-tripped. nil on the wire means
		// "no preference" — render the A9 fallback label so the
		// CLI output stays self-documenting (the customer doesn't
		// need to read ADR-088 to know what "no overflow_node"
		// means in practice).
		if a.OverflowNode == nil || *a.OverflowNode == "" {
			fmt.Printf("%-30s %s\n", "overflow node:", "none (A9 fallback)")
		} else {
			fmt.Printf("%-30s %s\n", "overflow node:", *a.OverflowNode)
		}
		fmt.Printf("%-30s %s\n", "status:", a.Status)
		// Issue #1053: the API already returns the trailing 30-day
		// cache hit-rate rollup. Keep it visible in the default app
		// view so developers can tell whether repeat deploys are
		// benefiting from the builder cache without switching to JSON.
		fmt.Printf("%-30s %.1f%% (last 30d)\n", "build cache hit rate:", a.BuildCacheHitRatePct)
		// Issue #1395 / A4: show a best-effort wake-tier recommendation
		// only for apps with enough recent wake history. JSON output stays
		// a stable AppResponse payload, so this is text-mode only.
		if *environment == "" {
			renderWakeRecommendation(ctx, client, slug, a)
		}
		return 0
	}

	printAppSettingsTarget(slug, *environment, "explicit --environment", req)
	updated, err := (environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}).UpdateApp(ctx, slug, req)
	if err != nil {
		return printErr("Could not update app", explainPerInstanceConcurrencyRefusal(err, explicit["per-instance-concurrency"]))
	}
	if jsonOutput {
		return jsonOut(writeJSON(updated))
	}
	printAppSettingsReceipt(slug, *environment, req)
	if hint := requireAuthnStillOnHint(req, updated); hint != "" {
		fmt.Fprintln(os.Stderr, hint)
	}
	if hint := functionConcurrencyDeployHint(req, updated); hint != "" {
		fmt.Fprintln(os.Stderr, hint)
	}
	if explicit["min"] && *min > 0 && updated.Status == "evicted_cold" {
		// As `app scale` does (Hunt 14 H14-94): a parked app's floor holds
		// only after its next wake (Hunt 34 H34-11).
		PrintOK(osStdout, "%s", parkedMinInstancesNote(slug, *min))
	}
	if explicit["min"] && *min > 0 {
		// Silent on Whoami failure: the customer just updated an app
		// successfully, don't surface an unrelated auth/network blip
		// (e.g. mid-rotation token) as a missing cost line. The echo
		// is a transparency affordance, not a guarantee.
		if acct, err := client.Whoami(ctx); err == nil {
			printResidentCostEcho(api.Plan(acct.Plan), updated.RAMMB, *min)
		}
	}
	return 0
}

// cmdAppsRm implements `gregale apps rm <slug>` and `gregale apps -q <slug>`
// (DELETE /v1/apps/{slug}).
// On the interactive path (no -q) the user must retype the slug
// verbatim (issue #312) so a stray `y` cannot delete the app.

func cmdAppsRm(args []string) int {
	fs := newFlagSet("apps-rm", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "preview deletion without changing resources")
	quiet := fs.Bool("q", false, "suppress confirmation prompt")
	fs.BoolVar(quiet, "yes", false, "confirm deletion without prompting")
	fs.BoolVar(quiet, "quiet", false, "suppress confirmation prompt")
	deleteBindings := fs.Bool("delete-bindings", false, "revoke the app's managed PostgreSQL bindings first (deleting the app otherwise refuses while any is live)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale app delete <slug> [--dry-run|-q|--quiet|--yes] [--delete-bindings]", "apps")
		return 1
	}
	if code := requireAutomationConfirmation(*quiet || *dryRun, "--yes (or --quiet)"); code != 0 {
		return code
	}
	slug := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *dryRun || !*quiet {
		preview, err := previewAppDeletion(context.Background(), client, slug)
		if err != nil {
			return printErr("Could not preview app deletion", err)
		}
		if *dryRun {
			return writeDestructivePreview(preview)
		}
		if jsonOutput {
			return printErr("Confirmation required", errors.New("app deletion requires --yes or --quiet in JSON mode; inspect --dry-run first"))
		}
		renderDestructivePreview(osStderr, preview)
	}
	if !*quiet {
		fmt.Fprintf(os.Stderr, "Delete %q and all its deployments?\n", slug)
		if !requireTyped(slug) {
			return 130
		}
	}
	var revoked, keptDatabases []string
	if *deleteBindings {
		ctx := context.Background()
		app, err := client.GetApp(ctx, slug)
		if err != nil {
			return printErr("Could not read the app", err)
		}
		bindings, err := appPostgresBindings(ctx, client, slug, app.ID)
		if err != nil {
			return printErr("Could not list the app's database bindings", err)
		}
		revoked, _, err = revokeDataAPIBindings(ctx, client, bindings)
		if err != nil {
			return printErr("Could not revoke a database binding", err)
		}
		keptDatabases = boundDatabaseNames(bindings)
	}
	if err := client.DeleteApp(context.Background(), slug); err != nil {
		if !*deleteBindings && strings.Contains(err.Error(), "app_has_postgres_bindings") {
			err = fmt.Errorf("%w; rerun with --delete-bindings to revoke them first", err)
		}
		return printErr("Could not delete app", err)
	}
	if jsonOutput {
		out := map[string]any{
			"slug":    slug,
			"status":  "deleted",
			"deleted": true,
		}
		if *deleteBindings {
			out["revoked_bindings"] = revoked
			out["kept_databases"] = keptDatabases
		}
		return jsonOut(writeJSON(out))
	}
	if len(revoked) > 0 {
		PrintOK(osStdout, "Revoked %d database binding(s) and deleted %s", len(revoked), slug)
		printKeptDatabases(osStdout, keptDatabases)
		return 0
	}
	PrintOK(osStdout, "Deleted %s", slug)
	return 0
}

// cmdAppsRestore implements `gregale apps restore <slug>`.
func cmdAppsRestore(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale app restore <slug>", "apps")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	app, err := client.RestoreApp(context.Background(), args[0])
	if err != nil {
		return printErr("Restore failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(app))
	}
	PrintOK(osStdout, "Restored %s", app.Slug)
	// A cache's data is deleted with it: the restored cache is empty (prod
	// hunt 2026-12-05). Any other app's lookup answers 404 and prints nothing.
	if _, err := client.GetRedisCache(context.Background(), app.Slug); err == nil {
		_, _ = fmt.Fprintf(osStdout, "%s is a Redis-compatible cache: its settings are back, but its data was deleted with it, so it starts empty.\n", app.Slug)
	}
	return 0
}

// cmdAppsPurge implements `gregale app purge <slug>`: it permanently removes
// one of the caller's deleted apps now instead of at the end of its restore
// window, so the slug can be reused at once (redeploying a Compose project
// after a teardown). The interactive path makes the user retype the slug.
func cmdAppsPurge(args []string) int {
	fs := newFlagSet("apps-purge", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "purge without prompting; required in non-interactive and JSON mode")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale app purge <slug> [--yes]", "apps")
		return 1
	}
	if code := requireAutomationConfirmation(*yes, "--yes"); code != 0 {
		return code
	}
	slug := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	deleted, err := findDeletedApp(ctx, client, slug)
	if err != nil {
		return printErr("Could not list deleted apps", err)
	}
	if deleted == nil {
		return printErr("Nothing to purge", fmt.Errorf("no deleted app named %q; delete it first with `gregale app delete %s`", slug, slug))
	}
	if !*yes {
		if jsonOutput {
			return printErr("Confirmation required", errors.New("app purge requires --yes in JSON mode"))
		}
		fmt.Fprintf(os.Stderr, "Permanently remove deleted app %q, its deployments and snapshots? This cannot be undone.\n", slug)
		if !requireTyped(slug) {
			return 130
		}
	}
	out, err := client.PurgeDeletedApp(ctx, deleted.ID)
	if err != nil {
		return printErr("Could not purge app", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if out.Purged {
		PrintOK(osStdout, "Purged %s; the name is free to reuse", out.Slug)
		return 0
	}
	PrintOK(osStdout, "Purge of %s started (waiting on %s); it can no longer be restored, and the name frees up within a few minutes", out.Slug, out.PendingReason)
	return 0
}

// cmdDeployTarball extends cmdDeploy with `--tarball`, `--runtime`, `--handler`,
// `--dockerfile`. Image digest stays as the default input. `--repo owner/name`
// opens the dashboard's repo-picker page (slice 8) where the customer binds
// the repo + branch; subsequent pushes auto-deploy via the webhook path.
//
// buildCreateRequest stamps the issue #737 / ADR-083 fields onto the
// CreateAppRequest the CLI hands to apid. Two non-obvious fields:
//
//   - Type: shapeFunction → "function", else "" (apid treats empty
//     as "app"). Without this, apid stores the row as type=app and
//     the multipart validator at cmd/apid/deploy_inputs.go:144
//     rejects the function deploy.
//
//   - Runtime: only set when resolvedShape == shapeFunction AND
//     runtime is non-empty. apid's buildApp validator at
//     cmd/apid/handlers.go:98 requires Runtime to be in the function
//     whitelist on a function-typed app; an empty Runtime trips a
//     400 between the "Detected: function, ..." line and the
//     multipart upload, which would silently break the headline
//     auto-detection feature. The auto-detect path always populates
//     runtime via inferFunctionRuntime before this is called; the
//     explicit --function --tarball path relies on the explicit
//     --runtime flag, with --handler defaulting to "handler.handler"
//     (defaultTemplateHandler, commands2.go:48).
func buildCreateRequest(slug string, sh shape, runtime string, requireAuthnPtr *bool, appProtocolPtr *string, resourceProfile ...string) api.CreateAppRequest {
	req := api.CreateAppRequest{
		Slug:         slug,
		RequireAuthn: requireAuthnPtr,
		AppProtocol:  appProtocolPtr,
	}
	if len(resourceProfile) > 0 {
		req.ResourceProfile = resourceProfile[0]
	}
	if sh == shapeFunction {
		req.Type = "function"
		if runtime != "" {
			req.Runtime = runtime
		}
	}
	return req
}

// validateDeploySourceSelection keeps the source transport explicit. Deploy
// accepts zero selectors for the local zero-config path, or exactly one of the
// explicit selectors below. A ref is meaningful only for the repository
// transport. Run this before authentication or source I/O so a malformed CI
// invocation cannot silently deploy different bytes.
func validateDeploySourceSelection(sourcePath string, worktree bool, image, archive, repo, templateName string, githubSnippet bool, ref, sourceBranch string) error {
	var selected []string
	if sourcePath != "" || worktree {
		if sourcePath != "" {
			selected = append(selected, "--path")
		} else {
			selected = append(selected, "--worktree")
		}
	}
	if image != "" {
		selected = append(selected, "--image")
	}
	if archive != "" {
		selected = append(selected, "--tarball")
	}
	if repo != "" && !githubSnippet {
		selected = append(selected, "--repo")
	}
	if templateName != "" {
		selected = append(selected, "--template")
	}
	if githubSnippet {
		selected = append(selected, "--github")
	}
	if ref != "" && repo == "" && !githubSnippet {
		return errors.New("--ref requires --repo")
	}
	if sourceBranch != "" && repo == "" {
		return errors.New("--source-branch requires --repo")
	}
	if sourceBranch != "" && !isGitHubCommitSHA(ref) {
		return errors.New("--source-branch requires --ref to be a full 40-character commit SHA")
	}
	if sourceBranch != "" {
		if err := validateGitHubRef(sourceBranch); err != nil {
			return fmt.Errorf("invalid --source-branch: %w", err)
		}
	}
	if len(selected) > 1 {
		return fmt.Errorf("source selectors are mutually exclusive: %s", strings.Join(selected, ", "))
	}
	return nil
}

func validateRepoDeployFlags(explicit map[string]bool) error {
	var unsupported []string
	for _, name := range []string{
		"function", "app", "runtime", "handler", "dockerfile", "vcpu",
		"execution-mode", "restart-policy", "startup-deadline-s", "max-retries",
		"doctor-strict", "no-doctor", "secret-scan",
	} {
		if explicit[name] {
			unsupported = append(unsupported, "--"+name)
		}
	}
	if len(unsupported) == 0 {
		return nil
	}
	return fmt.Errorf("unsupported with --repo: %s", strings.Join(unsupported, ", "))
}

func validateSourceRefPreviewFlags(explicit map[string]bool, sourceBranch string) error {
	var unsupported []string
	for _, name := range []string{
		"traffic-percent", "no-traffic", "rollout", "canary-preset", "canary-stages", "canary-audience", "canary-audience-for", "safe", "rollback-on-5xx", "disable-startup-cpu-boost", "mcp-task-migration-override", "accept-migration-risks",
		"reason", "tag", "deployed-by", "pr-number", "idempotency-key",
		"wait", "no-wait", "timeout", "app-protocol",
	} {
		if explicit[name] {
			unsupported = append(unsupported, "--"+name)
		}
	}
	if sourceBranch != "" {
		unsupported = append(unsupported, "--source-branch")
	}
	if len(unsupported) == 0 {
		return nil
	}
	return fmt.Errorf("unsupported with --repo --dry-run/--diff: %s", strings.Join(unsupported, ", "))
}

func validateExplicitDockerfile(sourceDir string) error {
	if sourceDir == "" {
		return errors.New("--dockerfile requires a local, tarball, or template source containing Dockerfile")
	}
	info, err := os.Stat(filepath.Join(sourceDir, "Dockerfile"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("--dockerfile was set but Dockerfile was not found at the selected source root")
		}
		return fmt.Errorf("inspect Dockerfile: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("dockerfile at the selected source root must be a regular file")
	}
	return nil
}

func validateDeployLifecycleFlags(executionMode, restartPolicy string, startupDeadlineS, maxRetries int) error {
	manifest := api.AppManifest{
		ExecutionMode:    executionMode,
		RestartPolicy:    restartPolicy,
		StartupDeadlineS: startupDeadlineS,
		MaxRetries:       maxRetries,
	}
	return manifest.ValidateLifecyclePlan(api.PlanScale)
}

func applyDeployLifecycleToCreateRequest(req *api.CreateAppRequest, executionMode, restartPolicy string, startupDeadlineS, maxRetries int) {
	if req == nil {
		return
	}
	// Empty lifecycle flags mean "use the resolved plan default". Preserve a
	// simple-app plan's explicit request mode while still letting an explicit
	// deploy flag override it.
	if executionMode != "" {
		req.ExecutionMode = executionMode
	}
	if restartPolicy != "" {
		req.RestartPolicy = restartPolicy
	}
	if startupDeadlineS != 0 {
		req.StartupDeadlineS = startupDeadlineS
	}
	if maxRetries != 0 {
		req.MaxRetries = maxRetries
	}
}

// materializeCommittedGitSource builds the HEAD archive selected by the
// zero-config path, snapshots it, and returns the matching extracted source
// view. Callers must use sourceDir for every source-derived decision and
// archivePath for the eventual upload.
func materializeCommittedGitSource(prov zeroConfigProvenance, selectedSourceDir, sourceRoot, sourcePath, workspaceContextRoot string) (archivePath, sourceDir string, cleanup func(), err error) {
	tmpFile, err := os.CreateTemp("", "gregale-git-head-*.tar.gz")
	if err != nil {
		return "", "", nil, fmt.Errorf("could not create temp tarball: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", nil, fmt.Errorf("could not close temp tarball: %w", err)
	}
	defer func() { _ = os.Remove(tmpPath) }()

	prefix := ""
	switch {
	case workspaceContextRoot != "":
		err = gitArchiveHEAD(prov.Root, tmpPath)
	case sourcePath == "":
		err = gitArchiveHEAD(prov.Root, tmpPath)
	default:
		prefix, err = gitRelativePath(prov.Root, selectedSourceDir)
		if err == nil {
			err = gitArchiveHEADPath(prov.Root, prefix, tmpPath)
		}
	}
	if err != nil {
		return "", "", nil, err
	}
	// Symlinks, submodules and Git LFS files become the bytes they stand
	// for before anything reads the archive (ADR-20261026152731).
	if prefix = path.Clean(filepath.ToSlash(prefix)); prefix == "." {
		prefix = ""
	}
	warnings, err := normalizeGitArchive(gitArchiveSource{repoRoot: prov.Root, prefix: prefix, commit: "HEAD"}, tmpPath)
	if err != nil {
		return "", "", nil, fmt.Errorf("prepare committed source: %w", err)
	}
	for _, warning := range warnings {
		PrintWarn(osStderr, "%s", warning)
	}

	archivePath, archiveRoot, cleanup, err := materializeDeployArchive(tmpPath)
	if err != nil {
		return "", "", nil, err
	}
	sourceDir = archiveRoot
	if sourceRoot != "" {
		sourceDir = filepath.Join(archiveRoot, filepath.FromSlash(sourceRoot))
		info, statErr := os.Stat(sourceDir)
		if statErr != nil || !info.IsDir() {
			cleanup()
			if statErr != nil {
				return "", "", nil, fmt.Errorf("committed source root %q: %w", sourceRoot, statErr)
			}
			return "", "", nil, fmt.Errorf("committed source root %q is not a directory", sourceRoot)
		}
	}
	return archivePath, sourceDir, cleanup, nil
}

// incompatibleCreateOnlyFlags enforces an explicit allowlist for the mode
// that reserves app metadata without creating a deployment. Any option whose
// only destination is a deployment must fail instead of being silently lost.
func incompatibleCreateOnlyFlags(explicit map[string]bool) []string {
	allowed := map[string]struct{}{
		"create-only": {}, "name": {}, "template": {}, "path": {}, "worktree": {},
		"function": {}, "app": {}, "runtime": {}, "handler": {}, "size": {}, "profile": {},
		"vcpu": {}, "require-authn": {}, "no-require-authn": {}, "platform-tenant-required": {}, "no-platform-tenant-required": {}, "app-protocol": {},
		"execution-mode": {}, "restart-policy": {}, "startup-deadline-s": {}, "max-retries": {},
		"json": {},
	}
	var incompatible []string
	for name := range explicit {
		if _, ok := allowed[name]; !ok {
			incompatible = append(incompatible, "--"+name)
		}
	}
	sort.Strings(incompatible)
	return incompatible
}

// createOrFetchApp resolves an owned app before reserving a new slot. This
// makes redeploy independent of create-admission ordering when the account is
// already at its app cap. A missing app still falls through to CreateApp; a
// 409 then retries the lookup once to cover a concurrent same-account create.
func createOrFetchApp(ctx context.Context, client *Client, req api.CreateAppRequest, requireAuthnPtr *bool, appProtocolPtr *string, publicAuthPtr *api.PublicAuthBlock, resolved ...*api.AppResponse) error {
	return createOrFetchAppWith(ctx, client, req, req, requireAuthnPtr, appProtocolPtr, publicAuthPtr, resolved...)
}

// createOrFetchAppWith creates the app from req, or configures an existing
// one from existingReq, which leaves out defaults meant only for a new app.
func createOrFetchAppWith(ctx context.Context, client *Client, req, existingReq api.CreateAppRequest, requireAuthnPtr *bool, appProtocolPtr *string, publicAuthPtr *api.PublicAuthBlock, resolved ...*api.AppResponse) error {
	setResolved := func(app api.AppResponse) {
		if len(resolved) > 0 && resolved[0] != nil {
			*resolved[0] = app
		}
	}
	existing, err := client.GetApp(ctx, req.Slug)
	if err == nil {
		setResolved(existing)
		return configureExistingApp(ctx, client, existing, existingReq, requireAuthnPtr, appProtocolPtr, publicAuthPtr)
	}
	var ae *APIError
	if !errors.As(err, &ae) || ae.Problem.Status != http.StatusNotFound {
		return err
	}
	created, err := client.CreateApp(ctx, req)
	if err == nil {
		setResolved(created)
		if publicAuthPtr != nil {
			_, err = client.UpdateApp(ctx, req.Slug, api.UpdateAppRequest{PublicAuth: publicAuthPtr})
		}
		return err
	}
	if !errors.As(err, &ae) || ae.Problem.Status != http.StatusConflict {
		return err
	}
	if ae.Problem.Code == api.CodeAppNameUnavailable {
		// app_name_blocklist: nobody holds the name; it is not offered.
		return &slugTakenError{slug: req.Slug, unavailable: true}
	}
	existing, err = client.GetApp(ctx, req.Slug)
	if err != nil {
		return slugInUseError(ctx, client, req.Slug)
	}
	setResolved(existing)
	return configureExistingApp(ctx, client, existing, existingReq, requireAuthnPtr, appProtocolPtr, publicAuthPtr)
}

// slugInUseError explains a CreateApp 409 that the follow-up GetApp cannot
// resolve. The slug belongs to another account, or to one of the caller's
// own deleted apps, which holds its slug until it is purged; the second case
// gets a restore hint instead of a dead end (Hunt 14 H14-93). The lookup is
// best effort: any error falls back to the generic message.
func slugInUseError(ctx context.Context, client *Client, slug string) error {
	if app, err := findDeletedApp(ctx, client, slug); err == nil && app != nil {
		if app.RestoreEligible {
			return &ownDeletedSlugError{msg: fmt.Sprintf("slug %q belongs to an app you deleted%s; restore it with `gregale app restore %s`, free the name now with `gregale app purge %s`, or pick a different --name", slug, deletedAppUntil(app.DeleteGraceUntil, " that can be restored until "), slug, slug)}
		}
		return &ownDeletedSlugError{msg: fmt.Sprintf("slug %q is held by an app you deleted until it is purged%s; free it now with `gregale app purge %s`, or pick a different --name", slug, deletedAppUntil(app.DeleteGraceUntil, " after "), slug)}
	}
	return &slugTakenError{slug: slug}
}

// ownDeletedSlugError is a 409 on create for a slug one of the caller's own
// deleted apps still holds. A deploy that asked for the name gets the
// restore/purge hint; a suffixed alternative held this way is skipped
// (createOrFetchAppWithAlternatives).
type ownDeletedSlugError struct{ msg string }

func (e *ownDeletedSlugError) Error() string { return e.msg }

// slugTakenError is a 409 on create for a slug the caller does not hold:
// another owner has it. A deploy may then take an alternative name
// (createOrFetchAppWithAlternatives).
type slugTakenError struct {
	slug string
	// unavailable: the platform does not offer the name (app_name_blocklist)
	// rather than another owner holding it.
	unavailable bool
}

func (e *slugTakenError) Error() string {
	if e.unavailable {
		return fmt.Sprintf("app name %q is not available; pick a different --name", e.slug)
	}
	return fmt.Sprintf("slug %q is already in use; pick a different --name", e.slug)
}

// findDeletedApp returns the caller's deleted app holding slug, or nil when
// the first 200 inventory rows hold none. An app deleted, restored and
// deleted again lists once per tombstone; the newest comes first.
func findDeletedApp(ctx context.Context, client *Client, slug string) (*api.DeletedAppSummary, error) {
	cursor := ""
	for page := 0; page < 4; page++ {
		list, err := client.ListDeletedApps(ctx, cursor, 50)
		if err != nil {
			return nil, err
		}
		for i := range list.Apps {
			if list.Apps[i].Slug == slug {
				return &list.Apps[i], nil
			}
		}
		if list.NextCursor == "" {
			break
		}
		cursor = list.NextCursor
	}
	return nil, nil
}

func deletedAppUntil(t *time.Time, prefix string) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return prefix + t.UTC().Format("2006-01-02 15:04 UTC")
}

// usageTrafficCell labels the two ADR-046 byte counters, neither of which is
// billed. tx_bytes is the HTTP response bytes the gateway sent to clients;
// net_tx_bytes is what left the app's own network interface. Responses travel
// over vmmd's stream bridge, not that interface, so net is not a superset of
// tx: printing net alone as "egress" showed 0.000 GB for an app that had
// served 0.69 GB of responses (Hunt 14 H14-95).
func usageTrafficCell(txBytes, netTxBytes int64) string {
	const gib = 1024 * 1024 * 1024
	return fmt.Sprintf("responses %.2f GB · outbound %.2f GB", float64(txBytes)/gib, float64(netTxBytes)/gib)
}

// openPublicAuthAfterTokenRemoval is the public_auth change implied by
// --no-require-authn. Paid plans default public_auth to bearer, so dropping
// only the token requirement would leave the URL answering 401; that default
// opens. An access control the owner chose (ip_allowlist, basic,
// internal_only) stays: resetting it opened IP-restricted apps to everyone
// (production-us hunt #5, H5-37).
// requireAuthnStillOnHint explains why opening the public URL did not open
// the app: require_authn (on by default for new apps) is a separate gate
// that still answers 401 without a Gregale bearer token (hunt #6, H5-58).
func requireAuthnStillOnHint(req api.UpdateAppRequest, updated api.AppResponse) string {
	if req.PublicAuth == nil || req.PublicAuth.Mode != api.AppPublicAuthModeOpen || !updated.RequireAuthn {
		return ""
	}
	return "Requests still need a Gregale bearer token: require_authn is on. Pass --no-require-authn to make the app public."
}

// functionConcurrencyDeployHint says when a function_concurrency change
// reaches requests: imaged stamps it into the function's build (ADR-1342),
// so the live deployment keeps its workers until the next deploy.
func functionConcurrencyDeployHint(req api.UpdateAppRequest, updated api.AppResponse) string {
	if req.FunctionConcurrency == nil || updated.Type != "function" {
		return ""
	}
	return fmt.Sprintf("function_concurrency=%d applies from the next deploy; run `gregale deploy` to rebuild %s with it.", *req.FunctionConcurrency, updated.Slug)
}

func openPublicAuthAfterTokenRemoval(current api.AppResponse) *api.PublicAuthBlock {
	switch current.PublicAuth.Mode {
	case "", api.AppPublicAuthModeBearer:
		return &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen}
	default:
		return nil
	}
}

func configureExistingApp(ctx context.Context, client *Client, existing api.AppResponse, req api.CreateAppRequest, requireAuthnPtr *bool, appProtocolPtr *string, publicAuthPtr *api.PublicAuthBlock) error {
	requestedType := req.Type
	if requestedType == "" {
		requestedType = "app"
	}
	if _, problem := api.ValidateExistingAppShape(existing.Type, existing.Runtime, requestedType, req.Runtime); problem != nil {
		problem.Detail = fmt.Sprintf("app %q: %s", req.Slug, problem.Detail)
		return &api.APIError{Problem: *problem}
	}
	if requireAuthnPtr == nil && req.PlatformTenantRequired == nil && appProtocolPtr == nil && publicAuthPtr == nil && req.ResourceProfile == "" &&
		req.ExecutionMode == "" && req.RestartPolicy == "" && req.StartupDeadlineS == 0 && req.MaxRetries == 0 && req.ServiceReplicas == nil &&
		!existingHealthPathDiffers(existing, req.HealthPath) {
		return nil
	}
	if requireAuthnPtr != nil && !*requireAuthnPtr && publicAuthPtr != nil && publicAuthPtr.Mode == api.AppPublicAuthModeOpen {
		publicAuthPtr = openPublicAuthAfterTokenRemoval(existing)
	}
	upd := api.UpdateAppRequest{RequireAuthn: requireAuthnPtr, PlatformTenantRequired: req.PlatformTenantRequired, PublicAuth: publicAuthPtr, AppProtocol: appProtocolPtr}
	if req.ExecutionMode != "" {
		value := req.ExecutionMode
		upd.ExecutionMode = &value
	}
	if req.RestartPolicy != "" {
		value := req.RestartPolicy
		upd.RestartPolicy = &value
	}
	if req.StartupDeadlineS != 0 {
		value := req.StartupDeadlineS
		upd.StartupDeadlineS = &value
	}
	if req.MaxRetries != 0 {
		value := req.MaxRetries
		upd.MaxRetries = &value
	}
	if req.ServiceReplicas != nil {
		upd.ServiceReplicas = req.ServiceReplicas
	}
	if req.ResourceProfile != "" {
		profile := req.ResourceProfile
		upd.ResourceProfile = &profile
	}
	if existingHealthPathDiffers(existing, req.HealthPath) {
		health := req.HealthPath
		upd.HealthPath = &health
	}
	_, err := client.UpdateApp(ctx, req.Slug, upd)
	return err
}

// declaredHealthPath is the health path gregale.yaml's hosting.health names,
// or "" when the source has none or only an inferred one.
func declaredHealthPath(sourceDir string) string {
	profile, err := frameworkprofile.AnalyzeDir(sourceDir)
	if err != nil || !profile.HealthFromConfig {
		return ""
	}
	return profile.HealthPath
}

// existingHealthPathDiffers reports whether a redeploy declares a health path
// (gregale.yaml hosting.health) that the app does not have yet. The edge answers the app's health_path, so a stale value kept
// shadowing a route the new release serves itself. An unnamed path never
// resets it: that stays `gregale app update --health-path`.
func existingHealthPathDiffers(existing api.AppResponse, health string) bool {
	if health == "" {
		return false
	}
	current := existing.Manifest.HealthPath
	if current == "" {
		current = "/healthz"
	}
	return current != health
}

// manifestCronClient is the narrow surface deployManifestTriggers
// reads from the SDK. Splitting it lets the unit test inject a
// recording fake (cmd/gregale/manifest_test.go) without an httptest
// server and without coupling the test to the SDK's full method
// surface. *api.Client satisfies it by structural typing — no
// adapter required at the call site.
type manifestCronClient interface {
	ListCrons(ctx context.Context, slug string) ([]api.CronResponse, error)
	CreateCron(ctx context.Context, slug string, req api.CreateCronRequest) (api.CronResponse, error)
	UpdateCron(ctx context.Context, id string, req api.UpdateCronRequest) (api.CronResponse, error)
	DeleteCron(ctx context.Context, id string) error
	Whoami(ctx context.Context) (api.AccountResponse, error)
}

type manifestQueueBindingClient interface {
	ListQueueBindings(ctx context.Context, slug string) ([]api.QueueBindingResponse, error)
	CreateQueueBinding(ctx context.Context, slug string, req api.CreateQueueBindingRequest) (api.QueueBindingResponse, error)
	UpdateQueueBinding(ctx context.Context, slug, id string, req api.UpdateQueueBindingRequest) (api.QueueBindingResponse, error)
	DeleteQueueBinding(ctx context.Context, slug, id string) error
}

// manifestScalingClient is the narrow surface used to apply the app-level
// scaling declaration after a deployment is accepted. Keeping it separate
// from the cron seam makes the manifest helpers easy to exercise with small
// fakes and avoids coupling trigger tests to app PATCH behavior.
type manifestScalingClient interface {
	GetApp(ctx context.Context, slug string) (api.AppResponse, error)
	UpdateApp(ctx context.Context, slug string, req api.UpdateAppRequest) (api.AppResponse, error)
}

func cliQueueWaitMilliseconds(milliseconds int, duration time.Duration, setMilliseconds, setDuration bool) (int, bool, error) {
	if setMilliseconds && setDuration {
		return 0, false, fmt.Errorf("--max-queue-wait and --max-queue-wait-ms are mutually exclusive")
	}
	if !setDuration {
		return milliseconds, setMilliseconds, nil
	}
	maxWait := time.Duration(api.MaxConcurrencyQueueWaitMS) * time.Millisecond
	if duration < 0 || duration > maxWait {
		return 0, false, fmt.Errorf("--max-queue-wait must be between 0 and %s; got %s", maxWait, duration)
	}
	if duration%time.Millisecond != 0 {
		return 0, false, fmt.Errorf("--max-queue-wait must use whole milliseconds; got %s", duration)
	}
	return int(duration / time.Millisecond), true, nil
}

func cliScalingPolicyPatchWithQueues(ctx context.Context, client interface {
	GetApp(context.Context, string) (api.AppResponse, error)
}, slug, overflow string, maxQueueWaitMS, maxQueueDepth int, setOverflow, setMaxQueueWait, setMaxQueueDepth bool, wakeMaxQueueDepth, wakeMaxQueueWaitSeconds int, setWakeDepth, setWakeWait bool) (*api.ScalingPolicy, error) {
	if setOverflow && overflow != api.ConcurrencyOverflowQueue && overflow != api.ConcurrencyOverflowDrop {
		return nil, fmt.Errorf("--concurrency-overflow must be %q or %q; got %q", api.ConcurrencyOverflowQueue, api.ConcurrencyOverflowDrop, overflow)
	}
	if setMaxQueueDepth && maxQueueDepth < 0 {
		return nil, fmt.Errorf("--max-queue-depth must be >= 0; got %d", maxQueueDepth)
	}
	if setMaxQueueWait && (maxQueueWaitMS < 0 || maxQueueWaitMS > api.MaxConcurrencyQueueWaitMS) {
		return nil, fmt.Errorf("--max-queue-wait-ms must be between 0 and %d; got %d", api.MaxConcurrencyQueueWaitMS, maxQueueWaitMS)
	}
	if setWakeDepth && wakeMaxQueueDepth < 0 {
		return nil, fmt.Errorf("--wake-max-queue-depth must be >= 0; got %d", wakeMaxQueueDepth)
	}
	if setWakeWait && (wakeMaxQueueWaitSeconds < 0 || wakeMaxQueueWaitSeconds > api.WakeQueueMaxWaitSeconds) {
		return nil, fmt.Errorf("--wake-max-queue-wait-seconds must be between 0 and %d; got %d", api.WakeQueueMaxWaitSeconds, wakeMaxQueueWaitSeconds)
	}
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return nil, fmt.Errorf("read app before updating concurrency policy: %w", err)
	}
	policy := scalingPolicyFromApp(app)
	if setOverflow {
		policy.ConcurrencyOverflow = overflow
	}
	if setMaxQueueWait {
		policy.MaxQueueWaitMS = maxQueueWaitMS
	}
	if setMaxQueueDepth {
		policy.MaxQueueDepth = maxQueueDepth
	}
	if setWakeDepth {
		policy.WakeMaxQueueDepth = wakeMaxQueueDepth
	}
	if setWakeWait {
		policy.WakeMaxQueueWaitSeconds = wakeMaxQueueWaitSeconds
	}
	return policy, nil
}

// scalingPolicyFromApp copies the app's scaling policy, or the platform
// default one, for a read-modify-write of some of its fields.
func scalingPolicyFromApp(app api.AppResponse) *api.ScalingPolicy {
	policy := &api.ScalingPolicy{
		MinInstances:      app.MinInstances,
		ScaleOutCooldownS: 5,
		ScaleInCooldownS:  60,
	}
	if app.ScalingPolicy != nil {
		copyPolicy := *app.ScalingPolicy
		if app.ScalingPolicy.Target != nil {
			target := *app.ScalingPolicy.Target
			copyPolicy.Target = &target
		}
		policy = &copyPolicy
	}
	// App.MinInstances is the current canonical floor even when a legacy
	// scaling_policy JSON object omitted the mirrored field.
	policy.MinInstances = app.MinInstances
	fillScalingPolicyCooldowns(policy)
	return policy
}

// errNegativePerInstanceConcurrency rejects --per-instance-concurrency
// below zero before any request (ADR-20261022203523). The upper bound is the
// app's concurrency_per_vm, which the API enforces (ADR-20261101215228).
func errNegativePerInstanceConcurrency(value int) error {
	return fmt.Errorf("--per-instance-concurrency must be >= 0 (0 uses the platform default); got %d", value)
}

// explainPerInstanceConcurrencyRefusal turns the API's dark-launch refusal of
// per_instance_concurrency, which answers like an unknown field so an N-1
// apid and this one agree (ADR-20261022203523), into what it means for the
// caller: the setting is not enabled for this account yet.
func explainPerInstanceConcurrencyRefusal(err error, requested bool) error {
	if requested && err != nil && strings.Contains(err.Error(), "unknown field(s): per_instance_concurrency") {
		const detail = "--per-instance-concurrency is in early access and not enabled for this account"
		const hint = "leave it unset to use the platform default"
		// printErr renders the APIError it finds in the chain, so a wrapped
		// explanation never reached the screen (prod 2026-11-19 showed the
		// raw "unknown field(s)"). Rewrite the problem itself.
		var ae *APIError
		if errors.As(err, &ae) {
			explained := *ae
			explained.Problem.Detail = detail
			explained.Problem.Hint = hint
			return &explained
		}
		return fmt.Errorf("%s; %s (%w)", detail, hint, err)
	}
	return err
}

const manifestTriggerCleanupTimeout = 10 * time.Second

func manifestCronKey(schedule, path string) string {
	return schedule + "\x00" + path
}

func manifestCronRequest(slug string, trigger gregalemanifest.Trigger) api.CreateCronRequest {
	enabled := trigger.IsEnabled()
	timezone := trigger.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	skip := false
	if trigger.SkipIfRunning != nil {
		skip = *trigger.SkipIfRunning
	}
	return api.CreateCronRequest{
		AppID: slug, Schedule: trigger.Schedule, Path: trigger.Path,
		Enabled: &enabled, Timezone: timezone, SkipIfRunning: &skip,
	}
}

// loadWorkflowManifestForDeploy performs the workflow-only preflight before
// the CLI creates or fetches the target app and returns the definitions to
// include in the deployment request.
func loadWorkflowManifestForDeploy(ctx context.Context, client manifestCronClient, cwd string) ([]api.WorkflowSpec, error) {
	if cwd == "" {
		return nil, nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil {
		return nil, err
	}
	if !ok || m == nil {
		return nil, nil
	}
	// Validate the complete manifest before CreateApp. This keeps hosting
	// overrides and trigger typos from leaving a newly-created app behind
	// when the later fan-out would otherwise be the first validation point.
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if len(m.Workflows) == 0 {
		// A present manifest with no workflows is an explicit desired empty
		// set. Preserve non-nil so preview can report removal from the latest
		// deployment rather than treating it as omitted intent.
		return []api.WorkflowSpec{}, nil
	}
	acct, err := client.Whoami(ctx)
	if readRefused(err) {
		// A deploy credential (deploy:write) may not read the account. apid
		// checks the workflows against the plan when it creates the
		// deployment, so the CLI's early check is only skipped
		// (ADR-20261031162858 amendment 1).
		return append([]api.WorkflowSpec{}, m.Workflows...), nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve account plan for workflow manifest: %w", err)
	}
	if err := m.ValidateForPlan(api.Plan(acct.Plan)); err != nil {
		return nil, err
	}
	return append([]api.WorkflowSpec{}, m.Workflows...), nil
}

// loadExtensionSidecarsManifestForDeploy resolves the manifest's companion
// declarations before any deployment mutation. Preset-only companions keep
// their image empty here; apid resolves the operator-pinned digest.
func loadExtensionSidecarsManifestForDeploy(ctx context.Context, client manifestCronClient, cwd string) (api.Sidecars, error) {
	if cwd == "" {
		return nil, nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil {
		return nil, err
	}
	if !ok || m == nil || (len(m.Companions) == 0 && len(m.Extensions) == 0) {
		return nil, nil
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	acct, err := client.Whoami(ctx)
	if readRefused(err) {
		// As for workflows: a deploy credential skips the early plan check
		// and apid decides (ADR-20261031162858 amendment 1).
		return m.ToSidecars()
	}
	if err != nil {
		return nil, fmt.Errorf("resolve account plan for companion manifest: %w", err)
	}
	if err := m.ValidateForPlan(api.Plan(acct.Plan)); err != nil {
		return nil, err
	}
	return m.ToSidecars()
}

// validateSingleAppManifestTargets prevents the single-app deploy path from
// silently dropping declarations it cannot apply. Project deploy owns
// cross-workload and unified broker-trigger reconciliation; the direct path
// currently supports only cron triggers for its selected slug.
func validateSingleAppManifestTargets(cwd, slug string) error {
	if cwd == "" {
		return nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil {
		return err
	}
	if !ok || m == nil {
		return nil
	}
	if err := m.Validate(); err != nil {
		return err
	}
	for i, trigger := range m.Triggers {
		if !trigger.Targets(slug) {
			return fmt.Errorf("trigger %d targets app %q, but this single-app deploy targets %q; fix the app name or use --project", i+1, trigger.App, slug)
		}
		if trigger.Kind != gregalemanifest.TriggerKindCron && trigger.Kind != gregalemanifest.TriggerKindRealtime {
			return fmt.Errorf("trigger %d uses kind %q; deploy reconciles cron and realtime manifest triggers only; pass --no-triggers and create it with `gregale trigger create` after deployment", i+1, trigger.Kind)
		}
	}
	for i, route := range m.AsyncRoutes {
		if route.App != slug {
			return fmt.Errorf("async_routes entry %d targets app %q, but this single-app deploy targets %q; fix the app name or use --project", i+1, route.App, slug)
		}
	}
	for i, route := range m.Routes {
		if route.To != slug {
			return fmt.Errorf("routes entry %d sends traffic to app %q, but this single-app deploy targets %q; fix `to` or use --project", i+1, route.To, slug)
		}
	}
	printManifestWarnings(m)
	return nil
}

// printManifestWarnings reports manifest problems that do not block a deploy.
func printManifestWarnings(m *gregalemanifest.Manifest) {
	for _, warning := range m.TemplatedPathWarnings() {
		_, _ = fmt.Fprintf(osStderr, "warning: gregale.yaml %s\n", warning)
	}
}

// validateProjectManifestConfig rejects app-only declarations that the
// multi-workload planner cannot safely fan out. Failing explicitly is safer
// than silently applying only triggers while ignoring a scaling block.
func validateProjectManifestConfig(cwd string) error {
	if cwd == "" {
		return nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil {
		return err
	}
	if !ok || m == nil {
		return nil
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := m.AppRequiredForRealtimeTriggers(); err != nil {
		return err
	}
	if m.Scaling != nil {
		return errors.New("scaling is supported on single-app deploys; configure each workload separately after project apply")
	}
	if m.RetryPolicy != nil {
		return errors.New("retry_policy is supported on single-app deploys; configure each workload separately after project apply")
	}
	printManifestWarnings(m)
	for _, warning := range projectManifestDatabaseWarnings(m) {
		_, _ = fmt.Fprintf(osStderr, "warning: gregale.yaml %s\n", warning)
	}
	return nil
}

// projectManifestDatabaseWarnings names the databases: entries a project
// deploy leaves unattached. Only a single-app deploy attaches them
// (deployManifestPostgresBindings); a project deploy used to drop them
// without a word, so its apps started with no database credential.
func projectManifestDatabaseWarnings(m *gregalemanifest.Manifest) []string {
	var out []string
	for _, dependency := range m.Databases {
		app := dependency.App
		if app == "" {
			app = "<app>"
		}
		command := "gregale postgres attach " + dependency.Database + " " + app
		if dependency.EnvironmentKey != "" {
			command += " --env " + dependency.EnvironmentKey
		}
		if dependency.Access != "" {
			command += " --access " + dependency.Access
		}
		out = append(out, fmt.Sprintf("databases: a project deploy does not attach %s; after it applies, run `%s` and redeploy that app",
			dependency.Database, command))
	}
	return out
}

// deployManifestQueueBindings reconciles the optional queue_bindings block as
// desired state. Binding identity is the stable name; queue_name changes are
// PATCHed in place so the consumer/autoscaling controller keeps its binding id.
func deployManifestQueueBindings(ctx context.Context, client manifestQueueBindingClient, slug, cwd string, sourceDeploy ...bool) error {
	if cwd == "" {
		return nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil || !ok || m == nil || m.QueueBindings == nil {
		return err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if len(sourceDeploy) != 0 && sourceDeploy[0] {
		if status, ok := client.(interface {
			GetPostgresChanges(context.Context, string) (api.PostgresChangesResponse, error)
		}); ok {
			_, err := status.GetPostgresChanges(ctx, slug)
			var remote *api.APIError
			switch {
			case err == nil:
				return nil // The release owns queue changes for configured capture.
			case errors.As(err, &remote) && remote.Problem.Code == "postgres_changes_not_found":
				if m.PostgresChanges != nil {
					return nil // The first release will provision its capture queue.
				}
			case errors.As(err, &remote) && remote.Problem.Code == api.CodeForbidden:
				// Deploy-only tokens can submit the manifest. Source intake
				// decides whether its queues can change before rollout.
				return nil
			case errors.As(err, &remote) && (remote.Problem.Status == http.StatusNotFound ||
				remote.Problem.Code == "postgres_changes_unavailable" || remote.Problem.Code == api.CodePlanFeatureGated):
				// The destination has no Postgres Changes support.
			default:
				return fmt.Errorf("read Postgres Changes before applying queue bindings: %w", err)
			}
		}
	}
	mode, class := manifestQueueBindingDefaults(m)
	return reconcileQueueBindings(ctx, client, slug, m.QueueBindings, mode, class)
}

// manifestQueueBindingDefaults is the mode and workload class an app's
// queue_bindings take when an entry omits them, as the server defaults them:
// a function app (a `function:` block) consumes by push as an HTTP workload,
// like an entry under `functions:`; every other app pulls as a worker. A
// function app's bindings used to default to pull/worker and failed with
// "workload_class \"worker\" does not match app workload class \"http\"".
func manifestQueueBindingDefaults(m *gregalemanifest.Manifest) (string, string) {
	if m != nil && m.Function != nil {
		return "push", "http"
	}
	return "pull", "worker"
}

// reconcileQueueBindings makes an app's default-environment queue bindings
// match bindings, by name. An omitted mode or workload class takes the
// caller's default: pull/worker for an app, push/http for a function.
func reconcileQueueBindings(ctx context.Context, client manifestQueueBindingClient, slug string, bindings []gregalemanifest.QueueBinding, defaultMode, defaultClass string) error {
	existing, err := client.ListQueueBindings(ctx, slug)
	if err != nil {
		return fmt.Errorf("list existing queue bindings: %w", err)
	}
	existingByName := make(map[string]api.QueueBindingResponse, len(existing))
	for _, row := range existing {
		if row.Environment != "" {
			continue
		}
		existingByName[row.Name] = row
	}
	desired := make(map[string]gregalemanifest.QueueBinding, len(bindings))
	for _, binding := range bindings {
		desired[binding.Name] = binding
	}
	for _, row := range existing {
		if row.Environment != "" {
			continue
		}
		if _, keep := desired[row.Name]; !keep {
			if err := client.DeleteQueueBinding(ctx, slug, row.ID); err != nil {
				return fmt.Errorf("delete stale queue binding %s: %w", row.Name, err)
			}
		}
	}
	for _, binding := range bindings {
		mode := binding.Mode
		if mode == "" {
			mode = defaultMode
		}
		class := binding.WorkloadClass
		if class == "" {
			class = defaultClass
		}
		maxConcurrency := binding.MaxConcurrency
		if maxConcurrency == 0 {
			maxConcurrency = 1
		}
		enabled := true
		if binding.Enabled != nil {
			enabled = *binding.Enabled
		}
		retry := (*api.RetryPolicyDTO)(nil)
		if binding.RetryPolicy != nil {
			retry = &api.RetryPolicyDTO{MaxAttempts: binding.RetryPolicy.MaxAttempts, BaseSeconds: binding.RetryPolicy.BaseSeconds, MaxSeconds: binding.RetryPolicy.MaxSeconds, JitterSeconds: binding.RetryPolicy.JitterSeconds}
		}
		current, exists := existingByName[binding.Name]
		if !exists {
			if _, err := client.CreateQueueBinding(ctx, slug, api.CreateQueueBindingRequest{Name: binding.Name, QueueName: binding.QueueName, Mode: mode, WorkloadClass: class, Enabled: &enabled, MaxConcurrency: maxConcurrency, RetryPolicy: retry}); err != nil {
				return fmt.Errorf("create queue binding %s: %w", binding.Name, err)
			}
			continue
		}
		retryChanged := retry != nil && !queueBindingRetryPolicyEqual(current.RetryPolicy, retry)
		if current.QueueName == binding.QueueName && current.Mode == mode && current.WorkloadClass == class && current.Enabled == enabled && current.MaxConcurrency == maxConcurrency && !retryChanged {
			continue
		}
		if _, err := client.UpdateQueueBinding(ctx, slug, current.ID, api.UpdateQueueBindingRequest{QueueName: &binding.QueueName, Mode: &mode, WorkloadClass: &class, Enabled: &enabled, MaxConcurrency: &maxConcurrency, RetryPolicy: retry}); err != nil {
			return fmt.Errorf("update queue binding %s: %w", binding.Name, err)
		}
	}
	return nil
}

func queueBindingRetryPolicyEqual(a, b *api.RetryPolicyDTO) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.MaxAttempts == b.MaxAttempts && a.BaseSeconds == b.BaseSeconds && a.MaxSeconds == b.MaxSeconds && a.JitterSeconds == b.JitterSeconds
}

// templateFunctionConfig returns the wire defaults for templates whose
// source is a function handler. The same values are recorded in each
// template's gregale.yaml so a materialized project and a direct template
// deploy select the same runtime and handler.
func templateFunctionConfig(name string) (runtime, handler string, ok bool) {
	switch name {
	case "function-node":
		return runtimeNode22, defaultTemplateHandler, true
	case "function-node24":
		return runtimeNode24, defaultTemplateHandler, true
	case "function-python":
		return runtimePython312, defaultTemplateHandler, true
	case "function-python313":
		return runtimePython313, defaultTemplateHandler, true
	case "function-go":
		// The Go handler is a static binary; the wire handler value is
		// vestigial, but the deploy API still requires it to be non-empty.
		return runtimeGo124, "handler.go", true
	case "function-rust", "agent-infinity-rust":
		// ADR-987: built from the template's Dockerfile; the handler value
		// is vestigial, but the deploy API requires it to be non-empty.
		return runtimeBinary, "handler", true
	case "cron-worker", "event-worker", "queue-worker", "agent-stateless-node", "agent-team-node":
		return runtimeNode22, defaultTemplateHandler, true
	default:
		return "", "", false
	}
}

// cmdDeployTarball implements `gregale deploy` (image / tarball / repo
// / template / zero-config). Zero-config (issue #313) packs the selected source directory
// and proceeds down the --tarball path. Issue #737 / ADR-083 added the
// function-vs-app auto-detect on the zero-config path and the
// --function / --app explicit-shape flags.
//
// `--template NAME` materializes one of the embedded starter
// projects (cmd/gregale/templates/embed.go) into a tempdir, tars+gzip it,
// and proceeds down the --tarball path. For the function templates
// we force --runtime / --handler so the runner wires up correctly without
// the customer having to know those flags.
func cmdDeployTarball(args []string) int {
	defer pinActiveProfile()()
	if len(args) > 0 && args[0] == "check" {
		return cmdDeployCheck(args[1:])
	}
	if len(args) > 0 && args[0] == "resolve-contract" {
		return cmdProjectMigrationRecovery(args[1:])
	}
	if len(args) > 0 && (args[0] == "abort" || args[0] == "recover" || args[0] == "status" || args[0] == "contract") {
		return cmdProjectDeployControl(args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "retry" {
		return cmdDeployRetry(context.Background(), args[1:])
	}
	if len(args) > 0 && args[0] == "resume" {
		return cmdDeployResume(context.Background(), args[1:])
	}
	return cmdDeployTarballToExisting(context.Background(), args, false)
}

// deployExecution lets long-lived CLI workflows own cancellation and observe
// the deployment ID as soon as the upload has been accepted. Ordinary
// `gregale deploy` calls leave both fields unset and retain the signal-driven
// behavior below.
type deployExecution struct {
	projectRetry     map[string]string
	projectPlan      func(context.Context, *Client, api.PlanResponse) error
	confirmProject   func(api.PlanResponse) (bool, error)
	onProjectAttempt func(string) error
	onProjectApply   func(api.ApplyResponse) error
	skipProjectLink  bool // The guided session persists its own verified source context.
	onQueued         func(api.DeploymentResponse)
	onReceipt        func(*DeployReceipt) int
	attemptID        string
	onSessionSaved   func(string) error
	resumeCommand    string
	onSubmission     func(deploySubmission) error
	onUploadSession  func(deployUploadIdentity) error
	onSourceSync     func(time.Duration, error)
	onStage          func(string, string, int64, string)
	onTerminal       func(api.DeploymentResponse) int
	onWaitEnd        func()
	onFailure        func(api.DeploymentResponse, string, string)
	onError          func(error)
	resolveApp       func(context.Context, *Client, api.CreateAppRequest) (api.AppResponse, error)
	prefixBuildLogs  bool
	compactProgress  bool // Guided sessions own their review and progress display.
	streamLogsOnJSON bool
	developerSource  *devSourceSyncState
	// devBuildNow opts developer-source syncs out of build coalescing
	// (ADR-20261021221906); untilDevPatched finishes a sync whose build was deferred
	// behind its live patch, and reports false to follow the build instead.
	devBuildNow     bool
	untilDevPatched func(context.Context, api.DeploymentResponse) (int, bool)
	// overrideEnv carries non-secret values that belong only to the new
	// deployment revision. MCP hosting uses it to pin a candidate catalog.
	overrideEnv map[string]string
	// replaces is the serving deployment a zero-traffic candidate is meant to
	// replace. It is part of the derived retry key, so repeating a deploy that
	// was promoted builds a new candidate instead of replaying the live one.
	replaces string
	// livenessProbe replaces the plan-default /healthz liveness probe on a
	// tarball deploy. The Data API sends /livez: its /healthz reports SQL
	// readiness, which a busy pool or a database blip fails without the
	// process being wedged.
	livenessProbe       *api.DeploymentLivenessProbe
	extraSourceExcludes []string
	// Long-lived sessions can finish the same source doctor checks before
	// presenting their review. Reuse that result instead of repeating prose
	// that cannot see the session's validated secrets-file keys.
	sourcePreflightChecked bool
}

func (e deployExecution) notifyQueued(dep api.DeploymentResponse) {
	if e.onQueued != nil {
		e.onQueued(dep)
	}
}

// cmdDeployTarballToExisting is the shared deploy implementation. `gregale
// dev` has already reserved its preview app, so it skips the create-or-fetch
// probe; this also avoids incorrectly tripping the app-count quota while
// redeploying an existing developer environment.
func cmdDeployTarballToExisting(ctx context.Context, args []string, existingApp bool, executions ...deployExecution) (exitCode int) {
	// The preflight flag is package-global because the packer lives in a
	// separate file. Reset it per invocation so a previous strict deploy
	// cannot suppress scans in the next CLI command or test.
	doctorPreflightRan = false
	execution := deployExecution{}
	if len(executions) > 0 {
		execution = executions[0]
	}
	if len(execution.projectRetry) > 0 {
		ctx = api.ContextWithProjectRetry(ctx, execution.projectRetry)
	}
	doctorPreflightRan = execution.sourcePreflightChecked
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	developerSync := execution.developerSource
	anonymousDeploySession = nil
	defer func() {
		if exitCode == 0 {
			printAnonymousClaimNotice(osStderr)
		}
	}()
	fs := newFlagSet("deploy", flag.ContinueOnError)
	image := fs.String("image", "", "digest-pinned image reference")
	localImageName := fs.String("local-image", "", "deploy a linux/amd64 image from this machine's Docker without a registry")
	localImages := fs.Bool("local-images", false, "deploy a Compose project from local Docker: build its build: services locally and upload them, with image: tags that exist only on this machine")
	bootLocalImage := fs.Bool("boot", false, "with --local-image (or --local-images: the whole Compose project), first run it with local Docker and stop the deploy if it crashes, listens on the wrong address, runs out of memory or fails its HTTP or gRPC health check")
	bootEnvFile := fs.String("boot-env-file", "", "with --boot, KEY=VALUE lines for the local boot only, docker env-file format; nothing in it is uploaded")
	dockerConfigPath := fs.String("docker-config", "", "with --image, save the credential `docker login` stored for the image's registry to the app; in a Compose project, send its image services' registry credentials and save them to the project (an atomic release also pins tags with it, default ~/.docker)")
	imageArchivePath := fs.String("image-archive", "", "deploy a linux/amd64 image from a `docker save` archive without a registry")
	tarball := fs.String("tarball", "", "path to source archive (tar.gz)")
	sourcePath := fs.String("path", "", "deploy this source directory (relative to the current directory)")
	sourceMode := fs.String("source", "auto", "local source to deploy: auto, head, or worktree")
	worktree := fs.Bool("worktree", false, "deploy the selected source directory from the working tree, including local changes")
	anonymous := fs.Bool("anonymous", false, "deploy without an account when not logged in; prints a link a person opens to claim the app")
	// Issue #739 / ADR-092: --repo pairs with --ref to drive the
	// headless source-ref deploy (server-side foundation lives in
	// cmd/apid/handlers_source_ref.go). The previous M7.5 dashboard
	// browser flow is deleted in PR-B; --repo without --ref is an
	// explicit 1-exit error.
	repo := fs.String("repo", "", "GitHub repo to deploy from (owner/name)")
	ref := fs.String("ref", "", "git ref for --repo (branch, tag, or 40-char SHA)")
	sourceBranch := fs.String("source-branch", "", "branch that produced a pinned --ref; reject promotion if it moves")
	bindingRepo := fs.String("repository", "", "GitHub owner/name to bind to a project")
	installID := fs.Int64("install-id", 0, "GitHub installation id for a project binding")
	productionBranch := fs.String("production-branch", "main", "production branch for a project binding")
	// Issue #270: --github emits a copy-paste-ready GitHub Actions
	// workflow snippet to stdout and exits 0. It does not authenticate or
	// write files; --pin-action explicitly resolves the public Action tag.
	// See cmd_deploy_github.go for the snippet body.
	githubSnippet := fs.Bool("github", false, "emit a GitHub Actions workflow snippet for the Gregale deploy action")
	pinnedActionSHA := fs.String("pinned-sha", "", "with --github only, pin the generated deploy Action to this full 40-character commit SHA")
	pinGithubAction := fs.Bool("pin-action", false, "with --github only, resolve the current v0 Action tag to its commit SHA")
	templateName := fs.String("template", "", "start from an embedded template (run with a bad value to see available names)")
	dockerfile := fs.Bool("dockerfile", false, "build with the supplied Dockerfile inside --tarball")
	issueSourceMaps := fs.String("issue-source-maps", "", "portable manifest path inside the selected source root; requires zero production traffic")
	issueSourceMapDirectory := fs.String("issue-source-map-directory", "", "deployed bundle directory corresponding to the manifest's directory (for example /app/dist)")
	runtime := fs.String("runtime", "", "function runtime (node22|python312|go124|go124-alpine|node24|python313|binary)")
	handler := fs.String("handler", "", "function handler (e.g. handler.handler)")
	name := fs.String("name", "", "app name (default: selected source directory, or current directory)")
	profile := new(string)
	resourceSizeFlag(fs, profile, "named app resource size: micro|small|medium|large|xlarge")
	vcpu := fs.Int("vcpu", 0, "assert the guest vCPU count, one per GB of RAM (omit to use the size's)")
	executionMode := fs.String("execution-mode", "", "app lifecycle mode: request|service|worker|job")
	restartPolicy := fs.String("restart-policy", "", "restart policy: no|on-failure|always|unless-stopped")
	startupDeadlineS := fs.Int("startup-deadline-s", 0, "maximum startup deadline in seconds (0 = plan default)")
	maxRetries := fs.Int("max-retries", 0, "maximum lifecycle restart attempts (0 = plan default)")
	// Issue #737 / ADR-083: explicit shape override. Without either flag
	// the CLI auto-detects from the cwd (handler.*-only → function,
	// otherwise app). With --function or --app, detection is skipped.
	// Mutually exclusive — silently mixing is exactly the bug this ADR
	// fixes. The --function path requires --runtime (or accepts the
	// default "handler.handler" wire value if --handler is unset).
	function := fs.Bool("function", false, "deploy as a function (single handler.* file); skips cwd auto-detection")
	app := fs.Bool("app", false, "deploy as an app (Railpack framework); skips cwd auto-detection and clears --runtime/--handler")
	// Phase 3 (repo decomposition) — one-key provision flags. Presence
	// of --only or --project-slug short-circuits the existing CreateApp
	// + DeployTarball path and routes through ScanProject →
	// ApplyProjectPlan. --project is the discoverable opt-in for the
	// same path when the project slug should be derived from --name or
	// the selected source; explicit --project-slug remains available for
	// stable CI names. --yes / --json are absorbed by the global
	// json_flag.go layer and live alongside the others so a single
	// `gregale deploy --tarball X --yes --json --project-slug S` works.
	yes := fs.Bool("yes", false, "skip the apply confirmation prompt")
	deployOnly := fs.String("only", "", "comma-separated workloads to apply; retain unselected project workloads")
	// ADR-124 inverse-allowlist. Mutex with --only (server rejects
	// overlap with code='exclude_only_overlap' but the CLI short-
	// circuits so the operator gets the error pre-flight).
	deployExclude := fs.String("exclude", "", "comma-separated workload names to omit from the apply set (ADR-124)")
	// ADR-124 ship-blocker #4 (PR-followup): when --exclude
	// produced a destructive subset (Removed non-empty), print a
	// one-line warning before the plan view. The full WillDeploy /
	// Skipped / Unaffected / Removed partition is opt-in via
	// --show-affected so the default render stays terse; the warn
	// is the nudge that drives the operator to re-run with the
	// flag when a soft-delete is in play. ADR §3 documents this
	// as "warning + show-affected opt-in" (not auto-promote).
	deployShowAffected := fs.Bool("show-affected", false, "render the WillDeploy + Skipped + Unaffected + Removed partition (ADR-124)")
	// ADR-124 follow-up #3 (PR-B commit 5): --persist-exclude is the
	// write-side complement to --exclude. When set, the operator's
	// excluded slugs are recorded into deployment_scope_exclusions
	// on a successful apply; subsequent deploys without --exclude
	// honor the persisted set automatically (the apply path folds
	// them into the engine call's excludeList, see
	// cmd/apid/scan_service.go::scanService apply-time fallback).
	// Default OFF — the operator's intent is explicit. The audit
	// log (kind=project.scope.excluded) is the durable record beyond
	// the 90-day active window; ADR-127 §1 documents the no-FK
	// posture.
	deployPersistExclude := fs.Bool("persist-exclude", false, "record --exclude slugs into deployment_scope_exclusions for future deploys (ADR-124 follow-up #3)")
	workerHealthProjectDeploy := fs.Bool("worker-health", false, "require real worker delivery health before finalizing; requires --workers")
	stabilizeProjectDeploy := fs.Bool("stabilize", false, "monitor health for ten minutes after progressive rollout succeeds")
	progressiveProjectDeploy := fs.Bool("progressive", false, "progressively route 5%, 25%, then 100%; requires --atomic --verify --config-file")
	workersProjectDeploy := fs.Bool("workers", false, "include one existing push-queue worker in the atomic verified project release")
	migrateProjectDeploy := fs.Bool("migrate", false, "run one backward-compatible release command before atomic cutover; requires --atomic --verify")
	releaseSecretsFile := fs.String("release-secrets-file", "", "rotate complete production secret snapshots with an atomic verified HTTP release")
	releaseSecretRequestID := fs.String("release-secrets-request-id", "", "reuse the printed encrypted staging request after an uncertain response")
	releaseConfigFile := fs.String("config-file", "", "non-secret workload env JSON to activate with code; requires --atomic --verify")
	verifyProjectDeploy := fs.Bool("verify", false, "verify an atomic project release with configured route probes and automatically roll back regressions")
	addProjectServices := fs.Bool("add-services", false, "reserve new HTTP services and publish them with the atomic project release")
	safeProjectDeploy := fs.Bool("atomic", false, "build an existing HTTP project at zero traffic, then atomically publish its ready release")
	projectDeploy := fs.Bool("project", false, "deploy all detected workloads as one project (slug defaults from --name or source)")
	projectSlug := fs.String("project-slug", "", "kebab slug for the project (triggers one-key provision)")
	appSlugPrefix := fs.String("prefix", "", "name the project's new apps <prefix><service>, e.g. --prefix shop- (overrides x-gregale-slug-prefix)")
	adoptApps := fs.Bool("adopt", false, "move your standalone apps named like new services into the project instead of failing")
	// --environment targets a registered project environment. The server
	// resolves the name to the deployment scope after checking the app's
	// project registry; omitted preserves the legacy default scope.
	environment := fs.String("environment", "", "registered project environment to deploy to (for example staging)")
	// SAFE-RELEASES production-leveling Stream F: canary ladder
	// selectors. --canary-preset picks a catalog entry
	// (none/slow/balanced/aggressive/1-10-50-100/adaptive) or "custom";
	// --canary-stages is a comma-separated
	// "percent@duration" list (e.g. "1@30s,10@2m,100@0s")
	// required only when --canary-preset=custom. The CLI parses
	// + validates BEFORE the network round-trip so a typo
	// surfaces as an exit-2 error instead of a 422.
	rolloutChoice := fs.String("rollout", "", "how this release reaches traffic: safe (adaptive canary with rollback; waits for 100%), fast (5% -> 50% -> 100%) or immediate (all at once); default: the app's release policy")
	canaryPreset := fs.String("canary-preset", "", "deprecated: use --rollout. Canary preset name (none|slow|balanced|aggressive|1-10-50-100|adaptive|custom)")
	canaryStages := fs.String("canary-stages", "", "deprecated: use --rollout; still the way to run a custom ladder with --canary-preset=custom (e.g. \"1@30s,10@2m,100@0s\")")
	var audienceFlags canaryAudienceFlags
	fs.StringVar(&audienceFlags.who, "canary-audience", "", "release to these customers first, then to everyone in stages: customer:ID, customer:ref:REF, plan:NAME or cohort:KEY, comma separated")
	fs.StringVar(&audienceFlags.duration, "canary-audience-for", "", "how long only the chosen customers get the release, 5m to 24h (default 1h); it also waits for 20 of their requests")
	safeDeploy := fs.Bool("safe", false, "deprecated: use --rollout safe")
	// Issue #560: per-deployment require_authn opt-in (Cloud Run
	// --no-allow-unauthenticated analogue). Same flag pair as
	// cmdApp / cmdAppScale. Mirrors the --warm-snapshot /
	// --no-warm-snapshot pattern: positive and explicit-negative
	// are both opt-in (so customers can flip either way without a
	// separate set-true / set-false command); the unset value
	// (no flag) is the global default of false. The plan gate
	// (Pro/Scale only) is enforced server-side at the apid PATCH
	// + CreateApp handlers, so Free/Hobby customers get the same
	// 403 plan_require_authn_not_allowed whether they reach the
	// gate through `gregale deploy --require-authn` or `gregale
	// app <slug> --require-authn`.
	requireAuthn := fs.Bool("require-authn", false, "require Authorization: Bearer <token> on every request (Pro/Scale only)")
	noRequireAuthn := fs.Bool("no-require-authn", false, "drop the token requirement; a bearer-protected public URL opens, an IP allowlist, basic auth or internal_only setting stays")
	platformTenantRequired := fs.Bool("platform-tenant-required", false, "require verified platform tenant identity on app traffic")
	noPlatformTenantRequired := fs.Bool("no-platform-tenant-required", false, "allow app traffic without platform tenant identity")
	// ADR-124: per-app wire-protocol selector (PATCH path).
	// Same single-string flag shape as the CREATE path above.
	// Empty value = no change (the Set bit in UpdateAppParams
	// is unset, so the SQL keeps the existing value).
	appProtocol := fs.String("app-protocol", "", "wire-protocol selector: http1|http2|grpc (omit to leave unchanged)")
	healthcheckPath := fs.String("healthcheck-path", "", "startup readiness HTTP path (for example /readyz)")
	healthcheckGRPC := fs.Bool("healthcheck-grpc", false, "use standard gRPC health for startup readiness")
	healthcheckGRPCService := fs.String("healthcheck-grpc-service", "", "service name for --healthcheck-grpc; empty checks the overall server")
	readinessPath := fs.String("readiness-path", "", "steady-state readiness HTTP path: an instance that fails it leaves routing until it passes, without a restart (for example /ready)")
	// Issue #556 PR-A: per-deployment traffic-split weight. Sentinel
	// value -1 = "unset" — `fs.Int` doesn't have a
	// pointer type, so the explicit `fs.Visit` check below
	// distinguishes "absent" from "explicit zero". The handler
	// validates [0, 100] on the request path; we just thread the
	// pointer through.
	trafficPercent := fs.Int("traffic-percent", -1, "split weight for this deployment (0-100; -1 = the app release policy)")
	noTraffic := fs.Bool("no-traffic", false, "stage the deployment with 0% production traffic and print its preview URL")
	var queueCanaryBindings stringListFlag
	fs.Var(&queueCanaryBindings, "queue-canary-binding", "declare safe handler-completion support for a manifest push HTTP binding (repeatable; this deployment only)")
	acceptMigrationRisks := fs.Bool("accept-migration-risks", false, "preview: deploy although the app blocks risky SQL migrations")
	acceptAPIChanges := fs.Bool("accept-api-changes", false, "preview: deploy although the app blocks API changes that break clients")
	mcpTaskMigrationOverride := fs.Bool("mcp-task-migration-override", false, "allow this deployment to replace incompatible MCP task workers once")
	overrideFreeze := fs.String("override-freeze", "", "release to production during a deploy freeze; the reason is audited (ADR-20261019071733)")
	releaseAtFlag := fs.String("at", "", "build now and start the production rollout at this time; freezes are checked then")
	releaseNotifyFlag := fs.String("release-notify", "", "Slack or email channels told when a scheduled release starts or cannot start (with --at)")
	rollbackOn5xx := fs.Bool("rollback-on-5xx", false, "automatically roll back after repeated first-wake 5xx responses")
	disableStartupCPUBoost := fs.Bool("disable-startup-cpu-boost", false, "disable the temporary CPU boost during VM startup")
	// Issue #791 PR-C / ADR-090: skip the `gregale.yaml` triggers fan-out.
	// The flag is the explicit opt-out; without it, a present
	// gregale.yaml with a `triggers:` block is applied after app
	// provisioning (and before the deploy body ships) — see
	// deployManifestTriggers. The source-ref path stages against its
	// already-existing app before posting its JSON request.
	noTriggers := fs.Bool("no-triggers", false, "skip `gregale.yaml` trigger and async-route changes")
	// Deployment completion is wait-by-default for compatibility with the
	// existing deploy command; --no-wait returns once apid queues the
	// deployment so CI and scripts can continue immediately.
	waitDeploy := fs.Bool("wait", false, "wait for readiness; projects also wait for rollout and configuration (default)")
	noWaitDeploy := fs.Bool("no-wait", false, "return after the deployment is queued")
	// --create-only reserves the app metadata without uploading a deployment.
	// This supports service templates whose secrets must be configured before
	// their first process starts, while reusing the normal shape/runtime path.
	createOnly := fs.Bool("create-only", false, "create or reserve the app without uploading a deployment")
	waitTimeoutSeconds := secondsOrDurationFlag(fs, "timeout", defaultDeployWaitTimeoutSeconds, fmt.Sprintf("maximum wait (seconds or a duration such as 10m) for deploy completion (default %d)", defaultDeployWaitTimeoutSeconds))
	idempotencyKey := fs.String("idempotency-key", "", "stable logical retry key for this deployment (optional)")
	// Hosted MCP passes this only when retrying one approved upload commit.
	resumeUploadID := fs.String("resume-upload-id", "", "require this existing resumable upload on retry")
	firstDeployTarget := fs.String("first-deploy-target", "", "bind a hosted first deploy to a new or previously reviewed app identity")
	// --secret-scan toggles the pkg/secretscan pre-pack pass that
	// drops credential-shaped lines (Stripe live keys, GitHub PATs, AWS
	// access keys, OpenAI, Anthropic, Google API, PEM private keys, and
	// Shannon-entropy-flagged unknowns) from .env* files before they are
	// sealed into the upload tarball. Default ON because the failure mode
	// (a Stripe key committed to .env.production by accident) ships a
	// secret to the customer's running microVM where it's far harder to
	// detect. Override with `--secret-scan=off` for local dev sandboxes
	// that genuinely need to pass a Stripe test key at boot — the server
	// still receives whatever the CLI ships.
	secretScan := fs.String("secret-scan", "on", "scan .env* files for known credential patterns before packing (on|off; default on)")
	secretsFile := fs.String("secrets-file", "", "read KEY=VALUE pairs and seal them before the first deployment")
	// PR-0 of the deploy-diff cluster (see docs/adr/ draft):
	// gregale deploy --diff renders what the deploy would change
	// against the live state and exits per the gate. --json emits
	// the stable wire shape; --strict (default) blocks on schema
	// break / quota violation / missing required env; --lenient
	// exits 0 even on breaks (still renders them). --server-diff
	// routes the baseline + projection through apid's
	// POST /v1/apps/{slug}/diff (PR-1), not the SDK client
	// locally. The flag pair --strict / --lenient mirrors the
	// existing --require-authn / --no-require-authn mutex shape
	// at commands2.go:791-799.
	diff := fs.Bool("diff", false, "preview what would change without deploying")
	// `--dry-run` is the discoverable deploy-preflight spelling. Keep
	// `--diff` as the compatibility spelling, but make the intent clear
	// to users who are asking "will this deploy work?" rather than
	// inspecting a state diff. Both paths are strictly read-only: no
	// CreateApp, upload, deployment, or other write is allowed after the
	// authenticated client is acquired.
	dryRun := fs.Bool("dry-run", false, "run deploy preflight without uploading or changing remote state")
	eventFixtures := fs.String("event-fixtures", "", "compare active and proposed event routing using a local JSON fixture file")
	eventHistoryFrom := fs.String("event-history-from", "", "inclusive platform acceptance timestamp for retained-event routing impact")
	eventHistoryUntil := fs.String("event-history-until", "", "exclusive platform acceptance timestamp for retained-event routing impact")
	eventHistoryLimit := fs.Int("event-history-limit", api.EventReplayPreviewPageDefault, "maximum retained events examined for routing impact")
	maxEventLoss := fs.Int("max-event-loss", 0, "fail a deploy preview if retained-event losses exceed this budget or the scan is inconclusive")
	postgresCapacity := fs.Bool("postgres-capacity", false, "review PostgreSQL rollout overlap with a single-app dry run")
	postgresPoolMax := fs.Int64("postgres-pool-max", 0, "candidate connections per replica per bound database for the PostgreSQL rollout check")
	explainFiles := fs.Bool("explain-files", false, "with --dry-run, inspect local payload files and exclusion rules without login or remote calls")
	// --plan is the local, no-auth preview for the simple stateless app path.
	// Unlike --dry-run/--diff it does not compare remote state or call apid; it
	// only resolves framework, listener, resource, and state defaults.
	simplePlan := fs.Bool("plan", false, "show the simple stateless app plan without login, upload, or remote changes")
	// --preview is the clearer spelling: `gregale plan` changes the billing plan.
	fs.BoolVar(simplePlan, "preview", false, "alias of --plan")
	diffJSON := fs.Bool("json", false, "emit JSON output (with --diff or --dry-run)")
	diffStrict := fs.Bool("strict", false, "exit non-zero on schema/quota/env breaks (default with --diff)")
	diffLenient := fs.Bool("lenient", false, "exit zero even on breaks; --diff still renders them")
	serverDiff := fs.Bool("server-diff", false, "compute the diff on apid via POST /v1/apps/{slug}/diff (PR-1) instead of locally")
	// Cluster A (error-explanations, spec §6.4 amendment 1):
	// run `gregale doctor` first and abort the deploy on any
	// error-class finding. The doctor runs over the local cwd (or
	// the auto-pack temp dir) BEFORE any HTTP call, so a
	// customer who has a top-level data/ directory gets the
	// stateless_only_violation prose locally rather than
	// uploading + 422-ing. Warnings remain warn-only (mirrors the
	// standalone cmdDoctor semantics). Scoped via --doctor-strict
	// because --strict/--lenient are taken by --diff above.
	//
	// Explicit archives are extracted into an authoritative temporary source
	// view below, so --doctor-strict also scans --tarball/--template contents.
	// Images still skip the local doctor; server-side validators remain the
	// source of truth for image deploys.
	doctorStrict := fs.Bool("doctor-strict", false, "run `gregale doctor` first; abort the deploy on any error-class finding (warnings are warn-only)")
	noDoctor := fs.Bool("no-doctor", false, "skip the automatic local doctor preflight")
	// Issue #977 / ADR-116: deployment annotations surface. Four
	// flags on the cmdDeployTarball path; the zero-config path
	// auto-captures deployed_by from `git config user.name` and
	// leaves reason/tag/PRNumber unset (no flags exposed there —
	// reason/tag are operator input). --reason / --tag / --deployed-by
	// map 1:1 to the api.DeployAnnotations struct that the multipart
	// writer (pkg/api/multipart.go) emits as form fields. --tag is
	// closed-set; the validator below rejects any other value.
	// --pr-number is the GitHub Action path's escape hatch (CI
	// knows the PR number from ${{ github.event.pull_request.number }});
	// manual CLI users almost never set it.
	reason := fs.String("reason", "", "free-text deploy reason recorded on the row (≤280 chars)")
	tag := fs.String("tag", "", "annotation tag (incident_recovery|hotfix|scheduled_maintenance|compliance_hold|partner_request)")
	deployedBy := fs.String("deployed-by", "", "operator label (auto-resolved from `git config user.name` when in a repo)")
	prNumber := fs.Int("pr-number", 0, "PR number (positive int; 0 = absent). Default unset; CI paths stamp via the GitHub Action.")
	if err := fs.Parse(args); err != nil {
		// newFlagSet already renders the error and help hint, or one JSON
		// problem. A second usage message would corrupt structured stderr.
		return 1
	}
	// Deploy has no positional arguments. Go's flag parser stops at the
	// first positional token, so accepting one also silently ignores every
	// later flag. Reject the complete remainder before validation, auth, or
	// source I/O; this prevents a stray token from bypassing --dry-run or
	// changing the target app.
	if fs.NArg() != 0 {
		// Every other command names the app with --app <slug>; here --app is
		// the shape selector, so `deploy --app my-app` left the slug behind as
		// a positional (production-us hunt #5, H5-26). Point at --name.
		if explicitAppFlag(fs) && !strings.HasPrefix(fs.Arg(0), "-") {
			return printErr("Invalid arguments", fmt.Errorf(
				"gregale deploy names the app with --name; --app only selects the app shape. Did you mean `gregale deploy --name %s`?",
				fs.Arg(0)))
		}
		// `deploy ./my-app` named neither --path nor the deploy verbs on
		// production-us rc.294 (Hunt 14 H14-64).
		if dir, ok := sourceDirPositional(fs); ok {
			return printErr("Invalid arguments", fmt.Errorf(
				"gregale deploy takes the source directory with --path. Did you mean `gregale deploy --path %s`?", dir))
		}
		code := printErr("Invalid arguments", fmt.Errorf(
			"gregale deploy accepts flags only; unexpected positional arguments: %s",
			strings.Join(fs.Args(), " ")))
		_ = unknownSubcommandChoices(os.Stderr, "deploy", nestedCliCommand("deploy"), fs.Arg(0))
		return code
	}
	// Capture explicit presence once. Several deploy flags use sentinel values,
	// and create-only/preflight validation must distinguish an omitted default
	// from a customer-supplied value before authentication or source I/O.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	// A local image follows the --image path until submission, where it is
	// uploaded instead of pulled (ADR-20261127120000).
	localImage, localImageCode := planLocalImageDeploy(*localImageName, *imageArchivePath, explicit)
	if localImageCode != 0 {
		return localImageCode
	}
	if err := deployBootFlagProblem(*localImageName, *localImages, *bootLocalImage, *createOnly, explicit); err != nil {
		return printErr("Invalid flags", err)
	}
	if *localImages {
		if err := localImagesFlagProblem(explicit); err != nil {
			return printErr("Invalid flags", err)
		}
	}
	if localImage != nil {
		*image = localImage.displayName
	}
	// Read the registry credential before any network call, so a missing
	// `docker login` fails before the deploy changes anything.
	// A project deploy reads --docker-config for its Compose image
	// services instead: to pin an atomic release's tags (ADR-20261019120004
	// amendment 1) and to send their registries' credentials
	// (ADR-20261205140000).
	singleImageConfig := *dockerConfigPath
	if *image == "" && (*safeProjectDeploy || *projectDeploy || explicit["project-slug"] || *localImages || *deployOnly != "" || *deployExclude != "") {
		singleImageConfig = ""
	}
	registryCredential, credentialErr := resolveDeployDockerConfig(ctx, singleImageConfig, *image, runDockerCredentialHelper)
	if credentialErr != nil {
		return printErr("Could not read registry credentials", credentialErr)
	}
	if explicit["resume-upload-id"] {
		if *resumeUploadID == "" || *idempotencyKey == "" || *sourcePath == "" || *createOnly ||
			*image != "" || *repo != "" || *simplePlan || *dryRun || *diff || *serverDiff || *explainFiles {
			return printErr("Invalid upload retry", errors.New("--resume-upload-id requires a directory deploy with its original idempotency key"))
		}
	}
	if explicit["first-deploy-target"] {
		if (*firstDeployTarget != "new" && !api.ValidDeploymentResponseCheckID(*firstDeployTarget)) ||
			*idempotencyKey == "" || !api.ValidAppSlug(*name) || *sourcePath == "" || !*app || *createOnly ||
			*environment != "" || *image != "" || *repo != "" || *projectDeploy || *projectSlug != "" || existingApp {
			return printErr("Invalid first deploy target", errors.New("first deploy target requires a named single-app directory deploy in the default scope with its original idempotency key"))
		}
	}
	if explicit["postgres-pool-max"] {
		if *postgresPoolMax < 1 || *postgresPoolMax > api.PostgresPoolMaxAccepted {
			return printErr("Invalid --postgres-pool-max", fmt.Errorf("must be between 1 and %d", api.PostgresPoolMaxAccepted))
		}
		*postgresCapacity = true
	}
	if *postgresCapacity && (*explainFiles || *simplePlan || *githubSnippet || *repo != "" || (!*dryRun && !*diff && !*serverDiff)) {
		return printErr("Invalid PostgreSQL capacity flags", errors.New("--postgres-capacity and --postgres-pool-max require an authenticated single-app deploy preview"))
	}
	if *explainFiles {
		return cmdDeploySourceFiles(ctx, deploySourceFilesOptions{path: *sourcePath, source: *sourceMode, worktree: *worktree,
			function: *function, app: *app, project: *projectDeploy || *projectSlug != "", runtime: *runtime,
			secretScan: *secretScan, secretsFile: *secretsFile, dryRun: *dryRun, json: jsonOutput || *diffJSON}, explicit)
	}
	if explicit["rollout"] {
		if err := applyRolloutFlag(*rolloutChoice, explicit, safeDeploy, canaryPreset); err != nil {
			return printErr("Invalid rollout policy", err)
		}
	}
	if *migrateProjectDeploy && (!*safeProjectDeploy || !*verifyProjectDeploy) {
		return printErr("Invalid migration deploy", errors.New("--migrate requires --atomic --verify --project"))
	}
	if *addProjectServices && (!*safeProjectDeploy || !*projectDeploy || *releaseConfigFile != "" || *releaseSecretsFile != "" || *migrateProjectDeploy || *workersProjectDeploy || *progressiveProjectDeploy) {
		return printErr("Invalid service addition", errors.New("--add-services requires --project --atomic without configuration, secret, migration, worker or progressive changes"))
	}
	if *workerHealthProjectDeploy && !*workersProjectDeploy {
		return printErr("Invalid worker health verification", errors.New("--worker-health requires --workers --atomic --verify --project"))
	}
	if *stabilizeProjectDeploy && !*progressiveProjectDeploy {
		return printErr("Invalid stabilization", errors.New("--stabilize requires --progressive"))
	}
	if *progressiveProjectDeploy && (!*safeProjectDeploy || !*verifyProjectDeploy || (*releaseConfigFile == "" && *releaseSecretsFile == "") || *workersProjectDeploy && !*workerHealthProjectDeploy) {
		return printErr("Invalid progressive release", errors.New("--progressive requires --project --atomic --verify --config-file and --worker-health when --workers is used"))
	}
	if *workersProjectDeploy && (!*safeProjectDeploy || !*verifyProjectDeploy) {
		return printErr("Invalid worker release", errors.New("--workers requires --atomic --verify --project"))
	}
	var releaseConfigRequestHash string
	var releaseSecretValues map[string]map[string]string
	if *releaseSecretsFile != "" && (!*safeProjectDeploy || !*verifyProjectDeploy || !*projectDeploy || !*yes || *migrateProjectDeploy || *workersProjectDeploy || *dryRun || *diff || *repo != "" || *tarball != "") {
		return printErr("Invalid atomic secrets release", errors.New("--release-secrets-file requires --project --atomic --verify --yes and local HTTP source"))
	}
	if *releaseSecretRequestID != "" && (*releaseSecretsFile == "" || !api.ValidDeploymentAttemptID(*releaseSecretRequestID)) {
		return printErr("Invalid secret staging request", errors.New("a valid request ID requires --release-secrets-file"))
	}
	if *releaseConfigFile != "" && (!*safeProjectDeploy || !*verifyProjectDeploy) {
		return printErr("Invalid release configuration", errors.New("--config-file requires --atomic --verify --project"))
	}
	if *verifyProjectDeploy && !*safeProjectDeploy {
		return printErr("Invalid release verification", errors.New("--verify requires --atomic --project"))
	}
	if *safeProjectDeploy {
		if !*projectDeploy || *image != "" || *repo != "" || *deployOnly != "" || *deployExclude != "" || *deployPersistExclude || *secretsFile != "" || len(execution.projectRetry) > 0 || *environment != "" && *environment != "production" {
			return printErr("Invalid safe deploy", errors.New("--atomic requires --project and a complete production source deploy without secrets or exclusions"))
		}
		*noTriggers = true
		*environment = "production"
		ctx = api.ContextWithProjectSafeRelease(ctx)
		if *addProjectServices {
			ctx = api.ContextWithProjectServiceAdditions(ctx)
		}
		if *verifyProjectDeploy {
			ctx = api.ContextWithProjectReleaseVerification(ctx)
			if *releaseConfigFile != "" {
				raw, err := readProjectReleaseConfig(*releaseConfigFile)
				if err != nil {
					return printErr("Invalid release configuration", err)
				}
				_, releaseConfigRequestHash, _ = api.NormalizeProjectReleaseConfig(raw)
				ctx = api.ContextWithProjectReleaseConfig(ctx, raw)
			}
		}
	}
	if *migrateProjectDeploy {
		ctx = api.ContextWithProjectReleaseMigration(ctx)
	}
	if *workersProjectDeploy {
		ctx = api.ContextWithProjectReleaseWorkers(ctx)
		if *workerHealthProjectDeploy {
			ctx = api.ContextWithProjectWorkerHealth(ctx)
		}
	}
	if *stabilizeProjectDeploy {
		ctx = api.ContextWithProjectStabilization(ctx)
	}
	if *progressiveProjectDeploy {
		ctx = api.ContextWithProjectProgressiveRelease(ctx)
	}
	if *appSlugPrefix != "" {
		if err := reposcan.ValidateSlugPrefix(*appSlugPrefix); err != nil {
			return printErr("Invalid --prefix", err)
		}
		ctx = api.ContextWithProjectAppSlugPrefix(ctx, *appSlugPrefix)
	}
	// This CLI understands adoption, so a name collision refuses the plan
	// instead of taking a suffixed name (ADR-20261219113705 slice 3).
	ctx = api.ContextWithProjectAdopt(ctx, *adoptApps)
	selectedSourceMode, sourceModeErr := resolveDeploySourceMode(*sourceMode, explicit["source"], *worktree,
		*image != "" || *tarball != "" || *repo != "" || *templateName != "" || *githubSnippet, *createOnly)
	if sourceModeErr != nil {
		return printErr("Invalid source selection", sourceModeErr)
	}
	if selectedSourceMode == deploySourceWorktree {
		*worktree = true
	}
	if *noTraffic {
		if explicit["traffic-percent"] {
			return printErr("Invalid rollout policy", fmt.Errorf("--no-traffic and --traffic-percent are mutually exclusive"))
		}
		if *safeDeploy || explicit["canary-preset"] || explicit["canary-stages"] {
			return printErr("Invalid rollout policy", fmt.Errorf("--no-traffic cannot be combined with --safe, --canary-preset, or --canary-stages"))
		}
		// --no-traffic is the discoverable spelling for the existing wire
		// contract. Keep the server as the source of truth by forwarding the
		// same explicit zero used by --traffic-percent=0.
		*trafficPercent = 0
	}
	rollbackOn5xxPtr, rollbackPolicyErr := resolveDeployRollbackOn5xx(*safeDeploy, explicit["rollback-on-5xx"], *rollbackOn5xx)
	if rollbackPolicyErr != nil {
		return printErr("Invalid rollout policy", rollbackPolicyErr)
	}
	var disableStartupCPUBoostPtr *bool
	if explicit["disable-startup-cpu-boost"] {
		disableStartupCPUBoostPtr = disableStartupCPUBoost
	}
	// Project scope controls are all planner inputs. Treat each one as a
	// project deploy request even when the operator omitted the discoverable
	// --project spelling; otherwise --exclude/--show-affected silently fell
	// through to the single-app upload path and were ignored.
	projectRequested := *deployOnly != "" || *deployExclude != "" ||
		*deployPersistExclude || *deployShowAffected || explicit["project-slug"] || *projectDeploy ||
		*localImages // a Compose project from local images (ADR-20261130140000)
	if *postgresCapacity && projectRequested {
		return printErr("Invalid PostgreSQL capacity flags", errors.New("the rollout capacity check requires a single-app deploy preview"))
	}
	if *resumeUploadID != "" && (projectRequested || developerSync != nil) {
		return printErr("Invalid upload retry", errors.New("--resume-upload-id requires a single app upload"))
	}
	if sourceMapErr := validateDeployIssueSourceMaps(explicit, *issueSourceMaps, *issueSourceMapDirectory,
		*trafficPercent == 0, projectRequested || *image != "" || *repo != "" || *templateName != "" || *githubSnippet ||
			*simplePlan || *dryRun || *diff || *serverDiff || *createOnly || developerSync != nil ||
			*safeDeploy || explicit["canary-preset"] || explicit["canary-stages"] || audienceFlags.set()); sourceMapErr != nil {
		return printErr("Invalid source-map publication", sourceMapErr)
	}
	if *issueSourceMaps != "" {
		// Explicit --traffic-percent=0 receives the same dark-deploy output
		// and promotion guidance as --no-traffic.
		*noTraffic = true
	}
	if *waitTimeoutSeconds <= 0 {
		return printErr("Invalid --timeout", fmt.Errorf("must be greater than zero seconds"))
	}
	if *waitTimeoutSeconds > int((24*time.Hour)/time.Second) {
		return printErr("Invalid --timeout", fmt.Errorf("must be at most 86400 seconds"))
	}
	if err := validateDeployIdempotencyKey(*idempotencyKey); err != nil {
		return printErr("Invalid --idempotency-key", err)
	}
	// run() consumes the global --json before dispatch. Keep the
	// deploy-local --json spelling equivalent for the diff path,
	// whose renderer uses a separate option field.
	*diffJSON = *diffJSON || jsonOutput
	if (*diffStrict || *diffLenient) && !*dryRun && !*diff && !*serverDiff {
		return printErr("Invalid flags", fmt.Errorf("--strict and --lenient require --dry-run, --diff, or --server-diff"))
	}
	preview, previewErr := deployPreviewRequested(*dryRun, *diff, *serverDiff)
	if previewErr != nil {
		return printErr("Invalid flags", previewErr)
	}
	unsupportedEventPreview := projectRequested || *image != "" || *repo != "" || *githubSnippet || *simplePlan || *noTriggers || developerSync != nil
	if explicit["event-fixtures"] {
		if strings.TrimSpace(*eventFixtures) == "" {
			return printErr("Invalid flags", errors.New("--event-fixtures requires a JSON fixture path"))
		}
		if !preview {
			return printErr("Invalid flags", errors.New("--event-fixtures requires --dry-run, --diff, or --server-diff"))
		}
		if unsupportedEventPreview {
			return printErr("Invalid flags", errors.New("--event-fixtures requires a single-app source preview with manifest trigger reconciliation"))
		}
	}
	var eventLossBudget *int
	if explicit["max-event-loss"] {
		if !preview {
			return printErr("Invalid flags", errors.New("--max-event-loss requires --dry-run, --diff, or --server-diff"))
		}
		if !explicit["event-history-from"] || !explicit["event-history-until"] {
			return printErr("Invalid flags", errors.New("--max-event-loss requires --event-history-from and --event-history-until"))
		}
		if *maxEventLoss < 0 {
			return printErr("Invalid flags", errors.New("--max-event-loss must be non-negative"))
		}
		eventLossBudget = maxEventLoss
	}
	var eventHistory *api.EventRoutingImpactRequest
	if explicit["event-history-from"] || explicit["event-history-until"] || explicit["event-history-limit"] {
		if !preview {
			return printErr("Invalid flags", errors.New("event history requires --dry-run, --diff, or --server-diff"))
		}
		if unsupportedEventPreview {
			return printErr("Invalid flags", errors.New("event history requires a single-app source preview with manifest trigger reconciliation"))
		}
		var historyErr error
		eventHistory, historyErr = parseDeployEventHistory(*eventHistoryFrom, *eventHistoryUntil, *eventHistoryLimit)
		if historyErr != nil {
			return printErr("Invalid event history window", historyErr)
		}
	}
	// Normalise the new spelling before any source resolution. This keeps
	// the existing, well-tested read-only diff path as the single
	// implementation while making `gregale deploy --dry-run` safe by
	// construction.
	*diff = preview
	if len(queueCanaryBindings) > 0 && (projectRequested || *image != "" || *repo != "" || *githubSnippet || *simplePlan || *createOnly || *noTriggers || developerSync != nil) {
		return printErr("Invalid flags", errors.New("--queue-canary-binding requires a single source deployment with manifest reconciliation; unsupported with project, image, repo, github, plan, create-only, no-triggers, or developer sync"))
	}
	if *mcpTaskMigrationOverride && (*diff || *simplePlan || *githubSnippet) {
		return printErr("Invalid flags", errors.New("--mcp-task-migration-override requires a single-app deployment and cannot be used with preview, --plan, or --github"))
	}
	if *acceptMigrationRisks && (*diff || *simplePlan || *githubSnippet || *image != "") {
		return printErr("Invalid flags", errors.New("--accept-migration-risks needs a source deploy of one app; it cannot be used with preview, --plan, --github, or --image"))
	}
	if *acceptAPIChanges && (*diff || *simplePlan || *githubSnippet || *image != "") {
		return printErr("Invalid flags", errors.New("--accept-api-changes needs a source deploy of one app; it cannot be used with preview, --plan, --github, or --image"))
	}
	// Resolve one environment for preview and deployment. The single-app
	// diff engine cannot compare named environments, so refuse that target
	// instead of silently comparing the default scope.
	contextDir, contextErr := deployContextDirectory(*sourcePath)
	if contextErr != nil {
		return printErr("Could not resolve deploy source", contextErr)
	}
	if !explicit["environment"] {
		resolvedEnvironment, resolveErr := resolveEnvironmentFromContext(*environment, contextDir)
		if resolveErr != nil {
			return printErr("Could not read local project context", resolveErr)
		}
		*environment = resolvedEnvironment
	}
	if *environment != "" && *diff && !projectRequested && *repo == "" {
		return printErr("Unsupported preview environment", fmt.Errorf("single-app --dry-run and --diff cannot compare environment %q; use a project preview, or pass --environment= to explicitly preview the default scope", *environment))
	}
	// --strict / --lenient mutex. Same rationale as
	// --require-authn / --no-require-authn above.
	if *diffStrict && *diffLenient {
		return printErr("Invalid flags", fmt.Errorf("--strict and --lenient are mutually exclusive"))
	}
	if *createOnly && *diff {
		return printErr("Invalid flags", fmt.Errorf("--create-only cannot be combined with --dry-run or --diff"))
	}
	if *createOnly && *secretsFile != "" {
		return printErr("Invalid flags", fmt.Errorf("--create-only cannot be combined with --secrets-file; configure secrets after reserving the app"))
	}
	if *createOnly && existingApp {
		return printErr("Invalid flags", fmt.Errorf("--create-only cannot be used from an existing developer app"))
	}
	if *createOnly {
		if incompatible := incompatibleCreateOnlyFlags(explicit); len(incompatible) > 0 {
			return printErr("Invalid flags", fmt.Errorf("--create-only cannot be combined with deployment-only options: %s", strings.Join(incompatible, ", ")))
		}
	}
	if err := audienceFlags.apply(explicit, *noTraffic, safeDeploy, canaryPreset); err != nil {
		return printErr("Invalid rollout policy", err)
	}
	if *safeDeploy {
		if explicit["canary-preset"] || explicit["canary-stages"] || explicit["traffic-percent"] {
			return printErr("Invalid rollout policy", fmt.Errorf("%s cannot be combined with --canary-preset, --canary-stages, or --traffic-percent", safeFlagName(explicit)))
		}
		if (explicit["wait"] && !*waitDeploy) || (explicit["no-wait"] && *noWaitDeploy) {
			return printErr("Invalid flags", fmt.Errorf("%s cannot be combined with --no-wait; safe deploys wait for the health-gated rollout to complete (a deploy without --rollout follows the app's release policy and returns at 1%% with --no-wait)", safeFlagName(explicit)))
		}
		*canaryPreset = api.DefaultReleaseCanaryPreset
		if !explicit["timeout"] {
			*waitTimeoutSeconds = safeDeployWaitTimeoutSeconds(*waitTimeoutSeconds)
		}
	}
	if *safeDeploy && projectRequested {
		return printErr("Invalid flags", fmt.Errorf("%s currently supports single-app deploys only; use --canary-preset with a project deploy", safeFlagName(explicit)))
	}
	releaseAt, releaseNotify, releaseAtErr := resolveDeployReleaseAt(*releaseAtFlag, *releaseNotifyFlag, explicit, *noTraffic,
		projectRequested || *githubSnippet || *simplePlan || *dryRun || *diff || *serverDiff || *createOnly || developerSync != nil)
	if releaseAtErr != nil {
		return printErr("Invalid rollout policy", releaseAtErr)
	}
	// A scheduled release waits like a dark deployment until its time.
	parkedDeploy := *noTraffic || releaseAt != ""
	if *environment != "" {
		if !api.ValidProjectEnvironmentSlug(*environment) {
			return printErr("Invalid --environment", fmt.Errorf("must be a lowercase project environment slug; got %q", *environment))
		}
		if problem := api.ValidateScope(*environment); problem != nil {
			return printErr("Invalid --environment", &api.APIError{Problem: *problem})
		}
	}
	// Issue #560: flag-pair mutex check (mirrors cmdApp /
	// cmdAppScale --warm-snapshot/--no-warm-snapshot). Setting
	// both is unambiguous noise; reject before any side effects.
	if *requireAuthn && *noRequireAuthn {
		return printErr("Invalid flags", fmt.Errorf("--require-authn and --no-require-authn are mutually exclusive"))
	}
	if explicit["platform-tenant-required"] && explicit["no-platform-tenant-required"] {
		return printErr("Invalid flags", fmt.Errorf("--platform-tenant-required and --no-platform-tenant-required are mutually exclusive"))
	}
	if *diff && !projectRequested && (explicit["platform-tenant-required"] || explicit["no-platform-tenant-required"]) {
		return printErr("Invalid flags", fmt.Errorf("platform tenant policy flags cannot be combined with --dry-run or --diff"))
	}
	if *doctorStrict && *noDoctor {
		return printErr("Invalid flags", fmt.Errorf("--doctor-strict and --no-doctor are mutually exclusive"))
	}
	if *secretsFile != "" && (*githubSnippet || *diff || *dryRun || *repo != "") {
		return printErr("Invalid flags", fmt.Errorf("--secrets-file cannot be combined with --github, --diff, --dry-run, or --repo"))
	}
	if *simplePlan {
		planFlag := "--plan"
		if explicit["preview"] {
			planFlag = "--preview"
		}
		if *projectDeploy || *deployOnly != "" || *deployExclude != "" || *projectSlug != "" {
			return printErr("Invalid flags", errors.New(planFlag+" previews a single app; for a project run: gregale deploy --project --dry-run"))
		}
		if *diff || *dryRun || *serverDiff || *createOnly {
			return printErr("Invalid flags", errors.New(planFlag+" cannot be combined with deploy mutation or project preview flags"))
		}
		if *tarball != "" || *templateName != "" || *repo != "" || *githubSnippet {
			return printErr("Invalid flags", errors.New(planFlag+" supports the current directory, --path, or --image; use --dry-run for archives and repositories"))
		}
		if *secretsFile != "" {
			return printErr("Invalid flags", errors.New(planFlag+" cannot be combined with --secrets-file"))
		}
		// The simple plan is a request-mode app: an explicit request mode is
		// its own default, and the preview used to refuse even that while
		// deploy accepted it (#6632). Other modes are not simple apps.
		if explicit["execution-mode"] && strings.TrimSpace(*executionMode) != api.ExecutionModeRequest {
			mode := strings.TrimSpace(*executionMode)
			return printErr("Invalid flags", fmt.Errorf("%s previews request-mode apps; preview --execution-mode %s with `gregale deploy --dry-run --execution-mode %s`", planFlag, mode, mode))
		}
		for _, name := range []string{"runtime", "handler", "restart-policy", "startup-deadline-s", "max-retries", "vcpu", "rollout", "safe", "traffic-percent", "no-traffic", "canary-preset", "canary-stages", "canary-audience", "canary-audience-for", "rollback-on-5xx", "disable-startup-cpu-boost", "mcp-task-migration-override", "accept-migration-risks", "require-authn", "no-require-authn", "platform-tenant-required", "no-platform-tenant-required", "app-protocol"} {
			if explicit[name] {
				return printErr("Invalid flags", fmt.Errorf("%s cannot be combined with --%s", planFlag, name))
			}
		}
	}
	if projectRequested {
		if *image != "" {
			return printErr("Invalid flags", errors.New("project deploy requires a source archive; --image deploys one app"))
		}
		if *githubSnippet {
			return printErr("Invalid flags", errors.New("project deploy cannot be combined with --github"))
		}
		if *function || *app || *runtime != "" || *handler != "" {
			return printErr("Invalid flags", errors.New("project deploy cannot be combined with --function, --app, --runtime, or --handler"))
		}
		if _, _, ok := templateFunctionConfig(*templateName); ok {
			return printErr("Invalid flags", errors.New("project deploy cannot be combined with a function template"))
		}
	}
	if *profile != "" {
		if _, ok := api.ResourceProfileSpecFor(*profile); !ok {
			return printErr("Invalid "+resourceSizeSpelling(explicit), fmt.Errorf("must be one of micro, small, medium, large, xlarge; got %q", *profile))
		}
	}
	if *vcpu < 0 {
		return printErr("Invalid --vcpu", fmt.Errorf("must be zero (plan default) or greater; got %d", *vcpu))
	}
	healthcheck, healthErr := resolveDeployHealthcheck(*healthcheckPath, *healthcheckGRPC, *healthcheckGRPCService, explicit)
	if healthErr != nil {
		return printErr("Invalid startup healthcheck", healthErr)
	}
	if healthcheck != nil && (*diff || *dryRun || *simplePlan || projectRequested || *githubSnippet || *createOnly) {
		return printErr("Invalid flags", errors.New("startup healthcheck flags require a single-app deployment; they cannot be combined with preview, --github, --project, or --create-only"))
	}
	readiness, readinessErr := resolveDeployReadiness(*readinessPath, explicit)
	if readinessErr != nil {
		return printErr("Invalid --readiness-path", readinessErr)
	}
	if readiness != nil && (*diff || *dryRun || *simplePlan || projectRequested || *githubSnippet || *createOnly || *repo != "") {
		return printErr("Invalid flags", errors.New("--readiness-path needs a single-app source or --image deployment; for --repo, --project or --github set hosting.readiness_probe in gregale.yaml"))
	}
	if explicit["app-protocol"] && !api.IsValidAppProtocol(*appProtocol) {
		problem := api.NewProblem(http.StatusBadRequest, api.CodeAppProtocolInvalid,
			"Invalid app protocol", "app_protocol must be one of: http1, http2, grpc")
		return printErr("Invalid --app-protocol", &api.APIError{Problem: *problem})
	}
	if err := validateDeployLifecycleFlags(*executionMode, *restartPolicy, *startupDeadlineS, *maxRetries); err != nil {
		return printErr("Invalid lifecycle flags", err)
	}
	if *trafficPercent < -1 || *trafficPercent > 100 {
		return printErr("Invalid --traffic-percent", &api.APIError{Problem: *api.ErrInvalidTrafficPercent(*trafficPercent)})
	}
	canarySpec, canaryErr := buildCanarySpec(*canaryPreset, *canaryStages)
	if canaryErr == nil {
		canaryErr = audienceFlags.addTo(canarySpec)
	}
	if canaryErr != nil {
		// The flag validation message is the detail. ErrInvalidCanaryPreset
		// takes a preset name, so passing the message printed
		// `canary preset "--canary-stages requires …" is not in the
		// closed-set catalog`.
		problem := api.NewProblem(http.StatusUnprocessableEntity, api.CodeInvalidCanaryPreset, "Invalid canary rollout", canaryErr.Error()).
			WithDocs("https://gregale.dev/docs/rollouts#how-a-rollout-proceeds")
		return printErr("Invalid canary rollout", &api.APIError{Problem: *problem})
	}
	if explicit["traffic-percent"] && canarySpec != nil {
		return printErr("Invalid rollout policy", &api.APIError{Problem: *api.ErrValidation("traffic_percent and canary are mutually exclusive rollout policies")})
	}
	// Issue #737 / ADR-083: --function and --app are mutually exclusive.
	// Setting both is ambiguous noise; reject before any side effects so
	// the customer's first response from the CLI is not a silent shape
	// pick. Mirrors the --require-authn/--no-require-authn check above.
	if *function && *app {
		return printErr("Invalid flags", fmt.Errorf("--function and --app are mutually exclusive"))
	}
	if err := validateDeploySourceSelection(*sourcePath, *worktree, *image, *tarball, *repo, *templateName, *githubSnippet, *ref, *sourceBranch); err != nil {
		return printErr("Invalid flags", err)
	}
	if *image != "" && localImage == nil && !api.ValidDeploymentImage(*image) {
		return printErr("Invalid --image", &api.APIError{Problem: *imageDigestRequiredProblem(*image)})
	}
	// Resolve template shape into immutable command intent before any source
	// materialization. The parsed flag pointers remain an exact record of what
	// the customer supplied, while every preview/apply adapter uses these
	// effective values.
	deployFunction, deployApp := *function, *app
	deployRuntime, deployHandler := *runtime, *handler
	if *templateName != "" {
		if !templateAvailableContext(ctx, *templateName) {
			return printErr("Invalid --template", fmt.Errorf("unknown template %q (known: %s)", *templateName, strings.Join(templates.ListedNames(), ", ")))
		}
		if *templateName == templates.PrivateNode {
			return printErr("Scaffold the private Node project first", errors.New("run gregale init --template hello-node-private --path ./my-api, then gregale start ./my-api"))
		}
		// The data-api template is the bare runtime: it cannot start without a
		// database binding and token settings, and its copy in this CLI may be
		// older than the runtime the platform serves (ADR-20261031095954).
		if *templateName == "data-api" {
			return printErr("Deploy a Data API with gregale data-api", errors.New("gregale data-api create NAME --database DATABASE ... creates one, and gregale data-api deploy NAME upgrades an existing one to the runtime the platform serves"))
		}
		if rt, hnd, functionTemplate := templateFunctionConfig(*templateName); functionTemplate {
			if deployApp {
				return printErr("Invalid template shape", fmt.Errorf("function template %q cannot be deployed with --app", *templateName))
			}
			if deployRuntime != "" && deployRuntime != rt {
				return printErr("Invalid template runtime", fmt.Errorf("template %q requires runtime %q; got %q", *templateName, rt, deployRuntime))
			}
			if deployHandler != "" && deployHandler != hnd {
				return printErr("Invalid template handler", fmt.Errorf("template %q requires handler %q; got %q", *templateName, hnd, deployHandler))
			}
			deployFunction, deployRuntime, deployHandler = true, rt, hnd
		} else if deployFunction {
			return printErr("Invalid template shape", fmt.Errorf("app template %q cannot be deployed with --function", *templateName))
		}
	}
	// --secret-scan=off is the documented escape hatch for customers who
	// genuinely need to ship a Stripe test key at boot (local dev
	// sandboxes). Validate the value eagerly so a typo (--secret-scan=0,
	// --secret-scan=false) fails fast with a clear message rather than
	// silently being treated as "on".
	secretScanMode, secretScanErr := parseSecretScanFlag(*secretScan)
	if secretScanErr != nil {
		return printErr("Invalid flags", secretScanErr)
	}
	// Issue #977 / ADR-116: --tag closed-set validation. Server-side
	// validation is the source of truth (DB CHECK + handler regex);
	// the CLI pre-validates so a typo never ships a half-formed
	// annotation row. Reject early before any side effects so the
	// customer's first response from the CLI is the explicit failure.
	// Empty is allowed (no tag); non-empty must match the closed set.
	if *tag != "" && !isValidDeploymentAnnotationTag(*tag) {
		return printErr("Invalid --tag", fmt.Errorf("must be one of: incident_recovery, hotfix, scheduled_maintenance, compliance_hold, partner_request"))
	}
	// --reason length cap mirrors the DB CHECK (≤280 chars). Operators
	// get a fast clear error here rather than a 422 after the upload.
	if reasonErr := validateDeploymentReason(*reason); reasonErr != nil {
		return printErr("Invalid --reason", reasonErr)
	}
	if *prNumber < 0 {
		return printErr("Invalid --pr-number", fmt.Errorf("must be a positive integer or 0 for absent"))
	}
	// Function-only fields on an explicit app are contradictory. Reject them
	// instead of clearing values that preview would otherwise display but apply
	// could never persist.
	if deployApp && (deployRuntime != "" || deployHandler != "") {
		return printErr("Invalid flags", fmt.Errorf("--runtime and --handler require a function-shaped deploy and cannot be combined with --app"))
	}
	// fs.Visit distinguishes "unset" from "explicit zero": if the
	// customer passed either --require-authn or --no-require-authn
	// (but not both — checked above), we propagate the bool to the
	// CreateApp call so a fresh deploy can opt in/out at create
	// time. nil = unset → apid server default (false), so existing
	// customers see no behaviour change.
	if projectRequested {
		var unsupported []string
		for _, name := range []string{
			"traffic-percent", "no-traffic", "rollout", "canary-preset", "canary-stages", "canary-audience", "canary-audience-for", "safe",
			"rollback-on-5xx", "disable-startup-cpu-boost", "mcp-task-migration-override", "accept-migration-risks",
			"reason", "tag", "deployed-by", "pr-number",
			// Project plans currently infer each workload's execution
			// configuration from the scanned source. Reject single-app
			// overrides here instead of silently dropping them from both
			// the scan and apply requests.
			"function", "app", "runtime", "handler", "dockerfile",
			"vcpu", "size", "profile", "require-authn", "no-require-authn",
			"app-protocol", "execution-mode", "restart-policy", "startup-deadline-s", "max-retries",
		} {
			if explicit[name] {
				unsupported = append(unsupported, "--"+name)
			}
		}
		if len(unsupported) > 0 {
			return printErr("Unsupported project deploy flags", projectDeployFlagRefusal(unsupported))
		}
	}
	if explicit["wait"] && explicit["no-wait"] {
		return printErr("Invalid flags", fmt.Errorf("--wait and --no-wait are mutually exclusive"))
	}
	waitForDeploy := true
	if explicit["wait"] {
		waitForDeploy = *waitDeploy
	}
	if explicit["no-wait"] && *noWaitDeploy {
		waitForDeploy = false
	}
	// Output format must not change deployment lifecycle semantics. JSON
	// deploys wait by default just like human-readable deploys; --no-wait is
	// the only mode that returns the queued receipt immediately.
	jsonWait := jsonOutput && waitForDeploy
	// `gregale dev --json` needs to observe the real stage stream so it can
	// emit the edit-to-live receipt instead of the ordinary terminal JSON
	// deployment receipt.
	streamLogsOnJSON := jsonOutput && execution.streamLogsOnJSON
	if streamLogsOnJSON {
		waitForDeploy = true
		jsonWait = false
	}
	var requireAuthnPtr *bool
	var publicAuthPtr *api.PublicAuthBlock
	switch {
	case explicit["require-authn"]:
		v := true
		requireAuthnPtr = &v
	case explicit["no-require-authn"]:
		v := false
		requireAuthnPtr = &v
		publicAuthPtr = &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen}
	}
	var platformTenantRequiredPtr *bool
	switch {
	case explicit["platform-tenant-required"]:
		v := *platformTenantRequired
		platformTenantRequiredPtr = &v
	case explicit["no-platform-tenant-required"]:
		v := !*noPlatformTenantRequired
		platformTenantRequiredPtr = &v
	}
	// This starter depends on gateway-verified customer context. Set the
	// create/update intent before the app can receive its first request.
	if *templateName == "customer-platform" && platformTenantRequiredPtr == nil {
		v := true
		platformTenantRequiredPtr = &v
	}
	// ADR-124: per-app wire-protocol selector (deploy path).
	// Single-string flag (closed set); empty value = omit so
	// the per-plan default applies server-side. The
	// commands2.go:cmdApp handler validates the closed set
	// already; this path surfaces as a JSON body field only.
	var appProtocolPtr *string
	if explicit["app-protocol"] {
		v := *appProtocol
		appProtocolPtr = &v
	}
	// Issue #556 PR-A: derive the optional traffic_percent pointer.
	// Sentinel -1 (the default value above) means "absent" — the
	// handler will default to 100 server-side. Any explicit value
	// (including 0) is forwarded as-is; the handler validates
	// [0, 100] (422) and the plan gate (403) on the request path.
	optTrafficPercent := func(v int) *int {
		if v < 0 {
			return nil
		}
		return &v
	}
	slug := *name
	// A project deploy names its project from the link's "project", never
	// from its "app" (ChronoLake finding 25.3).
	linkedProject := ""
	if projectRequested && slug == "" && *projectSlug == "" {
		var linkErr error
		linkedProject, linkErr = linkedProjectSlug(contextDir)
		if linkErr != nil {
			return printErr("Could not read local project context", linkErr)
		}
		if linkedProject == "" {
			// Prod hunt r89, rechecked on rc.391: in a checkout with no
			// saved link, gregale.yaml's project.name fell through to the
			// single-app lookup below, which refused the project-only
			// manifest ("pass --app", which deploy then rejected).
			linkedProject = committedProjectName(contextDir)
		}
		if linkedProject != "" {
			slug = projectDeployPlaceholderSlug(contextDir, linkedProject)
		}
	}
	// An explicit --project-slug skips the link lookup above, but the checkout
	// may still carry the project-only link the previous project deploy wrote
	// (linkCheckoutAfterProjectDeploy). linkedDefaultAppName below refuses
	// such a link, so `deploy --project --project-slug X` failed on every run
	// after the first (boa multi-service deploy, 2026-11-21).
	if projectRequested && slug == "" && *projectSlug != "" {
		slug = projectDeployPlaceholderSlug(contextDir, *projectSlug)
	}
	if slug == "" {
		var nameErr error
		slug, nameErr = linkedDefaultAppName(contextDir)
		if nameErr != nil {
			// A plain `gregale deploy` of a Compose project links the checkout
			// to the project only (linkCheckoutAfterProjectDeploy). The next
			// plain deploy found that link, asked for one app and failed
			// "has multiple or no workloads" on every run after the first
			// (deploy-path probe 2026-11-21, R6-1). A project-only link with
			// no --name means the project: deploy it as the first run did.
			if !projectRequested && linkedProjectOnly(contextDir) {
				return cmdDeployTarballToExisting(ctx, append([]string{"--project"}, args...), false)
			}
			return printErr("Could not read local project context", nameErr)
		}
	}
	if !api.ValidAppSlug(slug) {
		problem := api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid slug", "slug must be 3–40 chars, lowercase letters, digits, and hyphens")
		return printErr("Invalid --name", &api.APIError{Problem: *problem})
	}

	// Issue #1182 §P1 follow-up: receipt emission needs the
	// zero-config provenance (commit_sha + dirty) at the --json
	// emission site, which sits well below the zero-config branch.
	// Hoist a pointer so the branch can populate and the emission
	// site can read. Stays nil on image / source-ref / non-git
	// cwd-auto-pack paths; the receipt constructor handles a nil
	// prov cleanly (commit_sha and dirty zero-valued).
	var prov *zeroConfigProvenance
	var dirtyFileCount int
	var dirtyBuildFiles []string

	// --github emits a copy-paste GitHub Actions workflow snippet to
	// stdout and exits 0 (issue #270). This path does not authenticate or
	// write files; --pin-action opts into a public tag lookup. The snippet
	// uses the resolved slug from --name / cwd (slug variable above)
	// and emits ${{ github.* }} placeholders by default, or concrete
	// values when running inside a Actions runner (GITHUB_REPOSITORY +
	// GITHUB_SHA env vars). Slots above the --repo short-circuit so a
	// customer can run `gregale deploy --github --name my-app` without
	// a --ref. The slug is the only required input.
	if *githubSnippet {
		if err := validateGithubSnippetFlags(explicit); err != nil {
			return printErr("Unsupported workflow options", err)
		}
		if platformTenantRequiredPtr != nil {
			return printErr("Invalid flags", fmt.Errorf("--platform-tenant-required and --no-platform-tenant-required cannot be combined with --github"))
		}
		if *dryRun {
			return printErr("Invalid flags", fmt.Errorf("--dry-run cannot be combined with --github"))
		}
		if *safeDeploy {
			return printErr("Invalid flags", fmt.Errorf("--safe cannot be combined with --github; add safe rollout policy to the generated workflow explicitly"))
		}
		if audienceFlags.set() {
			return printErr("Invalid flags", fmt.Errorf("--canary-audience cannot be combined with --github; add it to the generated workflow explicitly"))
		}
		if *noTraffic {
			return printErr("Invalid flags", fmt.Errorf("--no-traffic cannot be combined with --github; add deployment traffic policy to the generated workflow explicitly"))
		}
		snippetArgs := []string{"--app", slug}
		if *diffJSON {
			snippetArgs = append(snippetArgs, "--json")
		}
		for _, pair := range [][2]string{{"--repo", *repo}, {"--ref", *ref}, {"--environment", *environment}} {
			if pair[1] != "" {
				snippetArgs = append(snippetArgs, pair[0], pair[1])
			}
		}
		if *pinnedActionSHA != "" {
			snippetArgs = append(snippetArgs, "--pinned-sha", *pinnedActionSHA)
		}
		if *pinGithubAction {
			snippetArgs = append(snippetArgs, "--pin-action")
		}
		return cmdDeployGithubSnippet(ctx, snippetArgs)
	}
	if *pinnedActionSHA != "" || *pinGithubAction {
		return printErr("Invalid flags", fmt.Errorf("--pinned-sha and --pin-action require --github"))
	}

	// --repo is the headless source-ref deploy path (issue #739 /
	// ADR-092). The previous M7.5 dashboard browser flow was deleted
	// in PR-B; the server resolves the install token from
	// github_installations, so CI runs need only GREGALE_TOKEN + --ref.
	if *repo != "" {
		if err := validateRepoDeployFlags(explicit); err != nil {
			return printErr("Invalid flags", err)
		}
		if *createOnly {
			return printErr("Invalid flags", fmt.Errorf("--create-only is not supported with --repo; use --template or --path"))
		}
		if *profile != "" {
			return printErr("Invalid flags", fmt.Errorf("%s cannot be combined with --repo", resourceSizeSpelling(explicit)))
		}
		if err := validateRepoSlug(*repo); err != nil {
			return printErr("Invalid --repo", err)
		}
		// --ref is required because the new endpoint needs a
		// buildable commit. A bare --repo (no --ref) is almost
		// always a CI mis-copy; reject before any side effects so
		// the customer's first response is the explicit failure.
		if *ref == "" {
			PrintFail(os.Stderr, "missing --ref (required with --repo)")
			return 1
		}
		if err := validateGitHubRef(*ref); err != nil {
			return printErr("Invalid --ref", err)
		}
		// --repo with --project deploys every service of the connected
		// repository: the control plane fetches the ref, the plan is
		// reviewed, and exactly that reviewed source is applied.
		if projectRequested {
			if err := validateRepoProjectFlags(explicit, *sourceBranch); err != nil {
				return printErr("Invalid flags", err)
			}
			repoProjectSlug := *projectSlug
			if repoProjectSlug == "" {
				repoProjectSlug = defaultProjectSlug(filepath.Base(*repo) + ".tar.gz")
				if *name != "" {
					repoProjectSlug = sanitizeProjectSlug(*name)
				}
			}
			scan := connectedRepoScanOptions{
				repo: *repo, ref: *ref, projectSlug: repoProjectSlug,
				bindingRepo: *bindingRepo, productionBranch: *productionBranch,
				installID: *installID, environment: *environment,
				only: *deployOnly, exclude: *deployExclude, showAffected: *deployShowAffected,
			}
			if *diff {
				return executeConnectedRepoPreview(ctx, scan, *diffJSON, !*diffLenient, *noTriggers)
			}
			return deployConnectedRepoProject(ctx, connectedRepoProjectDeploy{
				scan: scan, yes: *yes, wait: waitForDeploy,
				waitTimeout: time.Duration(*waitTimeoutSeconds) * time.Second, noTriggers: *noTriggers,
			})
		}
		if *diff {
			if err := validateSourceRefPreviewFlags(explicit, *sourceBranch); err != nil {
				return printErr("Invalid flags", err)
			}
			projectSlug := defaultProjectSlug(filepath.Base(*repo) + ".tar.gz")
			if *name != "" {
				projectSlug = sanitizeProjectSlug(*name)
			}
			return executeConnectedRepoPreview(ctx, connectedRepoScanOptions{
				repo: *repo, ref: *ref, projectSlug: projectSlug,
				bindingRepo: *bindingRepo, productionBranch: *productionBranch,
				installID: *installID, environment: *environment,
			}, *diffJSON, !*diffLenient, *noTriggers)
		}
		refIntent := deployIdempotencyIntent{
			Slug: slug, Repo: *repo, Ref: *ref, SourceBranch: *sourceBranch, Reason: *reason, Tag: *tag, AppProtocol: *appProtocol,
			DeployedBy: resolveDeployedBy(*deployedBy), PRNumber: *prNumber,
			TrafficPercent: *trafficPercent, CanaryPreset: *canaryPreset,
			CanaryStages: *canaryStages, CanaryAudience: audienceFlags.who, CanaryAudienceFor: audienceFlags.duration, Environment: *environment, RollbackOn5xx: rollbackOn5xxPtr, DisableStartupCPUBoost: disableStartupCPUBoostPtr, Healthcheck: healthcheck, NoTriggers: *noTriggers, RequireAuthn: requireAuthnPtr, PlatformTenantRequired: platformTenantRequiredPtr, PublicAuth: publicAuthPtr,
			MCPTaskMigrationOverride: *mcpTaskMigrationOverride, AcceptMigrationRisks: *acceptMigrationRisks, AcceptAPIChanges: *acceptAPIChanges, OverrideFreeze: *overrideFreeze,
			ReleaseAt: releaseAt, ReleaseNotify: releaseNotify,
		}
		refKey, keyErr := deployIdempotencyKey(*idempotencyKey, refIntent)
		if keyErr != nil {
			return printErr("Invalid --idempotency-key", keyErr)
		}
		// Source-ref deploys resolve framework, entrypoint, and listener only
		// after apid checks out the requested ref. Render everything the CLI
		// knows now, and name that remote-resolution boundary instead of
		// inventing local runtime details. This remains before authentication,
		// app creation, trigger reconciliation, or the source-ref POST.
		if !jsonOutput {
			renderDeployPreflight(osStdout, deployPreflightSummary{
				Slug:              slug,
				Source:            deployPreflightRepoSource(*repo, *ref),
				RuntimeResolution: "detected remotely after checkout",
				ResourceBehavior:  "preserve existing · plan default for new app",
				Environment:       *environment,
				Release: deployPreflightScheduled(releaseAt, audienceFlags.describe(deployPreflightRelease(
					*safeDeploy, *canaryPreset, *trafficPercent, rollbackOn5xxPtr,
				))),
			})
		}
		code := cmdDeployRepoSourceRefContextWithJSONWaitOptionsAndManifestAndRollout(ctx, slug, *repo, *ref, api.DeployAnnotations{
			SourceBranch:             *sourceBranch,
			Reason:                   *reason,
			Tag:                      *tag,
			Environment:              *environment,
			DeployedBy:               resolveDeployedBy(*deployedBy),
			PRNumber:                 *prNumber,
			TrafficPercent:           optTrafficPercent(*trafficPercent),
			Canary:                   canarySpec,
			MCPTaskMigrationOverride: *mcpTaskMigrationOverride, AcceptMigrationRisks: *acceptMigrationRisks, AcceptAPIChanges: *acceptAPIChanges,
			RollbackOn5xx:          rollbackOn5xxPtr,
			DisableStartupCPUBoost: disableStartupCPUBoostPtr, Healthcheck: healthcheck,
			OverrideFreeze: *overrideFreeze, ReleaseAt: releaseAt, ReleaseNotify: releaseNotify,
		}, waitForDeploy, jsonWait, refKey, time.Duration(*waitTimeoutSeconds)*time.Second, *noTriggers, *safeDeploy, parkedDeploy,
			sourceRefAppPolicy{PlatformTenantRequired: platformTenantRequiredPtr, RequireAuthn: requireAuthnPtr, PublicAuth: publicAuthPtr, AppProtocol: appProtocolPtr})
		return code
	}

	// Remember whether the source was explicitly supplied. The zero-config
	// path may populate *tarball later with an auto-packed cwd archive, but its
	// metadata source must remain the selected working tree rather than an
	// extracted copy.
	explicitTarball := *tarball != ""
	originalTarball := *tarball

	// --template materializes an embedded starter project. For function
	// templates we force the runtime + handler so the customer doesn't
	// need to know the convention; for app templates we leave them
	// unset so imaged auto-detects.
	if *templateName != "" {
		if *templateName == "coding-agent" {
			return printErr("Deploy the functions project from source", errors.New("run gregale init --template coding-agent --path reviewer and follow README.md in that directory"))
		}
		if templates.CategoryFor(*templateName) == "operations" && !*createOnly {
			return printErr("Prepare the Operations starter first", fmt.Errorf("use gregale init --template %s --path %s, install the local SDK bundle and follow README.md, then deploy that source directory", *templateName, *templateName))
		}
		f, err := os.CreateTemp("", "gregale-template-*.tar.gz")
		if err != nil {
			return printErr("Could not create temp file", err)
		}
		tmpPath := f.Name()
		_ = f.Close()
		defer func() { _ = os.Remove(tmpPath) }()
		if err := templates.TarGz(*templateName, tmpPath); err != nil {
			return printErr("Could not materialize template", err)
		}
		*tarball = tmpPath
		explicitTarball = true
		// --image would have precedence over --template by accident;
		// reject it explicitly so the customer isn't surprised by
		// which one wins.
		if *image != "" {
			PrintFail(os.Stderr, "--template and --image are mutually exclusive")
			return 1
		}
	}
	if deployFunction && deployRuntime == "" && *tarball == "" && *image == "" && *repo == "" && contextDir != "" {
		// `deploy --function` of a directory holding handler.py refused to
		// infer the runtime the plain `deploy` of the same directory infers
		// (prod hunt r27).
		if rt, _, ok := inferFunctionRuntime(contextDir); ok {
			deployRuntime = rt
		}
	}
	if deployFunction && deployRuntime == "" {
		return printErr("Invalid --runtime", fmt.Errorf("--function requires one of: %s", strings.Join(api.FunctionRuntimes, ", ")))
	}
	if deployRuntime != "" && !api.ValidFunctionRuntime(deployRuntime) {
		return printErr("Invalid --runtime", fmt.Errorf("functions require runtime %s; got %q", strings.Join(api.FunctionRuntimes, ", "), deployRuntime))
	}

	// Read and validate the optional secret bundle before any app mutation.
	// The values stay in memory until the app exists; they are never included
	// in the source archive or printed by the CLI.
	var deploySecrets []secretsPair
	if *releaseSecretsFile != "" {
		var err error
		releaseSecretValues, err = readProjectReleaseSecrets(*releaseSecretsFile)
		if err != nil {
			return printErr("Invalid release secret file", err)
		}
		execution.extraSourceExcludes = append(execution.extraSourceExcludes, *releaseSecretsFile)
	}

	if *secretsFile != "" {
		var secretErr error
		deploySecrets, secretErr = readSecretsFile(*secretsFile)
		if secretErr != nil {
			return printErr("Could not read --secrets-file", secretErr)
		}
		// The file itself must stay out of the source archive. `gregale
		// start` excluded it, but `deploy --secrets-file` packed a .env-style
		// file kept in the source tree verbatim (hunt #10, H10-41).
		if abs, absErr := filepath.Abs(*secretsFile); absErr == nil {
			execution.extraSourceExcludes = append(execution.extraSourceExcludes, abs)
		}
		if *templateName != "" {
			if err := validateTemplateSecrets(*templateName, deploySecrets); err != nil {
				return printErr("Invalid --secrets-file", err)
			}
		}
		execution.extraSourceExcludes = append(execution.extraSourceExcludes, *secretsFile)
	}

	// Zero-config (issue #313): no source flag → pack the selected source
	// directory and deploy it, mirroring the --template branch above (temp
	// tarball → set *tarball → fall through to the shared upload path). This
	// is an App-type deploy (runtime/handler stay unset) so the server's
	// builder detects the framework; we only detect locally for the UX line and
	// to set --dockerfile when a Dockerfile is at the root. --repo returned
	// earlier and --template already set *tarball, so reaching here with both
	// *image and *tarball empty means the customer gave no source at all.
	// Issue #737 / ADR-083: resolved shape from the selected source directory or
	// the explicit --function/--app short-circuit. Defaults to
	// shapeApp so a --tarball / --image / --template deploy (no cwd
	// pack) stays on the existing app-shaped path. The CreateApp call
	// below reads resolvedShape and sets Type="function" on the wire
	// only when the cwd path picked function mode — explicit
	// --function/--app outside the cwd pack also write to
	// resolvedShape via this variable in the same branch.
	var resolvedShape = shapeApp
	var gitArchivePath string
	var gitArchiveExcludes []string
	var gitArchiveBuildOnlyFiles map[string][]byte
	// sourceRoot is persisted only for workspace-context deploys. An empty
	// value means the uploaded archive root and preserves the legacy wire shape.
	var sourceRoot string
	// resolvedSimplePlan is resolved once the selected source is authoritative. The
	// normal deploy and `--plan` paths then share the same app defaults without
	// affecting functions, projects, or explicit lifecycle modes.
	var resolvedSimplePlan *simpleapp.Plan
	var workspaceContextRoot string
	// Issue #737 / ADR-083: explicit --function / --app on a
	// --tarball / --template path skips the cwd detector (no cwd
	// pack happens), but still flips resolvedShape so CreateApp
	// sends Type="function" when the customer asked for it. Without
	// this branch, `gregale deploy --tarball my.tgz --function` would
	// still create an app-type app row.
	if deployFunction {
		resolvedShape = shapeFunction
		// Default the wire --handler to the function-template
		// convention so a customer who runs `gregale deploy
		// --tarball my.tgz --function --runtime node22` without
		// --handler gets the same shape as
		// `gregale --template function-node --tarball my.tgz`.
		// Without this, apid's function validator rejects the
		// empty handler form field with a 400.
		if deployHandler == "" {
			deployHandler = defaultTemplateHandler
		}
	} else if deployApp {
		resolvedShape = shapeApp
	}
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil {
		// Don't fail the deploy yet — only the no-(--image|--tarball)
		// path actually reads cwd. We still need it for the
		// gregale.yaml fan-out (issue #791 PR-C), so we surface
		// the error there if needed.
		cwd = ""
	}
	sourceDir := cwd
	if *image != "" {
		// An immutable image has no local source view. Keep cwd out of
		// framework detection, doctor, manifest, workflow, and trigger paths.
		sourceDir = ""
	}
	if *sourcePath != "" {
		if cwdErr != nil {
			return printErr("Could not resolve deploy source", cwdErr)
		}
		var sourceErr error
		sourceDir, sourceErr = resolveDeploySourceDir(cwd, *sourcePath)
		if sourceErr != nil {
			return printErr("Invalid deploy source", sourceErr)
		}
		// Resolve workspace membership independently of GitHub provenance so
		// --worktree also gets the same repository context when the repo has no
		// origin. Only an explicitly selected workload can expand the upload
		// scope; a plain deploy from a repository root remains unchanged.
		if repoRoot, rootErr := gitRootFromCwd(sourceDir); rootErr == nil {
			tree := deployContextTree(repoRoot, sourceDir, *worktree, selectedSourceMode == deploySourceHEAD)
			contextRoot, selectedRoot, workspace, contextReason, contextErr := resolveWorkspaceContextReason(repoRoot, sourceDir, tree)
			if contextErr != nil {
				return printErr("Could not resolve workspace build context", contextErr)
			}
			if contextReason != "" {
				_, _ = fmt.Fprintf(osStderr, "Build context: %s.\n", contextReason)
			}
			if workspace {
				workspaceContextRoot = contextRoot
				sourceRoot = selectedRoot
			}
		}
	}
	// Compose secrets declared with file: are read from the checkout and
	// sent with the deploy, never inside the source (ADR-20261213183620).
	var fileSecrets composeFileSecretSet
	if sourceDir != "" && *image == "" {
		var fileErr error
		fileSecrets, fileErr = composeFileSecrets(sourceDir, deploySecrets)
		if fileErr != nil {
			return printErr("Could not read a Compose secret file", fileErr)
		}
		deploySecrets = append(deploySecrets, fileSecrets.pairs...)
		execution.extraSourceExcludes = append(execution.extraSourceExcludes, fileSecrets.paths...)
	}
	if !api.ValidAppSlug(slug) {
		problem := api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid slug", "slug must be 3–40 chars, lowercase letters, digits, and hyphens")
		return printErr("Invalid --name", &api.APIError{Problem: *problem})
	}
	// ADR-985: a manifest listing several functions fans out into one
	// single-function deploy per entry, before any app or upload exists.
	if !existingApp && developerSync == nil && !projectRequested && !deployFunction && !deployApp &&
		*image == "" && *tarball == "" && *templateName == "" && *repo == "" {
		fnManifest, fnFromCode, isFunctionSet, fnErr := functionSetManifestFromCode(sourceDir)
		if fnErr != nil {
			return printErr("Invalid deploy manifest", fnErr)
		}
		if isFunctionSet {
			if eventHistory != nil {
				return printErr("Invalid flags", errors.New("event history requires a single workload"))
			}
			if *eventFixtures != "" {
				return printErr("Invalid flags", errors.New("--event-fixtures requires a single workload"))
			}
			if *issueSourceMaps != "" {
				return printErr("Invalid source-map publication", errors.New("source-map publication requires a single workload; select its source with --path"))
			}
			// A guided single-app launch owns its target; fan-out would
			// bypass that resolver and deploy different app names.
			if execution.resolveApp != nil {
				return printErr("Function set needs a separate deployment", errors.New("this guided launch targets one app; use gregale deploy to review and deploy the function set"))
			}
			if len(queueCanaryBindings) > 0 {
				return printErr("Invalid flags", errors.New("--queue-canary-binding requires a single workload"))
			}
			// --plan/--preview stays local: the fan-out reserved each app
			// before its child plan refused --runtime (rc.318 field report).
			if *simplePlan {
				return functionSetDeploy{cwd: cwd, projectDir: sourceDir, projectSlug: slug, manifest: fnManifest, fromCode: fnFromCode, out: osStdout}.printPlan()
			}
			return deployFunctionSet(ctx, functionSetDeploy{
				args: args, cwd: cwd, projectDir: sourceDir, projectSlug: slug, manifest: fnManifest, fromCode: fnFromCode,
				planOnly:   *dryRun || *diff || *serverDiff || *createOnly,
				noTriggers: *noTriggers,
			})
		}
	}
	// A plain `gregale deploy` of a repository whose root is no single app
	// but a Compose project or several service roots deploys the project.
	// Nothing is created before the project plan is reviewed (or --yes).
	// --plan shows the project's split itself (printDeployWorkloadPlan).
	if !projectRequested && !existingApp && len(executions) == 0 && developerSync == nil && !*simplePlan &&
		!deployFunction && !deployApp && deployRuntime == "" && deployHandler == "" &&
		*image == "" && *tarball == "" && *templateName == "" && *repo == "" && sourceDir != "" {
		if reason := multiServiceSource(sourceDir); reason != "" {
			if !jsonOutput {
				PrintProgress(osStderr, "%s; deploying it as one project (use --app or --function to deploy a single app)", reason)
			}
			return cmdDeployTarballToExisting(ctx, append([]string{"--project"}, args...), false)
		}
	}
	if !projectRequested && !existingApp && !jsonOutput && !*simplePlan && *image == "" && *tarball == "" &&
		*templateName == "" && *repo == "" && sourceDir != "" {
		if compose := composeFileIn(sourceDir); compose != "" {
			PrintProgress(osStderr, "%s is not used: this deploys the folder as one app (use --project to deploy the Compose project)", compose)
		}
	}
	if !projectRequested && !existingApp && !jsonOutput && sourceDir != "" {
		if committedName := committedProjectName(sourceDir); committedName != "" {
			// Prod hunt r89: a plain deploy made a standalone app although
			// gregale.yaml names a project.
			PrintProgress(osStderr, "gregale.yaml names project %s; this deploys one standalone app (use --project to deploy the project)", committedName)
		}
	}
	// --project is an explicit, safe opt-in to project apply. Keep the
	// existing single-app slug rules for --name and --path, while making
	// tarball/template invocations intuitive by using their basename when
	// no name was supplied. An explicit --project-slug always wins.
	if projectRequested && *projectSlug == "" {
		projectName := slug
		switch {
		case *name == "" && *tarball != "":
			projectName = defaultProjectSlug(*tarball)
		case *name == "" && *templateName != "":
			projectName = *templateName
		case *name == "" && linkedProject != "":
			projectName = linkedProject
		case *name == "":
			// gregale.yaml `project: {name: X}` names the project first
			// (prod hunt r89: `config explain` said it won, but deploy
			// used the directory name and doubled the service slug).
			// Compose names its project at the top level; a directory
			// name that differs must not claim another project's apps.
			if committedName := committedProjectName(sourceDir); committedName != "" {
				projectName = committedName
			} else if composeName := composeProjectName(sourceDir); composeName != "" {
				projectName = composeName
			}
		}
		*projectSlug = sanitizeProjectSlug(projectName)
	}
	if projectRequested && !api.ValidProjectSlug(*projectSlug) {
		return printErr("Invalid --project-slug", projectSlugValidationError(*projectSlug))
	}
	if *appSlugPrefix != "" && !projectRequested {
		return printErr("Invalid --prefix", errors.New("--prefix names a project's new apps; use it with --project"))
	}
	if *adoptApps && !projectRequested {
		return printErr("Invalid --adopt", errors.New("--adopt moves standalone apps into a project; use it with --project"))
	}
	var explicitHeadProv *zeroConfigProvenance
	if selectedSourceMode == deploySourceHEAD {
		resolved, resolveErr := resolveExplicitHeadProvenance(sourceDir)
		if resolveErr != nil {
			return printErr("Could not select committed HEAD", fmt.Errorf("--source=head requires a Git repository with a commit: %w", resolveErr))
		}
		explicitHeadProv = &resolved
	}
	// Authenticate before any deploy-time zero-config source scan or archive
	// extraction. The local --plan path is the deliberate exception: it resolves
	// the same source selection below but never needs account state or remote
	// access. Explicit HEAD validation above only reads local Git metadata.
	//
	// zero-config path can inspect the working tree, run doctor checks, and
	// materialise a potentially large archive; doing that for an unauthenticated
	// invocation wastes customer CPU/IO and can expose source-side diagnostics
	// before the CLI reports the actionable login error. Explicit image/tarball
	// deploys retain their historical auth point below because they do not scan
	// or package the working tree here.
	localZeroConfig := *image == "" && *tarball == ""
	var client *Client
	var err error
	if !*simplePlan && (localZeroConfig || explicitTarball) {
		var authErr error
		client, authErr = deployClientOrAnonymous(ctx, 5*time.Minute, *anonymous, projectRequested)
		if authErr != nil {
			return printErr("Not logged in", authErr)
		}
	}
	// An explicitly shaped reservation is complete without source bytes. Stop
	// before zero-config discovery, git inspection, doctor, hashing, or archive
	// creation so an unrelated working tree cannot affect create-only latency.
	if *createOnly && *templateName == "" && *sourcePath == "" && !*worktree && (deployFunction || deployApp) {
		createReq := buildCreateRequest(slug, resolvedShape, deployRuntime, requireAuthnPtr, appProtocolPtr, *profile)
		createReq.PlatformTenantRequired = platformTenantRequiredPtr
		applyDeployLifecycleToCreateRequest(&createReq, *executionMode, *restartPolicy, *startupDeadlineS, *maxRetries)
		if *vcpu != 0 {
			createReq.VCPU = *vcpu
		}
		requestedSlug := slug
		var createErr error
		var nameUnavailable bool
		slug, nameUnavailable, createErr = createOrFetchAppWithAlternatives(ctx, client, createReq, createReq, sourceDir, nil, requireAuthnPtr, appProtocolPtr, publicAuthPtr, nil)
		if createErr != nil {
			return printErr("Could not create or fetch app", createErr)
		}
		printSlugAlternativeNotice(requestedSlug, slug, nameUnavailable)
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"slug": slug, "status": "ready"}))
		}
		PrintOK(osStdout, "App %s is ready for configuration; no deployment uploaded.", slug)
		return 0
	}
	if explicitTarball {
		// Snapshot and extract the explicit archive before any doctor,
		// preview, manifest, or trigger work. The snapshot is also the path
		// uploaded below, so every local decision is made against the exact
		// bytes that reach the API rather than against the caller's cwd.
		archivePath, archiveSourceDir, archiveCleanup, archiveErr := materializeDeployArchive(*tarball)
		if archiveErr != nil {
			return printErr("Bad --tarball", archiveErr)
		}
		*tarball = archivePath
		sourceDir = archiveSourceDir
		defer archiveCleanup()
	}
	if localZeroConfig {
		selectedSourceDir := sourceDir
		provVal, ok, perr := zeroConfigProvenance{}, false, error(nil)
		if explicitHeadProv != nil {
			provVal, ok = *explicitHeadProv, true
		} else {
			provVal, ok, perr = resolveZeroConfigProvenance(selectedSourceDir)
		}
		if ok {
			prov = &provVal
			if provVal.Dirty {
				if dirtyOut, dirtyErr := runGitCmd(provVal.Root, "status", "--porcelain"); dirtyErr == nil {
					for _, line := range strings.Split(strings.TrimRight(dirtyOut, "\n"), "\n") {
						if line != "" {
							dirtyFileCount++
						}
					}
					dirtyBuildFiles = uncommittedBuildFiles(dirtyOut, provVal.Root, selectedSourceDir)
					if file, untracked := uncommittedProjectFile(dirtyOut, provVal.Root, selectedSourceDir); file != "" && !*worktree {
						switch {
						case untracked && path.Base(file) != "gregale.yaml":
							// HEAD has no Compose file, so the project would plan no workloads.
							return printErr("Compose file not committed", fmt.Errorf("%s is not committed, and deploy ships committed HEAD without it; commit it, or rerun with --worktree to ship the working tree", file))
						case untracked:
							PrintWarn(osStderr, "%s is not committed; this deploy ignores it. Use --worktree to ship it.", file)
						default:
							PrintWarn(osStderr, "%s has uncommitted changes; this deploy uses its committed version. Use --worktree to ship your edits.", file)
						}
					}
				}
			}
			if dirtyFileCount > 0 && !*worktree {
				PrintWarn(osStderr, "%d local %s excluded from deploy; shipping committed HEAD.%s Use --worktree to include them.", dirtyFileCount, pluralizeDeployChange(dirtyFileCount), dirtyBuildFilesSuffix(dirtyBuildFiles))
			}
			if *deployedBy == "" && provVal.DeployedBy != "" {
				*deployedBy = provVal.DeployedBy
			}
			if !*worktree {
				archiveRoot := selectedSourceDir
				if workspaceContextRoot != "" || *sourcePath == "" {
					archiveRoot = provVal.Root
				}
				for name := range packExtraExcludeSet(archiveRoot, execution.extraSourceExcludes) {
					gitArchiveExcludes = append(gitArchiveExcludes, name)
				}
				archivePath, committedSourceDir, committedCleanup, archiveErr := materializeCommittedGitSource(
					provVal, selectedSourceDir, sourceRoot, *sourcePath, workspaceContextRoot,
				)
				if archiveErr != nil {
					return printErr("Could not archive git HEAD", archiveErr)
				}
				gitArchivePath = archivePath
				sourceDir = committedSourceDir
				defer committedCleanup()
				if workspaceContextRoot != "" {
					PrintProgress(os.Stderr, "archiving workspace HEAD (%s) with build root %s", provVal.SHA[:7], sourceRoot)
				} else if *sourcePath == "" {
					PrintProgress(os.Stderr, "archiving HEAD (%s) from %s", provVal.SHA[:7], filepath.Base(cwd))
				} else {
					PrintProgress(os.Stderr, "archiving HEAD (%s) from --path %s", provVal.SHA[:7], *sourcePath)
				}
			}
		} else if !errors.Is(perr, ErrNotInGitRepo) && !errors.Is(perr, ErrNoGitRemote) {
			return printErr("Could not resolve git metadata", perr)
		}
	}
	if *simplePlan {
		sourceKind := simpleapp.SourceDirectory
		if *image != "" {
			sourceKind = simpleapp.SourceImage
		}
		// ADR-20261026145832: deploy --plan is the one local plan. A source
		// with several workloads shows its split, as `scan` does, without
		// login or upload.
		if *image == "" {
			if scan, scanErr := reposcan.Scan(os.DirFS(sourceDir)); scanErr == nil && len(scan.Workloads) > 1 {
				return printDeployWorkloadPlan(scan)
			}
		}
		// A plan must refuse what the deploy would refuse. The deploy runs
		// these manifest checks only after login, so --plan used to print
		// an "apply this plan" for a manifest the deploy rejects (H10-67).
		if *image == "" && !projectRequested && !*noTriggers {
			if manifestErr := validateSingleAppManifestTargets(sourceDir, slug); manifestErr != nil {
				return printErr("Invalid deploy manifest", manifestErr)
			}
		}
		plan, planWarnings, planErr := resolveSimpleAppPlanWithWarnings(sourceDir, slug, *profile, sourceKind, *app, *function, strings.TrimSpace(*executionMode))
		if planErr != nil {
			return printErr("Could not resolve simple app plan", planErr)
		}
		source, changes := deployPreflightSource(prov, *worktree, dirtyFileCount, *image, *templateName, originalTarball, *sourcePath)
		preview := newCLIPreview("local inference", slug, *environment, source, changes, "No login or remote state checked; resource defaults and runtime inference are not a deployment guarantee.")
		deploymentPreviewTargetSources(preview, contextDir, *name != "", explicit["environment"])
		specs, err := previewEventSubscriptions(diffCLIOptions{Slug: slug, Cwd: sourceDir, Image: *image, Environment: *environment, NoTriggers: *noTriggers})
		if err != nil {
			return printErr("Invalid event subscriptions", err)
		}
		preview.EventSubscriptions = specs
		return renderSimpleAppPlanWithWarnings(osStdout, plan, planWarnings, jsonOutput || *diffJSON, preview)
	}
	if (deployRuntime != "" || deployHandler != "") && !deployFunction {
		functionSource := localZeroConfig && detectShape(sourceDir) == shapeFunction
		if !functionSource {
			return printErr("Invalid function flags", fmt.Errorf("--runtime and --handler require an explicit or detected function-shaped deploy"))
		}
	}
	if *dockerfile {
		if dockerfileErr := validateExplicitDockerfile(sourceDir); dockerfileErr != nil {
			return printErr("Invalid --dockerfile", dockerfileErr)
		}
	}
	// Cluster A: local doctor preflight. Zero-config deploys run the
	// deterministic source checks automatically in warn-only mode; the
	// explicit --doctor-strict variant keeps the fail-fast policy gate.
	// Runs runDoctorChecks against the selected source directory (cwd for
	// zero-config, extracted archive contents for --tarball/--template) BEFORE
	// any HTTP / pack. Errors exit 1 with the doctor report printed to stderr
	// (pre-network, no half-state).
	// Warnings render but don't fail (mirrors the standalone cmdDoctor
	// exit semantics). The selected source is scanned regardless of whether
	// it came from --tarball, --template, or zero-config — the doctor catches
	// source-side failure modes
	// (stateless_only_violation, app_loopback_bound, env_var_missing) from the
	// selected source. Only when that source is unreachable (cwdErr != nil for
	// zero-config) does the gate skip — in that case the server-side validators
	// on upload are the catch.
	// A declared durable-entity project must have its source artifacts prepared
	// before upload, even when advisory doctor checks are disabled. This does not
	// execute handlers or enable platform preview gates.
	if sourceDir != "" {
		if check, present := doctorCheckDurableEntities(sourceDir); present && check.Status == "error" {
			return printErr("Durable entity project is not ready", errors.New(check.Hint))
		}
	}
	doctorEnabled := *doctorStrict || (!*noDoctor && localZeroConfig)
	if doctorEnabled && sourceDir != "" && (!execution.sourcePreflightChecked || *doctorStrict) {
		doctorShape := resolvedShape
		if !deployFunction && !deployApp {
			doctorShape = detectShape(sourceDir)
		}
		// env-required compares the app's env and secret names first; a
		// reference missing only from local files is a warning (CLI audit
		// 2026-10-31). The plain deploy reads them too: without them it
		// warned that REDIS_URL was undeclared on an app a cache binding had
		// set it on (prod hunt 2026-11-28). Outside --doctor-strict the read
		// is best effort with a short timeout: a first deploy has no app
		// yet, and an unreadable app only keeps the local-files warning, not
		// a "not checked" note.
		// A project deploy's slug names the project, not an app: reading its
		// env asked apid for /v1/apps/<project>/secrets of an app that need
		// not exist. The project plan checks each service.
		var appEnv *doctorAppEnv
		switch {
		case projectRequested:
		case *doctorStrict:
			loaded := loadDoctorAppEnv(ctx, slug, sourceDir)
			appEnv = &loaded
		default:
			quick, cancel := context.WithTimeout(ctx, doctorAppEnvQuickTimeout)
			if loaded := loadDoctorAppEnv(quick, slug, sourceDir); loaded.Reason == "" {
				appEnv = &loaded
			}
			cancel()
		}
		rep := runDoctorChecksForApp(sourceDir, doctorShape, appEnv)
		if projectRequested {
			// The project root is not one app: the plan scans each Compose
			// service on its own, and an image-only project has no source
			// framework at all. A root profile warned "framework_not_detected
			// ... supply an explicit Dockerfile" for a valid project of
			// digest-pinned images (retail-store GREG-05).
			rep.Profile = nil
		}
		if *doctorStrict && rep.HasErrors() {
			if jsonOutput {
				_ = json.NewEncoder(osStderr).Encode(struct {
					Doctor doctorReport `json:"doctor"`
					Exit   int          `json:"exit"`
				}{rep, 1})
			} else {
				renderDoctorDeploy(osStderr, rep, true)
			}
			return 1
		}
		if *doctorStrict && rep.HasStrictWarnings() && !jsonOutput {
			renderDoctorDeploy(osStderr, rep, true)
		}
		if !*doctorStrict && (rep.HasErrors() || rep.HasWarnings() || rep.HasProfileWarnings()) {
			renderDoctorDeployPreflight(rep, jsonOutput)
		}
		// Cluster A (F7 perf): doctor already walked the selected source. Signal
		// runPackPreflight to skip its own loopback-bind and
		// arch-mismatch scans so we don't double-walk the repo.
		doctorPreflightRan = true
	}
	// localSourceWarning names credential-looking files a local-files
	// upload (no Git archive) left out; the receipt repeats it for --json.
	localSourceWarning := ""
	if *image == "" && *tarball == "" {
		if cwdErr != nil {
			return printErr("Could not read current directory", cwdErr)
		}
		// Issue #1182: refactored zero-config `gregale deploy` (no
		// flags). When the selected source is in a git repo with an
		// `origin` remote we pack via `git archive HEAD` (the committed
		// tree, not the working tree) and fall through to the normal
		// buildCreateRequest → CreateApp → DeployTarball pipeline
		// below. The legacy cmdDeployZeroConfig + mustOpen +
		// sourceTarballSidecar trio is gone — that path bypassed
		// CreateApp and dropped every deploy flag. The new path
		// preserves ADR-115's source-tarball trust boundary (the
		// source-tarball endpoint stays as the install-token CI
		// path) by NOT routing through it; it goes through the same
		// CreateApp + DeployTarball wire as --tarball / --template.
		//
		// `--path` normally changes only the selected tree: `git archive
		// HEAD:path/to/app` makes that directory the archive root. When the
		// selected path is a declared workspace workload, the full repository
		// is retained as the build context and sourceRoot points at the member.
		// The explicit `--worktree` opt-in skips the Git archive and packs the
		// selected directory (or its workspace repository context) from disk.
		//
		// Three outcomes from resolveZeroConfigProvenance:
		//   - ok=true,  err=nil   → pack HEAD, stamp provenance
		//   - ok=false, err=ErrNotInGitRepo / ErrNoGitRemote → fall
		//     through to the cwd-auto-pack branch below
		//     (existing behavior preserved for non-git dirs and for
		//     git repos without origin)
		//   - ok=false, err=other → surface the error
		// Provenance and the committed archive were resolved before doctor.
		// sourceDir now names the extracted HEAD view in default mode, or the
		// selected working directory when --worktree/non-git fallback applies.
		// Issue #737 / ADR-083: resolveDeployShape does detect +
		// infer + print in one seam so the unit test can drive the
		// "Detected:" line without bringing up apid. The print goes
		// BEFORE the multipart upload so the customer's first
		// response from the CLI is the deploy shape. An explicit
		// --function / --app short-circuits the detector — see the
		// mutex block above.
		//
		// Issue #1182: resolve the per-plan upload cap from the
		// customer's account before any packing happens. The CLI used
		// to use the Free/Hobby floor (100 MB) for every customer
		// because it lacked an authed round-trip this early; that
		// silently truncated Pro/Scale archives to 100 MB even though
		// the server would have accepted 250 MB. The Whoami call uses
		// a separate authed client so the deploy timeout on
		// authedClientWithDeployTimeout (5 min, line 1382) is not
		// affected — Whoami is a small JSON GET and never needs the
		// deploy budget.
		sourceCap := sourceUploadCap{mb: defaultZeroConfigSourceCapMB, verified: true}
		if client != nil {
			sourceCap = resolveSourceUploadCap(ctx, client)
			if warning := sourceCap.warning(); warning != "" {
				PrintWarn(osStderr, "%s", warning)
			}
		}
		planCapMB := sourceCap.mb
		if gitArchivePath != "" {
			// Project deploys deliberately have no single root workload. The
			// server-side planner scans the complete repository and selects each
			// workload independently, so asking the single-app detector to classify
			// the repository root rejects valid monorepos whose markers only live in
			// nested members.
			if !projectRequested && !deployFunction && !deployApp {
				detected, rt, hnd, detectErr := detectGitArchiveShape(gitArchivePath, sourceRoot)
				if detectErr != nil {
					return printErr("Could not detect committed deploy source", detectErr)
				}
				if detected == shapeFunction {
					resolvedShape = shapeFunction
					displayRuntime, displayHandler := rt, hnd
					if deployRuntime != "" {
						displayRuntime = deployRuntime
					} else {
						deployRuntime = rt
					}
					if deployHandler != "" {
						displayHandler = deployHandler
					} else {
						deployHandler = hnd
					}
					if !jsonOutput && !execution.compactProgress {
						PrintOK(osStdout, "Detected: function, runtime=%s, handler=%s, class=function", displayRuntime, displayHandler)
					}
				}
			}
			buildOnlyFiles, buildOnlyErr := gitArchiveGoBuildOnlyFiles(
				gitArchivePath, sourceRoot, resolvedShape, deployRuntime,
			)
			if buildOnlyErr != nil {
				return printErr("Could not prepare committed deploy source", buildOnlyErr)
			}
			gitArchiveBuildOnlyFiles = buildOnlyFiles
			path, n, scanFindings, packErr := packGitArchive(gitArchivePath, planCapMB, secretScanMode, gitArchiveBuildOnlyFiles, dockerfileSource(sourceDir), gitArchiveExcludes...)
			if packErr != nil {
				return printErr("Could not pack committed HEAD", sourceCap.explain(packErr))
			}
			if n == 0 {
				return printErr("No deployable source found in "+filepath.Base(sourceDir),
					errors.New("the committed HEAD contains no regular source files after deploy exclusions"))
			}
			defer func() { _ = os.Remove(path) }()
			renderSecretScanWarnings(scanFindings, osStderr)
			PrintProgress(osStderr, "packing %d file(s) from committed HEAD", n)
			*tarball = path
		}
		// Run the source-directory auto-detect + auto-pack switch when
		// no Git archive was selected. This covers the existing
		// non-git/non-origin fallback and the explicit --worktree mode.
		if *tarball == "" && projectRequested {
			// Preserve the complete selected repository for ScanProject. A project
			// root is allowed to contain only nested workload markers; framework
			// detection belongs to the planner, not this single-app CLI path.
			var excludes []string
			excludes, localSourceWarning = excludeDeployCredentials(sourceDir, dockerfileSource(sourceDir), execution.extraSourceExcludes...)
			overrides, scanFindings, scanErr := scanAndRedactEnvFiles(sourceDir, secretScanMode)
			scanFindings, scanErr = withoutExcludedFindings(sourceDir, excludes, scanFindings, scanErr)
			if scanErr != nil {
				return printErr("Secret scan failed", scanErr)
			}
			path, _, n, packErr := autoPackSource(sourceDir, sourceDir, false, planCapMB, overrides, excludes...)
			if packErr != nil {
				return printErr("Could not pack project source", sourceCap.explain(packErr))
			}
			if n == 0 {
				_ = os.Remove(path)
				return printErr("No project source found in "+filepath.Base(sourceDir), errors.New("the selected directory contains no regular source files after deploy exclusions"))
			}
			defer func() { _ = os.Remove(path) }()
			renderSecretScanWarnings(scanFindings, osStderr)
			PrintProgress(osStderr, "packing %d project file(s) from %s", n, filepath.Base(sourceDir))
			*tarball = path
		}
		if *tarball == "" {
			// production-us hunt #4: a gregale.yaml that failed to parse made
			// shape detection fall back to file heuristics and print
			// "Detected: app" for a function before the real error appeared.
			if _, _, manifestErr := gregalemanifest.Load(sourceDir); manifestErr != nil {
				return printErr("Invalid deploy manifest", manifestErr)
			}
			detected, rt, hnd, err := resolveDeployShape(sourceDir, deployFunction, deployApp, jsonOutput || execution.compactProgress, deployRuntime, deployHandler)
			if err != nil {
				if staticOnlySource(sourceDir) {
					err = errStaticOnlySource
				}
				return printErr("No deployable source found in "+filepath.Base(sourceDir), err)
			}
			switch detected {
			case shapeFunction:
				// An explicit --runtime / --handler on the CLI wins over
				// the inferred value (customer may be overriding the
				// default-extension→runtime map). The helper already
				// printed "Detected: function, runtime=<rt>, handler=<h>"
				// using the inferred values; the wire uses whatever is
				// in deployRuntime / deployHandler here.
				if deployRuntime == "" {
					deployRuntime = rt
				}
				if deployHandler == "" {
					deployHandler = hnd
				}
				// Pack the cwd so the multipart upload has a tarball —
				// the function convention needs the file on the wire for
				// imaged to stage it. The secret-scan pass runs before the
				// tarball is sealed so a Stripe key committed to
				// .env.production by accident is dropped before it leaves
				// the workstation; --secret-scan=off disables it.
				packRoot := sourceDir
				flatContext := false
				if workspaceContextRoot != "" {
					packRoot = workspaceContextRoot
					flatContext = true
				}
				var excludes []string
				excludes, localSourceWarning = excludeDeployCredentials(packRoot, dockerfileSource(sourceDir), execution.extraSourceExcludes...)
				overrides, scanFindings, scanErr := scanAndRedactEnvFiles(packRoot, secretScanMode)
				scanFindings, scanErr = withoutExcludedFindings(packRoot, excludes, scanFindings, scanErr)
				if scanErr != nil {
					return printErr("Secret scan failed", scanErr)
				}
				path, _, n, err := autoPackSource(sourceDir, packRoot, flatContext, planCapMB, overrides, excludes...)
				if err != nil {
					return printErr("Could not pack deploy source", sourceCap.explain(err))
				}
				defer func() { _ = os.Remove(path) }()
				renderSecretScanWarnings(scanFindings, osStderr)
				PrintProgress(osStderr, "packing %d file(s) from %s", n, filepath.Base(sourceDir))
				*tarball = path
				resolvedShape = shapeFunction
			case shapeApp:
				packRoot := sourceDir
				flatContext := false
				if workspaceContextRoot != "" {
					packRoot = workspaceContextRoot
					flatContext = true
				}
				var excludes []string
				excludes, localSourceWarning = excludeDeployCredentials(packRoot, dockerfileSource(sourceDir), execution.extraSourceExcludes...)
				overrides, scanFindings, scanErr := scanAndRedactEnvFiles(packRoot, secretScanMode)
				scanFindings, scanErr = withoutExcludedFindings(packRoot, excludes, scanFindings, scanErr)
				if scanErr != nil {
					return printErr("Secret scan failed", scanErr)
				}
				path, fw, n, err := autoPackSource(sourceDir, packRoot, flatContext, planCapMB, overrides, excludes...)
				if err != nil {
					return printErr("Could not pack deploy source", sourceCap.explain(err))
				}
				defer func() { _ = os.Remove(path) }()
				renderSecretScanWarnings(scanFindings, osStderr)
				if fw == fwDocker {
					*dockerfile = true
				}
				PrintProgress(osStderr, "packing %d file(s) from %s", n, filepath.Base(sourceDir))
				*tarball = path
				resolvedShape = shapeApp
			}
		}
	}

	if !projectRequested && resolvedShape == shapeFunction && sourceDir != "" && developerSync == nil && !isFunctionSetMember(ctx) {
		warnIgnoredFunctionConfig(osStderr, sourceDir, slug, deployRuntime, deployHandler)
	}

	// gregale.yaml's worker: section (or lifecycle.execution_mode) decides how
	// the first boot is judged, so it must reach the app before the build: a
	// worker created in request mode never passes the HTTP readiness check,
	// and the saved settings only apply after a live deploy (Hunt 12 H12-28).
	if !projectRequested && resolvedShape == shapeApp && !explicit["execution-mode"] && sourceDir != "" {
		if mode := manifestDeployExecutionMode(sourceDir); mode != "" {
			*executionMode = mode
		}
	}
	// An explicit --execution-mode request is the simple plan's own mode, so
	// it gets the same plan --plan previews (#6632).
	if !projectRequested && resolvedShape == shapeApp && (*executionMode == "" || strings.TrimSpace(*executionMode) == api.ExecutionModeRequest) &&
		*restartPolicy == "" && *startupDeadlineS == 0 && *maxRetries == 0 {
		sourceKind := simpleapp.SourceDirectory
		if *image != "" {
			sourceKind = simpleapp.SourceImage
		}
		plan, planErr := resolveSimpleAppPlan(sourceDir, slug, *profile, sourceKind, true, false, strings.TrimSpace(*executionMode))
		if planErr != nil {
			return printErr("Could not resolve simple app plan", planErr)
		}
		resolvedSimplePlan = &plan
	}

	queueCanaryNames, queueCanaryErr := deploymentQueueCanaryBindings(*tarball, sourceRoot, queueCanaryBindings)
	if queueCanaryErr != nil {
		return printErr("Invalid --queue-canary-binding", queueCanaryErr)
	}
	if len(queueCanaryNames) > 0 {
		overrides := make(map[string]string, len(execution.overrideEnv)+1)
		for key, value := range execution.overrideEnv {
			overrides[key] = value
		}
		encoded, _ := json.Marshal(queueCanaryNames)
		overrides[api.QueueCanaryCapabilityEnv] = string(encoded)
		execution.overrideEnv = overrides
	}

	var preparedIssueSourceMaps *issues.SourceMapSet
	if *issueSourceMaps != "" {
		set, snapshot, cleanup, sourceMapErr := prepareDeployIssueSourceMaps(*tarball, sourceRoot, *issueSourceMaps, *issueSourceMapDirectory)
		if sourceMapErr != nil {
			return printErr("Source maps do not match the deployment source", sourceMapErr)
		}
		defer cleanup()
		preparedIssueSourceMaps, *tarball = set, snapshot
		if !jsonOutput {
			PrintProgress(osStdout, "Source maps: %d verified bundle(s); publish before promoting production traffic", len(set.Request.Manifest.Artifacts))
		}
	}

	// Render one coherent, non-secret summary after the source view and local
	// inference are authoritative, but before any app creation, binding change,
	// trigger staging, or source upload. Project deploys and read-only previews
	// already have dedicated plan renderers; developer watch mode has its own
	// per-sync receipt and must not repeat this block on every save.
	if !jsonOutput && !*diff && !projectRequested && developerSync == nil && !execution.compactProgress {
		source, localChanges := deployPreflightSource(
			prov, *worktree, dirtyFileCount, *image, *templateName, originalTarball, *sourcePath,
		)
		buildPlan := buildPreviewBuildPlan(sourceDir, resolvedShape, deployRuntime, deployHandler, "", *image != "", *dockerfile)
		renderDeployPreflight(osStdout, deployPreflightSummary{
			Slug:                slug,
			Source:              source,
			LocalChanges:        localChanges,
			Environment:         *environment,
			BuildPlan:           buildPlan,
			SimpleAppPlan:       resolvedSimplePlan,
			ResourceProfile:     *profile,
			ExecutionMode:       *executionMode,
			Healthcheck:         healthcheck,
			AppProtocol:         strings.TrimSpace(*appProtocol),
			QueueCanaryBindings: queueCanaryNames,
			Release: deployPreflightScheduled(releaseAt, audienceFlags.describe(deployPreflightRelease(
				*safeDeploy, *canaryPreset, *trafficPercent, rollbackOn5xxPtr,
			))),
			Image:  *image != "",
			Caches: manifestRedisPlanLines(sourceDir, slug, *environment),
		})
	}

	if client == nil {
		var authErr error
		client, authErr = deployClientOrAnonymous(ctx, 5*time.Minute, *anonymous, projectRequested)
		if authErr != nil {
			return printErr("Not logged in", authErr)
		}
	}
	if !projectRequested && !*noTriggers {
		if manifestErr := validateSingleAppManifestTargets(sourceDir, slug); manifestErr != nil {
			return printErr("Invalid deploy manifest", manifestErr)
		}
	}
	if projectRequested {
		if manifestErr := validateProjectManifestConfig(sourceDir); manifestErr != nil {
			return printErr("Invalid project deploy manifest", manifestErr)
		}
	}
	if explicitTarball && *diff {
		if archiveErr := validatePreviewArchivePlanLimit(ctx, client, *tarball); archiveErr != nil {
			return printErr("Bad --tarball", archiveErr)
		}
	}
	// Fingerprint local source bytes before the first deployment mutation so
	// the default logical retry key follows the exact archive being shipped.
	// Deploys with an explicit key can skip this extra read unless source-map
	// publication needs to verify the accepted deployment's source identity.
	if localImage != nil {
		// Save and convert only now, after every check that could refuse
		// the deploy: the image can be gigabytes. --boot runs first, so a
		// broken image is neither saved nor uploaded.
		if *bootLocalImage {
			// A local image has no source dir, so read gregale.yaml's mode
			// from the working directory here (the source path reads it at
			// manifestDeployExecutionMode above).
			bootMode := strings.TrimSpace(*executionMode)
			if bootMode == "" && cwd != "" {
				bootMode = manifestDeployExecutionMode(cwd)
			}
			if err := deployBootModeProblem(bootMode, healthcheck); err != nil {
				return printErr("Invalid flags", err)
			}
			if code := runDeployBootCheck(ctx, deployBootFlags{image: localImage.sourceName, app: slug, healthPath: *healthcheckPath, envFile: *bootEnvFile, ramMB: deployBootRAMMB(*profile), mode: bootMode, grpc: deployBootGRPC(healthcheck)}); code != 0 {
				return code
			}
		}
		localImageCleanup, code := localImage.prepare(ctx)
		defer localImageCleanup()
		if code != 0 {
			return code
		}
	}
	sourceSHA256 := ""
	// Previews also need the digest even with an explicit idempotency key.
	if *tarball != "" && (strings.TrimSpace(*idempotencyKey) == "" || *diff || preparedIssueSourceMaps != nil) {
		sourceSHA256, err = tarballSHA256(*tarball)
		if err != nil {
			// Keep the established CLI error title for invalid customer
			// tarballs (including symlink rejection); fingerprinting is
			// a preflight detail, not a new failure category.
			return printErr("Bad --tarball", err)
		}
	}
	appProtocolIntent := ""
	if appProtocolPtr != nil {
		appProtocolIntent = *appProtocolPtr
	}
	deployIntent := deployIdempotencyIntent{
		OverrideEnv: execution.overrideEnv, Replaces: execution.replaces,
		Slug: slug, Shape: resolvedShape, Runtime: deployRuntime, Handler: deployHandler, HasSecrets: len(deploySecrets) > 0,
		Image: localImageIntent(*image, localImage), SourceSHA256: sourceSHA256, SourceRoot: sourceRoot,
		Profile: *profile, Dockerfile: *dockerfile, RequireAuthn: requireAuthnPtr, PlatformTenantRequired: platformTenantRequiredPtr, PublicAuth: publicAuthPtr,
		AppProtocol: appProtocolIntent, ExecutionMode: *executionMode, RestartPolicy: *restartPolicy,
		StartupDeadlineS: *startupDeadlineS, MaxRetries: *maxRetries, Reason: *reason, Tag: *tag,
		DeployedBy: resolveDeployedBy(*deployedBy), PRNumber: *prNumber,
		TrafficPercent: *trafficPercent, CanaryPreset: *canaryPreset,
		CanaryStages: *canaryStages, CanaryAudience: audienceFlags.who, CanaryAudienceFor: audienceFlags.duration, Environment: *environment, RollbackOn5xx: rollbackOn5xxPtr, DisableStartupCPUBoost: disableStartupCPUBoostPtr,
		MCPTaskMigrationOverride: *mcpTaskMigrationOverride, AcceptMigrationRisks: *acceptMigrationRisks, AcceptAPIChanges: *acceptAPIChanges, Healthcheck: healthcheck, ReadinessProbe: readiness, NoTriggers: *noTriggers,
		ProjectSlug: *projectSlug, DeployOnly: *deployOnly, DeployExclude: *deployExclude, OverrideFreeze: *overrideFreeze,
		ReleaseAt: releaseAt, ReleaseNotify: releaseNotify, LocalImages: *localImages,
	}
	if preparedIssueSourceMaps != nil {
		deployIntent.IssueSourceMapsSHA256 = preparedIssueSourceMaps.Digest
	}
	deployKey, keyErr := deployIdempotencyKey(*idempotencyKey, deployIntent)
	if keyErr != nil {
		return printErr("Invalid --idempotency-key", keyErr)
	}
	// Deploy preview short-circuit (PR-0 of the deploy-diff cluster).
	// Runs AFTER authedClient so the SDK reads can resolve, and
	// BEFORE the Phase 3 / CreateApp / Deploy body so no writes
	// happen. --diff and --dry-run never ship a deploy.
	if *diff {
		if *dockerfile && *tarball != "" {
			if err := validateExplicitDockerfileArchive(*tarball, sourceRoot); err != nil {
				return printErr("Dockerfile build unavailable", err)
			}
		}
		previewWorkflows, workflowErr := loadWorkflowManifestForDeploy(ctx, client, sourceDir)
		if workflowErr != nil {
			return printErr("Workflow manifest validation failed", workflowErr)
		}
		previewWorkflows = memberWorkflows(ctx, slug, previewWorkflows)
		// Project deploys have a different preview contract from a
		// single-app diff: the apply path is driven by ScanProject, so
		// preview must use that same planner and render the complete
		// workload/managed/warning response. Keeping this branch ahead
		// of runDiff prevents a project preview from silently falling
		// back to the root-app diff (issue #1976).
		if projectRequested {
			if *profile != "" {
				return printErr("Invalid flags", fmt.Errorf("%s applies to a single app and cannot be combined with --project, --only, or --project-slug", resourceSizeSpelling(explicit)))
			}
			var previewImages []composeLocalImage
			if *localImages {
				// The preview names the local-image services on the scan
				// but builds and uploads nothing.
				images, err := previewComposeLocalImages(ctx, sourceDir, splitCSV(*deployOnly), splitCSV(*deployExclude))
				if err != nil {
					return printErr("Could not prepare local images", err)
				}
				previewImages = images
				ctx = localImagesScanContext(ctx, images)
			}
			if *safeProjectDeploy {
				// Preview the digests the release would deploy.
				var err error
				if ctx, err = atomicImagePinsContext(ctx, sourceDir, previewImages, *dockerConfigPath); err != nil {
					return printErr("Could not pin image tags", err)
				}
			}
			if explicit["docker-config"] {
				// The preview checks the images with them; only an
				// apply stores them.
				var err error
				if ctx, err = projectRegistryCredentialsContext(ctx, sourceDir, previewImages, *dockerConfigPath); err != nil {
					return printErr("Could not read registry credentials", err)
				}
			}
			return runProjectDeployPreviewWithMode(ctx, client, *tarball, *projectSlug,
				*bindingRepo, *productionBranch, *deployOnly, *deployExclude, *installID,
				*deployShowAffected, *diffJSON,
				*diffStrict || !*diffLenient, *noTriggers, *environment, platformTenantRequiredPtr)
		}
		opts := buildDiffOptionsWithLifecycle(slug, resolvedShape, deployRuntime, deployHandler, *image, sourceDir, requireAuthnPtr, appProtocolPtr, *profile, *vcpu, *executionMode, *restartPolicy, *startupDeadlineS, *maxRetries)
		source, changes := deployPreflightSource(prov, *worktree, dirtyFileCount, *image, *templateName, originalTarball, *sourcePath)
		opts.Preview = newCLIPreview("remote comparison", slug, "", source, changes, "Compares current remote settings; build execution and readiness are not verified. State can change before deployment.")
		deploymentPreviewTargetSources(opts.Preview, contextDir, *name != "", explicit["environment"])
		opts.TargetLinked = sourceLinkedTo(contextDir, slug)
		opts.BuildPlan = buildPreviewBuildPlan(sourceDir, resolvedShape, deployRuntime, deployHandler, sourceSHA256, *image != "", *dockerfile)
		if *postgresCapacity {
			var commit string
			if gitArchivePath != "" && prov != nil {
				commit = prov.SHA
			}
			candidate := postgresdiagnosis.NewRolloutCandidate(*image, sourceSHA256, commit)
			opts.PostgresCandidate, opts.PostgresPoolMax = &candidate, *postgresPoolMax
		}
		opts.TrafficPercent = optTrafficPercent(*trafficPercent)
		opts.Canary = canarySpec
		opts.Workflows = previewWorkflows
		opts.EventFixturesPath = *eventFixtures
		opts.EventHistory = eventHistory
		opts.MaxEventLoss = eventLossBudget
		opts.QueueCanaryBindings = queueCanaryNames
		opts.PRNumber = *prNumber
		opts.NoTriggers, opts.Environment = *noTriggers, *environment
		opts.Safe = *safeDeploy
		opts.JSON = *diffJSON
		// --strict is the default; --lenient opts out.
		opts.Strict = !*diffLenient
		opts.Lenient = *diffLenient
		opts.ServerDiff = *serverDiff
		return runDiff(ctx, client, opts)
	}

	if *resumeUploadID != "" && *tarball == "" {
		return printErr("Invalid upload retry", errors.New("no source archive was resolved for the original upload"))
	}

	// Phase 3 (repo decomposition) one-key provision path. Triggered
	// by any project scope control (--project, --project-slug, --only,
	// --exclude, --persist-exclude, or --show-affected) on a --tarball /
	// --template / zero-config
	// pack. The plan is fetched via ScanProject, the apply is
	// transactional on the server (rollback on over-quota per
	// ADR-050), and mutation requires --yes or an interactive prompt;
	// non-TTY invocations fail closed after rendering the plan.
	if projectRequested {
		if *createOnly {
			// A project deploy creates and binds what gregale.yaml declares
			// with `create` before the first build (ADR-20261106105015 §1),
			// so there is nothing to bootstrap with an empty app first.
			return printErr("Invalid flags", fmt.Errorf("--create-only cannot be combined with --only or --project-slug; to have resources ready before the first build, declare them in gregale.yaml with `create: true`"))
		}
		if *profile != "" {
			return printErr("Invalid flags", fmt.Errorf("%s applies to a single app and cannot be combined with --project, --only, or --project-slug", resourceSizeSpelling(explicit)))
		}
		// Make sure the tarball resolves the same way it does for
		// the legacy path: --template materialises, zero-config packs
		// $PWD. The block above already populated *tarball in those
		// cases; if it's still empty, we have no source.
		if *tarball == "" {
			return printErr("One-key provision requires --tarball, --template, or a TTY cwd",
				errors.New("no source resolved"))
		}
		if (*bindingRepo == "") != (*installID == 0) {
			return printErr("Invalid project binding", errors.New("--repository and --install-id must be provided together"))
		}
		if *bindingRepo != "" {
			if err := validateRepoSlug(*bindingRepo); err != nil {
				return printErr("Invalid --repository", err)
			}
		}
		openTarball, err := openCustomerFile(*tarball)
		if err != nil {
			return printErr("Could not open tarball", err)
		}
		defer func() { _ = openTarball.Close() }()
		prodBranch := *productionBranch
		onlyList := splitCSV(*deployOnly)
		excludeList := splitCSV(*deployExclude)
		if ok, clash := intersect(onlyList, excludeList); ok {
			return printErr("Invalid flags", fmt.Errorf(
				"--only and --exclude share workload(s): %s",
				strings.Join(clash, ", ")))
		}
		if releaseSecretValues != nil {
			raw, hash, err := stageProjectReleaseSecretConfig(ctx, client, *projectSlug, *releaseSecretRequestID, releaseSecretValues, *releaseConfigFile)
			if err != nil {
				return printErr("Release secret staging failed", err)
			}
			releaseConfigRequestHash = hash
			ctx = api.ContextWithProjectReleaseConfig(ctx, raw)
			if *progressiveProjectDeploy {
				ctx = api.ContextWithProjectProgressiveRelease(ctx)
			}
			if *stabilizeProjectDeploy {
				ctx = api.ContextWithProjectStabilization(ctx)
			}
		}
		var composeImages []composeLocalImage
		if *localImages {
			composeImages, err = prepareComposeLocalImages(ctx, sourceDir, onlyList, excludeList)
			if err != nil {
				return printErr("Could not prepare local images", err)
			}
			if *bootLocalImage {
				if code := runComposeDeployBootCheck(ctx, composeBootFlags{dir: sourceDir, only: onlyList, exclude: excludeList, envFile: *bootEnvFile, ramMB: deployBootRAMMB(*profile), deploy: true}); code != 0 {
					return code
				}
			}
			ctx = localImagesScanContext(ctx, composeImages)
		}
		if *safeProjectDeploy {
			// An atomic release deploys digests: pin each Compose image tag
			// now, so the scan and apply bind the same images
			// (ADR-20261019120004 amendment 1).
			if ctx, err = atomicImagePinsContext(ctx, sourceDir, composeImages, *dockerConfigPath); err != nil {
				return printErr("Could not pin image tags", err)
			}
		}
		if explicit["docker-config"] {
			if ctx, err = projectRegistryCredentialsContext(ctx, sourceDir, composeImages, *dockerConfigPath); err != nil {
				return printErr("Could not read registry credentials", err)
			}
		}
		plan, err := client.ScanProjectWithBindingEnvironment(ctx, openTarball, filepath.Base(*tarball),
			*projectSlug, *bindingRepo, prodBranch, *installID, onlyList, excludeList, *deployPersistExclude, *noTriggers, *environment, platformTenantRequiredPtr)
		if err != nil {
			return printErr("Scan failed", err)
		}
		if *localImages {
			if err := localImagesPlanProblem(plan, composeImages); err != nil {
				return printErr("Local images unavailable", err)
			}
		}
		if *safeProjectDeploy && (plan.SafeRelease == nil || *stabilizeProjectDeploy && (plan.SafeRelease.Verification == nil || plan.SafeRelease.Verification.Stabilization == nil || !plan.SafeRelease.Verification.Stabilization.Enabled) || *progressiveProjectDeploy && (plan.SafeRelease.Verification == nil || !plan.SafeRelease.Verification.Progressive || plan.SafeRelease.Configuration == nil) || *workerHealthProjectDeploy && (plan.SafeRelease.Verification == nil || plan.SafeRelease.Verification.WorkerHealth == nil) || *workersProjectDeploy && (plan.SafeRelease.Worker == nil || plan.SafeRelease.Worker.AppID == "" || len(plan.SafeRelease.Worker.BindingHash) != 64) || *migrateProjectDeploy && (plan.SafeRelease.ReleaseCommand == nil || plan.SafeRelease.ReleaseCommand.Compatibility != "backward-compatible" || !plan.SafeRelease.ReleaseCommand.VerifyBaseline || len(plan.SafeRelease.ReleaseCommand.CommandHash) != 64) || *verifyProjectDeploy && plan.SafeRelease.Verification == nil || (*releaseConfigFile != "" || releaseSecretValues != nil) && (plan.SafeRelease.Configuration == nil || plan.SafeRelease.Configuration.RequestHash != releaseConfigRequestHash) || releaseSecretValues != nil && (plan.SafeRelease.Configuration == nil || plan.SafeRelease.Configuration.Secrets == nil)) {
			return printErr("Safe deploy unavailable", errors.New("server did not provide a safe release plan; no project apply was submitted"))
		}
		if !jsonOutput && plan.SafeRelease != nil && plan.SafeRelease.Configuration != nil && plan.SafeRelease.Configuration.TargetHash != plan.SafeRelease.Configuration.PreviousHash {
			PrintProgress(osStdout, "Non-secret configuration will activate with code; previous configuration version %d", plan.SafeRelease.Configuration.PreviousVersion)
		}
		if *addProjectServices && (plan.SafeRelease == nil || !plan.SafeRelease.AddServices || len(plan.SafeRelease.Additions) == 0) {
			return printErr("Service additions unavailable", errors.New("server did not acknowledge the service addition plan; no project apply was submitted"))
		}
		if !jsonOutput && *addProjectServices {
			for _, addition := range plan.SafeRelease.Additions {
				PrintProgress(osStdout, "New service at cutover: %s (%s)", addition.Slug, addition.RootDir)
			}
		}

		var secretOwners projectSecretOwners
		if len(deploySecrets) > 0 {
			secretOwners = fileSecrets.addTo(projectSecretOwnersFor(sourceDir, plan.Workloads))
		}
		plan = withProvidedEnvKeys(plan, deploySecrets, secretOwners)
		if execution.projectPlan != nil && plan.CanApply {
			if err := execution.projectPlan(ctx, client, plan); err != nil {
				return printErr("Could not review project target", err)
			}
		}
		if execution.confirmProject != nil && plan.CanApply {
			ok, err := execution.confirmProject(plan)
			if err != nil {
				return startInputExit(err)
			}
			if !ok {
				return 0
			}
		} else if code := confirmProjectPlan(plan, excludeList, *deployShowAffected, *yes); code != 0 {
			return code
		}
		approvalToken := ""
		if plan.EnvironmentProtected {
			approval, approvalErr := client.ApproveProjectEnvironment(ctx, *projectSlug, *environment,
				api.CreateProjectEnvironmentApprovalRequest{PlanToken: plan.PlanToken})
			if approvalErr != nil {
				return printErr("Protected environment approval failed", approvalErr)
			}
			approvalToken = approval.ApprovalToken
		}
		var stagedLocalImages map[string]string
		if *localImages {
			// The reviewed plan named these services; stage their images
			// for the project, then name each upload on the apply.
			uploads, stageErr := stageComposeLocalImages(ctx, client, plan, composeImages)
			if stageErr != nil {
				return printErr("Could not upload local images; no project apply was submitted", stageErr)
			}
			ctx = api.ContextWithProjectLocalImages(ctx, uploads)
			stagedLocalImages = uploads
		}
		// Returning before the apply is sent leaves nothing to deploy the
		// staged uploads; cancel them so they stop holding the account's
		// open-upload budget.
		applySent := false
		defer func() {
			if !applySent {
				cancelStagedLocalImages(ctx, client, stagedLocalImages)
			}
		}()
		// Re-open because the previous reader consumed the body.
		// openCustomerFile is the same helper used in the scan call
		// above; it's the documented path for any CLI-supplied tarball
		// (Lstat + symlink-follow guard).
		openTarball2, err := openCustomerFile(*tarball)
		if err != nil {
			return printErr("Could not reopen tarball", err)
		}
		defer func() { _ = openTarball2.Close() }()
		applyCtx := api.ContextWithOverrideFreeze(api.ContextWithIdempotencyKey(ctx, deployOperationIdempotencyKey(deployKey, "project-apply")), *overrideFreeze)
		attemptID := ""
		if *idempotencyKey != "" {
			sum := sha256.Sum256([]byte("project-apply\x00" + deployKey))
			attemptID = hex.EncodeToString(sum[:16])
		}
		projectSession, projectLock, saveErr := newSavedProjectDeploy(client, *projectSlug, *environment, api.ApplyResponse{PlanResponse: api.PlanResponse{SafeRelease: plan.SafeRelease}}, attemptID)
		if saveErr != nil {
			return printErr("Could not save project submission attempt; no apply was submitted", saveErr)
		}
		defer func() { _ = projectLock.Close() }()
		if execution.onProjectAttempt != nil {
			if err := execution.onProjectAttempt(projectSession.record.ID); err != nil {
				return printErr("Could not save the guided project session", err)
			}
		}
		projectSession.addWarning(localSourceWarning)
		applyCtx = api.ContextWithDeploymentAttempt(applyCtx, projectSession.record.Project.AttemptID)
		applySent = true
		apply, err := client.ApplyProjectPlanWithInitialSecrets(applyCtx, plan.PlanToken, openTarball2, filepath.Base(*tarball),
			*projectSlug, *bindingRepo, prodBranch, *installID, onlyList, excludeList, *deployPersistExclude, *noTriggers, *environment, approvalToken,
			projectDeployInitialSecrets(plan.Workloads, deploySecrets, secretOwners), platformTenantRequiredPtr)
		releaseUnusedLocalImages(ctx, client, plan, stagedLocalImages, apply, err)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.Problem.Code == "project_submission_mismatch" {
				projectSession.record.Project.Refused = true
				projectSession.record.Outcome = deploySubmissionRejected
				_ = projectSession.save()
			}
			return projectSubmissionFailure(projectSession, err)
		}
		if apply.SubmissionAttemptID == "" {
			if *safeProjectDeploy {
				return projectSubmissionFailure(projectSession, errors.New("atomic apply returned no durable attempt identity; inspect the saved attempt before retrying"))
			}
			projectSession.record.Project.AttemptID = ""
		} else if apply.SubmissionAttemptID != projectSession.record.Project.AttemptID {
			return projectSubmissionFailure(projectSession, errors.New("server returned a different project submission attempt"))
		}
		if saveErr := projectSession.rememberProjectApply(apply); saveErr != nil {
			return renderProjectDeployReceipt(plan, apply, projectSession, false, saveErr)
		}
		if execution.onProjectApply != nil {
			if err := execution.onProjectApply(apply); err != nil {
				return projectSubmissionFailure(projectSession, err)
			}
		}
		if len(execution.projectRetry) > 0 {
			if err := validateProjectRetryAcceptance(execution.projectRetry, apply); err != nil {
				return projectSubmissionFailure(projectSession, err)
			}
		}
		if len(deploySecrets) > 0 && !jsonOutput {
			PrintOK(osStdout, "Configured %d secret(s) before deployment across %d workload(s)", len(deploySecrets), len(plan.Workloads))
			skipped := secretOwners.skipped(plan.Workloads, deploySecrets)
			for _, key := range slices.Sorted(maps.Keys(skipped)) {
				PrintProgress(osStdout, "%s not set on %s: only other services reference it", key, strings.Join(skipped[key], ", "))
			}
		}
		if *safeProjectDeploy {
			if apply.SafeRelease == nil || apply.SafeRelease.PreviousReleaseID != plan.SafeRelease.PreviousReleaseID {
				return projectSubmissionFailure(projectSession, errors.New("server did not preserve the safe release baseline"))
			}
			if waitForDeploy {
				return waitForSafeProjectRelease(ctx, client, projectSession, time.Duration(*waitTimeoutSeconds)*time.Second)
			}
		}
		if !execution.skipProjectLink && !explicit["tarball"] && *templateName == "" && *environment == "" {
			linkCheckoutAfterProjectDeploy(osStderr, contextDir, *projectSlug, jsonOutput)
		}
		var projectWaitTimeouts []projectWaitTimeout
		if waitForDeploy && !*safeProjectDeploy && len(apply.Builds) > 0 {
			apply, projectWaitTimeouts = waitForProjectApplyTimeouts(withProjectWaitProgress(ctx, osStderr, jsonOutput), client, apply,
				time.Duration(*waitTimeoutSeconds)*time.Second)
		}
		code := finishProjectDeploy(ctx, client, plan, apply, projectSession, projectWaitTimeouts, time.Duration(*waitTimeoutSeconds)*time.Second)
		if !jsonOutput {
			renderProjectEndpointsFor(ctx, osStdout, client, apply, *projectSlug, *environment)
		}
		return code
	}

	// A template or gregale.yaml that turns on a capability the account does
	// not have stops here, before the app or an upload exists (#5756).
	if err := refuseHiddenManifestCapabilities(ctx, *templateName, sourceDir); err != nil {
		return printErr("Capability not enabled", err)
	}

	var workflowDefs []api.WorkflowSpec
	var sidecarDefs api.Sidecars
	if !*createOnly {
		workflowDefs, err = loadWorkflowManifestForDeploy(ctx, client, sourceDir)
		if err != nil {
			return printErr("Workflow manifest validation failed", err)
		}
		workflowDefs = memberWorkflows(ctx, slug, workflowDefs)
		sidecarDefs, err = loadExtensionSidecarsManifestForDeploy(ctx, client, sourceDir)
		if err != nil {
			return printErr("Extension manifest validation failed", err)
		}
	}
	manifestScope, err := manifestDeploymentScope(slug, sourceDir, *environment)
	if err != nil {
		return printErr("Manifest resource scope resolution failed", err)
	}
	if *firstDeployTarget != "" && scopeOrDefault(manifestScope) != api.DefaultEnvScope {
		return printErr("Invalid first deploy target", errors.New("the manifest selects a scope outside the first deploy review"))
	}
	// The deploy session is written after the app is created or updated;
	// prove it can be before changing anything remotely (#6625).
	if !*createOnly {
		if err := preflightDeploySessionStorage(client); err != nil {
			return printErr("Could not save deploy session", err)
		}
	}
	// A datastore image is refused after the app exists, which left an
	// empty app counting toward the app quota (prod 2026-11-15: --image
	// redis). Refuse it here, before anything is created.
	if *image != "" {
		if hint, denied := statefuldenylist.Match(*image); denied {
			return printErr("Stateless-only platform", fmt.Errorf("image %s runs a datastore, which loses its data when the app parks; %s. Nothing was created or deployed", *image, hint))
		}
	}
	resolvedApp := api.AppResponse{}
	if existingApp {
		// Developer sessions already own the app and intentionally skip the
		// create-or-fetch probe. Read its metadata once so receipts still use
		// the customer-facing canonical URL when a custom domain is configured.
		if app, readErr := client.GetApp(ctx, slug); readErr == nil {
			resolvedApp = app
		}
		if platformTenantRequiredPtr != nil {
			if _, err := client.UpdateApp(ctx, slug, api.UpdateAppRequest{PlatformTenantRequired: platformTenantRequiredPtr}); err != nil {
				return printErr("Could not update app tenant policy", err)
			}
		}
	}
	if !existingApp {
		createReq := buildCreateRequest(slug, resolvedShape, deployRuntime, requireAuthnPtr, appProtocolPtr, *profile)
		createReq.PlatformTenantRequired = platformTenantRequiredPtr
		if resolvedSimplePlan != nil {
			applySimpleAppPlanToCreateRequest(&createReq, *resolvedSimplePlan)
		}
		applyDeployLifecycleToCreateRequest(&createReq, *executionMode, *restartPolicy, *startupDeadlineS, *maxRetries)
		if *vcpu != 0 {
			createReq.VCPU = *vcpu
		}
		if err := requireTemplateSecretsBeforeFirstStart(ctx, client, *templateName, *secretsFile, *createOnly, slug); err != nil {
			return printErr("Template needs setup before its first deploy", err)
		}
		if execution.resolveApp != nil {
			resolvedApp, err = execution.resolveApp(ctx, client, createReq)
		} else if *firstDeployTarget == "new" {
			resolvedApp, err = client.CreateApp(api.ContextWithIdempotencyKey(ctx, deployKey), createReq)
		} else if *firstDeployTarget != "" {
			resolvedApp, err = client.GetApp(ctx, slug)
			if err == nil && !sameUUID(resolvedApp.ID, *firstDeployTarget) {
				err = errors.New("app identity changed after the first deploy review")
			}
		} else {
			// The simple plan's request-mode default describes a new app; on a
			// redeploy it converted worker, service and job apps back to
			// request mode before the build (Hunt 12 H12-28).
			existingReq := createReq
			if resolvedSimplePlan != nil {
				existingReq.ExecutionMode = ""
				// Only gregale.yaml's hosting.health moves an existing app's
				// health_path; a path inferred from the source must not
				// overwrite one set with `gregale app update --health-path`.
				existingReq.HealthPath = declaredHealthPath(sourceDir)
			}
			if !*createOnly {
				if code := guardUnlinkedExistingApp(ctx, client, slug, contextDir, *yes); code != 0 {
					return code
				}
			}
			// --create-only links the directory too: the MCP Tasks README
			// reserves each role with it and then deploys, and the unlinked
			// deploy warned it would replace a running release that did not
			// exist (MCP Tasks prod re-probe 2026-11-23).
			_, getErr := client.GetApp(ctx, slug)
			creating := isNotFound(getErr)
			// Another owner may hold the name: deploy under the caller's
			// suffixed alternative instead (createOrFetchAppWithAlternatives).
			var confirmExisting func(string) bool
			if !*createOnly {
				confirmExisting = func(alt string) bool {
					return guardUnlinkedExistingApp(ctx, client, alt, contextDir, *yes) == 0
				}
			}
			if *environment == "" {
				if accessErr := checkManifestAccessFlags(ctx, client, slug, sourceDir, *requireAuthn, *noRequireAuthn); accessErr != nil {
					return printErr("Manifest access conflicts with a flag", accessErr)
				}
			}
			requestedSlug := slug
			var nameUnavailable bool
			slug, nameUnavailable, err = createOrFetchAppWithAlternatives(ctx, client, createReq, existingReq, sourceDir, confirmExisting, requireAuthnPtr, appProtocolPtr, publicAuthPtr, &resolvedApp)
			if errors.Is(err, errDeployToAlternativeDeclined) {
				return 1
			}
			if err == nil {
				printSlugAlternativeNotice(requestedSlug, slug, nameUnavailable)
			}
			// A --template deploy sends the embedded template, not this
			// directory, so linking the directory to the new app is wrong:
			// `init --path web --deploy` run from a parent linked the parent,
			// and every sibling (a Compose project beside web/) then deployed
			// as that app (prod hunt r52). init links its --path itself.
			if err == nil && creating && *templateName == "" {
				rememberCreatedApp(contextDir, slug)
			}
		}
		if err != nil {
			return printErr("Could not create or fetch app", err)
		}
		if *createOnly {
			if err := deployManifestPostgresBindings(ctx, client, slug, sourceDir, *environment); err != nil {
				printPostgresDeployBindingDiagnosis(ctx, client, osStderr, slug, err)
				return printErr("Manifest database bindings failed", err)
			}
			if err := deployManifestObjectStorageBindings(ctx, client, slug, sourceDir, *environment); err != nil {
				return printErr("Manifest object-storage bindings failed", err)
			}
			if err := deployManifestRedisCaches(ctx, client, slug, sourceDir, *environment); err != nil {
				return printErr("Manifest Redis caches failed", err)
			}
			if err := deployManifestVolumes(ctx, client, slug, sourceDir, *environment); err != nil {
				return printErr("Manifest volumes failed", err)
			}
			if jsonOutput {
				return jsonOut(writeJSON(map[string]any{
					"slug":   slug,
					"status": "ready",
				}))
			}
			PrintOK(osStdout, "App %s is ready for configuration; no deployment uploaded.", slug)
			return 0
		}
	} else if *profile != "" {
		// Developer sessions reuse an existing app and skip the
		// create-or-fetch probe. Apply the requested profile explicitly so
		// `gregale dev ... --profile` has the same effect as a normal deploy.
		if _, err := client.UpdateApp(ctx, slug, api.UpdateAppRequest{ResourceProfile: profile}); err != nil {
			return printErr("Could not update app resource profile", err)
		}
	}
	appURL := deployedAppURL(slug)
	if resolvedApp.ID != "" {
		appURL = canonicalAppURL(resolvedApp)
	} else if existingApp {
		appURL = deploymentAppURL(ctx, client, slug)
	}
	if err := deployManifestPostgresBindings(ctx, client, slug, sourceDir, *environment); err != nil {
		printPostgresDeployBindingDiagnosis(ctx, client, osStderr, slug, err)
		return printErr("Manifest database bindings failed", err)
	}
	if err := deployManifestObjectStorageBindings(ctx, client, slug, sourceDir, *environment); err != nil {
		return printErr("Manifest object-storage bindings failed", err)
	}
	if err := deployManifestRedisCaches(ctx, client, slug, sourceDir, *environment); err != nil {
		return printErr("Manifest Redis caches failed", err)
	}
	if err := deployManifestVolumes(ctx, client, slug, sourceDir, *environment); err != nil {
		return printErr("Manifest volumes failed", err)
	}
	// ADR-20261122220000: gregale.verify.yaml gates this deployment, so it
	// is stored before the deployment is created. The contract is app-wide,
	// so only a production deploy changes it: a staging deploy must not
	// replace the checks that gate production.
	if *environment == "" && verifyProductionScope(manifestScope) {
		if err := deployVerificationContract(ctx, client, slug, sourceDir); err != nil {
			return printErr("Verification contract not applied", err)
		}
	}
	// Lifecycle is app-wide, so only a production deploy changes it, as a
	// production push does (ADR-20261110190000 §5).
	if resolvedShape == shapeFunction && *environment == "" && *image == "" && !isFunctionSetMember(ctx) {
		if err := applyFunctionHookLifecycle(ctx, client, slug, sourceDir, deployHandler); err != nil {
			return printErr("Could not apply snapshot hooks", err)
		}
	}
	if len(deploySecrets) > 0 {
		if err := setDeploySecretsWithScope(ctx, client, slug, deploySecrets, *environment); err != nil {
			return printErr("Could not configure --secrets-file", err)
		}
		if !jsonOutput {
			PrintOK(osStdout, "Configured %d secret(s) before deployment", len(deploySecrets))
		}
	}
	// After the app exists and --secrets-file values are sealed, so a first
	// deploy is checked and the file's names count (deploy-path review P10).
	if !projectRequested {
		warnMissingRequiredSecrets(ctx, client, slug, manifestScope, sourceDir)
	}

	// Issue #791 PR-C / ADR-090: gregale.yaml triggers are staged after
	// CreateApp so the slug exists for the FK, and before the deployment
	// request. Definite rejection restores the prior configuration. Accepted
	// or uncertain submission commits the staged state;
	// a later wait failure or cancellation does not undo accepted intent.
	// --no-triggers
	// opts out of the entire fan-out.
	var sessionLock *flock.Flock
	productionScope := verifyProductionScope(strings.TrimSpace(*environment)) && verifyProductionScope(manifestScope)
	savedSession, sessionLock, err := newSavedDeploySession(ctx, client, slug, resolvedApp.ID, sourceDir, deployKey, prov, *safeDeploy, parkedDeploy)
	if err != nil {
		return printErr("Could not save deploy session", appExistsNothingDeployed(slug, err))
	}
	defer func() { _ = sessionLock.Close() }()
	savedSession.addWarning(localSourceWarning)
	savedSession.resumeOverride = execution.resumeCommand
	if execution.attemptID != "" {
		savedSession.record.AttemptID = execution.attemptID
	} else if *firstDeployTarget != "" {
		savedSession.record.AttemptID = api.HostedFirstDeployAttemptID(deployKey)
	}
	savedSession.record.SourceSHA256 = sourceSHA256
	savedSession.record.SimpleAppPlan = newDeployReceipt(api.DeploymentResponse{}, nil, "", "", resolvedSimplePlan).SimpleAppPlan
	if err := savedSession.save(); err != nil {
		return printErr("Could not save deploy metadata", err)
	}
	if execution.onSessionSaved != nil {
		if err := execution.onSessionSaved(savedSession.record.ID); err != nil {
			return printErr("Could not link the saved deploy session", err)
		}
	}
	if productionScope && !*noTriggers && *trafficPercent != 0 {
		step, err := readDeployPostgresChanges(sourceDir)
		if err != nil {
			return savedSession.failure("Could not save manifest Postgres Changes", "configuration", err)
		}
		savedSession.record.PostgresChanges = step
		if err := savedSession.save(); err != nil {
			return savedSession.failure("Could not save manifest Postgres Changes", "configuration", err)
		}
	}
	ctx = context.WithValue(ctx, deploySessionContextKey{}, savedSession)
	ctx = api.ContextWithDeploymentAttempt(ctx, savedSession.record.AttemptID)
	if err := savedSession.preparePolicyJournal(ctx, client, sourceDir); err != nil {
		return savedSession.failure("Could not save deployment policy journal", "configuration", err)
	}
	if err := savedSession.prepareCronJournal(ctx, client, sourceDir, *environment, !deployStagesManifestCrons(*noTriggers, *trafficPercent)); err != nil {
		return savedSession.failure("Could not save deployment cron journal", "configuration", err)
	}
	ctx = api.ContextWithDeploymentSubmissionBoundary(ctx, savedSession.markSubmissionStarted)
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), manifestTriggerCleanupTimeout)
		defer cancel()
		needed := savedSession.shouldCleanPolicies()
		managed := len(savedSession.record.PolicyJournal.Intent.Desired) > 0 || savedSession.record.CronJournal != nil && savedSession.record.CronJournal.Managed
		if err := savedSession.cleanPolicies(cleanupCtx, client); err != nil {
			PrintWarn(osStderr, "Deployment settings cleanup remains pending; %s: %v", savedSession.resumeCommand(), err)
		} else if needed && managed && !jsonOutput {
			PrintProgress(osStderr, "Deployment settings cleanup complete; no deployment created")
		}
	}()
	if !jsonOutput {
		PrintProgress(osStderr, "Recovery: %s", savedSession.resumeCommand())
	}
	if err := savedSession.stagePolicies(ctx, client); err != nil {
		return savedSession.failure("Could not stage deployment policies", "configuration", err)
	}
	// Realtime manifest triggers stay client-reconciled. Like staged crons,
	// they survive accepted or uncertain submissions and are restored only
	// when the submission is definitely rejected or never sent.
	realtimeTriggers := &manifestCronTransaction{}
	defer func() {
		changes := len(realtimeTriggers.steps)
		if changes == 0 {
			return
		}
		if err := realtimeTriggers.rollback(ctx); err != nil {
			PrintWarn(osStderr, "Manifest realtime trigger rollback incomplete: %v", err)
			return
		}
		PrintProgress(osStderr, "Manifest realtime trigger rollback complete (%d change(s) reverted)", changes)
	}()

	submissionFailed := func(title string, dep api.DeploymentResponse, submissionErr error, key string) int {
		outcome := submissionOutcome(dep, submissionErr)
		if outcome != deploySubmissionRejected {
			realtimeTriggers.commit()
		}
		if savedSession != nil {
			if saveErr := savedSession.submitted(dep, submissionErr); saveErr != nil {
				submissionErr = errors.Join(submissionErr, fmt.Errorf("save deploy recovery: %w", saveErr))
			}
		}
		if outcome == deploySubmissionAccepted && dep.ID != "" {
			execution.notifyQueued(dep)
		}
		var code int
		if savedSession != nil {
			stage := "submission"
			var phase *deployPhaseError
			if errors.As(submissionErr, &phase) {
				stage = phase.stage
			}
			code = savedSession.failure(title, stage, submissionErr)
		} else {
			code = printDeploySubmissionError(title, submissionErr, slug, key, "submission", dep.ID)
		}
		if execution.onError != nil {
			execution.onError(submissionErr)
		}
		return code
	}
	applyManifestScaling := func() error {
		return savedSession.applySettings(ctx, client)
	}
	applyActivatedManifest := func() error {
		if err := applyManifestScaling(); err != nil {
			return err
		}
		if !savedSession.record.PostgresChanges.pending() {
			return nil
		}
		deployment, err := client.GetDeployment(ctx, savedSession.record.DeploymentID)
		if err != nil {
			return err
		}
		return savedSession.applyActivatedPostgresChanges(ctx, client, deployment)
	}
	if err := savedSession.stageCrons(ctx, client); err != nil {
		return savedSession.failure("Could not stage deployment crons", "configuration", err)
	}
	if !*noTriggers && *trafficPercent != 0 && sourceDir != "" {
		if m, ok, loadErr := gregalemanifest.Load(sourceDir); loadErr != nil {
			return savedSession.failure("Could not load manifest realtime triggers", "configuration", loadErr)
		} else if ok {
			if err := reconcileManifestRealtime(ctx, client, slug, m, realtimeTriggers); err != nil {
				return savedSession.failure("Manifest realtime failed", "configuration", err)
			}
		}
	}

	if productionScope {
		if err := deployManifestQueueBindings(ctx, client, slug, sourceDir, *tarball != ""); err != nil {
			return printErr("Manifest queue bindings failed", err)
		}
	}
	if err := deployManifestLabels(ctx, client, slug, sourceDir); err != nil {
		return printErr("Manifest labels failed", err)
	}
	if err := deployManifestProtection(ctx, client, slug, sourceDir); err != nil {
		return printErr("Manifest protection failed", err)
	}

	recordQueued := func(dep api.DeploymentResponse) int {
		realtimeTriggers.commit()
		saveErr := savedSession.submitted(dep, nil)
		execution.notifyQueued(dep)
		if saveErr != nil {
			return savedSession.failure("Could not save accepted deployment", "submission", saveErr)
		}
		return 0
	}

	if *tarball != "" {
		sourceURL, commitSHA := zeroConfigSourceProvenance(prov)
		// The CLI already selected the build directory while packing. Preserve
		// an archive-root selection explicitly instead of inheriting a remote
		// app's configured root for an already cropped source archive.
		uploadRoot := sourceRoot
		if uploadRoot == "" {
			uploadRoot = "."
		}
		ann := api.DeployAnnotations{
			Scope:                  manifestScope,
			SourceURL:              sourceURL,
			CommitSHA:              commitSHA,
			Environment:            *environment,
			Reason:                 *reason,
			Tag:                    *tag,
			DeployedBy:             resolveDeployedBy(*deployedBy),
			PRNumber:               *prNumber,
			Workflows:              workflowDefs,
			TrafficPercent:         optTrafficPercent(*trafficPercent),
			Canary:                 canarySpec,
			RollbackOn5xx:          rollbackOn5xxPtr,
			DisableStartupCPUBoost: disableStartupCPUBoostPtr, Healthcheck: healthcheck,
			NoTriggers:               *noTriggers,
			Companions:               sidecarDefs,
			MCPTaskMigrationOverride: *mcpTaskMigrationOverride, AcceptMigrationRisks: *acceptMigrationRisks, AcceptAPIChanges: *acceptAPIChanges,
			OverrideEnv:    execution.overrideEnv,
			LivenessProbe:  execution.livenessProbe,
			ReadinessProbe: readiness,
			OverrideFreeze: *overrideFreeze,
			ReleaseAt:      releaseAt,
			ReleaseNotify:  releaseNotify,
		}
		var (
			dep           api.DeploymentResponse
			usedResumable bool
		)
		if developerSync != nil {
			var deployErr error
			sourceSyncStarted := time.Now()
			devAnn := ann
			devAnn.DevBuildNow = execution.devBuildNow
			dep, deployErr = deployDeveloperSource(client, ctx, slug, *tarball, deployRuntime, deployHandler, *dockerfile, uploadRoot, devAnn, developerSync)
			if execution.onSourceSync != nil {
				execution.onSourceSync(time.Since(sourceSyncStarted), deployErr)
			}
			if deployErr != nil {
				return submissionFailed("Source submission failed", dep, deployErr, "")
			}
		} else if canUseResumableUpload(resolvedShape, deployRuntime, deployHandler, *dockerfile, uploadRoot, ann, *trafficPercent, *canaryPreset, *canaryStages) {
			uploadOptions := api.UploadDeployOptions{
				Runtime: deployRuntime, Handler: deployHandler, Dockerfile: *dockerfile,
				SourceRoot: uploadRoot, Scope: ann.Scope, SourceURL: ann.SourceURL, CommitSHA: ann.CommitSHA,
				Environment: ann.Environment, RollbackOn5xx: ann.RollbackOn5xx, DisableStartupCPUBoost: ann.DisableStartupCPUBoost, Healthcheck: ann.Healthcheck,
				Reason: ann.Reason, Tag: ann.Tag,
				DeployedBy: ann.DeployedBy, PRNumber: ann.PRNumber, Workflows: workflowDefs, Companions: sidecarDefs,
				NoTriggers: ann.NoTriggers, OverrideFreeze: ann.OverrideFreeze,
				ReleaseAt: ann.ReleaseAt, ReleaseNotify: ann.ReleaseNotify,
			}
			var progress resumableUploadProgress
			if !jsonOutput {
				lastPercent := -1
				progress = func(uploaded, total int64) {
					percent := int(uploaded * 100 / total)
					if percent == lastPercent && uploaded != total {
						return
					}
					lastPercent = percent
					PrintProgress(osStderr, "uploading source: %d%% (%d/%d MiB)", percent, uploaded/(1024*1024), total/(1024*1024))
				}
			}
			var uploadErr error
			uploadCtx := api.ContextWithIdempotencyKey(ctx, deployKey)
			if *resumeUploadID != "" {
				uploadCtx = context.WithValue(uploadCtx, requiredUploadIDKey{}, *resumeUploadID)
			}
			if err := execution.preparingSubmission(deployKey, "resumable", resolvedApp.ID, *tarball); err != nil {
				return printErr("Could not save source submission", err)
			}
			dep, sourceSHA256, usedResumable, uploadErr = deployResumableTarball(client, uploadCtx, slug, *tarball, progress, execution.onUploadSession, uploadOptions)
			if uploadErr == nil && !usedResumable {
				if err := execution.preparingSubmission(deployKey, "multipart", resolvedApp.ID, *tarball); err != nil {
					return printErr("Could not save source submission", err)
				}
				multipartCtx := api.ContextWithIdempotencyKey(ctx, deployOperationIdempotencyKey(deployKey, "multipart"))
				dep, uploadErr = DeployTarballWithSourceRoot(client, multipartCtx, slug, *tarball, deployRuntime, deployHandler, *dockerfile, uploadRoot, ann)
			}
			if uploadErr != nil {
				return submissionFailed("Source submission failed", dep, uploadErr, deployKey)
			}
		} else {
			if *resumeUploadID != "" {
				return submissionFailed("Source submission failed", dep, errors.New("the deploy no longer supports its original resumable upload"), deployKey)
			}
			var deployErr error
			if err := execution.preparingSubmission(deployKey, "multipart", resolvedApp.ID, *tarball); err != nil {
				return printErr("Could not save source submission", err)
			}
			multipartCtx := api.ContextWithIdempotencyKey(ctx, deployOperationIdempotencyKey(deployKey, "multipart"))
			dep, deployErr = DeployTarballWithSourceRoot(client, multipartCtx, slug, *tarball, deployRuntime, deployHandler, *dockerfile, uploadRoot, ann)
			if deployErr != nil {
				return submissionFailed("Source submission failed", dep, deployErr, deployKey)
			}
		}
		// Submission acceptance ends client-side compensation. A wait timeout or
		// cancellation does not cancel the remote deployment.
		if code := recordQueued(dep); code != 0 {
			return code
		}
		if ann.ReleaseAt != "" && dep.ScheduledRelease == nil {
			// Recover the schedule independently because a replay can return a
			// release that already started. Older servers could also return
			// an accepted deployment whose schedule was never written.
			scheduled, err := client.GetDeploymentSchedule(ctx, dep.ID)
			if err != nil {
				return submissionFailed("Could not confirm the release schedule", dep, err, deployKey)
			}
			dep.ScheduledRelease = &scheduled
		}
		issueMaps, sourceMapErr := publishDeployIssueSourceMaps(ctx, client, slug, dep, sourceSHA256, sourceRoot, preparedIssueSourceMaps)
		if sourceMapErr != nil {
			return printDeployIssueSourceMapsError(sourceMapErr, slug, dep.ID, preparedIssueSourceMaps)
		}
		if issueMaps != nil && !jsonOutput {
			PrintOK(osStdout, "Source maps ready: %d map(s) for deployment %s (%s)", issueMaps.MapCount, issueMaps.DeploymentID, issueMaps.ManifestSHA256)
		}
		if developerSync == nil {
			warnMigrationRisks(ctx, client, dep.ID)
			warnAPIChanges(ctx, client, dep.ID)
		}
		if execution.untilDevPatched != nil && dep.DevPatch != nil && dep.DevPatch.BuildDeferredUntil != nil {
			if code, handled := execution.untilDevPatched(ctx, dep); handled {
				return code
			}
		}
		if jsonOutput && !streamLogsOnJSON {
			// Legacy multipart uploads do not calculate the digest while
			// streaming, so preserve the stable receipt field there by
			// hashing after the request completes.
			if sourceSHA256 == "" {
				if sha, hashErr := tarballSHA256(*tarball); hashErr != nil {
					PrintWarn(osStderr, "could not hash source tarball for receipt (%v); source_sha256 omitted", hashErr)
				} else {
					sourceSHA256 = sha
				}
			}
			if !jsonWait {
				if err := applyManifestScaling(); err != nil {
					return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
				}
				receipt := newDeployReceipt(dep, prov, appURL, sourceSHA256, resolvedSimplePlan)
				receipt.IssueSourceMaps = issueMaps
				if execution.onReceipt != nil {
					return execution.onReceipt(sessionDeployReceipt(ctx, receipt))
				}
				code := jsonOut(writeJSON(sessionDeployReceipt(ctx, receipt)))
				return code
			}
		}
		if !waitForDeploy {
			if err := applyManifestScaling(); err != nil {
				return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
			}
			renderQueuedDeployment(dep, appURL, parkedDeploy)
			renderCronActivation(ctx)
			return 0
		}
		if jsonWait {
			code := writeWaitedDeploymentReceiptUntilWithSourceMaps(ctx, client, dep, prov, appURL, sourceSHA256, slug, time.Duration(*waitTimeoutSeconds)*time.Second, *safeDeploy, parkedDeploy, issueMaps, resolvedSimplePlan)
			return code
		}
		code := streamDeployLogsContextWithOptions(ctx, client, dep, slug, streamDeployOptions{
			onStage:         execution.onStage,
			onTerminal:      execution.onTerminal,
			onWaitEnd:       execution.onWaitEnd,
			onFailure:       execution.onFailure,
			prefixBuildLogs: execution.prefixBuildLogs,
			quiet:           streamLogsOnJSON || execution.compactProgress,
			waitTimeout:     time.Duration(*waitTimeoutSeconds) * time.Second,
			waitForRollout:  *safeDeploy,
			followRollout:   !parkedDeploy && followRolloutByDefault(),
			darkDeploy:      parkedDeploy,
		})
		// A source deploy that waited in human mode returned here without
		// applying gregale.yaml's saved settings (worker, lifecycle, scaling,
		// retry_policy); only JSON waits and image deploys applied them
		// (Hunt 12 H12-30).
		if code == 0 {
			if err := applyActivatedManifest(); err != nil {
				return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
			}
		}
		return code
	}
	// Issue #977 / ADR-116: the image-deploy path uses the JSON wire
	// (CreateDeploymentRequest), so the annotation fields ride on the
	// pointer shape — nil vs empty-string matches the DTO convention.
	annPtr := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	annIntPtr := func(v int) *int {
		if v <= 0 {
			return nil
		}
		return &v
	}
	deployCtx := api.ContextWithIdempotencyKey(ctx, deployOperationIdempotencyKey(deployKey, "json"))
	imageReq := api.CreateDeploymentRequest{
		Image:                    *image,
		Scope:                    manifestScope,
		Environment:              *environment,
		RollbackOn5xx:            rollbackOn5xxPtr,
		DisableStartupCPUBoost:   disableStartupCPUBoostPtr,
		MCPTaskMigrationOverride: *mcpTaskMigrationOverride,
		OverrideFreeze:           *overrideFreeze,
		ReleaseAt:                releaseAt,
		ReleaseNotify:            releaseNotify,
		Overrides:                deployProbeOverrides(healthcheck, readiness),
		Workflows:                workflowDefs,
		Companions:               sidecarDefs,
		TrafficPercent:           optTrafficPercent(*trafficPercent),
		Reason:                   annPtr(*reason),
		Tag:                      annPtr(*tag),
		DeployedBy:               annPtr(resolveDeployedBy(*deployedBy)),
		PRNumber:                 annIntPtr(*prNumber),
		Canary:                   canarySpec,
	}
	var dep api.DeploymentResponse
	if localImage != nil {
		uploadCtx := api.ContextWithIdempotencyKey(ctx, deployOperationIdempotencyKey(deployKey, "local-image"))
		dep, err = submitLocalImage(uploadCtx, client, slug, localImage,
			localImageUploadOptions(localImage, imageReq, healthcheck, *noTriggers), execution.onUploadSession)
	} else {
		if err := registryCredential.save(ctx, client, slug); err != nil {
			return printErr("Could not save registry credentials", err)
		}
		dep, err = client.Deploy(deployCtx, slug, imageReq)
	}
	if err != nil {
		return submissionFailed("Deploy submission failed", dep, err, deployKey)
	}
	if code := recordQueued(dep); code != 0 {
		return code
	}
	if jsonOutput && !jsonWait && !streamLogsOnJSON {
		// Image deploy path: no source tarball bytes (the digest
		// rides on dep.ImageDigest), no git detection (prov is
		// nil from the function-scope hoist), so commit_sha /
		// dirty / source_sha256 stay empty in the receipt. The
		// receipt's only delta here is app_url, computed from
		// the CLI-known slug (not the 32-hex AppID — the
		// gateway routes on slug, so the receipt's URL has to
		// be slug-shaped to actually resolve).
		if err := applyManifestScaling(); err != nil {
			return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
		}
		code := jsonOut(writeJSON(sessionDeployReceipt(ctx, newDeployReceipt(dep, nil, appURL, "", resolvedSimplePlan))))
		return code
	}
	if !waitForDeploy {
		if err := applyManifestScaling(); err != nil {
			return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
		}
		renderQueuedDeployment(dep, appURL, parkedDeploy)
		renderCronActivation(ctx)
		return 0
	}
	if jsonWait {
		code := writeWaitedDeploymentReceiptUntilWithOptions(ctx, client, dep, nil, appURL, "", slug, time.Duration(*waitTimeoutSeconds)*time.Second, *safeDeploy, parkedDeploy, resolvedSimplePlan)
		if code == 0 {
			if err := applyManifestScaling(); err != nil {
				return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
			}
		}
		return code
	}
	code := streamDeployLogsContextWithOptions(ctx, client, dep, slug, streamDeployOptions{
		onStage:         execution.onStage,
		onTerminal:      execution.onTerminal,
		onWaitEnd:       execution.onWaitEnd,
		onFailure:       execution.onFailure,
		prefixBuildLogs: execution.prefixBuildLogs,
		quiet:           streamLogsOnJSON || execution.compactProgress,
		waitTimeout:     time.Duration(*waitTimeoutSeconds) * time.Second,
		waitForRollout:  *safeDeploy,
		followRollout:   !parkedDeploy && followRolloutByDefault(),
		darkDeploy:      parkedDeploy,
	})
	if code == 0 {
		if err := applyActivatedManifest(); err != nil {
			return savedSession.failure("Saved deploy settings remain pending", "configuration", err)
		}
	}
	return code
}

func validateDeploymentReason(reason string) error {
	count := utf8.RuneCountInString(reason)
	if count > 280 {
		return fmt.Errorf("must be ≤280 characters (got %d)", count)
	}
	return nil
}

// rollbackValueFlags take a separate value argument, which is never the slug.
var rollbackValueFlags = map[string]bool{"--cutover-within": true, "--traffic-window": true, "--health-timeout": true, "--stabilize-for": true, "--consecutive-successes": true, "--to": true, "--expected-current": true, "--from-promotion": true, "--from-incident": true, "--from-comparison": true, "--to-last-passing": true, "--reason": true, "--timeout": true, "--poll-interval": true, "--restore-plan-hash": true}

// splitRollbackSlug takes the app from the one <slug> positional or --app,
// wherever they appear, and returns the remaining flags in order. Rollback
// read the slug only from the first argument, so `release rollback --app X`
// and `rollback --to v41 X` failed although the reference documents
// `[flags] <slug>` (CLI audit 2026-10-31).
func splitRollbackSlug(args []string) (string, []string, error) {
	var positional, flags []string
	app := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--app":
			if i+1 >= len(args) {
				return "", nil, errors.New("--app requires an app slug")
			}
			i++
			app = args[i]
		case strings.HasPrefix(a, "--app="):
			app = strings.TrimPrefix(a, "--app=")
		case rollbackValueFlags[a]:
			flags = append(flags, a)
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) > 1 {
		return "", nil, fmt.Errorf("unexpected argument %q (rollback takes one <slug>; pass the target with --to)", positional[1])
	}
	merged, err := mergeAppFlag(positional, app, 1)
	if err != nil {
		return "", nil, err
	}
	if len(merged) == 0 {
		return "", flags, nil
	}
	return merged[0], flags, nil
}

const rollbackUsage = "usage: gregale rollback <slug>|--app <slug> [--interactive] [--to <deployment_id|vN>|--last-healthy] [--expected-current <deployment_id|vN>] [--cutover-within DURATION] [--progressive [--guard-regressions [--traffic-window 3m] [--undo-on-latency-failure]]] [--verify [--verify-before-cutover] [--undo-on-health-failure] [--verify-latency] [--verify-live-traffic [--undo-on-live-traffic-failure]]] [--reason TEXT] [--acknowledge-releases] [--restore-databases] [--restore-plan-hash <SHA256>] [--health-timeout 2m] [--stabilize-for 30s] [--consecutive-successes 3] [--wait|--wait-for-recovery|--no-wait] [--timeout 10m] [--poll-interval 2s] [--json]\n       gregale release rollback --from-promotion ATTEMPT_ID [--to-last-passing DEPLOYMENT_ID] [--app SLUG] [--reason TEXT] [--yes]\n       gregale release rollback --from-incident INCIDENT_ID [--app SLUG] [--reason TEXT] [--yes]\n       gregale release rollback --from-comparison COMPARISON_ID [--app SLUG] [--reason TEXT] [--yes]"

// cmdRollback, cmdPark, cmdWake implement their eponymous routes.
//
// SAFE-RELEASES-G (issue #976, PR-G): cmdRollback now honours an
// optional `--to <deployment_id>` flag. When set, the handler validates
// that the named deployment (a) belongs to this app and (b) has
// status='superseded', and returns a typed error otherwise. When
// omitted, behaviour is unchanged — rollback to the most-recent
// superseded deployment. --json (top-level) emits the
// DeploymentResponse on stdout for SDK / e2e consumers.
func cmdRollback(args []string) int {
	if len(args) > 0 && args[0] == "cancel" {
		return cmdRollbackCancel(args[1:])
	}
	if len(args) > 0 && args[0] == "undo" {
		return cmdRollbackUndo(args[1:])
	}
	if len(args) > 0 && (args[0] == "targets" || args[0] == "protect") {
		return cmdRollbackTargets(args[0], args[1:])
	}
	if len(args) > 0 && (args[0] == "diagnose" || args[0] == "verify") {
		return cmdRollbackVerification(args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "check" {
		return cmdRollbackCheck(args[1:])
	}
	if len(args) > 0 && args[0] == "status" {
		return cmdRollbackStatus(args[1:])
	}
	if len(args) > 0 && args[0] == "switches" {
		return cmdRollbackSwitches(args[1:])
	}
	if len(args) > 0 && args[0] == "switch" {
		return cmdRollbackSwitch(args[1:])
	}

	if hasHelpFlag(args) {
		PrintUsage(osStdout, rollbackUsage, "rollback")
		return 0
	}
	slug, rest, slugErr := splitRollbackSlug(args)
	if slugErr != nil {
		return printErr("Invalid rollback", slugErr)
	}
	var to, current, reason, fromPromotion, fromIncident, fromComparison, lastPassing string
	lastPassingSet := false
	lastHealthy, toSet := false, false
	verify, beforeCutover, undoOnHealthFailure := false, false, false
	var progressive, guardRegressions, verifyLiveTraffic, verifyLatency, undoOnLiveTrafficFailure, undoOnLatencyFailure, waitForRecovery bool
	var cutoverWithin *int32
	var trafficWindowSeconds int32
	fromPromotionSet, fromIncidentSet, fromComparisonSet, yes := false, false, false, false
	interactive := false
	checked := false
	acknowledgeReleases := false
	restoreDatabases := false
	var restorePlanHash *string
	var healthPolicy *api.DatabaseSwitchHealthPolicy
	timeoutSet := false
	var err error
	wait, noWait := false, false
	timeout, interval := 10*time.Minute, 2*time.Second
	for i := 0; i < len(rest); i++ {
		a := rest[i] //nolint:gosec // G602: i starts at zero and the loop condition bounds it by len(rest).
		toSet = toSet || a == "--to" || strings.HasPrefix(a, "--to=")
		switch {
		case a == "--last-healthy":
			lastHealthy = true
		case a == "--verify":
			verify = true
		case a == "--progressive":
			progressive, verify, beforeCutover, verifyLiveTraffic, verifyLatency = true, true, true, true, true
		case a == "--guard-regressions":
			guardRegressions = true
		case a == "--traffic-window" || strings.HasPrefix(a, "--traffic-window="):
			_, value, inline := strings.Cut(a, "=")
			if !inline && i+1 < len(rest) {
				i++
				value = rest[i]
			}
			if trafficWindowSeconds, err = parseRollbackTrafficWindow(value); err != nil {
				return printErr("Invalid traffic window", err)
			}
		case a == "--verify-latency":
			verifyLatency, verifyLiveTraffic = true, true
		case a == "--verify-live-traffic":
			verifyLiveTraffic = true
		case a == "--wait-for-recovery":
			waitForRecovery, wait = true, true
		case a == "--undo-on-live-traffic-failure":
			undoOnLiveTrafficFailure = true
		case a == "--undo-on-latency-failure":
			undoOnLatencyFailure = true
		case a == "--undo-on-health-failure":
			undoOnHealthFailure = true
		case a == "--verify-before-cutover":
			beforeCutover = true
		case a == "--cutover-within" || strings.HasPrefix(a, "--cutover-within="):
			_, value, inline := strings.Cut(a, "=")
			if !inline && i+1 < len(rest) {
				i++
				value = rest[i]
			}
			if err := setCutoverWithin(&cutoverWithin, value); err != nil {
				return printErr("Invalid cutover deadline", err)
			}
		case a == "--interactive":
			interactive = true
		case a == "--acknowledge-releases":
			acknowledgeReleases = true
		case a == "--health-timeout" || a == "--stabilize-for" || a == "--consecutive-successes" || strings.HasPrefix(a, "--health-timeout=") || strings.HasPrefix(a, "--stabilize-for=") || strings.HasPrefix(a, "--consecutive-successes="):
			key, value, inline := strings.Cut(a, "=")
			if !inline && i+1 < len(rest) {
				i++
				value = rest[i]
			}
			if err := setRollbackHealthFlag(&healthPolicy, key, value); err != nil {
				return printErr("Invalid health policy", err)
			}
		case a == "--restore-databases":
			restoreDatabases = true
		case a == "--restore-plan-hash" || strings.HasPrefix(a, "--restore-plan-hash="):
			_, value, inline := strings.Cut(a, "=")
			if !inline && i+1 < len(rest) {
				i++
				value = rest[i]
			}
			if restorePlanHash != nil || !api.ValidRollbackPlanHash(value) {
				return printErr("Invalid rollback", errors.New("--restore-plan-hash requires one lowercase SHA-256 digest from --restore-impact"))
			}
			restorePlanHash = &value
		case a == "--to":
			i++
			if i >= len(rest) {
				return printErr("Missing value", fmt.Errorf("--to requires a deployment_id"))
			}
			to = rest[i] //nolint:gosec // G602: bounds checked immediately above
		case strings.HasPrefix(a, "--to="):
			to = a[len("--to="):]
		case a == "--wait":
			wait = true
		case a == "--no-wait":
			noWait = true
		case a == "--expected-current" || a == "--from-promotion" || a == "--from-incident" || a == "--from-comparison" || a == "--to-last-passing" || a == "--reason" || a == "--timeout" || a == "--poll-interval":
			i++
			if i >= len(rest) {
				return printErr("Missing value", fmt.Errorf("%s requires a value", a))
			}
			value := rest[i] //nolint:gosec // G602: i is non-negative and bounds checked immediately above.
			switch a {
			case "--expected-current":
				checked = true
				current = value
			case "--from-promotion":
				fromPromotionSet = true
				fromPromotion = value
			case "--from-incident":
				fromIncidentSet = true
				fromIncident = value
			case "--from-comparison":
				fromComparisonSet, fromComparison = true, value
			case "--to-last-passing":
				lastPassingSet, lastPassing = true, value
			case "--reason":
				reason = value
			case "--timeout":
				timeoutSet = true
				timeout, err = time.ParseDuration(value)
			case "--poll-interval":
				interval, err = time.ParseDuration(value)
			}
			if err != nil {
				return printErr("Invalid duration", err)
			}
		case strings.HasPrefix(a, "--expected-current="):
			checked = true
			current = strings.TrimPrefix(a, "--expected-current=")
		case strings.HasPrefix(a, "--from-promotion="):
			fromPromotionSet = true
			fromPromotion = strings.TrimPrefix(a, "--from-promotion=")
		case strings.HasPrefix(a, "--from-incident="):
			fromIncidentSet = true
			fromIncident = strings.TrimPrefix(a, "--from-incident=")
		case strings.HasPrefix(a, "--from-comparison="):
			fromComparisonSet, fromComparison = true, strings.TrimPrefix(a, "--from-comparison=")
		case strings.HasPrefix(a, "--to-last-passing="):
			lastPassingSet, lastPassing = true, strings.TrimPrefix(a, "--to-last-passing=")
		case strings.HasPrefix(a, "--reason="):
			reason = strings.TrimPrefix(a, "--reason=")
		case strings.HasPrefix(a, "--timeout=") || strings.HasPrefix(a, "--poll-interval="):
			key, value, _ := strings.Cut(a, "=")
			if key == "--timeout" {
				timeoutSet = true
				timeout, err = time.ParseDuration(value)
			} else {
				interval, err = time.ParseDuration(value)
			}
			if err != nil {
				return printErr("Invalid duration", err)
			}
		case a == "--yes" || a == "-y":
			yes = true
		case strings.HasPrefix(a, "-"):
			return printErr("Unknown flag", fmt.Errorf("%q (rollback accepts --to <deployment|vN>)", a))
		default:
			return printErr("Unexpected argument", fmt.Errorf("%q (rollback takes one <slug>; pass the target with --to)", a))
		}
	}
	if cutoverWithin != nil && (restoreDatabases || interactive || fromPromotionSet || fromIncidentSet || fromComparisonSet || !lastHealthy && (!validDeploymentRef(to) || !validDeploymentRef(current))) {
		return printErr("Invalid rollback", errors.New("--cutover-within requires --last-healthy or an exact --to and --expected-current pair for a code rollback"))
	}
	if undoOnLatencyFailure && (!progressive || !guardRegressions) {
		return printErr("Invalid rollback", errors.New("--undo-on-latency-failure requires --progressive and --guard-regressions"))
	}
	if waitForRecovery {
		if noWait {
			return printErr("Invalid rollback", errors.New("--wait-for-recovery cannot be combined with --no-wait"))
		}
		if !verifyLiveTraffic || !undoOnLiveTrafficFailure && !undoOnHealthFailure && !undoOnLatencyFailure {
			return printErr("Invalid rollback", errors.New("--wait-for-recovery requires --verify-live-traffic and an automatic undo option"))
		}
		if !timeoutSet {
			timeout = rollbackRecoveryTimeout
		}
	}
	if guardRegressions && !progressive {
		return printErr("Invalid rollback", errors.New("--guard-regressions requires --progressive"))
	}
	if !api.ValidRollbackTrafficWindow(trafficWindowSeconds, progressive, guardRegressions) {
		return printErr("Invalid rollback", errors.New("--traffic-window requires --progressive and --guard-regressions"))
	}
	if progressive && !timeoutSet {
		stageTimeout := api.RollbackTrafficStageTimeout
		if trafficWindowSeconds != 0 {
			stageTimeout = api.RollbackExtendedTrafficStageTimeout
		}
		timeout += 2 * stageTimeout
	}
	if undoOnLiveTrafficFailure && !verifyLiveTraffic {
		return printErr("Invalid rollback", errors.New("--undo-on-live-traffic-failure requires --verify-live-traffic"))
	}
	if verifyLatency && !verify {
		return printErr("Invalid rollback", errors.New("--verify-latency requires --verify"))
	}
	if verifyLiveTraffic && !verify {
		return printErr("Invalid rollback", errors.New("--verify-live-traffic requires --verify"))
	}
	if undoOnHealthFailure && !verify {
		return printErr("Invalid rollback", errors.New("--undo-on-health-failure requires --verify"))
	}
	if beforeCutover && !verify {
		return printErr("Invalid rollback", errors.New("--verify-before-cutover requires --verify"))
	}
	if verify {
		if restoreDatabases || interactive || fromPromotionSet || fromIncidentSet || fromComparisonSet || (!lastHealthy && (!validDeploymentRef(to) || !validDeploymentRef(current))) {
			return printErr("Invalid rollback", errors.New("--verify requires --last-healthy or an exact --to and --expected-current pair for a code rollback"))
		}
		if healthPolicy == nil {
			policy := api.DefaultDatabaseSwitchHealthPolicy()
			healthPolicy = &policy
		}
	}
	if healthPolicy != nil {
		if !restoreDatabases && !verify {
			return printErr("Invalid rollback", errors.New("health verification options require --restore-databases or --verify"))
		}
		if err := healthPolicy.Validate(); err != nil {
			return printErr("Invalid health policy", err)
		}
	}
	if restorePlanHash != nil && (!restoreDatabases || !acknowledgeReleases) {
		return printErr("Invalid rollback", errors.New("--restore-plan-hash requires --restore-databases and --acknowledge-releases"))
	}
	if lastHealthy && (toSet || fromPromotionSet || fromIncidentSet || fromComparisonSet || lastPassingSet || interactive || restoreDatabases || acknowledgeReleases || yes || checked && !validDeploymentRef(current)) {
		return printErr("Invalid rollback", errors.New("--last-healthy selects a checked code rollback and cannot be combined with another selector, release acknowledgement or database restore"))
	}
	if lastPassingSet && (!fromPromotionSet || fromIncidentSet || fromComparisonSet || !api.ValidDeploymentResponseCheckID(lastPassing)) {
		return printErr("Invalid last passing rollback", errors.New("--to-last-passing requires an exact deployment ID and --from-promotion"))
	}
	if fromComparisonSet && (!api.ValidProductionReplayComparisonID(fromComparison) || fromPromotionSet || fromIncidentSet) {
		return printErr("Invalid comparison rollback", errors.New("--from-comparison requires a comparison UUID as the only rollback evidence selector"))
	}
	if !fromIncidentSet && slug == "" {
		slug = linkedAppForMissingSlug()
		if slug == "" {
			PrintUsage(os.Stderr, rollbackUsage, "rollback")
			return 1
		}
	}
	if fromIncidentSet {
		if _, ok := api.RegressionIncidentKey(fromIncident); !ok {
			return printErr("Invalid incident rollback", errors.New("--from-incident requires a production regression incident ID"))
		}
		if fromPromotionSet || checked || to != "" || interactive || restoreDatabases || acknowledgeReleases || noWait {
			return printErr("Invalid incident rollback", errors.New("--from-incident selects the rollback pair and follows it through production verification"))
		}
	}
	if fromPromotionSet || fromIncidentSet || fromComparisonSet {
		if checked || to != "" || interactive || restoreDatabases || acknowledgeReleases || noWait {
			return printErr("Invalid evidence rollback", errors.New("the evidence selects an exact pair and follows it through production verification"))
		}
		if err := validateRollbackFlags(false, "", "", "", wait, timeout, interval); err != nil {
			return printErr("Invalid rollback", err)
		}
		return cmdRollbackFromEvidence(slug, fromPromotion, fromIncident, fromComparison, lastPassing, reason, yes, timeout, interval)
	}
	if interactive {
		for i := 0; i < len(rest); i++ {
			switch {
			case rest[i] == "--interactive":
			case rest[i] == "--timeout" || rest[i] == "--poll-interval":
				i++ // The parser above already checked the value.
			case strings.HasPrefix(rest[i], "--timeout=") || strings.HasPrefix(rest[i], "--poll-interval="):
			default:
				return printErr("Invalid interactive rollback flags", errors.New("--interactive accepts only --timeout and --poll-interval; choose the target and confirm in the flow"))
			}
		}
		if err := validateRollbackFlags(false, "", "", "", false, timeout, interval); err != nil {
			return printErr("Invalid rollback", err)
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", errors.New("--interactive requires terminal input and output; use --to and --expected-current for scripts or JSON"))
		}
		return cmdRollbackInteractive(slug, timeout, interval)
	}
	if wait && noWait {
		return printErr("Invalid rollback", errors.New("--wait and --no-wait are mutually exclusive"))
	}
	waitOptions := rollbackWaitOptions{wait: wait, recovery: waitForRecovery, interval: interval}
	checkedRequest := api.RollbackRequest{
		Reason: reason, LastHealthy: lastHealthy, CutoverWithinSeconds: cutoverWithin,
		Verify: verify, VerifyBeforeCutover: beforeCutover, HealthPolicy: healthPolicy, UndoOnHealthFailure: undoOnHealthFailure,
		Progressive: progressive, GuardRegressions: guardRegressions, TrafficWindowSeconds: trafficWindowSeconds,
		VerifyLiveTraffic: verifyLiveTraffic, VerifyLatency: verifyLatency, UndoOnLiveTrafficFailure: undoOnLiveTrafficFailure,
		UndoOnLatencyFailure: undoOnLatencyFailure,
	}
	if lastHealthy {
		if err := validateRollbackFlags(false, "", "", "", wait, timeout, interval); err != nil {
			return printErr("Invalid rollback", err)
		}
		return cmdCheckedRollback(slug, "", current, checkedRequest, false, timeout, waitOptions)
	}
	if err := validateRollbackFlags(checked, to, current, reason, wait, timeout, interval); err != nil {
		return printErr("Invalid rollback", err)
	}
	if restoreDatabases {
		if current != "" {
			return printErr("Invalid rollback", errors.New("--restore-databases cannot be combined with --expected-current; the switch checks the live release itself"))
		}
		if !timeoutSet {
			timeout = databaseSwitchDefaultTimeout
		}
		return cmdRollbackRestoreDatabases(slug, to, restorePlanHash, healthPolicy, acknowledgeReleases, noWait, timeout, interval)
	}
	if current != "" {
		return cmdCheckedRollback(slug, to, current, checkedRequest, acknowledgeReleases, timeout, waitOptions)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	dep, err := sendRollbackOverReleases(slug, api.RollbackRequest{}, acknowledgeReleases, func(req api.RollbackRequest) (api.DeploymentResponse, error) {
		if !req.AcknowledgeReleases {
			return client.RollbackTo(context.Background(), slug, to)
		}
		if to != "" {
			req.TargetDeploymentID = &to
		}
		return client.RollbackWithRequest(context.Background(), slug, req)
	})
	if errors.Is(err, errRollbackDeclined) {
		return 1
	}
	if err != nil {
		return printErr("Rollback failed", err)
	}
	// ADR-1446: a plain rollback waits until the previous release actually
	// serves again and reports the measured recovery. An older server that
	// returns no receipt keeps the request-only output below.
	if !noWait && dep.RollbackOperation != nil && dep.RollbackOperation.ID != "" {
		return waitPlainRollback(client, slug, *dep.RollbackOperation, timeout, interval)
	}
	if jsonOutput {
		return jsonOut(writeJSON(dep))
	}
	if dep.Status != "live" {
		if to != "" {
			PrintOK(osStdout, "Rollback started for %s (%s); validating explicit target %s", dep.ID, dep.Status, to)
			return 0
		}
		PrintOK(osStdout, "Rollback started for %s (%s)", dep.ID, dep.Status)
		return 0
	}
	if to != "" {
		PrintOK(osStdout, "Rolled back to %s (%s) via explicit target %s", dep.ID, dep.Status, to)
		return 0
	}
	PrintOK(osStdout, "Rolled back to %s (%s)", dep.ID, dep.Status)
	return 0
}

// validateRollbackFlags names the one rule a rollback invocation breaks.
// production-us hunt #4: `rollback <slug> --reason X --wait` printed a single
// sentence covering five different rules, none of which said that --wait and
// --reason belong to the checked (--expected-current) form.
func validateRollbackFlags(checked bool, to, current, reason string, wait bool, timeout, interval time.Duration) error {
	switch {
	case checked && current == "":
		return errors.New("--expected-current requires a deployment id or vN revision")
	case current == "" && reason != "":
		// A plain rollback waits for its outcome by default (ADR-1446), so
		// --wait is accepted there; only --reason needs the checked form.
		return errors.New("--reason only applies to a checked rollback: add --to <deployment|vN> --expected-current <deployment|vN>, or drop it")
	case current != "" && to == "":
		return errors.New("a checked rollback (--expected-current) also needs --to <deployment|vN>")
	case timeout <= 0:
		return fmt.Errorf("--timeout must be positive; got %s", timeout)
	case interval <= 0:
		return fmt.Errorf("--poll-interval must be positive; got %s", interval)
	}
	return nil
}

func cmdPark(args []string) int {
	if len(args) == 0 {
		// Prod hunt r85: a linked checkout names the app.
		if linked, err := resolveAppFlagOrContext(""); err == nil && linked != "" {
			args = []string{linked}
		}
	}
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale app park [slug]", "park-wake")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.Park(context.Background(), args[0]); err != nil {
		return printErr("Park failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]string{
			"slug":   args[0],
			"status": "parked",
			"state":  "cold",
		}))
	}
	// A cache keeps its data when it parks; "cold" read as emptied (prod
	// hunt 2026-12-05). Any other app's lookup answers 404.
	if _, cacheErr := client.GetRedisCache(context.Background(), args[0]); cacheErr == nil {
		PrintOK(osStdout, "Parked Redis cache %s with its data; its next connection wakes it.", args[0])
		return 0
	}
	PrintOK(osStdout, "Parked (cold)")
	app, getErr := client.GetApp(context.Background(), args[0])
	if getErr == nil && (inspectExecutionMode(app) == api.ExecutionModeWorker || app.WorkloadClass == "worker") {
		// A parked worker pool does not autoscale on its backlog (H8-23):
		// say how it comes back (Hunt 32 H32-32).
		PrintWarn(osStderr, "%s is a worker pool: it stays parked, whatever its queue backlog, until `gregale app wake %s`", args[0], args[0])
	}
	if getErr == nil && app.MinInstances > 0 {
		// The floor holds only for an active app (H5-54): parking a floored
		// app parks it until the next wake, with no word (Hunt 34 H34-11).
		PrintWarn(osStderr, "%s keeps no warm instances while parked: its floor of %d is neither held nor billed until its next request or `gregale app wake %s`", args[0], app.MinInstances, args[0])
	}
	return 0
}

func cmdWake(args []string) int {
	fs := newFlagSet("wake", flag.ContinueOnError)
	wait := fs.Bool("wait", false, "wait for the requested wake to reach running")
	waitTimeout := fs.Duration("timeout", time.Minute, "maximum time to wait for the requested wake")
	pollInterval := fs.Duration("poll-interval", 250*time.Millisecond, "interval between instance status checks")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	// Accept flags after the slug too (`gregale wake my-api --wait`), as the
	// help synopsis shows; the flag package stops at the first positional.
	slug := fs.Arg(0)
	if fs.NArg() > 1 {
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return 1
		}
		if fs.NArg() != 0 {
			slug = ""
		}
	}
	if slug == "" && fs.NArg() == 0 {
		// Prod hunt r85: a linked checkout names the app.
		if linked, err := resolveAppFlagOrContext(""); err == nil {
			slug = linked
		}
	}
	if slug == "" || *waitTimeout <= 0 || *pollInterval < 100*time.Millisecond {
		PrintUsage(os.Stderr, "usage: gregale app wake [--wait] [--timeout D] [--poll-interval D] [slug]", "park-wake")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	response, err := client.Wake(context.Background(), slug)
	if err != nil {
		return printErr("Wake failed", err)
	}
	if response.AlreadyRunning {
		// No wake was queued: the app was already serving. --wait is
		// satisfied immediately instead of polling for an instance that
		// schedd will never create.
		if jsonOutput {
			return jsonOut(writeJSON(map[string]string{
				"slug": slug, "status": "running", "wake_id": response.WakeID, "instance_id": response.InstanceID,
			}))
		}
		PrintOK(osStdout, "Already running (instance %s)", response.InstanceID)
		return 0
	}
	if strings.TrimSpace(response.WakeID) == "" {
		return printErr("Wake failed", errors.New("server accepted the wake without returning a wake_id"))
	}
	// A worker pool's wake only reconciles it to its desired replicas; with
	// min 0 and no queued work that is none, so --wait would wait out its
	// timeout for an instance schedd never creates (Hunt 14 H14-75).
	idleWorker := idleScaleToZeroWorker(context.Background(), client, slug)
	if idleWorker != "" && *wait {
		return printErr("Wake did not start a replica", errors.New(idleWorker))
	}
	status := "waking"
	// A wake that resumes a frozen VM names it: the VM keeps its own wake_id
	// when it thaws, so it is waited on by id (#6639).
	instanceID := response.InstanceID
	if *wait {
		instance, waitErr := waitForAppWakeOrInstance(context.Background(), client, slug, response.WakeID, response.InstanceID, *waitTimeout, *pollInterval)
		if waitErr != nil {
			return printErr("Wake failed", waitErr)
		}
		status = instance.State
		instanceID = instance.ID
	}
	if jsonOutput {
		receipt := map[string]string{
			"slug":    slug,
			"status":  status,
			"wake_id": response.WakeID,
		}
		if instanceID != "" {
			receipt["instance_id"] = instanceID
		}
		return jsonOut(writeJSON(receipt))
	}
	if *wait {
		PrintOK(osStdout, "Wake completed (%s, instance %s)", response.WakeID, instanceID)
		return 0
	}
	PrintOK(osStdout, "Wake queued (%s)", response.WakeID)
	if idleWorker != "" {
		PrintWarn(osStderr, "%s", idleWorker)
	}
	return 0
}

// idleScaleToZeroWorker explains, for a worker pool whose minimum is 0, that a
// wake starts no replica until the pool has work. It is empty for every other
// app, and when the app cannot be read.
func idleScaleToZeroWorker(ctx context.Context, client *Client, slug string) string {
	app, err := client.GetApp(ctx, slug)
	if err != nil || (inspectExecutionMode(app) != api.ExecutionModeWorker && app.WorkloadClass != "worker") {
		return ""
	}
	if lo, _ := workerReplicaBounds(app); lo != 0 {
		return ""
	}
	return fmt.Sprintf("%s is a worker pool with min 0: it starts replicas when it has work, not on wake. To keep one running, run `gregale worker scale %s --min 1`.", slug, slug)
}

func waitForAppWake(ctx context.Context, client *Client, slug, wakeID string, timeout, pollInterval time.Duration) (api.InstanceResponse, error) {
	return waitForAppWakeOrInstance(ctx, client, slug, wakeID, "", timeout, pollInterval)
}

// waitForAppWakeOrInstance waits for the instance a wake stamped with wakeID
// to run or, when resumeID is set, for that frozen instance to run under its
// own wake_id. Only the wake's own instance can fail the wait: a frozen VM
// schedd parks instead of thawing is replaced by a boot under wakeID.
func waitForAppWakeOrInstance(ctx context.Context, client *Client, slug, wakeID, resumeID string, timeout, pollInterval time.Duration) (api.InstanceResponse, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var lastReadErr error
	for {
		instances, err := client.ListInstancesWithHistory(waitCtx, slug, true)
		if err != nil {
			// The poll in flight when the wait deadline fires fails with the
			// wait's own context error. Recording it made the timeout read as
			// "Could not reach Gregale … check your network connection".
			if waitCtx.Err() == nil {
				lastReadErr = err
			}
		} else {
			for _, instance := range instances {
				if resumeID != "" && instance.ID == resumeID && instance.State == "running" {
					return instance, nil
				}
			}
			for _, instance := range instances {
				if instance.WakeID != wakeID {
					continue
				}
				switch instance.State {
				case "running":
					return instance, nil
				case "failed", "stopped", "parked", "evicting_account_deleting":
					return api.InstanceResponse{}, fmt.Errorf("wake %s reached terminal state %s", wakeID, instance.State)
				}
			}
		}

		select {
		case <-waitCtx.Done():
			subject := "wake " + wakeID
			if resumeID != "" {
				subject += " (resuming frozen instance " + resumeID + ")"
			}
			if lastReadErr != nil {
				return api.InstanceResponse{}, fmt.Errorf("%s did not reach running within %s (last status read failed: %w)", subject, timeout, lastReadErr)
			}
			return api.InstanceResponse{}, fmt.Errorf("%s did not reach running within %s", subject, timeout)
		case <-ticker.C:
		}
	}
}

// cmdTrafficSet implements `gregale traffic set` (issue #556 PR-A).
// The dispatch from main() splits on the sub-command name: `set`
// lands here, future sub-commands (status, split) would route
// alongside. The flag pair is --deployment <id> + --percent N; the
// client.UpdateDeploymentTraffic method hits PATCH
// /v1/deployments/{id}/traffic. The handler enforces the plan gate
// (Pro+ only, 403) and range [0, 100] (422); the CLI just threads
// the values through and prints the canonical "Set … → N%" OK line.
//
// Flag-presence check mirrors --min-instances in cmdApp / cmdAppScale:
// absent --deployment or --percent fails loud with usage rather
// than silently PATCHing the wrong row.
func cmdTrafficSet(args []string) int {
	fs := newFlagSet("traffic set", flag.ContinueOnError)
	// --app is optional: it is only needed to resolve a `v42` revision
	// handle (ADR-198), because this endpoint is addressed by deployment
	// id alone and carries no app context. Passing a uuid keeps working
	// with no --app, so the pre-ADR-198 invocation is unchanged.
	app := fs.String("app", "", "app slug; only needed to resolve a vN revision outside a linked project")
	deployment := fs.String("deployment", "", "deployment id or vN revision to set the traffic split on")
	percent := fs.Int("percent", -1, "traffic weight in [0, 100]; -1 = unset (server default 100)")
	slug, args := peelLeadingSlug(args)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	slug, err := leadingDeploymentID(slug, deployment)
	if err != nil {
		return printErr("Invalid arguments", err)
	}
	if err := mergeLeadingSlug(app, slug); err != nil {
		return printErr("Invalid arguments", err)
	}
	if *deployment == "" || *percent < 0 {
		PrintUsage(os.Stderr, "usage: gregale release traffic set [<slug>|--app <slug>] --deployment <id|vN> --percent N", "traffic")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	// ADR-198: use the ambient resolver so `traffic set` behaves like every
	// other deployment-addressing command — --app when given, else the
	// linked project.
	deploymentID, err := resolveDeploymentArg(context.Background(), client, *app, *deployment)
	if err != nil {
		return printErr("Traffic set failed", err)
	}
	dep, err := client.PatchDeploymentsIdTraffic(context.Background(), deploymentID, *percent)
	if err != nil {
		return printErr("Traffic set failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(dep))
	}
	PrintOK(osStdout, "Set %s → %d%%", deploymentLabel(dep), dep.TrafficPercent)
	return 0
}

// TrafficPromotionReceipt is the machine-readable result of
// `gregale traffic promote`. The nested deployment is the server's refreshed
// row after the atomic sibling rebalance; the transition fields let automation
// distinguish a real promotion from an idempotent retry.
type TrafficPromotionReceipt struct {
	Deployment       api.DeploymentResponse  `json:"deployment"`
	FromPercent      int                     `json:"from_percent"`
	ToPercent        int                     `json:"to_percent"`
	AlreadyPromoted  bool                    `json:"already_promoted"`
	BindingsCheck    *api.BindingCheckReport `json:"bindings_check,omitempty"`
	RouteRemovalGate *routeRemovalGateReport `json:"route_removal_gate,omitempty"`
}

// cmdTrafficPromote is the intent-level counterpart to traffic set. It keeps
// the low-level percentage command available while making the common dark
// deployment transition explicit and idempotent. The existing traffic PATCH
// performs the atomic sibling rebalance, audit write, and gateway notification.
func cmdTrafficPromote(args []string) int {
	fs := newFlagSet("traffic promote", flag.ContinueOnError)
	fromPR := fs.String("from-pr", "", "review the staged candidate from a GitHub pull request URL")
	fromRoute := fs.String("from-preview-comparison", "", "review the exact candidate and route check from a saved comparison")
	path := fs.String("path", "", "confirm the original GET path from the saved comparison")
	rollout := fs.String("rollout", "", "use the balanced preset from a saved preview comparison")
	resume := fs.String("resume", "", "resume the original pull request promotion plan")
	yes := fs.Bool("yes", false, "confirm the reviewed pull request promotion")
	app := fs.String("app", "", "app slug; only needed to resolve a vN revision outside a linked project")
	deployment := fs.String("deployment", "", "deployment id or vN revision to promote to 100% production traffic")
	ifServing := fs.String("if-serving", "", "promote only if this deployment id or vN revision still serves 100% of production traffic")
	verifyProduction := fs.Bool("verify-production", false, "verify the exact release on its canonical production URL after promotion")
	requireBindings := fs.Bool("require-bindings", false, "require the server to enforce a fresh bindings check before promoting")
	maxAge := fs.Duration("max-verification-age", api.DefaultBindingVerificationAge, "maximum binding verification age (requires --require-bindings)")
	allowUnsupported := fs.Bool("allow-unsupported", false, "waive unsupported queue/outbound probes (requires --require-bindings)")
	requireAck := fs.Bool("require-application-ack", false, "require current PostgreSQL/object-storage application acknowledgements (requires --require-bindings)")
	removalMode := fs.String("route-removal-mode", "", "opt-in CLI route-removal preflight: report or enforce; requires --app and --if-serving")
	removalReadiness := fs.String("route-readiness", "", "migration readiness report for the serving deployment")
	removalMapping := fs.String("route-mapping", "", "reviewed successor mapping JSON")
	removalApproval := fs.String("route-owner-approval", "", "owner attestation for this exact change")
	removalAge := fs.Duration("route-evidence-max-age", 72*time.Hour, "maximum route evidence age (at most 72h)")
	eventHistoryFrom := fs.String("event-history-from", "", "inclusive retained-event acceptance time")
	eventHistoryUntil := fs.String("event-history-until", "", "exclusive retained-event acceptance time")
	eventHistoryLimit := fs.Int("event-history-limit", api.EventReplayPreviewPageDefault, "maximum retained events examined at cutover")
	maxEventLoss := fs.Int("max-event-loss", 0, "maximum events that may lose a match at cutover")
	at := fs.String("at", "", "start the release's rollout at this time instead of now")
	releaseNotify := fs.String("release-notify", "", "Slack or email channels told when the scheduled release starts or cannot start")
	slug, args := peelLeadingSlug(args)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	prMode := false
	fs.Visit(func(f *flag.Flag) {
		prMode = prMode || f.Name == "from-pr" || f.Name == "resume" || f.Name == "from-preview-comparison" || f.Name == "path" || f.Name == "rollout"
	})
	if prMode {
		compatible := slug == ""
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "from-pr", "from-preview-comparison", "path", "rollout", "resume", "app", "yes", "verify-production":
			default:
				compatible = false
			}
		})
		if !compatible {
			return printErr("Invalid pull request promotion options", errors.New("use --from-pr with --app or --resume with the original plan ID"))
		}
		return cmdPullRequestPromotion(*app, *fromPR, *fromRoute, *path, *rollout, *resume, *yes)
	}
	if *yes {
		return printErr("Invalid promotion options", errors.New("--yes confirms a promotion reviewed with --from-pr"))
	}
	slug, err := leadingDeploymentID(slug, deployment)
	if err != nil {
		return printErr("Invalid arguments", err)
	}
	if err := mergeLeadingSlug(app, slug); err != nil {
		return printErr("Invalid arguments", err)
	}
	if strings.TrimSpace(*deployment) == "" {
		PrintUsage(os.Stderr, "usage: gregale release traffic promote [<slug>|--app <slug>] --deployment <id|vN> [--if-serving <id|vN>]", "traffic")
		return 1
	}
	var ifServingSet, policySet bool
	fs.Visit(func(f *flag.Flag) {
		ifServingSet = ifServingSet || f.Name == "if-serving"
		policySet = policySet || f.Name == "max-verification-age" || f.Name == "allow-unsupported" || f.Name == "require-application-ack"
	})
	if policySet && !*requireBindings || *maxAge <= 0 {
		return printErr("Traffic promote failed", fmt.Errorf("--max-verification-age must be positive; binding policy flags require --require-bindings"))
	}
	if ifServingSet && !validDeploymentRef(*ifServing) {
		return printErr("Traffic promote failed", fmt.Errorf("--if-serving requires a deployment id or vN revision"))
	}
	eventLossPolicy, err := trafficEventLossPolicy(fs, *eventHistoryFrom, *eventHistoryUntil, *eventHistoryLimit, *maxEventLoss)
	if err != nil {
		return printErr("Invalid promotion event loss policy", err)
	}
	if eventLossPolicy != nil && (*at != "" || *releaseNotify != "") {
		return printErr("Invalid promotion event loss policy", errors.New("--max-event-loss applies to immediate promotion"))
	}
	var removalPolicySet bool
	fs.Visit(func(f *flag.Flag) { removalPolicySet = removalPolicySet || strings.HasPrefix(f.Name, "route-") })
	if removalPolicySet && (*removalMode != "report" && *removalMode != "enforce" || !validCLISlug(*app) || !ifServingSet || *removalAge <= 0 || *removalAge > 72*time.Hour) {
		return printErr("Invalid removal gate options", errors.New("use --route-removal-mode report|enforce with --app, --if-serving and an evidence age of at most 72h"))
	}
	if *verifyProduction && (!validCLISlug(*app) || !ifServingSet || *at != "" || *releaseNotify != "" || *requireBindings || removalPolicySet) {
		return printErr("Invalid --verify-production", errors.New("use --app and --if-serving for an immediate guarded promotion"))
	}
	var removalEvidence routeRemovalGateEvidence
	if removalPolicySet {
		var err error
		removalEvidence, err = readRouteRemovalGateEvidence(*removalReadiness, *removalMapping, *removalApproval)
		if err != nil {
			return printErr("Invalid removal evidence", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	deploymentID, err := resolveDeploymentArg(ctx, client, *app, *deployment)
	if err != nil {
		return printErr("Traffic promote failed", err)
	}
	if *at != "" || *releaseNotify != "" {
		return scheduleTrafficPromotion(ctx, client, deploymentID, *at, *releaseNotify, ifServingSet || *requireBindings || removalPolicySet)
	}
	var servingID string
	var servingDeployment api.DeploymentResponse
	if ifServingSet {
		resolved, resolveErr := resolveDeploymentArg(ctx, client, *app, *ifServing)
		if resolveErr != nil {
			return printErr("Traffic promote failed", resolveErr)
		}
		serving, readErr := client.GetDeployment(ctx, resolved)
		if readErr != nil {
			return printErr("Traffic promote failed", readErr)
		}
		servingID = serving.ID
		servingDeployment = serving
		if servingID == deploymentID {
			return printErr("Traffic promote failed", fmt.Errorf("--if-serving must name a different deployment from --deployment"))
		}
	}
	current, err := client.GetDeployment(ctx, deploymentID)
	if err != nil {
		return printErr("Traffic promote failed", err)
	}
	if current.Status != statusLive {
		return printErr("Traffic promote failed", fmt.Errorf("deployment %s is %s; only live deployments can be promoted", deploymentLabel(current), current.Status))
	}
	if staged := apihostingreceipt.StagedDeploymentResponse(current); current.TrafficPercent < 100 &&
		staged != nil && staged.BrowserCheckRequired && !staged.BrowserCheck.PassedFor(current.CommitSHA, current.ID) {
		return printErr("Traffic promote failed", api.NewProblem(http.StatusConflict, "staged_browser_check_required", "Staged release needs a passing browser check", staged.BrowserCheckDetail()))
	}
	if *verifyProduction {
		if current.ID != deploymentID || current.AppID != servingDeployment.AppID {
			return printErr("Invalid production target", errors.New("candidate and predecessor must be releases of the same app"))
		}
		appInfo, err := client.GetApp(ctx, *app)
		if err != nil {
			return printErr("Could not read production app", err)
		}
		if appInfo.ID != current.AppID || !appInfo.SupportsProductionServingVerification() {
			return printErr("Invalid production target", errors.New("verification requires this app's public HTTP production release"))
		}
		return promoteAndVerifyProduction(ctx, client, *app, current, servingID)
	}
	var removalGate *routeRemovalGateReport
	if removalPolicySet {
		if servingDeployment.ID != servingID || current.ID != deploymentID || servingDeployment.AppID == "" || current.AppID != servingDeployment.AppID || servingDeployment.Status != statusLive || servingDeployment.TrafficPercent != 100 {
			return printErr("Route removal preflight failed", errors.New("baseline and candidate must belong to the same app; baseline must be live at 100% traffic"))
		}
		gateCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		base, baseContract := readRouteLifecycleInventory(gateCtx, client, *app, servingID, servingDeployment.AppID)
		prop, propContract := readRouteLifecycleInventory(gateCtx, client, *app, deploymentID, current.AppID)
		gate := buildRouteRemovalGate(*app, servingID, deploymentID, base.DocumentSHA256, prop.DocumentSHA256, *removalMode, baseContract, propContract, removalEvidence, *removalAge, time.Now().UTC())
		if gate.Status == "passed" {
			refreshRouteRemovalTraffic(gateCtx, client, &gate, *removalAge, time.Now().UTC())
		}
		removalGate = &gate
		if *removalMode == "enforce" && gate.Status == "blocked" {
			if jsonOutput {
				if code := jsonOut(writeJSON(struct {
					RouteRemovalGate *routeRemovalGateReport `json:"route_removal_gate"`
				}{&gate})); code != 0 {
					return code
				}
			} else {
				renderRouteRemovalGate(osStdout, gate)
			}
			return 1
		}
		if !jsonOutput {
			renderRouteRemovalGate(osStdout, gate)
		}
	}
	if *requireBindings {
		return promoteTrafficWithBindings(ctx, client, current, servingID, *maxAge, *allowUnsupported, *requireAck, eventLossPolicy, removalGate)
	}

	receipt := TrafficPromotionReceipt{
		Deployment:       current,
		FromPercent:      current.TrafficPercent,
		ToPercent:        100,
		RouteRemovalGate: removalGate,
	}
	if current.TrafficPercent == 100 && eventLossPolicy == nil {
		receipt.AlreadyPromoted = true
		if jsonOutput {
			return jsonOut(writeJSON(receipt))
		}
		PrintOK(osStdout, "%s is already promoted at 100%% production traffic.", deploymentLabel(current))
		return 0
	}

	var updated api.DeploymentResponse
	switch {
	case eventLossPolicy != nil:
		var expected *string
		if ifServingSet {
			expected = &servingID
		}
		updated, err = client.PromoteDeploymentWithEventLoss(ctx, deploymentID, expected, *eventLossPolicy)
	case ifServingSet:
		updated, err = client.PatchDeploymentTrafficIfServing(ctx, deploymentID, 100, servingID)
	default:
		updated, err = client.PatchDeploymentsIdTraffic(ctx, deploymentID, 100)
	}
	if err != nil {
		return printTrafficPromotionError(err)
	}
	if updated.TrafficPercent != 100 {
		return printErr("Traffic promote failed", fmt.Errorf("deployment %s reports %d%% production traffic after promotion; expected 100%%", deploymentLabel(updated), updated.TrafficPercent))
	}
	if err := confirmEventLossPromotion(updated, deploymentID, eventLossPolicy); err != nil {
		return printErr("Traffic promote failed", err)
	}
	receipt.Deployment = updated
	receipt.ToPercent = updated.TrafficPercent
	receipt.AlreadyPromoted = current.TrafficPercent == 100
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	renderTrafficEventLoss(osStdout, updated.EventLossPromotion)
	PrintOK(osStdout, "Promoted %s: %d%% → %d%% production traffic.", deploymentLabel(updated), receipt.FromPercent, receipt.ToPercent)
	return 0
}

// cmdTrafficStatus prints the live deployment weights that currently make up
// an app's routing table. Read access is available on every plan; Free and
// Hobby apps normally show one 100% row while Pro/Scale may show a split.
func cmdTrafficStatus(args []string) int {
	fs := newFlagSet("traffic status", flag.ContinueOnError)
	app := fs.String("app", "", appSlugFlagUsage)
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	positional, err := mergeAppFlag(positional, strings.TrimSpace(*app), 1)
	if err == nil {
		positional = withLinkedApp(positional, 1)
	}
	if err != nil {
		return printErr("Invalid arguments", err)
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		PrintUsage(os.Stderr, "usage: gregale release traffic status <slug>", "traffic")
		return 1
	}
	slug := strings.TrimSpace(positional[0])
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	deployments, err := client.ListAppDeploymentsAll(context.Background(), slug)
	if err != nil {
		return printErr("Traffic status failed", err)
	}
	live := make([]api.DeploymentResponse, 0, len(deployments))
	total := 0
	byScope := map[string]int{}
	for _, deployment := range deployments {
		if deployment.Status != statusLive {
			continue
		}
		live = append(live, deployment)
		total += deployment.TrafficPercent
		byScope[trafficScope(deployment)] += deployment.TrafficPercent
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			App                 string                   `json:"app"`
			Deployments         []api.DeploymentResponse `json:"deployments"`
			TotalPercent        int                      `json:"total_percent"`
			TotalPercentByScope map[string]int           `json:"total_percent_by_scope"`
		}{App: slug, Deployments: live, TotalPercent: total, TotalPercentByScope: byScope}))
	}
	if len(live) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No live deployments for app %q.\n", slug)
		return 0
	}
	defer printCanaryProgress(live)
	if len(byScope) > 1 {
		printScopedTrafficStatus(live, byScope)
		return 0
	}
	// ADR-198: lead with the revision, because that is the handle the
	// operator types back into `traffic set` / `rollback`. The id stays
	// in the table so a pre-ADR-198 row (revision 0) is still
	// addressable and so scripts parsing this output keep working.
	_, _ = fmt.Fprintln(osStdout, "REVISION\tDEPLOYMENT\tSTATUS\tTRAFFIC")
	for _, deployment := range live {
		revision := renderRevision(deployment.Revision)
		if revision == "" {
			revision = "-"
		}
		_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s\t%d%%\n", revision, deployment.ID, deployment.Status, deployment.TrafficPercent)
	}
	_, _ = fmt.Fprintf(osStdout, "Total\t\t\t%d%%\n", total)
	return 0
}

// printCanaryProgress names each rolling canary's current step. Traffic
// changes are refused while a canary runs, and advancing it needs that step;
// it appeared only in the refusal of a wrong guess (PulseWatch F17).
func printCanaryProgress(live []api.DeploymentResponse) {
	for _, d := range live {
		if d.CanaryTotalSteps <= 0 || d.RolloutState != "pending" && d.RolloutState != "rolling_out" {
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "Canary %s is rolling out at canary_step=%d (step %s). Advance it with:\n  %s deployment advance %s --expected-step %d\n",
			deploymentLabel(d), d.CanaryStep, api.CanaryStepOf(d.CanaryStep, d.CanaryTotalSteps), recoveryCLI(), recoveryArgument(d.ID), d.CanaryStep)
	}
}

// trafficScope names a deployment's traffic scope; an unscoped row is the
// default scope.
func trafficScope(deployment api.DeploymentResponse) string {
	if deployment.Scope == "" {
		return api.DefaultEnvScope
	}
	return deployment.Scope
}

// printScopedTrafficStatus renders one weight table per scope. Each project
// environment carries its own 100%; one combined total read "Total 300%" for
// an app live in three environments (H10-114).
func printScopedTrafficStatus(live []api.DeploymentResponse, byScope map[string]int) {
	scopes := make([]string, 0, len(byScope))
	for scope := range byScope {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	_, _ = fmt.Fprintln(osStdout, "SCOPE\tREVISION\tDEPLOYMENT\tSTATUS\tTRAFFIC")
	for _, scope := range scopes {
		for _, deployment := range live {
			if trafficScope(deployment) != scope {
				continue
			}
			revision := renderRevision(deployment.Revision)
			if revision == "" {
				revision = "-"
			}
			_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s\t%s\t%d%%\n", scope, revision, deployment.ID, deployment.Status, deployment.TrafficPercent)
		}
		_, _ = fmt.Fprintf(osStdout, "Total %s\t\t\t\t%d%%\n", scope, byScope[scope])
	}
}

// peelLeadingSlug lets the flag-addressed traffic leaves accept the app the
// way `traffic status <slug>` does. production-us hunt #4: `traffic promote
// <slug> --deployment v7` failed with "unexpected positional argument(s)".
// Only a leading non-flag word is taken, so a stray positional after the
// flags still reaches rejectUnexpectedFlagArgs.
func peelLeadingSlug(args []string) (string, []string) {
	if len(args) > 0 && args[0] != "" && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

// mergeLeadingSlug folds a peeled slug into --app, refusing two different apps.
func mergeLeadingSlug(app *string, slug string) error {
	if slug == "" {
		return nil
	}
	if *app != "" && *app != slug {
		return errAppFlagConflict
	}
	*app = slug
	return nil
}

// explicitAppFlag reports whether --app was passed to a flag set.
func explicitAppFlag(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "app" })
	return set
}

// cmdTraffic dispatches the implemented traffic leaves.
func cmdTraffic(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale release traffic <set|promote|verify|status|rollback> [args]", "traffic")
		return 1
	}
	switch args[0] {
	case "set":
		return cmdTrafficSet(args[1:])
	case "promote":
		return cmdTrafficPromote(args[1:])
	case "verify":
		return cmdTrafficVerify(args[1:])
	case "status":
		return cmdTrafficStatus(args[1:])
	case "rollback":
		return cmdTrafficRollback(args[1:])
	default:
		PrintUsage(os.Stderr, "usage: gregale release traffic <set|promote|verify|status|rollback> [args]", "traffic")
		return 1
	}
}

// cmdDomains dispatches domain setup, reviewed bindings and lifecycle commands.
// Adding prints the TXT record the
// customer must publish for verification (spec §7).
func cmdDomains(args []string) int {
	parent, _ := lookupCliCommand("domains")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale domains <setup|list|add|move|plan|apply|rm|set-default|verify|show|status|wait|doctor|host> [args]", "domains")
		return 1
	}
	switch args[0] {
	case "setup":
		return cmdDomainsSetup(args[1:])
	case "plan":
		return cmdDomainsPlan(args[1:])
	case "apply":
		return cmdDomainsApply(args[1:])
	case "move":
		return cmdDomainsMove(args[1:])
	case subList:
		return cmdDomainsList(args[1:])
	case subAdd:
		fs := newFlagSet("domains add", flag.ContinueOnError)
		domain := fs.String("domain", "", "domain to attach (or pass it as the first argument)")
		slug := fs.String("app", "", "app slug to attach to (defaults to linked context)")
		environment := fs.String("environment", "", "project environment to route this domain to")
		// Every other domains subcommand takes <domain> positionally, so
		// accept `domains add <domain> --app <slug>` too, with flags before
		// or after it.
		if err := parseInterspersed(fs, args[1:]); err != nil {
			return 1
		}
		if fs.NArg() == 1 {
			if *domain != "" && *domain != fs.Arg(0) {
				PrintUsage(os.Stderr, "usage: gregale domain create <domain> --app <slug> [--env <environment>]", "domains")
				return 1
			}
			*domain = fs.Arg(0)
		} else if fs.NArg() == 2 && *slug == "" {
			// prod 2026-11-20: `domain add <app> <domain>` printed only the
			// usage line. Name the form that works.
			app, name := fs.Arg(0), fs.Arg(1)
			if strings.Contains(app, ".") && !strings.Contains(name, ".") {
				app, name = name, app
			}
			return printErr("Unexpected argument", fmt.Errorf("pass the app with --app: gregale domain create %s --app %s", name, app))
		} else if fs.NArg() != 0 {
			PrintUsage(os.Stderr, "usage: gregale domain create <domain> --app <slug> [--env <environment>]", "domains")
			return 1
		}
		if *slug == "" {
			// Prod hunt r35: a linked checkout printed only the usage line.
			*slug, *environment = linkedAppAndEnvironment(*environment)
		}
		if *domain == "" || *slug == "" {
			PrintUsage(os.Stderr, "usage: gregale domain create <domain> --app <slug> [--env <environment>]", "domains")
			return 1
		}
		if err := domainNotURL(*domain); err != nil {
			return printErr("Invalid domain", err)
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		if detail, unavailable := customDomainsRuntimeUnavailable(context.Background(), client); unavailable {
			return printErr("Custom domains are unavailable", errors.New(detail))
		}
		d, err := client.CreateDomain(context.Background(), api.CreateCustomDomainRequest{Domain: *domain, AppID: *slug, Environment: *environment})
		if err != nil {
			return printErr("Could not add domain", err)
		}
		fmt.Printf("Add these records to your DNS:\n\n")
		printDomainDNSRecords(osStdout, d)
		fmt.Printf("\nKeep them in place: the certificate is issued and renewed automatically.\n")
		fmt.Printf("Then run 'gregale domain list' to see when verification completes.\n")
		return 0
	case subRm, "remove":
		// `domain add` works, so `domain remove` was the natural undo and
		// answered "Did you mean move?" (prod 2026-11-19).
		// --yes / -y may come before or after the domain, like the other
		// deletes; without it the CLI asks. It rejected a trailing --yes and
		// deleted with no prompt (Hunt 32 H32-14).
		// --app, which `domain create` requires, is accepted too and checked
		// against the binding (prod hunt r55: it printed usage).
		var positional []string
		yes := false
		app := ""
		rest := args[1:]
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			switch {
			case arg == "--yes" || arg == "-y" || arg == "--yes=true":
				yes = true
			case (arg == "--app" || arg == "-app") && i+1 < len(rest):
				i++
				app = rest[i]
			case strings.HasPrefix(arg, "--app=") || strings.HasPrefix(arg, "-app="):
				app = arg[strings.Index(arg, "=")+1:]
			default:
				positional = append(positional, arg)
			}
		}
		if len(positional) != 1 || strings.HasPrefix(positional[0], "-") {
			PrintUsage(os.Stderr, "usage: gregale domain delete <domain> [--app <slug>] [--yes]", "domains")
			return 1
		}
		domain := positional[0]
		if !yes {
			if code := confirmYesNo(fmt.Sprintf("Remove custom domain %s? Requests to it stop reaching the app.", domain), "--yes", "domain delete"); code != 0 {
				return code
			}
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		if app != "" {
			if err := domainBoundToApp(context.Background(), client, domain, app); err != nil {
				return printErr("Could not remove domain", err)
			}
		}
		if err := client.DeleteDomain(context.Background(), domain); err != nil {
			return printErr("Could not remove domain", err)
		}
		PrintOK(osStdout, "Removed")
		return 0
	case subDomainsVerify:
		return cmdDomainsVerify(args[1:])
	case subDomainsSetDefault:
		if len(args) != 2 {
			PrintUsage(os.Stderr, "usage: gregale domain default set <domain>", "domains")
			return 1
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		d, err := client.SetDefaultDomain(context.Background(), args[1])
		if err != nil {
			return printErr("Could not set default domain", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(d))
		}
		PrintOK(osStdout, "Default domain for %s: %s", d.AppID, d.Domain)
		return 0
	case subDomainsShow:
		return cmdDomainsShow(args[1:])
	case subDomainsStatus:
		return cmdDomainsStatus(args[1:])
	case subDomainsDoctor:
		return cmdDomainsDoctor(args[1:])
	case subDomainsHost:
		return cmdDomainsHost(args[1:])
	case subWait:
		return domainConditions.wait(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown domains subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "domains", parent, args[0])
}

// cmdCrons: list/add/update/rm.
func cmdCrons(args []string) int {
	parent, _ := lookupCliCommand("crons")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale crons <list|next|add|info|status|wait|update|rm|run|fire-now|runs|occurrences|cancel> [args]", "crons")
		return 1
	}
	switch args[0] {
	case "next":
		return cmdCronsNext(args[1:])
	case subStatus:
		return cronConditions.status(args[1:])
	case subWait:
		return cronConditions.wait(args[1:])
	case subLabel:
		return cmdCronLabel(args[1:])
	case subList:
		if rest, oneOff := takeBoolFlag(args[1:], "one-off"); oneOff {
			if delayedTasksHidden() {
				return unknownCronFlag("--one-off")
			}
			return cmdDelayedTaskList(rest)
		}
		fs := newFlagSet("crons-list", flag.ContinueOnError)
		slug := fs.String("app", "", "app slug (defaults to the linked app; optional with -l)")
		selector := addSelectorFlag(fs)
		if err := fs.Parse(args[1:]); err != nil {
			return 1
		}
		if rejectUnexpectedFlagArgs(fs) {
			return 1
		}
		if *selector == "" {
			// A selector spans the account; only a plain list takes the link.
			fillLinkedApp(slug)
		}
		if *slug == "" && *selector == "" {
			PrintUsage(os.Stderr, "usage: gregale cron list [--app <slug>] | -l SELECTOR [--app <slug>]", "crons")
			return 1
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		var out []api.CronResponse
		if *selector != "" {
			// -l without --app selects across every app (ADR-20261031100025).
			out, err = selectedCrons(context.Background(), client, *slug, *selector)
		} else {
			out, err = client.ListCrons(context.Background(), *slug)
		}
		if err != nil {
			return printErr("Could not list crons", err)
		}
		if jsonOutput {
			return jsonOut(writeNDJSON(out))
		}
		if len(out) == 0 && *selector != "" {
			_, _ = fmt.Fprintf(osStdout, "No cron matches %s\n", *selector)
			return 0
		}
		// The ID leads because `crons info|update|rm|runs` all require it
		// and nothing else printed it (issue #3362).
		_, _ = fmt.Fprintf(osStdout, "%-36s %-30s %-15s %-10s %s\n", "ID", "SCHEDULE", "STATE", "KIND", "TARGET")
		for _, c := range out {
			state := "enabled"
			if !c.Enabled {
				state = "disabled"
			} else if c.SuspendedReason != "" {
				state = "suspended: " + c.SuspendedReason
			}
			target := c.Path
			if c.Kind == "command" {
				target = formatCronCommand(c)
			}
			_, _ = fmt.Fprintf(osStdout, "%-36s %-30s %-15s %-10s %s\n", c.ID, c.Schedule, state, cronKindOrHTTP(c.Kind), target)
		}
		return 0
	case subAdd:
		if oneOff, ok := cronOneOffArgs(args[1:]); ok {
			if delayedTasksHidden() {
				return unknownCronFlag("--at")
			}
			return cmdCronsAddOneOff(args[1:], oneOff)
		}
		lock, addArgs, lockErr := takeLockFlags(args[1:])
		if lockErr != nil {
			return printErr("Invalid lock", lockErr)
		}
		fs := newFlagSet("crons-add", flag.ContinueOnError)
		interactive := fs.Bool("interactive", false, "choose and review a scheduled HTTP task")
		slug := fs.String("app", "", "app slug (defaults to the linked app)")
		schedule := fs.String("schedule", "", "cron expression (required)")
		path := fs.String("path", "", "path the cron sends a POST to (HTTP cron only; default: /)")
		command := fs.String("command", "", "executable for a deployment-attached command cron")
		commandArgs := registerJobsMultiFlag(fs, "arg", "append one command argument; repeat as needed")
		commandShell := fs.Bool("shell", false, "run --command as a shell string (requires exactly one string and no --arg flags)")
		timeoutSeconds := fs.Int("timeout-seconds", 0, fmt.Sprintf("command timeout in seconds (default: %d; command crons only)", api.CronCommandDefaultTimeoutSeconds))
		maxOutputBytes := fs.Int("max-output-bytes", 0, fmt.Sprintf("maximum captured output bytes (default: %d; command crons only)", api.CronCommandDefaultMaxOutputBytes))
		timezone := fs.String("timezone", "", "IANA timezone (defaults to UTC)")
		skipIfRunning := fs.Bool("skip-if-running", false, "skip a scheduled fire while the previous cron run is active")
		schedulePolicyJSON := fs.String("schedule-policy", "", "versioned schedule policy as JSON")
		failureRulesJSON := fs.String("failure-rules", "", "versioned retry/failure rules as JSON")
		retryMax := fs.Int("retry-max", 0, "additional command attempts after failure or timeout (0 disables retries; max 5)")
		retryBackoff := fs.Int("retry-backoff-seconds", 60, "base retry delay in seconds; doubles per attempt (1..3600)")
		environment := fs.String("environment", "", "project environment the cron runs in (default: production)")
		if err := fs.Parse(addArgs); err != nil {
			return 1
		}
		if rejectUnexpectedFlagArgs(fs) {
			return 1
		}
		if *interactive && lock != nil {
			return printErr("Invalid interactive cron flags", errors.New("--lock is not part of the interactive flow; create the cron with flags"))
		}
		if *interactive {
			invalid := false
			fs.Visit(func(f *flag.Flag) {
				if f.Name != "interactive" && f.Name != "app" {
					invalid = true
				}
			})
			if invalid {
				return printErr("Invalid interactive cron flags", errors.New("--interactive accepts only --app; choose the HTTP path, schedule, and timezone in the flow"))
			}
			if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
				return printErr("Interactive terminal required", errors.New("use crons add --app APP --schedule EXPR --path PATH for scripts"))
			}
			selected, err := resolveReadAppTarget(*slug)
			if err != nil {
				return readAppTargetError(err)
			}
			return cmdCronsAddInteractive(selected)
		}
		if *slug == "" {
			// Prod hunt r36: a linked checkout printed only the usage line;
			// `cron list` already reads the link (prod hunt r33).
			*slug, *environment = linkedAppAndEnvironment(*environment)
		}
		if *slug == "" || *schedule == "" {
			PrintUsage(os.Stderr, "usage: gregale cron create [--app <slug>] --schedule '*/5 * * * *' (--path / | --command EXEC [--arg ARG...]) [--timezone UTC] [--skip-if-running] [--retry-max N --retry-backoff-seconds N] [--environment ENV]", "crons")
			return 1
		}
		pathSet := false
		retryFlagsSet := false
		badLimit := ""
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "path" {
				pathSet = true
			}
			if f.Name == "retry-max" || f.Name == "retry-backoff-seconds" {
				retryFlagsSet = true
			}
			// Prod hunt r97: an explicit 0 silently became the 600-second default.
			if f.Name == "timeout-seconds" && *timeoutSeconds <= 0 {
				badLimit = fmt.Sprintf("--timeout-seconds must be at least 1; omit it for the %d-second default", api.CronCommandDefaultTimeoutSeconds)
			}
			if f.Name == "max-output-bytes" && *maxOutputBytes <= 0 {
				badLimit = fmt.Sprintf("--max-output-bytes must be at least 1; omit it for the %d-byte default", api.CronCommandDefaultMaxOutputBytes)
			}
		})
		if badLimit != "" {
			fmt.Fprintln(os.Stderr, badLimit)
			return 1
		}
		if *command != "" && pathSet {
			fmt.Fprintln(os.Stderr, "--path and --command are mutually exclusive")
			return 1
		}
		if *command == "" && (len(*commandArgs) > 0 || *commandShell || *timeoutSeconds != 0 || *maxOutputBytes != 0 || retryFlagsSet) {
			fmt.Fprintln(os.Stderr, "--arg, --shell, --timeout-seconds, --max-output-bytes, and retry options require --command")
			return 1
		}
		if *retryMax < 0 || *retryMax > 5 || *retryBackoff < 1 || *retryBackoff > 3600 {
			fmt.Fprintln(os.Stderr, "--retry-max must be 0..5 and --retry-backoff-seconds must be 1..3600")
			return 1
		}
		if *commandShell && len(*commandArgs) > 0 {
			fmt.Fprintln(os.Stderr, "--shell accepts one command string and cannot be combined with --arg")
			return 1
		}
		if *command != "" && strings.TrimSpace(*command) == "" {
			fmt.Fprintln(os.Stderr, "--command must not be empty")
			return 1
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		req := api.CreateCronRequest{
			AppID: *slug, Schedule: *schedule, Enabled: boolPtr(true),
			Timezone: *timezone, SkipIfRunning: boolPtr(*skipIfRunning),
			Environment: *environment,
		}
		if *schedulePolicyJSON != "" {
			policy, err := parseSchedulePolicyJSON(*schedulePolicyJSON)
			if err != nil {
				return printErr("Invalid schedule policy", err)
			}
			req.SchedulePolicy = policy
		}
		if *failureRulesJSON != "" {
			rules, err := parseFailureRulesJSON(*failureRulesJSON)
			if err != nil {
				return printErr("Invalid failure rules", err)
			}
			req.FailureRules = rules
		}
		if *command == "" {
			req.Path = *path
			if req.Path == "" {
				req.Path = "/"
			}
		} else {
			req.Command = append([]string{*command}, (*commandArgs)...)
			req.CommandShell = *commandShell
			req.TimeoutSeconds = *timeoutSeconds
			req.MaxOutputBytes = *maxOutputBytes
			req.RetryMax = *retryMax
			req.RetryBackoffSeconds = *retryBackoff
		}
		return createCronAndRender(context.Background(), client, *slug, req, lock)
	case subUpdate:
		return cmdCronsUpdate(args[1:])
	case subInfo:
		if rest, oneOff := takeBoolFlag(args[1:], "one-off"); oneOff {
			if delayedTasksHidden() {
				return unknownCronFlag("--one-off")
			}
			return cmdDelayedTaskGet(rest)
		}
		return cmdCronsInfo(args[1:])
	case subRuns:
		return cmdCronsRuns(args[1:])
	case "occurrences":
		return cmdCronsOccurrences(args[1:])
	case "cancel":
		if cronCancelsOneOff(args[1:]) && !delayedTasksHidden() {
			return cmdDelayedTaskCancel(args[1:])
		}
		return cmdCronsCancel(args[1:])
	case subRm:
		return cmdCronsRm(args[1:])
	case "run":
		// PR-C / issue #791: `gregale crons run <id>` enqueues a
		// fire-now request. Implementation lives in
		// commands_crons_fire_now.go (cmdCronsRun).
		return cmdCronsRun(args[1:])
	case "fire-now":
		// PR-D / issue #791: poll a fire-now request row by
		// request_id. Implementation in
		// commands_crons_fire_now.go (cmdCronsFireNowGet).
		return cmdCronsFireNowGet(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown crons subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "crons", parent, args[0])
}

// cronIDPattern is the 32-hex shape used by the API for cron ids
// (CronResponse.ID, the path segment of /v1/crons/{id}). Mirrors
// deploymentIDPattern — same 32-hex convention across the platform.
var cronIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$|^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func createCronAndRender(ctx context.Context, client *Client, slug string, req api.CreateCronRequest, lock *exclusiveLock) int {
	c, err := client.CreateCron(ctx, slug, req)
	if err != nil {
		return printErr("Could not create cron", err)
	}
	var binding *api.ExclusiveTriggerBindingRecord
	if lock != nil {
		if binding, err = bindExclusiveLock(ctx, client, "cron", c.ID, lock); err != nil {
			return printErr("Could not lock cron", err)
		}
	}
	if jsonOutput {
		if binding != nil {
			return jsonOut(writeJSON(struct {
				api.CronResponse
				Lock *api.ExclusiveTriggerBindingRecord `json:"lock"`
			}{c, binding}))
		}
		return jsonOut(writeJSON(c))
	}
	if binding != nil {
		defer func() { _, _ = fmt.Fprintf(osStdout, "Runs one at a time per key under lock %s.\n", binding.Policy) }()
	}
	// HTTP crons fire a synthetic POST (spec §4); a cron aimed at a GET-only
	// route failed every run with 404 while the receipt showed only the
	// path (H10-14).
	target := "POST " + c.Path
	if c.Kind == "command" {
		target = "command " + formatCronCommand(c)
	}
	PrintOK(osStdout, "Cron scheduled: %s %s", c.Schedule, target)
	_, _ = fmt.Fprintf(osStdout, "  id: %s\nThe schedule is saved; this does not confirm a completed execution.\n\nTrigger now (POSIX shells):\n  %s cron run %s\n", c.ID, recoveryCLI(), recoveryArgument(c.ID))
	return 0
}

// renderCronState writes the human multi-line state block for one
// cron. Routes through io.Writer so tests can capture the body via
// the osStdout seam (same pattern as renderDeploymentRow in
// commands_deployments.go). Widths assume short schedule / path /
// boolean fields; no id-style left-pad because cron ids aren't
// shown on the update block — the "Updated cron <id>" line above
// already names the row.
func renderCronState(w io.Writer, c api.CronResponse) {
	_, _ = fmt.Fprintf(w, "  %-10s %s\n", "schedule:", c.Schedule)
	if c.Kind == "command" {
		_, _ = fmt.Fprintf(w, "  %-10s %s\n", "command:", formatCronCommand(c))
		_, _ = fmt.Fprintf(w, "  %-10s %d retries, base delay %ds\n", "retries:", c.RetryMax, c.RetryBackoffSeconds)
	} else {
		_, _ = fmt.Fprintf(w, "  %-10s %s\n", "path:", c.Path)
	}
	_, _ = fmt.Fprintf(w, "  %-10s %s\n", "enabled:", strconv.FormatBool(c.Enabled))
	if c.SuspendedReason != "" {
		_, _ = fmt.Fprintf(w, "  %-10s %s\n", "suspended:", c.SuspendedReason)
	}
}

func cronKindOrHTTP(kind string) string {
	if kind == "" {
		return "http"
	}
	return kind
}

func formatCronCommand(c api.CronResponse) string {
	command := formatCommand(c.Command)
	if c.CommandShell {
		return "shell " + command
	}
	return command
}

// cmdCronsUpdate implements `gregale crons update <id> [--schedule EXPR]
// [--path PATH] [--timezone TZ] [--skip-if-running|--allow-overlap]
// [--retry-max N] [--retry-backoff-seconds N] [--enable|--disable]`.
// Partial-update semantics:
// every flag is optional, but at least one patch field must be set
// (the server happily no-ops an empty body and emits a cron-changed
// notification — a footgun we'd rather catch at the CLI). Uses
// fs.Visit to distinguish "unset" from explicit-zero so a customer
// can pass `--path ""` to clear the path without being re-defaulted
// to `/`. The `--enable|--disable` pair is mutually exclusive;
// --schedule is locally shape-checked (5 whitespace tokens) to match
// the server's cron check so a bad expression fails fast.
func cmdCronsUpdate(args []string) int {
	fs := newFlagSet("crons-update", flag.ContinueOnError)
	interactive := fs.Bool("interactive", false, "choose and edit an HTTP task")
	app := fs.String("app", "", "app slug for interactive task selection")
	schedule := fs.String("schedule", "", "cron expression (5 fields)")
	path := fs.String("path", "", "request path")
	timezone := fs.String("timezone", "", "IANA timezone (empty resets to UTC)")
	enable := fs.Bool("enable", false, "enable the cron")
	disable := fs.Bool("disable", false, "disable the cron")
	skipIfRunning := fs.Bool("skip-if-running", false, "skip scheduled fires while a prior run is active")
	allowOverlap := fs.Bool("allow-overlap", false, "allow scheduled fires to overlap")
	retryMax := fs.Int("retry-max", 0, "additional command attempts after failure or timeout (0 disables retries; max 5)")
	retryBackoff := fs.Int("retry-backoff-seconds", 60, "base retry delay in seconds; doubles per attempt (1..3600)")
	schedulePolicyJSON := fs.String("schedule-policy", "", "replace versioned schedule policy JSON")
	failureRulesJSON := fs.String("failure-rules", "", "replace versioned retry/failure rules JSON")
	clearSchedulePolicy := fs.Bool("clear-schedule-policy", false, "remove the schedule policy")
	clearFailureRules := fs.Bool("clear-failure-rules", false, "remove the failure rules")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *interactive {
		invalid := fs.NArg() != 0
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "interactive" && f.Name != "app" {
				invalid = true
			}
		})
		if invalid {
			return printErr("Invalid interactive cron flags", errors.New("use crons update --interactive with optional --app; choose the task and settings in the flow"))
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", errors.New("use crons update ID with explicit flags for scripts"))
		}
		slug, err := resolveReadAppTarget(*app)
		if err != nil {
			return readAppTargetError(err)
		}
		return cmdCronsUpdateInteractive(slug)
	}
	if logsFlagWasSet(fs, "app") {
		return printErr("Invalid app flag", errors.New("--app is only accepted with --interactive; use a task ID for explicit updates"))
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale cron update <id> [--schedule EXPR] [--path PATH] [--timezone TZ] [--skip-if-running|--allow-overlap] [--retry-max N] [--retry-backoff-seconds N] [--enable|--disable]", "crons")
		return 1
	}
	id := fs.Arg(0)
	if !cronIDPattern.MatchString(id) {
		PrintUsage(os.Stderr, "usage: gregale cron update <id>   (id is 32 hex chars)", "crons")
		return 1
	}
	if *enable && *disable {
		PrintUsage(os.Stderr, "usage: gregale cron update --enable | --disable (mutually exclusive)", "crons")
		return 1
	}
	if *skipIfRunning && *allowOverlap {
		PrintUsage(os.Stderr, "usage: gregale cron update --skip-if-running | --allow-overlap (mutually exclusive)", "crons")
		return 1
	}
	if *clearSchedulePolicy && *schedulePolicyJSON != "" || *clearFailureRules && *failureRulesJSON != "" {
		PrintUsage(os.Stderr, "usage: gregale cron update --schedule-policy JSON | --clear-schedule-policy, --failure-rules JSON | --clear-failure-rules (mutually exclusive)", "crons")
		return 1
	}
	// Reject no-fields-set early; the server otherwise no-ops and
	// emits a cron-changed notification — a footgun we'd rather
	// catch at the CLI before a pointless network round-trip.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if !explicit["schedule"] && !explicit["path"] && !explicit["timezone"] && !explicit["enable"] && !explicit["disable"] && !explicit["skip-if-running"] && !explicit["allow-overlap"] && !explicit["retry-max"] && !explicit["retry-backoff-seconds"] && !explicit["schedule-policy"] && !explicit["failure-rules"] && !*clearSchedulePolicy && !*clearFailureRules {
		PrintUsage(os.Stderr, "usage: gregale cron update <id> [--schedule EXPR] [--path PATH] [--timezone TZ] [--skip-if-running|--allow-overlap] [--retry-max N] [--retry-backoff-seconds N] [--enable|--disable]", "crons")
		return 1
	}
	// Local schedule shape check (5 whitespace tokens) mirrors the
	// server's cron check so a bad expression fails fast. We do NOT
	// validate field ranges — that's the scheduler's job.
	if explicit["schedule"] && len(strings.Fields(*schedule)) != 5 {
		PrintFail(os.Stderr, "Invalid --schedule %q (expected 5 fields, e.g. \"*/15 * * * *\")", *schedule)
		return 1
	}
	if explicit["retry-max"] && (*retryMax < 0 || *retryMax > 5) {
		PrintFail(os.Stderr, "Invalid --retry-max %d (expected 0..5)", *retryMax)
		return 1
	}
	if explicit["retry-backoff-seconds"] && (*retryBackoff < 1 || *retryBackoff > 3600) {
		PrintFail(os.Stderr, "Invalid --retry-backoff-seconds %d (expected 1..3600)", *retryBackoff)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var req api.UpdateCronRequest
	if explicit["schedule"] {
		s := *schedule
		req.Schedule = &s
	}
	if explicit["path"] {
		p := *path
		req.Path = &p
	}
	if explicit["timezone"] {
		tz := *timezone
		req.Timezone = &tz
	}
	if explicit["enable"] {
		v := true
		req.Enabled = &v
	}
	if explicit["disable"] {
		v := false
		req.Enabled = &v
	}
	if explicit["skip-if-running"] {
		v := true
		req.SkipIfRunning = &v
	}
	if explicit["allow-overlap"] {
		v := false
		req.SkipIfRunning = &v
	}
	if explicit["retry-max"] {
		v := *retryMax
		req.RetryMax = &v
	}
	if explicit["retry-backoff-seconds"] {
		v := *retryBackoff
		req.RetryBackoffSeconds = &v
	}
	if explicit["schedule-policy"] {
		policy, err := parseSchedulePolicyJSON(*schedulePolicyJSON)
		if err != nil {
			return printErr("Invalid schedule policy", err)
		}
		req.SchedulePolicy = policy
	}
	if explicit["failure-rules"] {
		rules, err := parseFailureRulesJSON(*failureRulesJSON)
		if err != nil {
			return printErr("Invalid failure rules", err)
		}
		req.FailureRules = rules
	}
	req.ClearSchedulePolicy, req.ClearFailureRules = *clearSchedulePolicy, *clearFailureRules
	return updateCronAndRender(context.Background(), client, id, req)
}

func updateCronAndRender(ctx context.Context, client *Client, id string, req api.UpdateCronRequest) int {
	updated, err := client.UpdateCron(ctx, id, req)
	if err != nil {
		return printErr("Could not update cron", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(updated))
	}
	PrintOK(osStdout, "Updated cron %s", updated.ID)
	renderCronState(osStdout, updated)
	return 0
}

// cmdKeys: list/add/rm. Adding returns the plaintext token once (spec §2.2).
func cmdKeys(args []string) int {
	parent, _ := lookupCliCommand("keys")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale keys <list|add|rm|rotate|grace-window> [args]", "keys")
		return 1
	}
	switch args[0] {
	case subList:
		if hasHelpFlag(args[1:]) {
			PrintUsage(osStdout, "usage: gregale key list", "keys")
			return 0
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		out, err := client.ListKeys(context.Background())
		if err != nil {
			return printErr("Could not list API keys", err)
		}
		if jsonOutput {
			return jsonOut(writeNDJSON(out))
		}
		renderAPIKeys(osStdout, out)
		return 0
	case subAdd:
		if hasHelpFlag(args[1:]) {
			PrintUsage(osStdout, "usage: gregale key create <label> [--agent] [--scopes scope,...] [--projects slug,...] [--approvals category,...|none] [--expires duration]", "keys")
			return 0
		}
		flags, positional := splitArgsForFlags(args[1:], "agent")
		fs := newFlagSet("keys add", flag.ContinueOnError)
		scopesCSV := fs.String("scopes", "", "comma-separated API key scopes (default: admin)")
		projectsCSV := fs.String("projects", "", "limit an agent key to these projects, comma-separated slugs")
		approvalsCSV := fs.String("approvals", "", "kinds of action an agent key must have a person approve: delete,production,credentials,billing,undo, all or none (default: the account's, billing only unless changed)")
		expires := fs.Duration("expires", 0, "expire the key after this long, e.g. 2h or 720h (default: the key's full lifetime)")
		agentKey := fs.Bool("agent", false, "a key for a coding agent: adds the agent scope, so risky requests need a person's approval and always-on cost is held to the agent's budget (default scopes: "+strings.Join(agentKeyDefaultScopes, ",")+")")
		if err := fs.Parse(flags); err != nil {
			return 1
		}
		if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
			PrintUsage(os.Stderr, "usage: gregale key create <label> [--agent] [--scopes scope,...] [--projects slug,...] [--approvals category,...|none] [--expires duration]", "keys")
			return 1
		}
		if strings.TrimSpace(positional[0]) == "" {
			// `key create ""` minted a key `key list` shows as "-", which
			// nobody can tell apart later (prod hunt r64).
			return printErr("Invalid label", errors.New("the key label cannot be blank; name what the key is for, e.g. gregale key create ci-deploy"))
		}
		projects := splitList(*projectsCSV)
		if flagWasSet(fs, "projects") && len(projects) == 0 {
			return printErr("Invalid projects", errors.New("--projects must name at least one project"))
		}
		var scopes []string
		if flagWasSet(fs, "scopes") {
			if strings.TrimSpace(*scopesCSV) == "" {
				return printErr("Invalid scopes", errors.New("--scopes must contain at least one scope"))
			}
			for _, scope := range strings.Split(*scopesCSV, ",") {
				scope = strings.TrimSpace(scope)
				if scope == "" {
					return printErr("Invalid scopes", errors.New("--scopes cannot contain an empty scope"))
				}
				scopes = append(scopes, scope)
			}
		}
		scopes = agentKeyScopes(scopes, *agentKey)
		if len(scopes) > 0 {
			var err error
			scopes, err = api.NormalizeCreateKeyScopes(scopes)
			if err != nil {
				return printErr("Invalid scopes", err)
			}
		}
		// A read-only key cannot delete, deploy or bill, so the warning
		// below misstated what it could do (prod hunt r45).
		readOnly := len(scopes) > 0 && !slices.ContainsFunc(scopes, func(s string) bool { return !strings.HasSuffix(s, ":read") })
		if agent := api.CodingAgentFromEnv(os.Getenv); agent != "" && !readOnly && !slices.Contains(scopes, api.ScopeAgent) {
			_, _ = fmt.Fprintf(osStderr, "Warning: %s is creating a key without the agent scope: Gregale will not ask a person before it deletes, deploys to production or changes billing, and will not hold its always-on cost to an agent budget. Add --agent for a key the agent uses.\n", agent)
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		approvals, err := approvalsFlag(fs, *approvalsCSV)
		if err != nil {
			return printErr("Invalid approvals", err)
		}
		if flagWasSet(fs, "expires") && *expires < api.MinAPIKeyRequestedLifetime {
			return printErr("Invalid expiry", fmt.Errorf("--expires must be at least %s", api.MinAPIKeyRequestedLifetime))
		}
		k, err := client.CreateKeyWith(context.Background(), api.CreateKeyRequest{Label: positional[0], Scopes: scopes, Projects: projects, ApprovalCategories: approvals, ExpiresInS: int64(expires.Seconds())})
		if err != nil {
			return printErr("Could not create API key", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(k))
		}
		PrintOK(osStdout, "New API key (shown ONCE):\n  %s", k.Plaintext)
		if k.ExpiresAt != "" {
			_, _ = fmt.Fprintf(osStdout, "  expires %s\n", k.ExpiresAt)
		}
		return 0
	case subRm:
		// Every other delete takes --yes; scripts that passed it here got
		// only the usage line and left the key active (prod 2026-11-19).
		// key delete does not prompt, so the confirmation flags are no-ops.
		args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool {
			return arg == "--yes" || arg == "-y" || arg == "--quiet" || arg == "-q"
		})
		if len(args) != 2 {
			PrintUsage(os.Stderr, "usage: gregale key delete <id> [--yes]", "keys")
			return 1
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		if err := client.DeleteKey(context.Background(), args[1]); err != nil {
			return printErr("Could not delete API key", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"id": args[1], "revoked": true}))
		}
		PrintOK(osStdout, "Removed")
		return 0
	case subRotate:
		return cmdKeysRotate(args[1:])
	case "grace-window":
		return cmdKeysGraceWindow(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown keys subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "keys", parent, args[0])
}

// cmdKeysRotate issues POST /v1/keys/{id}/rotate. The new plaintext
// is returned ONCE (same posture as add); the old key remains
// usable until old_key_expires_at — the dashboard default grace is
// 7 days (api.DefaultAPIKeyGraceWindowDays), overridable via
// `gregale keys grace-window`.
func cmdKeysRotate(args []string) int {
	fs := newFlagSet("keys rotate", flag.ContinueOnError)
	revokeOld := fs.Bool("revoke-old", false, "revoke the old key now instead of after the grace window (use when the key leaked)")
	graceDays := fs.Int("grace-days", -1, "days the old key keeps working, for this rotation only (0 to 30; default: the account's grace window)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale key rotate <key-id> [--revoke-old | --grace-days N]", "keys")
		return 1
	}
	if *revokeOld && *graceDays >= 0 {
		return printErr("Invalid flags", fmt.Errorf("--revoke-old and --grace-days are mutually exclusive"))
	}
	if *revokeOld {
		*graceDays = 0
	}
	id := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var resp api.RotateKeyResponse
	if *graceDays >= 0 {
		resp, err = client.RotateKeyWithGrace(context.Background(), id, *graceDays)
	} else {
		resp, err = client.RotateKey(context.Background(), id)
	}
	if err != nil {
		return printErr("Rotate failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Rotated key. New plaintext (shown ONCE):\n  %s", resp.KeyPlaintext)
	PrintProgress(osStdout, "  new id:        %s", resp.Key.ID)
	PrintProgress(osStdout, "  old key id:    %s", resp.OldKeyID)
	if *graceDays == 0 {
		PrintProgress(osStdout, "  old key:       revoked now")
		return 0
	}
	PrintProgress(osStdout, "  old key works until %s", resp.OldKeyExpiresAt)
	PrintProgress(osStdout, "If the old key leaked, revoke it now: gregale key delete %s", resp.OldKeyID)
	return 0
}

// cmdKeysGraceWindow reads or updates the per-account API-key
// rotation grace window (issue #189 / IAM-5). With no arg, prints
// the current override + plan default. `--reset` clears the
// override (falls back to the plan default).
func cmdKeysGraceWindow(args []string) int {
	fs := newFlagSet("keys grace-window", flag.ContinueOnError)
	reset := fs.Bool("reset", false, "clear the per-account override (fall back to plan default)")
	days := fs.Int("days", -1, "new grace window in days (0 to 30)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale key grace-window set [--reset | --days N]", "keys")
		return 1
	}
	if *reset && *days >= 0 {
		return printErr("Invalid flags", fmt.Errorf("--reset and --days are mutually exclusive"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *days >= 0 {
		d := *days
		resp, err := client.SetGraceWindow(context.Background(), &d)
		if err != nil {
			return printErr("Set grace-window failed", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(resp))
		}
		PrintOK(osStdout, "Grace window set to %d days (plan default: %d).", *resp.Days, resp.PlanDefault)
		return 0
	}
	if *reset {
		resp, err := client.SetGraceWindow(context.Background(), nil)
		if err != nil {
			return printErr("Reset grace-window failed", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(resp))
		}
		PrintOK(osStdout, "Grace window cleared (plan default: %d days).", resp.PlanDefault)
		return 0
	}
	resp, err := client.GetGraceWindow(context.Background())
	if err != nil {
		return printErr("Get grace-window failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if resp.Days == nil {
		PrintOK(osStdout, "Grace window: plan default (%d days)", resp.PlanDefault)
	} else {
		PrintOK(osStdout, "Grace window: %d days (plan default: %d)", *resp.Days, resp.PlanDefault)
	}
	return 0
}

// cmdUsage: dispatcher for `gregale usage [summary|daily|storage]`.
//
//	gregale usage                          → cmdUsageList     (per-app rows, current month)
//	gregale usage --month YYYY-MM          → cmdUsageList     (per-app rows, explicit month)
//	gregale usage summary                  → cmdUsageSummary  (account roll-up, current month)
//	gregale usage summary --month YYYY-MM  → cmdUsageSummary  (account roll-up, explicit month)
//	gregale usage daily [--day YYYY-MM-DD] → cmdUsageDaily    (per-(app, day) rollup, ADR-048 §5)
//	gregale usage storage [--day YYYY-MM-DD] → cmdUsageStorage (per-(app, day) snapshot+layer bytes, ADR-049 §B.3)
//
// Strict positional dispatch matches cmdCrons / cmdDomains / cmdKeys:
// an unknown positional returns 1 with `unknown usage subcommand "..."`.
// Flag-leading args (e.g. `--month`) are forwarded to cmdUsageList so
// the legacy `gregale usage --month YYYY-MM` invocation keeps working —
// the PR description's "back-compat" promise. Forwarding any flag-like
// arg to the leaf FlagSet also preserves its normal unknown-flag
// handling (cmdUsageList exits 1 on `--bogus`).
func cmdUsage(args []string) int {
	parent, _ := lookupCliCommand("usage")
	if len(args) == 0 {
		return cmdUsageList(nil)
	}
	if strings.HasPrefix(args[0], "-") {
		return cmdUsageList(args)
	}
	switch args[0] {
	case subSummary:
		return cmdUsageSummary(args[1:])
	case "daily":
		// Tier C: per-(app, day) usage rollup (ADR-048 §5).
		// Distinct from `usage summary` which aggregates the
		// whole month for billing.
		return cmdUsageDaily(args[1:])
	case "storage":
		// Tier C: per-(app, day) snapshot+layer byte rollup
		// (ADR-049 §B.3). Informational — not billed today.
		return cmdUsageStorage(args[1:])
	case "object-storage":
		return cmdUsageObjectStorage(args[1:])
	}
	// `usage basic-hello` printed the usage line and then the unknown
	// subcommand, the usage twice over (prod hunt r76). Name the word once,
	// say the rows are per app already, and list the subcommands.
	printCommandValidation(os.Stderr, "unknown usage subcommand %q: `gregale billing usage` lists every app's usage for the month.\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "usage", parent, args[0])
}

// cmdUsageList: GET /v1/usage?month=YYYY-MM. Defaults to the current
// month. Per-app rows (UsageResponse — AppID, MBSeconds, Requests).
//
// The wire shape is an ARRAY of UsageResponse objects — the OpenAPI
// spec, the server handler, the cross-language fixture, and the
// Node/Python SDKs all agree. See memory: getusage-wire-shape-mismatch.
// An empty month is a valid response (no traffic yet) and renders
// just the header row.
func cmdUsageList(args []string) int {
	fs := newFlagSet("usage-list", flag.ContinueOnError)
	month := fs.String("month", "", "month (YYYY-MM); default: current month")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *month == "" {
		*month = time.Now().UTC().Format("2006-01")
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var slugs map[string]string
	if !jsonOutput {
		slugs = appSlugsByID(client)
	}
	rows, err := client.GetUsage(context.Background(), *month)
	if err != nil {
		return printErr("Could not read usage", err)
	}
	if jsonOutput {
		// NDJSON matches every other per-resource list (apps, instances,
		// crons, domains, keys, secrets, deployments). One object per line
		// is jq-friendly and streams. The prior single-array writeJSON
		// shape was tied to the broken single-struct decode that PR #439
		// didn't fix — switching to NDJSON aligns with the rest of the
		// CLI and removes that vestigial coupling.
		return jsonOut(writeNDJSON(rows))
	}
	if len(rows) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No usage recorded for %s.\n", *month)
		return 0
	}
	// Largest consumers first, then a total: the rows came in app-id order,
	// so 200+ lines (most of them deleted apps) had to be summed by eye
	// (Hunt 12 H12-2).
	sortUsageRows(rows)
	// The included allowance is account-wide, so it is printed once rather
	// than repeated on every app row (production-us hunt #4).
	var sandboxes int
	for _, u := range rows {
		if u.Kind == api.UsageKindSandbox {
			sandboxes++
		}
	}
	_, _ = fmt.Fprintf(osStdout, "%s — requests · GB-hours · traffic (not billed)\n", usageRowsHeading(sandboxes))
	var totalMBSeconds int64
	for _, u := range rows {
		totalMBSeconds += u.MBSeconds
		// ADR-046: tx_bytes (HTTP response bytes, gateway-side) and
		// net_tx_bytes (root-side vethHost interface bytes, includes
		// framing) are informational, NOT billed. Surfaced as a
		// trailing column so a customer can spot egress anomalies
		// without grepping --json. Only printed when at least one
		// counter is non-zero — most months most apps are 0 and the
		// trailing column is noise.
		if u.TXBytes > 0 || u.NetTxBytes > 0 {
			_, _ = fmt.Fprintf(osStdout, "%s — %d · %.3f · %s\n",
				usageAppLabel(slugs, u), u.Requests, api.GBHoursFromMBSeconds(u.MBSeconds), usageTrafficCell(u.TXBytes, u.NetTxBytes))
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "%s — %d · %.3f\n", usageAppLabel(slugs, u), u.Requests, api.GBHoursFromMBSeconds(u.MBSeconds))
	}
	_, _ = fmt.Fprintf(osStdout, "Total: %.3f GB-hours across %s\n", api.GBHoursFromMBSeconds(totalMBSeconds), usageRowsCount(len(rows)-sandboxes, sandboxes))
	_, _ = fmt.Fprintf(osStdout, "Plan allowance: included %d GB-h this month, shared by every %s\n", rows[0].IncludedGBHours, usageRowsSharedBy(sandboxes))
	return 0
}

// usageRowsHeading, usageRowsCount and usageRowsSharedBy word the usage list
// for what it holds. Sandbox sessions draw on the same GB-hours as apps and
// are listed beside them, but the heading, the total and the allowance line
// called every row an app ("across 49 apps" for 49 sessions).
func usageRowsHeading(sandboxes int) string {
	if sandboxes == 0 {
		return "App"
	}
	return "App or sandbox session"
}

func usageRowsCount(apps, sandboxes int) string {
	count := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + one + "s"
	}
	switch {
	case sandboxes == 0:
		return count(apps, "app")
	case apps == 0:
		return count(sandboxes, "sandbox session")
	}
	return count(apps, "app") + " and " + count(sandboxes, "sandbox session")
}

func usageRowsSharedBy(sandboxes int) string {
	if sandboxes == 0 {
		return "app"
	}
	return "app and sandbox session"
}

// sortUsageRows orders usage rows by GB-hours, then requests, descending,
// with the app id as a stable tiebreak.
func sortUsageRows(rows []api.UsageResponse) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].MBSeconds != rows[j].MBSeconds {
			return rows[i].MBSeconds > rows[j].MBSeconds
		}
		if rows[i].Requests != rows[j].Requests {
			return rows[i].Requests > rows[j].Requests
		}
		return rows[i].AppID < rows[j].AppID
	})
}

// cmdUsageSummary: GET /v1/usage/summary?month=YYYY-MM. Account-wide
// roll-up (used / included / overage / overage cost). Distinct from
// cmdUsageList which returns per-app rows.
//
// Default-month behavior matches the SDK contract: an unset
// --month passes "" through and the server defaults to the
// current month. We deliberately don't fs.Visit for explicit
// --month "" because the server treats "" and "unset" the same
// (issue #64 family: avoid four lines for unobservable behavior).
func cmdUsageSummary(args []string) int {
	fs := newFlagSet("usage-summary", flag.ContinueOnError)
	month := fs.String("month", "", "month (YYYY-MM); default: current month")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	s, err := client.UsageSummary(context.Background(), *month)
	if err != nil {
		return printErr("Could not read usage summary", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	renderUsageSummary(osStdout, s)
	return 0
}

// cmdInvoices: GET /v1/invoices?month=YYYY-MM&before=RFC3339Nano&limit=N
// (issue #259). Surfaces the account's billing history in the same
// text/JSON dual-mode as cmdUsageSummary. --month and --limit are
// validated server-side (the handler returns 400 CodeValidation); the
// CLI just prints the server's RFC 7807 problem and exits 1 (user
// error per UX §3.2). Matches cmdUsageSummary's precedent — the CLI
// does not duplicate the validation that the server already does.
func cmdInvoices(args []string) int {
	fs := newFlagSet("invoices", flag.ContinueOnError)
	month := fs.String("month", "", "billing month (YYYY-MM); default: all months")
	before := fs.String("before", "", "pagination cursor (RFC3339Nano)")
	limit := fs.Int("limit", 25, "page size (1..100)")
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, "usage: gregale billing invoices [--month YYYY-MM] [--before C] [--limit N]", "invoices")
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.ListInvoices(context.Background(), *month, *before, *limit)
	if err != nil {
		return printErr("Could not list invoices", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	renderInvoices(osStdout, page)
	return 0
}

// renderInvoices writes the account's invoice page as a tabular
// block. Widths are tuned for the typical Stripe + Paddle label set;
// PDF cell renders Y when available, - otherwise. The hosted PDF URL
// is never printed — only the public hosted_url is in the response,
// and we don't echo it from the CLI so the customer has to click
// through to the provider portal via the dashboard.
func renderInvoices(w io.Writer, page api.InvoiceListResponse) {
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(w, "No invoices.")
		return
	}
	_, _ = fmt.Fprintln(w, "  ID                                NUMBER              PROVIDER PERIOD   STATUS  TOTAL      CUR PDF")
	for _, inv := range page.Items {
		cents := inv.TotalCents
		if cents < 0 {
			cents = -cents
		}
		total := fmt.Sprintf("%d.%02d", cents/100, cents%100)
		pdf := "-"
		if inv.PDFAvailable {
			pdf = "Y"
		}
		_, _ = fmt.Fprintf(w, "  %-33s %-19s %-8s %-7s %-6s %-10s %-3s %s\n",
			inv.ID, trunc(inv.Number, 19), inv.Provider, inv.PeriodEnd.Format("2006-01"),
			inv.Status, api.BillingCurrencySymbol+total, inv.Currency, pdf)
	}
	if page.NextBefore != "" {
		_, _ = fmt.Fprintf(w, "\n  next page: gregale billing invoices --before %s\n", page.NextBefore)
	}
}

// trunc clamps s to at most n runes, appending "…" when truncated.
func trunc(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	if n <= 1 {
		return string(runes[:n])
	}
	return string(runes[:n-1]) + "…"
}

// renderUsageSummary writes the account roll-up to w as a 5-row
// labelled block (matches the dashboard's usage page). Width = 13
// (longest label is "Overage cost"). GB-hour precision %.3f
// (matches cmdUsageList). Cents is integer.
//
// The customer-facing label is "Overage cost" — the wire field is
// `overage_cents` (cents, integer) but the dashboard labels it
// "overage cost" and the customer is reading the value, not the
// unit. The label here matches the dashboard.
func renderUsageSummary(w io.Writer, s api.UsageSummaryResponse) {
	const labelWidth = 13
	_, _ = fmt.Fprintf(w, "  %-*s %s\n", labelWidth, "Month:", s.Month)
	_, _ = fmt.Fprintf(w, "  %-*s %.3f GB-hours\n", labelWidth, "Used:", s.UsedGBHours)
	_, _ = fmt.Fprintf(w, "  %-*s %d GB-hours\n", labelWidth, "Included:", s.IncludedGBHours)
	_, _ = fmt.Fprintf(w, "  %-*s %.3f GB-hours\n", labelWidth, "Overage:", s.OverageGBHours)
	_, _ = fmt.Fprintf(w, "  %-*s %d cents\n", labelWidth, "Overage cost:", s.OverageCents)
	// ADR-20261023171905: quiet-paused time between requests that was not
	// billed, beside Used rather than inside it. Shown once there is any.
	if s.QuietPausedGBHours > 0 {
		_, _ = fmt.Fprintf(w, "  %-*s %.3f GB-hours (not billed)\n", labelWidth, "Quiet paused:", s.QuietPausedGBHours)
	}
	// Issue #279 / PR-B: per-month CPU-hours is informational —
	// not billed. Surfaced as a separate line so the customer
	// sees the measurement next to the billing total without
	// confusing the two.
	_, _ = fmt.Fprintf(w, "  %-*s %.6f CPU-hours\n", labelWidth, "CPU usage:", s.UsedCPUHours)
	_, _ = fmt.Fprintf(w, "  %-*s %.3f GB\n", labelWidth, "Egress:", s.UsedEgressGB)
	if s.Executions != nil {
		_, _ = fmt.Fprintf(w, "  %-*s %d runs (%d succeeded, %d failed, %d cancelled)\n",
			labelWidth, "Executions:", s.Executions.Runs, s.Executions.Succeeded,
			s.Executions.Failed, s.Executions.Cancelled)
		_, _ = fmt.Fprintf(w, "  %-*s %d ms wall / %d ms CPU\n",
			labelWidth, "Run compute:", s.Executions.WallTimeMS, s.Executions.CPUTimeMS)
	}
	// ADR-20261214155209 amendment 1: sandbox running time, billed (part
	// of Used) or, in shadow mode, what would have been.
	if sb := s.Sandboxes; sb != nil {
		if sb.GBHours > 0 {
			_, _ = fmt.Fprintf(w, "  %-*s %.3f GB-hours across %d sessions (in Used)\n", labelWidth, "Sandboxes:", sb.GBHours, sb.Sessions)
		}
		if sb.ShadowGBHours > 0 {
			_, _ = fmt.Fprintf(w, "  %-*s %.3f GB-hours would have been billed (not billed)\n", labelWidth, "Sandboxes:", sb.ShadowGBHours)
		}
	}
	if s.EgressBillingMode != "" {
		_, _ = fmt.Fprintf(w, "  %-*s %s\n", labelWidth, "Egress mode:", s.EgressBillingMode)
		_, _ = fmt.Fprintf(w, "  %-*s %s\n", labelWidth, "Egress from:", s.EgressBillingFrom)
		_, _ = fmt.Fprintf(w, "  %-*s %.0f GB\n", labelWidth, "Egress incl:", s.IncludedEgressGB)
		_, _ = fmt.Fprintf(w, "  %-*s %.3f GB @ %.3f cents/GB\n", labelWidth, "Egress over:", s.EgressOverageGB,
			float64(s.EgressMillicentsPerGB)/float64(api.MillicentsPerCent))
	}
}

func boolPtr(b bool) *bool { return &b }

// cmdConnect implements `gregale connect <service>`. Two surfaces:
//
//   - github: opens the dashboard's account page where the customer
//     finishes the OAuth + install steps via the slice-8 GitHub App flow.
//   - repo <owner>/<name>: opens the dashboard's /dashboard/apps/new
//     wizard pre-filled with the repo. The dashboard handles the
//     install + bind (PR-3). The CLI never leaves the repo string as
//     a query parameter unvalidated.
//
// We deliberately don't perform the OAuth dance from the CLI:
// the GitHub App install + bind requires the customer's browser
// session (GitHub OAuth + repo permissions), and the only state
// the platform needs (install_id, install_token) belongs in the
// server, not the CLI's token file.
//
// Issue #961 / Mega-B PR-1: `connect repo` widens the trust-root
// decision. The dashboard is the install-token trust root; the CLI
// is the source-of-truth root for the deploy input. See
// docs/adr/0XX-megab-trust-root.md.
func cmdConnect(args []string) int {
	if len(args) < 1 {
		PrintUsage(os.Stderr, "usage: gregale connect {github|repo <owner>/<name>}", "connect")
		return 1
	}
	switch args[0] {
	case svcGithub:
		// `connect github` takes no positional args.
		if len(args) != 1 {
			PrintUsage(os.Stderr, "usage: gregale github connect", "connect")
			return 1
		}
		if _, err := authedClient(); err != nil {
			return printErr("Not logged in", err)
		}
		target := dashboardAccountURL(apiBase())
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{
				"url":     target,
				"service": "github",
			}))
		}
		fmt.Printf("Opening %s to connect GitHub…\n", target)
		if err := openBrowser(target); err != nil {
			PrintFail(os.Stderr, "Could not open browser: %v", err)
			fmt.Fprintf(os.Stderr, "  Open this URL manually:\n  %s\n", target)
			return 0
		}
		return 0
	case svcRepo:
		// The repo subcommand takes a positional <owner>/<name> after
		// the verb. We invoke the dispatcher with the remaining args
		// so the subcommand handler can run its own validation +
		// usage error. The CLI surfaces the URL even when the
		// customer is not logged in (the dashboard will redirect
		// them to the login page followed by the wizard — the bind
		// flow is server-side, no API key required).
		return cmdConnectRepo(args[1:])
	default:
		PrintFail(os.Stderr, "unknown service %q (supported: %s, %s)", args[0], svcGithub, svcRepo)
		return 1
	}
}

// cmdOpen implements `gregale open <slug>`. Looks up the app's URL via
// the v1 API and launches the OS browser. With --dashboard, opens
// the dashboard's app-detail page instead of the public URL.
//
// Subcommands (Tier A8.1):
//   - docs [--slug <slug>]
//     Opens a public /docs/<slug> page when one exists, or the
//     consolidated /docs/cli reference when no page exists, in the default
//     browser. No API call needed — the docs site is the
//     canonical help surface and is reachable without an
//     authenticated session.
//
// The subcommand dispatch happens BEFORE the flag parse so the
// docs subcommand's own flags (--slug) don't collide with the
// parent `open` flags (--dashboard). The first positional arg
// selects the subcommand; everything after is forwarded.
func cmdOpen(args []string) int {
	// Subcommand dispatch: when the first positional is `docs`,
	// hand off to cmdOpenDocs with the remaining args.
	if len(args) > 0 && args[0] == "docs" {
		return cmdOpenDocs(args[1:])
	}
	fs := newFlagSet("open", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	dash := fs.Bool("dashboard", false, "open the dashboard page instead of the live URL")
	flags, positional := splitArgsForFlags(args, "dashboard")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	var mergeErr error
	positional, mergeErr = mergeAppFlag(positional, *appFlag, 1)
	if mergeErr != nil {
		return printErr("Invalid app target", mergeErr)
	}
	if len(positional) > 1 {
		PrintUsage(os.Stderr, "usage: gregale open [<slug>] [--dashboard] (slug defaults to linked project context)", "open")
		return 1
	}
	slug := ""
	if len(positional) == 1 {
		slug = positional[0]
	} else {
		var resolveErr error
		slug, resolveErr = resolveReadAppTarget("")
		if resolveErr != nil {
			return readAppTargetError(resolveErr)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	app, err := client.GetApp(context.Background(), slug)
	if err != nil {
		return printErr("Could not fetch app", err)
	}
	target := canonicalAppURL(app)
	if *dash {
		// Dashboard page is always served; skip the cold-wake probe.
		target = dashboardAppURL(apiBase(), slug)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Slug      string `json:"slug"`
			URL       string `json:"url"`
			Dashboard bool   `json:"dashboard"`
		}{slug, target, *dash}))
	}
	if !*dash {
		// Cold-wake transparency (UX §6.4, issue #65 D1). Probe with
		// a 2 s deadline; if the response carries the cold-wake header
		// (see pkg/wire.WakeHeader), print the cold-start line
		// immediately, then wait up to 8 s total for the app to warm
		// before opening — the user would otherwise see a 502 from the
		// gateway. Probe errors collapse
		// to "Opening." (don't block on a flaky probe).
		state, err := probeWakeState(target, openWakeProbeTimeout)
		switch {
		case err != nil:
			_, _ = fmt.Fprintln(osStdout, "Opening.")
		case state:
			_, _ = fmt.Fprintln(osStdout, "Waking app (cold start) — opening in your browser.")
			deadline := time.Now().Add(openWakeDeadline)
			for state && time.Now().Before(deadline) {
				time.Sleep(openWakePollInterval)
				state, _ = probeWakeState(target, openWakeProbeTimeout)
			}
		default:
			_, _ = fmt.Fprintln(osStdout, "App is warm — opening.")
		}
	}
	_, _ = fmt.Fprintf(osStdout, "Opening %s\n", target)
	if err := openBrowser(target); err != nil {
		PrintFail(os.Stderr, "Could not open browser: %v", err)
		fmt.Fprintf(os.Stderr, "  Open this URL manually:\n  %s\n", target)
		return 0
	}
	return 0
}

// docsOpenTopic is the docs URL slug for the `open` command's
// own man page. The `open docs` subcommand (cmdOpenDocs below)
// does not surface a "Docs:" line because the user is already
// ON the docs surface; this constant is consumed by PrintUsage
// when the subcommand's flag parser fails.
const docsOpenTopic = "open"

// cmdOpenDocs implements `gregale open docs [--slug <slug>]`. Opens
// the customer-facing CLI docs in the default browser. The docs
// site is reachable without an authenticated session, so this
// subcommand does NOT call authedClient — a logged-out customer
// hitting `gregale open docs apps` (perhaps from a fresh shell)
// still gets the right page.
//
// Slug resolution:
//   - positional arg: `gregale open docs storage` → /docs/storage
//   - --slug flag:    `gregale open docs --slug queue` → /docs/cli
//   - both or neither is an error (mutually exclusive, but at
//     least one is required — opening the bare docs root would
//     be confusing; `gregale man` already covers that case).
//   - empty slug defaults to the public docs root (/docs).
//
// The DocsTopic constant docsOpenTopic is exposed so the manifest
// entry below can pin the docs URL slug for the `open` command's
// own man page.
func cmdOpenDocs(args []string) int {
	fs := newFlagSet("open docs", flag.ContinueOnError)
	slugFlag := fs.String("slug", "", "docs page slug (e.g. apps, queue, deploy); opens the docs root when empty")
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, "usage: gregale open docs [<slug>] [--slug <slug>]", docsOpenTopic)
		return 1
	}
	slug := *slugFlag
	// Positional wins over --slug when both are given: the user
	// typed the slug directly, so the explicit position is more
	// intent-revealing than the flag.
	if fs.NArg() > 0 {
		if slug != "" && fs.Arg(0) != slug {
			PrintFail(os.Stderr, "conflicting slug: positional %q vs --slug %q", fs.Arg(0), slug)
			return 1
		}
		slug = fs.Arg(0)
	}
	if fs.NArg() > 1 {
		PrintFail(os.Stderr, "too many positional args (got %d, want 0 or 1)", fs.NArg())
		return 1
	}
	// Slug sanitization keeps the JSON result deterministic. The public docs
	// site has one consolidated CLI page, so command topics are resolved by
	// docsURLForTopic rather than appended to a retired per-command route.
	safeSlug := sanitizeSlugForURL(slug)
	// sanitizeSlugForURL returns appSlugFallback ("app") for the
	// empty string — that's the dashboardAppURL contract (never
	// produce a bare /dashboard/apps/ path). For docs we want
	// the opposite: empty slug means "open the docs root", so
	// re-empty the slug here after sanitization if the caller
	// supplied no slug at all.
	if slug == "" {
		safeSlug = ""
	}
	target := docsURLForTopic(safeSlug)
	if jsonOutput {
		// JSON path — emit the resolved URL and exit without
		// touching the browser. Scripting wrappers can pipe the
		// URL into a curl / xdg-open of their choice.
		return jsonOut(writeJSON(map[string]string{
			"url":  target,
			"slug": safeSlug,
		}))
	}
	_, _ = fmt.Fprintf(osStdout, "Opening %s\n", target)
	if err := openBrowser(target); err != nil {
		PrintFail(os.Stderr, "Could not open browser: %v", err)
		fmt.Fprintf(os.Stderr, "  Open this URL manually:\n  %s\n", target)
		return 0
	}
	return 0
}

// dashboardBaseURL returns the dashboard's public base URL. Today
// that's the API base minus /v1; the gatewayd-public reverse-proxy serves
// /dashboard/* from the same host. We use this so `gregale open` and
// `gregale connect` build a clickable URL the customer's browser can
// reach.
func dashboardBaseURL(api string) string {
	return strings.TrimRight(api, "/")
}

// dashboardAccountURL is the canonical "connect GitHub" entry point.
func dashboardAccountURL(api string) string {
	return dashboardBaseURL(api) + "/dashboard/account"
}

// dashboardAppsNewURL is the canonical "connect <repo>" entry point.
// Issue #961 / Mega-B PR-1: the CLI opens the dashboard's new-app
// wizard pre-filled with the repo's owner/name. The wizard renders
// the GitHub install + bind flows in the browser so the cookie
// session stays the install-token trust root.
//
// The query parameter is the GitHub-style "owner/name" string the
// customer already knows. The dashboard wizard decodes it (after
// sessionAuth) and lists the customer's installable repos for the
// selected installation. Encode it as a query value so this helper
// remains correct even when called outside the validated CLI path.
func dashboardAppsNewURL(api, ownerRepo string) string {
	q := url.Values{}
	q.Set("repo", ownerRepo)
	return dashboardBaseURL(api) + "/dashboard/apps/new?" + q.Encode()
}

// dashboardStatelessURL is the customer-facing landing page for the
// stateless contract (Move 1 PR-A): the contract copy, the 8-base
// denylist, the 10 closed paths, and the account's 50 most recent
// stateless.advisory audit rows. Reached via `gregale dashboard --stateless`
// (commands5.go). Mirrors the apid route registered at
// /dashboard/stateless (handlers_dashboard.go:89).
func dashboardStatelessURL(api string) string {
	return dashboardBaseURL(api) + "/dashboard/stateless"
}

// dashboardAppURL is the canonical per-app dashboard page.
//
// Review finding #10: the previous url.PathEscape mismatch with the
// apid router's substring-match would round-trip badly for slugs
// containing '/'. App slugs cannot legitimately contain '/' (the
// store's CreateApp sanitizer already rejects them — see
// pkg/api.ValidateAppConfig), but a buggy caller could hand us one
// and a PathEscape would encode it as %2F, which the apid router
// wouldn't decode before substring-matching. Sanitize to '_' on
// the CLI side so the dashboard link is always a valid round-trip.
func dashboardAppURL(api, slug string) string {
	return dashboardBaseURL(api) + "/dashboard/apps/" + sanitizeSlugForURL(slug)
}

// sanitizeSlugForURL strips characters that would either be
// percent-encoded by url.PathEscape (causing the apid router's
// substring-match to miss) or that would split the URL into a new
// path segment. App slugs are validated as [a-z0-9-] by the store;
// anything else becomes '_'.
func sanitizeSlugForURL(slug string) string {
	out := make([]byte, 0, len(slug))
	for i := 0; i < len(slug); i++ {
		c := slug[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '-' || c == '_' || c == '.':
			out = append(out, c)
		default:
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return appSlugFallback
	}
	return string(out)
}

// validateRepoSlug checks the owner/name shape so a malformed
// --repo doesn't reach the dashboard as a path-injection vector.
func validateRepoSlug(s string) error {
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return fmt.Errorf("expected OWNER/NAME, got %q", s)
	}
	for _, p := range parts {
		if p == "" || len(p) > 64 {
			return fmt.Errorf("invalid repo segment in %q", s)
		}
		for _, r := range p {
			allowed := (r >= 'a' && r <= 'z') ||
				(r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') ||
				r == '-' || r == '_' || r == '.'
			if !allowed {
				return fmt.Errorf("invalid character %q in %q", string(r), s)
			}
		}
	}
	return nil
}

// cmdLogs: tail app or deployment logs via SSE. Move 3 swaps the
// hand-rolled sseLineReader for the SDK's typed Decoder
// (pkg/api/sse.go) so the same parser powers gregale logs, gregale tail,
// and gregale queue tail. signal.NotifyContext on os.Interrupt makes
// Ctrl-C tear down the in-flight request within ~50 ms instead of
// waiting for the body Close to be GC'd.
//
// Issue #309 (tier-2 DX): --grep, --since, --level pass through to
// the server as query params. Today apid's Move 3 stub accepts but
// does not yet act on them (Move 4 will filter against vmmd's
// per-instance ring buffer); the flags land now so the wire
// contract is stable.
//
// Issue #315 (tier-2 DX): `gregale logs tail <slug>` is a thin alias
// for `gregale logs <slug> --follow`. The inner-subcommand dispatch
// mirrors cmdQueueDispatch (commands5.go:715-729). `tail` is the only
// inner subcommand today; the switch leaves room for future siblings
// (e.g. `logs list` for batch tail of all app's deployments) without
// a wire-format break.
// Mirrors gatewayd's archiveInstanceRegex; archive IDs are not restricted to UUIDs.
var archiveLogInstancePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func cmdLogs(args []string) int {
	return cmdLogsWithPreviewContext(args, nil)
}

func cmdLogsWithPreviewContext(args []string, viewPreview *logQueryPreviewView) int {
	if isRuntimeExportCommand(args) {
		return cmdLogsExport(args[1:])
	}
	if len(args) > 0 && args[0] == "defaults" {
		return cmdLogsDefaults(args[1:])
	}
	if len(args) > 0 && args[0] == "views" {
		return cmdLogViews(args[1:])
	}
	if len(args) > 0 && args[0] == "view" {
		return cmdLogsView(args[1:])
	}
	if len(args) > 0 && args[0] == subLogsSearch {
		return cmdLogsSearch(args[1:])
	}
	if len(args) > 0 && args[0] == subLogsFacets {
		return cmdLogsFacets(args[1:])
	}
	if len(args) > 0 && args[0] == subLogsSaved {
		return cmdLogsSaved(args[1:])
	}
	if len(args) > 0 && args[0] == subLogsTail {
		return cmdLogsTail(args[1:])
	}
	fs := newFlagSet("logs", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "preview the effective log query locally without authentication or remote reads")
	clearStatus := fs.Bool("clear-status", false, "remove the saved status filter for one ordinary HTTP view query")
	clearGrep := fs.Bool("clear-grep", false, "remove the saved text filter for one runtime view query")
	clearLevel := fs.Bool("clear-level", false, "remove the saved level filter for one runtime view query")
	clearRoute := fs.Bool("clear-route", false, "remove the saved route filter for one HTTP view query")
	latestFailure := fs.Bool("latest-failure", false, "read the latest failed deployment's retained build/deploy log")
	latestRequestError := fs.Bool("latest-request-error", false, "select newest retained HTTP 5xx telemetry in a bounded window")
	viewName := fs.String("view", "", "reuse a named local log view")
	savedView := fs.Bool("saved-view", false, "use the project-local preferred log view; excludes --view and other selectors")
	interactive := fs.Bool("interactive", false, "choose log source, time window, and filters interactively")
	follow := fs.Bool("follow", false, "follow new lines")
	deployment := fs.String("deployment", "", "deployment id or vN revision (default: latest)")
	fs.StringVar(deployment, "release", "", "release id or revision (alias for --deployment)")
	source := fs.String("source", "", "log source (runtime|http)")
	grep := fs.String("grep", "", "only show lines matching this substring")
	since := fs.String("since", "", "lookback duration (15m, 3d) or RFC3339 timestamp")
	level := fs.String("level", "", "only show lines at this level (info|warn|error)")
	status := fs.Int("status", 0, "only show HTTP requests with this status (100..599)")
	route := fs.String("route", "", "only show HTTP requests for this route label (METHOD /path)")
	requestID := fs.String("request", "", "show one HTTP request by public request id or row id")
	traceID := fs.String("trace", "", "show HTTP access logs correlated with this W3C trace id")
	limit := fs.Int("limit", 100, "HTTP request page size (1..200)")
	all := fs.Bool("all", false, "read every retained HTTP request page")
	archive := fs.Bool("archive", false, "read durable logs for one instance and UTC day")
	archiveInstance := fs.String("instance", "", "instance id for --archive")
	archiveDate := fs.String("date", "", "UTC day for --archive (today, yesterday, or YYYY-MM-DD)")
	// Error-explanations cluster (spec §6.4 amendment 1): when the
	// stream ends, print a 3-line summary covering the last failure
	// (lifted from the deployment's persisted error_code), the count
	// of error-level lines, and the top 3 most-frequent error
	// patterns. The summary is what makes `gregale logs <slug>
	// --explain` actionable — the customer no longer has to read the
	// whole stream to know which error fired.
	explain := fs.Bool("explain", false, "summarize failures and error patterns; --json requires an unfiltered --deployment snapshot")
	app := fs.String("app", "", appSlugFlagUsage)
	projectSlug := fs.String("project", "", "read every service of this project together, each line prefixed with its service")
	projectServices := fs.String("service", "", "with --project, only these services (comma-separated)")
	if err := parseAppLogFlags(fs, args); err != nil {
		// The parser already wrote its single JSON Problem. Keep the
		// existing synopsis for human output and unreported local errors.
		if diagnostic, ok := fs.Output().(*jsonFlagErrorWriter); !ok || !diagnostic.wrote {
			PrintUsage(os.Stderr, "usage: gregale logs [<slug>] [--source runtime|http] [--release ID|vN] [--since 15m|RFC3339] [--status N] [--route PATH] [--request ID|--trace TRACE_ID] [--limit N|--all]", "logs")
		}
		return 1
	}
	if *projectSlug != "" {
		return cmdLogsProject(fs, *projectSlug, *projectServices, *follow, *since, *grep, *level)
	}
	if *projectServices != "" {
		return printErr("Invalid --service", errors.New("--service selects services of a --project"))
	}
	savedViewPath := ""
	if *savedView {
		if logsFlagWasSet(fs, "view") || *latestFailure || *latestRequestError || *interactive {
			return printErr("Conflicting log selectors", errors.New("use --saved-view separately from --view, --latest-failure, --latest-request-error, and --interactive"))
		}
		defaults, path, err := readLogDefaults()
		if errors.Is(err, os.ErrNotExist) {
			return printErr("No saved log view defaults", errors.New("configure logs defaults set NAME with an existing saved view, or use --view NAME; no API request was made"))
		}
		if err != nil {
			return printErr("Could not read log defaults", err)
		}
		*viewName, savedViewPath = defaults.View, path
	}
	useView := logsFlagWasSet(fs, "view") || *savedView
	if *clearStatus && !useView {
		return printErr("Invalid status clear option", errors.New("--clear-status requires --view NAME for an ordinary HTTP view"))
	}
	if (*clearGrep || *clearLevel || *clearRoute) && !useView {
		return printErr("Invalid log filter clear option", errors.New("--clear-grep, --clear-level, and --clear-route require --view NAME with compatible saved filters"))
	}
	if *latestRequestError {
		invalid := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "dry-run" && f.Name != "app" && f.Name != "latest-request-error" && f.Name != "since" && f.Name != "route" {
				invalid = true
			}
		})
		if invalid || fs.NArg() > 1 {
			return printErr("Invalid latest request error flags", errors.New("--latest-request-error accepts only an app target, --since, and --route; HTTP telemetry is selected automatically"))
		}
		pos, err := mergeAppFlag(fs.Args(), *app, 1)
		if err != nil {
			return printErr("Invalid app target", err)
		}
		target := ""
		if len(pos) == 1 {
			target = pos[0]
		}
		slug, err := resolveLogsAppTarget(target, *dryRun)
		if err != nil {
			return readAppTargetError(err)
		}
		if *dryRun {
			return previewSelectedLogQuery(fs, slug, "latest_request_error", viewPreview)
		}
		return latestHTTPRequestError(slug, *since, *route)
	}
	if *latestFailure {
		invalid := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "dry-run" && f.Name != "app" && f.Name != "latest-failure" {
				invalid = true
			}
		})
		if invalid || fs.NArg() > 1 {
			return printErr("Invalid latest failure log flags", errors.New("--latest-failure accepts only an app target; use an explicit --deployment for other log filters"))
		}
		pos, err := mergeAppFlag(fs.Args(), *app, 1)
		if err != nil {
			return printErr("Invalid app target", err)
		}
		target := ""
		if len(pos) == 1 {
			target = pos[0]
		}
		slug, err := resolveLogsAppTarget(target, *dryRun)
		if err != nil {
			return readAppTargetError(err)
		}
		if *dryRun {
			return previewSelectedLogQuery(fs, slug, "latest_failure", viewPreview)
		}
		return runLatestFailureLogs(slug)
	}
	if useView {
		if *viewName == "" || fs.NArg() > 1 {
			return printErr("Invalid log view flags", errors.New("provide --view NAME and at most one app target"))
		}
		views, err := loadLogViews()
		if err != nil {
			return printErr("Could not read log views", err)
		}
		view, exists := views.Views[*viewName]
		if !exists {
			if *savedView {
				return printErr("Preferred log view is unavailable", fmt.Errorf("view %q is not in the local saved views; inspect logs defaults show and logs views list, then use logs defaults set NAME or --view NAME; no API request was made", *viewName))
			}
			return unknownSavedName("Unknown log view", *viewName, views.Views, func(candidate string) []string {
				return correctedSavedNameFlags([]string{"logs"}, fs, candidate, "view")
			}, []string{"logs", "views", "list"})
		}
		pos, err := mergeAppFlag(fs.Args(), *app, 1)
		if err != nil {
			return printErr("Invalid app target", err)
		}
		filters, overrides, err := logViewQueryArgs(fs, view)
		if err != nil {
			return printErr("Invalid log view overrides", err)
		}
		if view.LatestRequestError && !jsonOutput {
			sinceValue, routeValue := view.Since, view.Route
			if overrides["since"] {
				sinceValue = *since
			}
			if overrides["route"] {
				routeValue = *route
			}
			if sinceValue == "" {
				sinceValue = "15m"
			}
			_, _ = fmt.Fprintf(osStderr, "Using saved view %s: latest recorded HTTP 5xx; since=%s; route=%s\n", oneLine(*viewName), oneLine(sinceValue), oneLine(routeValue))
		}
		previewContext := &logQueryPreviewView{Name: *viewName, AppSource: logPreviewAppSource(fs), Overrides: overrides, DefaultsPath: savedViewPath}
		for _, filter := range []string{"grep", "level", "route", "status"} {
			if overrides["clear-"+filter] {
				previewContext.ClearedFilters = append(previewContext.ClearedFilters, filter)
			}
		}
		previewContext.Path, err = logViewsPath()
		if err != nil {
			return printErr("Could not locate log views", err)
		}
		queryArgs := append(pos, filters...)
		if *dryRun {
			queryArgs = append(queryArgs, "--dry-run")
		}
		return cmdLogsWithPreviewContext(queryArgs, previewContext)
	}
	if *interactive {
		invalid := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "app" && f.Name != "interactive" {
				invalid = true
			}
		})
		if invalid || fs.NArg() > 1 {
			return printErr("Invalid interactive log flags", errors.New("--interactive accepts only an app target; choose filters in the flow"))
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", errors.New("use explicit log filters for scripts or JSON"))
		}
		pos, err := mergeAppFlag(fs.Args(), *app, 1)
		if err != nil {
			return printErr("Invalid app target", err)
		}
		target := ""
		if len(pos) == 1 {
			target = pos[0]
		}
		slug, err := resolveLogsAppTarget(target, *dryRun)
		if err != nil {
			return readAppTargetError(err)
		}
		return cmdLogsInteractive(slug)
	}
	if *explain && jsonOutput {
		if err := validateJSONLogExplanation(fs, *deployment, *follow); err != nil {
			PrintUsage(osStderr, err.Error(), "logs")
			return 1
		}
	}
	if fs.NArg() > 1 {
		PrintUsage(os.Stderr, "usage: gregale logs [<slug>] [--source runtime|http] [--release ID|vN] [--since 15m|RFC3339] [--status N] [--route PATH] [--request ID|--trace TRACE_ID] [--limit N|--all] (slug defaults to linked project context)", "logs")
		return 1
	}
	if logsFlagWasSet(fs, "deployment") && logsFlagWasSet(fs, "release") {
		PrintUsage(os.Stderr, "--release and --deployment are aliases; use only one", "logs")
		return 1
	}
	httpQueryRequested := logsFlagWasSet(fs, "status") || logsFlagWasSet(fs, "route") ||
		logsFlagWasSet(fs, "request") || logsFlagWasSet(fs, "trace") || logsFlagWasSet(fs, "limit") || logsFlagWasSet(fs, "all")
	logSource, sourceErr := normalizeLogsSource(*source, httpQueryRequested)
	if sourceErr != nil {
		PrintUsage(os.Stderr, sourceErr.Error(), "logs")
		return 1
	}
	if logSource == logsSourceRuntime && httpQueryRequested {
		PrintUsage(os.Stderr, "--status, --route, --request, --trace, --limit, and --all require --source http", "logs")
		return 1
	}
	if logSource == logsSourceHTTP && !*dryRun && capabilityHiddenForRun(httpLogsCapability, false) {
		return printHTTPLogsUnavailable()
	}
	if logsFlagWasSet(fs, "status") && (*status < 100 || *status > 599) {
		PrintUsage(os.Stderr, "--status must be between 100 and 599", "logs")
		return 1
	}
	if logSource == logsSourceHTTP && (*limit < 1 || *limit > 200) {
		PrintUsage(os.Stderr, "--limit must be between 1 and 200", "logs")
		return 1
	}
	if logsFlagWasSet(fs, "request") && strings.TrimSpace(*requestID) == "" {
		PrintUsage(os.Stderr, "--request requires a non-empty request id", "logs")
		return 1
	}
	if logsFlagWasSet(fs, "trace") && !validTraceID(strings.TrimSpace(*traceID)) {
		PrintUsage(os.Stderr, "--trace must be a 32-character lowercase W3C trace id", "logs")
		return 1
	}
	if err := validateHTTPLogRoute(*route); err != nil {
		PrintUsage(os.Stderr, err.Error(), "logs")
		return 1
	}
	if strings.TrimSpace(*requestID) != "" && strings.TrimSpace(*traceID) != "" {
		PrintUsage(os.Stderr, "--request and --trace are mutually exclusive", "logs")
		return 1
	}
	if strings.TrimSpace(*requestID) != "" && (*all || logsFlagWasSet(fs, "limit")) {
		PrintUsage(os.Stderr, "--request cannot be combined with --all or --limit", "logs")
		return 1
	}
	if strings.TrimSpace(*traceID) != "" && *all {
		PrintUsage(os.Stderr, "--trace cannot be combined with --all; trace results are already bounded", "logs")
		return 1
	}
	archiveRequested := *archive || *archiveInstance != "" || *archiveDate != ""
	var archiveSelector *api.ArchiveLogSelector
	if archiveRequested {
		if !*archive || *archiveInstance == "" || *archiveDate == "" {
			PrintUsage(os.Stderr, "--archive, --instance ID, and --date today|yesterday|YYYY-MM-DD must be used together", "logs")
			return 1
		}
		if logSource == logsSourceHTTP || *follow || *deployment != "" || *grep != "" || *since != "" || *level != "" || httpQueryRequested {
			PrintUsage(os.Stderr, "--archive cannot be combined with HTTP queries, --follow, --release, --deployment, --grep, --since, or --level", "logs")
			return 1
		}
		if !archiveLogInstancePattern.MatchString(*archiveInstance) {
			PrintUsage(os.Stderr, "--instance must be 1..128 ASCII letters, numbers, dots, underscores, or hyphens (for example, instance-123); spaces and slashes are not allowed", "logs")
			return 1
		}
		resolvedDate, err := resolveArchiveLogDate(*archiveDate, time.Now())
		if err != nil {
			PrintUsage(os.Stderr, err.Error(), "logs")
			return 1
		}
		*archiveDate = resolvedDate
		archiveSelector = &api.ArchiveLogSelector{InstanceID: *archiveInstance, Date: *archiveDate}
	}
	if logSource == logsSourceHTTP && (*grep != "" || *level != "" || *explain || archiveRequested) {
		if inferred := logsHTTPOnlyFlagsSet(fs); !logsFlagWasSet(fs, "source") && len(inferred) > 0 {
			// `logs h14-py --grep healthz --limit 3` never asked for HTTP logs;
			// --limit chose them silently (Hunt 14 H14-64).
			flags, verb := strings.Join(inferred, ", "), "applies"
			if len(inferred) > 1 {
				verb = "apply"
			}
			PrintUsage(os.Stderr, fmt.Sprintf("%s %s only to HTTP request logs, which cannot be combined with --grep, --level, --explain, or --archive; drop %s to read runtime logs",
				flags, verb, flags), "logs")
			return 1
		}
		PrintUsage(os.Stderr, "HTTP log queries cannot be combined with --grep, --level, --explain, or --archive", "logs")
		return 1
	}
	if logSource == logsSourceHTTP && *follow && (strings.TrimSpace(*requestID) != "" || strings.TrimSpace(*traceID) != "" || *all || logsFlagWasSet(fs, "limit")) {
		// --follow polls new request rows; a single-request lookup or a
		// full-window read has nothing to follow.
		PrintUsage(os.Stderr, "--follow prints new HTTP requests as they are recorded; drop --request, --trace, --limit, or --all (filter with --route, --status, or --release)", "logs")
		return 1
	}
	// Validate --level early so a typo costs the customer a network
	// round-trip; --since is validated next so the SDK never sees a
	// malformed timestamp. Both call api.IsValidLogLevel / time.Parse
	// to share the wire contract with the apid handler (see
	// cmd/apid/handlers_ext.go::streamAppLogs), which re-validates
	// --level on the wire and rejects bad values with an
	// `event: error` SSE frame.
	if *level != "" && !api.IsValidLogLevel(*level) {
		PrintUsage(os.Stderr, "--level must be one of: info, warn, error", "logs")
		return 1
	}
	now := time.Now()
	normalizedSince, sinceErr := normalizeLogsSince(*since, logSource, now)
	if sinceErr != nil {
		PrintUsage(os.Stderr, sinceErr.Error(), "logs")
		return 1
	}
	slug := ""
	if pos, mergeErr := mergeAppFlag(fs.Args(), *app, 1); mergeErr != nil {
		PrintUsage(os.Stderr, "usage: gregale logs [<slug>|--app SLUG] ...\nerror: "+mergeErr.Error(), "logs")
		return 1
	} else if len(pos) == 1 {
		slug = pos[0]
	} else {
		var resolveErr error
		slug, resolveErr = resolveLogsAppTarget("", *dryRun)
		if resolveErr != nil {
			return readAppTargetError(resolveErr)
		}
	}
	if *dryRun {
		if !api.ValidAppSlug(slug) {
			return printErr("Invalid app target", errors.New("provide a valid app slug"))
		}
		return previewLogQuery(fs, slug, logSource, normalizedSince, archiveSelector, "query", viewPreview)
	}
	// ADR-198: --deployment accepts a vN handle. `slug` is already
	// resolved above (positional, else linked project), so the revision is
	// unambiguous without a second flag. A uuid short-circuits.
	deploymentRef := *deployment
	if deploymentRef != "" {
		logsClient, clientErr := authedClient()
		if clientErr != nil {
			return printErr("Not logged in", clientErr)
		}
		if *explain && jsonOutput {
			return runDeploymentLogExplanation(context.Background(), logsClient, slug, deploymentRef)
		}
		resolved, resolveErr := resolveDeploymentRef(context.Background(), logsClient, slug, deploymentRef)
		if resolveErr != nil {
			return printErr("Could not resolve deployment", resolveErr)
		}
		deploymentRef = resolved
		if logSource != logsSourceHTTP && !archiveRequested {
			if code, handled := buildLogsForUnrunDeployment(context.Background(), logsClient, slug, deploymentRef, *follow); handled {
				return code
			}
		}
	}
	if logSource == logsSourceHTTP && *follow {
		return followHTTPLogs(context.Background(), slug, api.DebugTelemetryListOptions{
			Since:        normalizedSince,
			Route:        *route,
			DeploymentID: deploymentRef,
			Status:       *status,
			Limit:        *limit,
		})
	}
	if logSource == logsSourceHTTP {
		return runHTTPLogsQuery(context.Background(), slug, deploymentRef, strings.TrimSpace(*requestID), strings.TrimSpace(*traceID), *route, normalizedSince, *status, *limit, *all, now)
	}
	if archiveSelector != nil {
		if code := expandArchiveInstance(slug, archiveSelector); code != 0 {
			return code
		}
	}
	return runLogs(context.Background(), slug, deploymentRef, api.LogFilter{
		Grep:  *grep,
		Since: normalizedSince,
		Level: *level,
	}, archiveSelector, *follow, *explain)
}

// cmdLogsTail implements `gregale logs tail <slug>` — issue #315
// (tier-2 DX). Equivalent to `gregale logs <slug> --follow`; provided
// as a verb-form alias so muscle-memory keyboard shortcuts (Docker,
// kubectl, journalctl) work without translating to the long form.
//
// `--follow` is rejected explicitly: passing it is a no-op signal of
// confusion (the alias already implies follow) and silently ignoring
// it would mask a real customer mistake. All other logs flags pass
// through verbatim so the alias and the long form stay wire-equivalent.
func cmdLogsTail(args []string) int {
	fs := newFlagSet("logs tail", flag.ContinueOnError)
	follow := fs.Bool("follow", false, "follow new lines (alias always follows; flag is redundant)")
	deployment := fs.String("deployment", "", "deployment id or vN revision (default: latest)")
	grep := fs.String("grep", "", "only show lines matching this substring")
	since := fs.String("since", "", "lookback duration (15m, 3d) or RFC3339 timestamp")
	level := fs.String("level", "", "only show lines at this level (info|warn|error)")
	if err := parseAppLogFlags(fs, args); err != nil {
		PrintUsage(os.Stderr, "usage: gregale logs tail <slug> [--deployment ID] [--grep SUBSTR] [--since RFC3339] [--level info|warn|error]", "logs")
		return 1
	}
	if fs.NArg() > 1 {
		PrintUsage(os.Stderr, "usage: gregale logs tail [<slug>] [--deployment ID] [--grep SUBSTR] [--since RFC3339] [--level info|warn|error] (slug defaults to linked project context)", "logs")
		return 1
	}
	if *follow {
		PrintFail(os.Stderr, "--follow is redundant with `logs tail` (alias always follows); drop the flag")
		return 1
	}
	if *level != "" && !api.IsValidLogLevel(*level) {
		PrintUsage(os.Stderr, "--level must be one of: info, warn, error", "logs")
		return 1
	}
	normalizedSince, sinceErr := normalizeLogsSince(*since, logsSourceRuntime, time.Now())
	if sinceErr != nil {
		PrintUsage(os.Stderr, sinceErr.Error(), "logs")
		return 1
	}
	slug := ""
	if fs.NArg() == 1 {
		slug = fs.Arg(0)
	} else {
		var resolveErr error
		slug, resolveErr = resolveReadAppTarget("")
		if resolveErr != nil {
			return readAppTargetError(resolveErr)
		}
	}
	return runLogs(context.Background(), slug, *deployment, api.LogFilter{
		Grep:  *grep,
		Since: normalizedSince,
		Level: *level,
	}, nil, true, false)
}

// runLogs is the shared SSE pump behind `gregale logs` and `gregale
// logs tail`. It owns the auth round-trip, the signal-driven cancel,
// and the typed Decoder loop so both call sites stay byte-identical on
// the wire. Extracted from the original cmdLogs body during the
// issue #315 tail-alias refactor.
//
// Exits with 130 on Ctrl-C (shell SIGINT convention), 0 on a clean
// `event: end` or io.EOF, and surfaces a renderAPIError / printErr
// path on the auth or attach errors that precede the SSE loop.
func runLogs(ctx context.Context, slug, deployment string, filter api.LogFilter, archive *api.ArchiveLogSelector, follow bool, explain bool) int {
	return runLogsExplainingMissingArchive(ctx, slug, deployment, filter, archive, follow, explain, "")
}

// runLogsExplainingMissingArchive is runLogs with the line printed when the
// requested archive does not exist; empty keeps the generic archive-gap line.
func runLogsExplainingMissingArchive(ctx context.Context, slug, deployment string, filter api.LogFilter, archive *api.ArchiveLogSelector, follow bool, explain bool, archiveMissing string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	// The live stream reads only running instances. Print what instances
	// that parked inside an explicit --since window wrote first, from the
	// retained archive (H10-100).
	retainedLines := 0
	if archive == nil && !follow && !jsonOutput && deployment == "" && filter.Since != "" {
		if since, err := time.Parse(time.RFC3339Nano, filter.Since); err == nil {
			retainedLines = printParkedWindowLogs(ctx, client, slug, filter, since, osStdout, osStderr)
		}
	}
	var body io.ReadCloser
	if archive != nil {
		body, err = client.StreamAppArchivedLogs(ctx, slug, *archive)
	} else {
		body, err = client.StreamAppLogs(ctx, slug, deployment, follow, filter)
	}
	if err != nil {
		// Ctrl-C before the stream connects is a deliberate stop, like
		// Ctrl-C while it streams, not an unreachable API (#2691).
		if ctx.Err() != nil {
			return 130
		}
		var ae *APIError
		if errors.As(err, &ae) {
			renderAPIError(os.Stderr, ae)
			return exitCodeForStatus(ae.Problem.Status)
		}
		return printErr("Could not reach the API", err)
	}
	defer func() { _ = body.Close() }()
	dec := api.NewDecoder(body)
	dec.SetCloseFn(body.Close)
	defer func() { _ = dec.Close() }()
	// --explain accumulator. Only allocates when explain=true (the
	// common path doesn't pay for the map). The collector runs the
	// stream through, captures error-level lines + pattern counts,
	// and emits a 3-line summary on stream end. The summary lives
	// in a shared model so bounded deployment snapshots and the
	// existing stream summary use the same severity and pattern rules.
	var collector *explainCollector
	if explain {
		collector = newExplainCollector(slug, deployment)
	}
	printedLines := retainedLines
	markRuntimeLine := func() {}
	// Only an unfiltered follow: with --grep, --level or --deployment a quiet
	// stream says nothing about whether the app writes output.
	if follow && archive == nil && !jsonOutput && printedLines == 0 && deployment == "" && filter.Grep == "" && filter.Level == "" {
		var stopIdleHint func()
		markRuntimeLine, stopIdleHint = startRuntimeFollowIdleHint(slug)
		defer stopIdleHint()
	}
	parkedFallback := false
	// reconnectAt is set when a follow stream ended on its idle timeout:
	// `gregale logs -f` reconnects instead of exiting 0 after ten quiet
	// minutes.
	var reconnectAt time.Time
	code, streamErr := consumeLogStream(ctx, dec.Events(), dec.Errors(), func(e api.Event) (bool, int) {
		// Move 4 (issue #254): the apid stub emits `event: degraded`
		// when schedd's StreamAppLogs RPC isn't wired yet (the
		// production-side path is a follow-up PR — this commit only
		// swaps the Move 3 stub for the real SSE shape on the apid
		// side). Move 3's `not_implemented` shape is dead code;
		// removed.
		if e.Event == "degraded" {
			// A parked app has no running instance; show its newest
			// retained logs instead of only naming the archive flags (H10-72),
			// under --json too, where scripts and agents read logs (H14-126).
			if archive == nil && !follow && isNoRunningInstanceLogs(e.Data) {
				parkedFallback = true
				return true, 0
			}
			if jsonOutput {
				_ = writeJSONProblem(appLogsDegradedProblem(e.Data))
			} else {
				fmt.Fprintln(os.Stderr, appLogsDegradedMessage(e.Data))
			}
			if collector != nil && !jsonOutput {
				collector.flush(osStdout)
			}
			return true, 3
		}
		if e.Event == "end" {
			if archive != nil {
				reason := appLogsArchiveEndReason(e.Data)
				if reason != "archive_complete" {
					switch {
					case jsonOutput:
						_ = writeJSONProblem(appLogsArchiveProblem(reason))
					case reason == "archive_missing" && archiveMissing != "":
						fmt.Fprintln(os.Stderr, archiveMissing)
					default:
						fmt.Fprintln(os.Stderr, appLogsArchiveMessage(reason))
					}
					if collector != nil && !jsonOutput {
						collector.flush(osStdout)
					}
					return true, 3
				}
			}
			if follow && archive == nil && appLogsArchiveEndReason(e.Data) == "timeout" {
				reconnectAt = time.Now()
				return true, 0
			}
			if collector != nil && !jsonOutput {
				collector.flush(osStdout)
			}
			return true, 0
		}
		if e.Event == "error" {
			// A rejected filter or plan gate: report it and fail, not
			// print it as a log line and exit 0.
			problem := appLogsStreamErrorProblem(e.Data)
			if jsonOutput {
				_ = writeJSONProblem(problem)
			} else {
				renderAPIError(os.Stderr, &APIError{Problem: problem})
			}
			return true, 1
		}
		if e.Data != "" {
			if archive != nil && (!retainedLineMatches(e.Data, filter.Grep) || !retainedLineLevelMatches(e.Data, filter.Level)) {
				return false, 0
			}
			printedLines++
			markRuntimeLine()
			line := e.Data
			if !jsonOutput {
				line = formatRuntimeLogLine(e.Data)
			}
			_, _ = fmt.Fprintln(osStdout, line)
			if collector != nil {
				collector.observe(e.Data)
			}
		}
		return false, 0
	})
	if collector != nil && !jsonOutput && code == 130 {
		collector.flush(osStdout)
	}
	if streamErr != nil {
		return printErr("Stream closed", streamErr)
	}
	if !reconnectAt.IsZero() && ctx.Err() == nil {
		_ = dec.Close()
		_ = body.Close()
		filter.Since = reconnectAt.UTC().Format(time.RFC3339Nano)
		return runLogsExplainingMissingArchive(ctx, slug, deployment, filter, archive, follow, explain, archiveMissing)
	}
	if parkedFallback {
		if retainedLines > 0 {
			return 0
		}
		return runParkedAppLogs(ctx, client, slug, deployment, filter, explain)
	}
	if code == 0 && !jsonOutput && !follow && printedLines == 0 {
		next := recoveryCLI() + " app health " + recoveryArgument(slug) + " --explain"
		if deployment != "" {
			next = recoveryCLI() + " deployment get " + recoveryArgument(deployment)
		}
		printEmptyResult("logs for app "+slug, fmt.Sprintf("deployment=%q; since=%q; level=%q; grep=%q; archive=%t", deployment, filter.Since, filter.Level, filter.Grep, archive != nil), next)
		_, _ = fmt.Fprintln(osStdout, "No returned lines does not establish that the app emitted no logs; filters and retention may limit the result.")
	}
	return code
}

// consumeLogStream preserves SSE wire order when the decoder makes both its
// event and terminal-error channels ready at once. A select may otherwise
// choose io.EOF before a buffered terminal frame, turning a degraded stream
// into a false success. Once a terminal error is observed we drain the event
// channel before interpreting it; Decoder closes that channel immediately
// after publishing the terminal condition.
func consumeLogStream(ctx context.Context, events <-chan api.Event, errs <-chan error, visit func(api.Event) (bool, int)) (int, error) {
	handle := func(event api.Event) (bool, int) {
		if visit == nil {
			return false, 0
		}
		return visit(event)
	}
	terminal := func(err error) (int, error) {
		if err == nil || errors.Is(err, io.EOF) {
			return 0, nil
		}
		return 0, err
	}
	for {
		select {
		case <-ctx.Done():
			return 130, nil
		case event, ok := <-events:
			if !ok {
				err, ok := <-errs
				if !ok {
					return 0, nil
				}
				return terminal(err)
			}
			if done, code := handle(event); done {
				return code, nil
			}
		case err, ok := <-errs:
			if !ok {
				err = nil
			}
			for {
				select {
				case <-ctx.Done():
					return 130, nil
				case event, more := <-events:
					if !more {
						return terminal(err)
					}
					if done, code := handle(event); done {
						return code, nil
					}
				}
			}
		}
	}
}

// streamDeployLogs opens GET /v1/deployments/{id}/logs?follow=1 and
// prints each `event: log` line until the server emits `event: status`.
// On `live` the function returns 0; on `failed` it renders one of the
// four UX §2.4 copy blocks via renderDeployFailure. If the stream
// breaks before a terminal frame arrives, it does one cheap
// GetDeployment poll to recover the terminal status; only if that
// also fails (or returns a non-terminal status) does it give up and
// tell the customer how to follow manually.
//
// Issue #64 D4 — replaces the old "✓ Queued build …" and exit.
//
// ADR-117 §3: also drives the 6-row deploy progress ticker via
// `event: stage` frames. The ticker is constructed before the SSE
// decoder loop and `Close()`d on every exit path so the customer's
// terminal never shows a half-drawn block. The `enabled` flag
// short-circuits the constructor when the customer piped the
// output (`gregale deploy … | tee /tmp/log`) — the static fallback
// in renderStageSummary is the path that fires instead.
type streamDeployOptions struct {
	onStage         func(string, string, int64, string)
	onTerminal      func(api.DeploymentResponse) int
	onWaitEnd       func()
	onFailure       func(api.DeploymentResponse, string, string)
	prefixBuildLogs bool
	quiet           bool
	waitTimeout     time.Duration
	waitForRollout  bool
	// followRollout follows a canary rollout to its end for a person at a
	// terminal (ADR-1450); unlike waitForRollout, Ctrl-C or the deadline
	// detaches with exit 0 because the rollout runs on Gregale.
	followRollout bool
	darkDeploy    bool
	// streamIdleTimeout overrides defaultDeployStreamIdleTimeout (tests).
	streamIdleTimeout time.Duration
}

func streamDeployLogsContextWithOptions(ctx context.Context, c *Client, dep api.DeploymentResponse, appSlug string, opts streamDeployOptions) (exit int) {
	waitTimeout := opts.waitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultDeployWaitTimeout
	}
	streamIdleTimeout := opts.streamIdleTimeout
	if streamIdleTimeout <= 0 {
		streamIdleTimeout = defaultDeployStreamIdleTimeout
	}
	recoveryStage := "deployment"
	defer func() {
		if exit == 3 || exit == 130 {
			err := errors.New("deployment wait stopped before completion")
			if exit == 130 {
				err = context.Canceled
			}
			printSessionWaitRecovery(ctx, err, dep, appSlug, recoveryStage, waitTimeout, opts.waitForRollout, exit)
		}
	}()
	waitCtx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	finishWaiting := func() {
		if opts.onWaitEnd != nil {
			finish := opts.onWaitEnd
			opts.onWaitEnd = nil
			finish()
		}
	}
	defer finishWaiting()
	warnWaitTimeout := func() {
		finishWaiting()
		if !jsonOutput {
			if session := sessionFromContext(ctx); session != nil {
				PrintWarn(osStderr, "deployment wait timed out after %s; server continues processing; resume with: %s", waitTimeout, session.resumeCommandWithTimeout(waitTimeout))
			} else {
				warnDeploymentTimeoutForMode(appSlug, dep.ID, waitTimeout, opts.waitForRollout)
			}
		}
	}
	warnWaitStopped := func(format string, args ...any) {
		finishWaiting()
		if !jsonOutput {
			PrintWarn(osStderr, format, args...)
		}
	}
	if !opts.quiet {
		PrintProgress(osStdout, "build queued for %s (deployment %s)", dep.AppID, dep.ID)
	}
	terminalDeploymentWithFailure := func(d api.DeploymentResponse, phase, reason string) int {
		if (opts.waitForRollout || opts.followRollout) && d.Status == statusLive {
			// The SSE terminal frame contains only lifecycle status on some
			// server versions. Refresh once so the rollout fields are present
			// before deciding whether safe deploy is actually complete.
			d = deploymentWithReceipt(waitCtx, c, d)
			if !deploymentRolloutComplete(d) {
				recoveryStage = "rollout"
				final, ok := waitForDeploymentRollout(waitCtx, c, d)
				if !ok && !opts.waitForRollout {
					// ADR-1450: following was a courtesy; the release is
					// live and its rollout keeps running on Gregale.
					finishWaiting()
					printRolloutDetached(d)
					return 0
				}
				if !ok {
					if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
						finishWaiting()
						if !jsonOutput {
							warnDeploymentRolloutTimeout(appSlug, dep.ID, waitTimeout)
						}
						return 3
					}
					return 130
				}
				d = final
			}
			if d.Status == statusLive && d.RolloutState == rolloutStateAborted {
				return renderSuccessfulDeployment(ctx, c, d, appSlug)
			}
		}
		finishWaiting()
		if d.Status == deploymentStatusFailed && opts.onFailure != nil {
			opts.onFailure(d, phase, reason)
		}
		if d.Status == statusLive && opts.darkDeploy {
			return renderSuccessfulDeploymentWithOptions(ctx, c, d, appSlug, true)
		}
		if opts.onTerminal != nil {
			return opts.onTerminal(d)
		}
		return terminalExitForDeploymentWithFailureContext(ctx, c, d, appSlug, nil)
	}
	terminalDeployment := func(d api.DeploymentResponse) int {
		if d.PromotionHold != nil {
			warnWaitStopped("promotion held: %s; inspect with gregale deployment %s", d.PromotionHold.Detail, d.ID)
			return 3
		}
		return terminalDeploymentWithFailure(d, "", d.Error)
	}
	terminalBuild := func(b api.BuildResponse) int {
		status := statusLive
		if b.Status == buildStatusFailed {
			status = deploymentStatusFailed
		}
		dep := api.DeploymentResponse{ID: b.DeploymentID, BuildID: b.ID, Status: status, Error: b.FailureClass}
		if status == deploymentStatusFailed && opts.onFailure != nil {
			opts.onFailure(dep, "image_build", b.FailureClass)
		}
		if status == statusLive {
			if final, ok := pollDeploymentFinalUntilContext(waitCtx, c, dep, waitTimeout); ok {
				return terminalDeployment(final)
			}
			return 3
		}
		if opts.onTerminal != nil {
			return opts.onTerminal(dep)
		}
		return terminalExitForBuildWithFailureContext(ctx, c, b, appSlug, nil)
	}
	body, err := c.StreamDeploymentLogs(waitCtx, dep.ID, nil, 0, true)
	if err != nil {
		if waitCtx.Err() != nil {
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				warnWaitTimeout()
				return 3
			}
			return 130
		}
		// Stream unreachable up front — first try the new
		// /v1/builds/{id} poller (DEPLOY-PROV-6 / ADR-089); only if
		// the build is still queued/running OR the new endpoint is
		// unavailable do we fall through to the legacy
		// pollDeploymentFinal. A fast tarball deploy on a slow link
		// is the canonical case where the stream never opened and
		// the build row is already terminal.
		if readRefused(err) && !opts.quiet {
			// deploy:write alone (a deploy token, a CI OIDC bearer) may not
			// read build logs; it follows the deployment it created.
			PrintProgress(osStdout, "build logs need apps:read; following the deployment's status instead")
		}
		if b, ok := pollBuildStatusContext(waitCtx, c, dep, 5*time.Second); ok {
			return terminalBuild(b)
		}
		// Follow the deployment row to the wait deadline, as the end of the
		// stream does below. One read used to give up on a deploy still
		// building, so a CI credential's every --wait ended in exit 3.
		if final, ok := pollDeploymentFinalUntilContext(waitCtx, c, dep, waitTimeout); ok {
			return terminalDeployment(final)
		}
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			warnWaitTimeout()
			return 3
		}
		warnWaitStopped("stream unreachable; follow manually: gregale logs %s --deployment %s --follow", appSlug, dep.ID)
		return 3
	}
	body = newIdleWatchdogReader(body, streamIdleTimeout)
	defer func() { _ = body.Close() }()
	dec := api.NewDecoder(body)
	dec.SetCloseFn(body.Close)
	defer func() { _ = dec.Close() }()
	// ADR-117 §3: ticker construction happens AFTER the decoder so
	// a decoder init failure doesn't draw a half-rendered block.
	tickerWriter := io.Writer(osStdout)
	if opts.quiet {
		tickerWriter = io.Discard
	}
	ticker := renderStageTicker(tickerWriter)
	defer ticker.Close()
	failedStage := ""
	failedReason := ""
	events, streamErrors := dec.Events(), dec.Errors()
	var streamErr error
streamLoop:
	for {
		select {
		case <-waitCtx.Done():
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				warnWaitTimeout()
				return 3
			}
			return 130
		case e, ok := <-events:
			if !ok {
				if streamErrors != nil {
					streamErr = <-streamErrors
				}
				if waitCtx.Err() == nil && streamErr != nil && !errors.Is(streamErr, io.EOF) {
					warnDeployStreamInterrupted(opts.quiet, streamErr)
				}
				break streamLoop
			}
			// Move 3: switch on the typed Event name. The decoder
			// preserves `event: <name>` so a single parser handles
			// all four frame shapes this stream emits (log, status,
			// end, error) plus heartbeat comments.
			switch e.Event {
			case "log":
				var entry struct {
					Line string `json:"line"`
				}
				if !opts.quiet && json.Unmarshal([]byte(e.Data), &entry) == nil && entry.Line != "" {
					prefix := ""
					if opts.prefixBuildLogs {
						prefix = "build | "
					}
					_ = printTerminalSafeLines(osStdout, prefix, entry.Line)
				}
			case "stage":
				// ADR-117 §3: server-side stage diff — drive the
				// ticker's per-row state. The decoder's `e.Data`
				// is the verbatim JSON line so the struct
				// shape mirrors what the server emits at
				// cmd/apid/handlers_ext.go::emitStageFrame:
				// {"name", "started_at", "duration_ms",
				//  "status", "reason"?}. Unknown statuses
				// pass through unchanged — the ticker treats
				// them as "pending" so a future server-side
				// status string renders without a CLI update.
				var stage struct {
					Name       string `json:"name"`
					Status     string `json:"status"`
					DurationMs int64  `json:"duration_ms"`
					Reason     string `json:"reason"`
				}
				if json.Unmarshal([]byte(e.Data), &stage) == nil && stage.Name != "" {
					ticker.HandleStageFrame(stage.Name, stage.Status, stage.DurationMs, stage.Reason)
					if stage.Status == stageStatusFailed {
						failedStage = stage.Name
						failedReason = stage.Reason
					}
					if opts.onStage != nil {
						opts.onStage(stage.Name, stage.Status, stage.DurationMs, stage.Reason)
					}
				}
			case statusLiteral:
				var status struct {
					Status string `json:"status"`
				}
				if json.Unmarshal([]byte(e.Data), &status) == nil && isTerminalDeploymentStatus(status.Status) {
					terminal := dep
					terminal.Status = status.Status
					if status.Status == deploymentStatusFailed {
						// Terminal SSE frames intentionally contain only status. Refresh
						// the durable row so the customer sees the persisted build/image/
						// readiness reason instead of the queued response's empty Error.
						if got, err := c.GetDeployment(waitCtx, dep.ID); err == nil && isCompletedDeployment(got) {
							return terminalDeploymentWithFailure(got, failedStage, failedReason)
						}
						terminal.Error = strings.TrimSpace(failedReason)
					}
					if status.Status == statusLive && len(dep.StageState) > 0 {
						if got, err := c.GetDeployment(waitCtx, dep.ID); err == nil && isCompletedDeployment(got) {
							return terminalDeploymentWithFailure(got, failedStage, failedReason)
						}
						continue
					}
					return terminalDeploymentWithFailure(terminal, failedStage, failedReason)
				}
			case "end":
				var end struct {
					Reason string `json:"reason"`
				}
				if !opts.quiet && json.Unmarshal([]byte(e.Data), &end) == nil && end.Reason != "" {
					PrintWarn(osStderr, "build log stream ended (%s); checking deployment status…", end.Reason)
				}
				break streamLoop
			case streamEventError:
				warnDeployStreamInterrupted(opts.quiet, nil)
				break streamLoop
			default:
				// Unknown frame shape — print raw so the customer can see it.
				if e.Data != "" {
					if !opts.quiet {
						if opts.prefixBuildLogs {
							fmt.Printf("build | %s\n", e.Data)
						} else {
							fmt.Println(e.Data)
						}
					}
				}
			}
		case err := <-streamErrors:
			if waitCtx.Err() != nil {
				if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
					warnWaitTimeout()
					return 3
				}
				return 130
			}
			// The parser can finish before its buffered events are consumed.
			// Drain those frames before handling EOF or a transport error.
			streamErr, streamErrors = err, nil
		}
	}
	if waitCtx.Err() != nil {
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			warnWaitTimeout()
			return 3
		}
		return 130
	}
	// Stream ended without a terminal frame — poll the new
	// /v1/builds/{id} endpoint (DEPLOY-PROV-6 / ADR-089, issue
	// #741) so a fast build that raced the SSE open isn't reported
	// as "follow manually" when we actually have the answer. Only
	// fall back to pollDeploymentFinal when the new poll reports
	// the build is still queued or running.
	if b, ok := pollBuildStatusContext(waitCtx, c, dep, 60*time.Second); ok {
		return terminalBuild(b)
	}
	// Tarball/function deployments created by older API paths may not carry
	// BuildID.  In that case the build poll above is intentionally skipped,
	// and a single deployment GET is too early: the build may have finished
	// while the scheduler is still priming and parking the VM.  Keep polling
	// the deployment row through that recovery window so a healthy deployment
	// is not reported as exit 3 merely because the SSE stream ended first.
	if final, ok := pollDeploymentFinalUntilContext(waitCtx, c, dep, waitTimeout); ok {
		return terminalDeployment(final)
	}
	if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		warnWaitTimeout()
		return 3
	}
	warnWaitStopped("stream ended without a terminal frame; follow manually: gregale logs %s --deployment %s --follow", appSlug, dep.ID)
	return 3
}

// pollDeploymentFinal does one cheap GET on the deployment row and
// returns (final, true) when status is live or failed. Returns
// (_, false) on any error or non-terminal status — the caller treats
// both as "no answer, give up cleanly".
//
// Deprecated by DEPLOY-PROV-6 / ADR-089 (issue #741): pollBuildStatus
// is the more-correct fallback now that /v1/builds/{id} exists.
// pollDeploymentFinal stays as a last-ditch safety net so a server
// where /v1/builds/{id} is unavailable still degrades gracefully;
// streamDeployLogs prefers the new path.
func pollDeploymentFinalContext(ctx context.Context, c *Client, dep api.DeploymentResponse) (api.DeploymentResponse, bool) {
	final, ok, _ := pollDeploymentFinalOnce(ctx, c, dep)
	return final, ok
}

func pollDeploymentFinalOnce(ctx context.Context, c *Client, dep api.DeploymentResponse) (api.DeploymentResponse, bool, error) {
	got, err := c.GetDeployment(ctx, dep.ID)
	if err != nil {
		return api.DeploymentResponse{}, false, err
	}
	if got.PromotionHold != nil || isCompletedDeployment(got) {
		return got, true, nil
	}
	return api.DeploymentResponse{}, false, nil
}

// readRefused reports an answer a retry will not change: the credential may
// not read the resource. A CI credential with only deploy:write (a deploy
// token, a GitHub Actions OIDC bearer) is refused build logs and build status
// but may read its deployment (ADR-20261031162858), so a wait stops asking
// for what it cannot read and follows the deployment row instead.
func readRefused(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) &&
		(apiErr.Problem.Status == http.StatusUnauthorized || apiErr.Problem.Status == http.StatusForbidden)
}

// pollDeploymentFinalUntil is the deployment-row counterpart to
// pollBuildStatus. It is used when the create response has no BuildID, so the
// deployment status is the only durable terminal signal available to the CLI.
// The first GET is immediate; subsequent requests use a small capped backoff
// and are bounded by deadline.
func pollDeploymentFinalUntilContext(ctx context.Context, c *Client, dep api.DeploymentResponse, deadline time.Duration) (api.DeploymentResponse, bool) {
	if deadline <= 0 {
		return pollDeploymentFinalContext(ctx, c, dep)
	}
	pollCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	backoff := time.Second
	for {
		final, ok, err := pollDeploymentFinalOnce(pollCtx, c, dep)
		if ok {
			return final, true
		}
		if readRefused(err) {
			return api.DeploymentResponse{}, false
		}
		timer := time.NewTimer(backoff)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			return api.DeploymentResponse{}, false
		case <-timer.C:
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

// pollBuildStatus polls GET /v1/builds/{id} until the build reaches
// a terminal status (succeeded|failed) or the deadline elapses.
// Replaces the one-shot pollDeploymentFinal the SSE fallback in
// streamDeployLogs used before DEPLOY-PROV-6 / ADR-089; with a real
// status endpoint there's no reason to give up after a single GET.
//
// Backoff: 1s base, capped at 5s, jittered ±10% to avoid the
// thundering-herd many CI jobs would trigger when they all exit SSE
// at the same instant. Deadline defaults to 60s; CLI flow currently
// uses the default — a future --wait flag could override.
//
// Context: each iteration derives a per-call context.WithTimeout
// capped at the remaining budget, so a hung server connection
// (e.g. server-side stall without an http.Client timeout firing)
// can't block the loop past the deadline. The SDK's http.Client
// also enforces a 30s per-call timeout as a second line of
// defence; both work together so the worst-case wall-clock here
// is `deadline` even on a pathological server.
//
// Returns (BuildResponse, true) on terminal status; (zero, false)
// on deadline elapse or persistent transient error so the SSE caller
// can fall back to the "follow manually" hint.
// Real-time knobs for the wait loops below. Package-level so tests can
// shrink wall-clock budgets to milliseconds; production never changes
// them. See docs: `gregale open` cold-wake wait (UX §6.4) and the build
// status poll (PROV-6).
var (
	openWakeProbeTimeout    = 2 * time.Second
	openWakeDeadline        = 8 * time.Second
	openWakePollInterval    = 500 * time.Millisecond
	buildPollInitialBackoff = 1 * time.Second
)

func pollBuildStatusContext(ctx context.Context, c *Client, dep api.DeploymentResponse, deadline time.Duration) (api.BuildResponse, bool) {
	if dep.BuildID == "" {
		// No build_id on the deployment row — server pre-dates
		// PROV-6, or the deployment was created via the fast-
		// path that skips the builds table. Bail out so the
		// caller falls through to pollDeploymentFinal.
		return api.BuildResponse{}, false
	}
	// parent context is the wall-clock deadline; per-iteration
	// children derive from this so the loop honors the budget.
	parent, cancelParent := context.WithTimeout(ctx, deadline)
	defer cancelParent()
	end := time.Now().Add(deadline)
	backoff := buildPollInitialBackoff
	for time.Now().Before(end) {
		// Per-call timeout: remaining budget, capped at the SDK's
		// 30s per-request timeout (lower of the two wins). Keeps
		// a single hung request from blocking past deadline.
		remaining := time.Until(end)
		if remaining <= 0 {
			return api.BuildResponse{}, false
		}
		callCtx, cancelCall := context.WithTimeout(parent, remaining)
		b, err := c.GetBuildsId(callCtx, dep.BuildID)
		cancelCall()
		if err == nil && isTerminalBuildStatus(b.Status) {
			return b, true
		}
		if readRefused(err) {
			// The caller falls back to the deployment row at once.
			return api.BuildResponse{}, false
		}
		// Jitter ±10% of the current backoff so N concurrent CI
		// jobs don't wake at the same wall-clock tick. Pseudo-
		// random via time.Now().UnixNano() avoids a math/rand
		// import (and its seeding dance in Go 1.20+). The mod
		// picks magnitude in [0, span); subtracting span/2
		// recentres it so the signed jitter is symmetric around
		// zero. Review finding #3 pinned the previous version
		// (which was always non-negative, producing [0, +20%]
		// rather than the documented ±20%) — this formula gives
		// the symmetric ±10% spread the docstring promises.
		span := int64(backoff / 5)
		if span < 1 {
			span = 1
		}
		jitter := time.Duration(time.Now().UnixNano()%span) - time.Duration(span/2)
		timer := time.NewTimer(backoff + jitter)
		select {
		case <-parent.Done():
			timer.Stop()
			return api.BuildResponse{}, false
		case <-timer.C:
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
	return api.BuildResponse{}, false
}

func terminalExitForDeploymentWithFailureContext(ctx context.Context, c *Client, d api.DeploymentResponse, appSlug string, onFailure func(api.DeploymentResponse, string, string)) int {
	if d.Status == statusLive {
		return renderSuccessfulDeployment(ctx, c, d, appSlug)
	}
	// A retracted deployment did not fail; say what happened and keep the
	// build-cancelled exit code (H10-48).
	switch d.Status {
	case deploymentStatusCancelled:
		PrintWarn(osStderr, "deployment %s was cancelled before it went live; the live release is unchanged", d.ID)
		return 2
	case deploymentStatusSuperseded:
		PrintWarn(osStderr, "deployment %s was superseded by a newer deployment before it went live", d.ID)
		return 2
	case deploymentStatusBuilt:
		PrintOK(osStderr, "deployment %s built its image for the services that build from it; nothing runs it", d.ID)
		return 0
	}
	// The SSE terminal frame can carry only the lifecycle status; a failed
	// build then printed "Deploy failed: build exited 1" without the
	// dep_install_failed hint, why and fix the deployment row has (H10-74).
	if d.ErrorCode == "" || (d.Status == deploymentStatusFailed && d.FailureEvidence == nil) {
		d = deploymentWithReceipt(ctx, c, d)
	}
	if onFailure != nil {
		onFailure(d, "", d.Error)
	}
	code := renderDeployFailure(d)
	printDeployFailureEvidence(osStderr, appSlug, d)
	printBuildFailureExcerpt(ctx, c, osStderr, d)
	if c != nil {
		printPostgresReleaseDiagnosis(ctx, c, osStderr, appSlug, d)
		printReleaseTaskOutput(ctx, c, osStderr, appSlug, d)
	}
	return code
}

func terminalExitForBuildWithFailureContext(ctx context.Context, c *Client, b api.BuildResponse, appSlug string, onFailure func(api.DeploymentResponse, string, string)) int {
	if b.Status == buildStatusSucceeded {
		dep := api.DeploymentResponse{ID: b.DeploymentID, Status: statusLive}
		return renderSuccessfulDeployment(ctx, c, dep, appSlug)
	}
	if b.Status == buildStatusCancelled {
		PrintWarn(osStderr, "build %s was cancelled; deployment %s did not complete", b.ID, b.DeploymentID)
		return 2
	}
	// Failed build — surface the lifecycle info. End users hitting
	// this path are CI scripts that lost their SSE; the canonical
	// log path includes the required app slug positional argument.
	PrintWarn(osStderr, "build %s failed (failure_class=%s); inspect logs with: gregale logs %s --deployment %s --follow",
		b.ID, b.FailureClass, appSlug, b.DeploymentID)
	if onFailure != nil {
		onFailure(api.DeploymentResponse{
			ID:        b.DeploymentID,
			BuildID:   b.ID,
			Error:     b.FailureClass,
			ErrorCode: inferDevDiagnosticCode(b.FailureClass, "image_build", ""),
		}, "image_build", b.FailureClass)
	}
	return 2
}

// deployedAppURL builds the customer-facing URL from the same configurable
// suffix used by the daemons. FAAS_APPS_DOMAIN is intentionally optional for
// the CLI: the public release defaults to the certificate-backed
// `*.gregale.dev` contract, while operators can point a CLI at another fleet.
func deployedAppURL(appID string) string {
	domain := strings.Trim(strings.TrimSpace(os.Getenv("FAAS_APPS_DOMAIN")), ".")
	if domain == "" || domain == "apps.gregale.dev" {
		domain = "gregale.dev"
	}
	return "https://" + appID + "." + domain
}

// appTypeAgents is the type of an app that only releases hosted agents
// (ADR-20261223120000 §9).
const appTypeAgents = "agents"

// canonicalAppURL prefers the server-resolved customer-facing URL while
// retaining compatibility with older API responses that only include url.
// appGetURL is the url row of `app get`. An internal app's canonical URL
// answers 404 on the public edge (prod hunt r26), so it says so instead of
// printing a dead link.
func appGetURL(app api.AppResponse) string {
	if app.Type == appTypeAgents {
		return "none (this app only releases agents)"
	}
	if api.NormalizeAppVisibility(api.AppVisibility(app.Visibility)) == api.AppVisibilityInternal {
		return "none (internal: reached by service bindings only)"
	}
	return canonicalAppURL(app)
}

func canonicalAppURL(app api.AppResponse) string {
	if app.Type == appTypeAgents {
		return "" // releases agents only: nothing answers requests
	}
	if value := strings.TrimSpace(app.CanonicalURL); value != "" {
		return value
	}
	if value := strings.TrimSpace(app.URL); value != "" {
		return value
	}
	return deployedAppURL(app.Slug)
}

// printDeployColdWakeSentence emits the UX §2.5 cold-wake honesty
// line after every successful deploy. Routes through osStdout so
// tests can capture and assert. The three lines are verbatim from
// docs/faas_ux_spec.md §2.5. They promise no wake time: the platform's
// restore target excludes the app, Cloudflare, and network distance.
func printDeployColdWakeSentence() {
	_, _ = fmt.Fprintln(osStdout,
		"  Your app scales to zero when idle. Gregale restores it from a snapshot;\n"+
			"  requests after that are instant. Public request time also depends on your\n"+
			"  app, Cloudflare, and the network distance to the serving region.")
}

// printDeployNoHTTPSentence replaces the cold-wake line for a worker or job,
// which never answers requests and does not scale to zero between them.
func printDeployNoHTTPSentence(appType, executionMode, appSlug string) {
	if appType == appTypeAgents {
		_, _ = fmt.Fprintln(osStdout, "  This app only releases agents; it runs no VM and has no URL.\n  Their triggers use this release from now on.")
		return
	}
	if executionMode == api.ExecutionModeJob {
		_, _ = fmt.Fprintf(osStdout, "  Your job runs to completion when triggered; it does not serve HTTP.\n  Follow it with: gregale logs %s\n", appSlug)
		return
	}
	_, _ = fmt.Fprintf(osStdout, "  Your worker runs continuously; it does not serve HTTP.\n  Follow it with: gregale logs %s\n", appSlug)
}

// renderDeployFailure maps the deployment's Error string to one of the
// four UX §2.4 copy blocks and exits 3 for infra, 1 for the rest.
//
// Error-explanations cluster (spec §6.4 amendment 1): when the
// deployment row carries a typed ErrorCode (one of the 9 cluster
// codes), prefer the whycopy catalog prose via mapFailureProblem
// so the customer sees the full Hint/Why/Fix shape rather than
// the legacy 4-class copy. Falls back to mapFailureMessage for
// pre-cluster rows that only have the raw failure_class string.
func renderDeployFailure(d api.DeploymentResponse) int {
	if strings.TrimSpace(d.Error) == "" {
		if cause := firstInspectFailureText(d.ErrorWhy); cause != "" {
			PrintFail(osStderr, "%s", cause)
			return 1
		}
		PrintFail(osStderr, "Deployment %s failed without a server reason. Inspect details with: gregale release get %s", d.ID, d.ID)
		return 1
	}
	if d.ErrorCode != "" {
		problem := &api.Problem{
			Code:   d.ErrorCode,
			Status: 422,
			Title:  d.ErrorCode,
			Detail: d.Error,
			Hint:   d.ErrorHint,
			Why:    d.ErrorWhy,
			Fix:    d.ErrorFix,
		}
		if lifted := mapFailureProblem(problem); lifted != "" {
			PrintFail(osStderr, "%s", lifted)
			// A process that exited 0 did not crash: it finished. Say so,
			// since the catalog copy above reads as a crash.
			cause, _ := whycopy.StartupCrashCause(whycopy.StartupCrash{Output: d.Error})
			causeShown := cause != "" && cause == d.ErrorWhy
			if !causeShown && d.ErrorCode == api.CodeAppStartupCrash && strings.Contains(d.Error, api.StartupCleanExitMarker) {
				_, _ = fmt.Fprintln(osStderr, "  your start command exited with status 0: it ran to completion instead of serving.\n  Start a long-running server in the foreground that listens on $PORT (a Dockerfile needs a CMD or ENTRYPOINT that does).")
			}
			// The catalog copy says the crash output "is in the error
			// detail" but never showed it; on prod the real cause
			// ("Error: X is not set", nginx's [emerg] line) was only
			// reachable through a second command (H10-21).
			excerpt := startupCrashExcerpt(d.Error)
			if len(excerpt) == 0 && whycopy.IsGeneral(d.ErrorCode, problem.Why) {
				_, _ = fmt.Fprintf(osStderr, "  error: %s\n", firstInspectFailureText(d.Error))
			}
			if len(excerpt) > 0 {
				_, _ = fmt.Fprintln(osStderr, "  last output from your app:")
				for _, line := range excerpt {
					_, _ = fmt.Fprintf(osStderr, "    %s\n", line)
				}
			}
			if hint := startupCrashCauseHint(d.ErrorCode, d.Error); hint != "" && !causeShown {
				_, _ = fmt.Fprintf(osStderr, "  %s\n", hint)
			}
			if d.Error == "infra" {
				return 3
			}
			return 1
		}
	}
	PrintFail(osStderr, "%s", mapFailureMessage(d.Error))
	if d.Error == "infra" {
		return 3
	}
	return 1
}

// startupProbeDeadline matches the server detail of a readiness probe that
// was refused until the startup deadline ran out, e.g. "readiness probe GET
// /healthz on :8080 got ECONNREFUSED (refused_count=1717, deadline=20s, ...)".
var startupProbeDeadline = regexp.MustCompile(`on :(\d+) got ECONNREFUSED \(refused_count=\d+, deadline=(\d+s)`)

// notListeningWithinDeadline rewrites the app_not_listening explanation when
// the probe was refused for the whole startup deadline. An app that only
// starts listening after 40 s was told to fix its bind address; the cause was
// a 20 s --startup-deadline-s (hunt #10, H10-31).
func notListeningWithinDeadline(p *api.Problem) {
	if p.Code != api.CodeAppNotListening {
		return
	}
	m := startupProbeDeadline.FindStringSubmatch(p.Detail)
	if m == nil {
		return
	}
	port, deadline := m[1], m[2]
	p.Hint = fmt.Sprintf("nothing listened on :%s within the %s startup deadline", port, deadline)
	p.Why = fmt.Sprintf("every readiness probe to :%s was refused until the %s startup deadline ran out: the app is either slow to start or never binds that port", port, deadline)
	p.Fix = fmt.Sprintf("• if the app is slow to start, raise the deadline (`gregale deploy --startup-deadline-s N`; now %s) or listen before doing warm-up work\n%s", deadline, p.Fix)
}

// startupCrashExcerpt returns up to eight lines of a startup crash's workload
// output, starting at its last error-looking line ("Error: …", nginx
// "[emerg]", a Python traceback, a Go panic), or the last eight lines when
// none matches. It returns nil for other failures.
func startupCrashExcerpt(detail string) []string {
	const marker = "exited before becoming ready): "
	i := strings.Index(detail, marker)
	if i < 0 {
		return nil
	}
	return crashExcerptLines(strings.Split(detail[i+len(marker):], "\n"))
}

// crashExcerptLines returns up to eight of lines, starting at the last
// error-looking one, or the last eight when none matches. Blank lines and
// guest-init noise are dropped. A project deploy uses it on a failed
// service's log lines, whose tail is often stack frames below the error.
//
// Stack frames ("at com.x.Exception...(X.java:1)", "... 12 more") are never
// the start, though they may name an Exception class. A Python traceback
// ends with its exception, whose class need not look like an error
// ("psycopg2.errors.InsufficientPrivilege: ..."), so once the match is in a
// traceback the excerpt is its tail.
func crashExcerptLines(raw []string) []string {
	var lines []string
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "guest-init: ") {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil
	}
	start := len(lines) - 8
	for j := len(lines) - 1; j >= 0; j-- {
		l := lines[j]
		if strings.HasPrefix(l, "at ") || strings.HasPrefix(l, "... ") {
			continue
		}
		if strings.Contains(l, "Error:") || strings.Contains(l, "[emerg]") || strings.HasPrefix(l, "Traceback ") ||
			strings.HasPrefix(l, "panic:") || strings.Contains(l, "Exception") || strings.HasPrefix(l, "fatal error:") {
			start = j
			break
		}
	}
	if match := start; match >= 0 {
		for t := match; t >= 0; t-- {
			if strings.HasPrefix(lines[t], "Traceback ") {
				// The match is the traceback, or its final exception.
				if t == match || match >= len(lines)-8 {
					start = max(t, len(lines)-8)
				}
				break
			}
		}
	}
	if start < 0 {
		start = 0
	}
	end := min(start+8, len(lines))
	return lines[start:end]
}

// startupCrashCauseHint names the fix for a crash cause the generic crash
// copy cannot: a serving DATABASE_URL that may not change the schema. The
// voting-app worker created its table at startup and died on SQLSTATE 42501
// "permission denied for schema public"; the deploy showed only the generic
// crash fix, so the agent spent turns finding MIGRATION_DATABASE_URL (agent
// eval 2026-11-23).
//
// A Node app that cannot load a module may have lost it to the dependency
// trace, which ships only the node_modules files the start and release
// commands load (ADR-20261130205742): name the module and the opt-out.
func startupCrashCauseHint(code, detail string) string {
	if code != api.CodeAppStartupCrash {
		return ""
	}
	if postgresSchemaDenied.MatchString(detail) {
		return "PostgreSQL refused a schema change: the serving DATABASE_URL cannot create or alter tables. " +
			"Attach the database with `gregale postgres attach <db> <app> --env MIGRATION_DATABASE_URL --access migration` " +
			"and run the change in release.command (gregale.yaml), which receives that credential."
	}
	if m := nodeModuleMissing.FindStringSubmatch(detail); m != nil {
		return fmt.Sprintf("Node could not load %q. If it is one of your dependencies, the app layer may have left it out: "+
			"Gregale ships only the node_modules files your start and release commands load, and a module loaded by a name built at runtime can be missed. "+
			"Set `trace_dependencies: false` in gregale.yaml and redeploy to ship all of node_modules. If it is not a dependency, add it to package.json.", m[1])
	}
	return ""
}

// nodeModuleMissing matches Node's error for a module it cannot find, from
// require (`Cannot find module 'x'`) or import (`Cannot find package 'x'`,
// `Cannot find module '/app/node_modules/x/y.mjs'`).
var nodeModuleMissing = regexp.MustCompile(`Cannot find (?:module|package) '([^'\n]{1,200})'`)

// postgresSchemaDenied matches PostgreSQL's wording for a refused schema
// change: creating in a schema, or altering an object the role does not own.
// A bare 42501 also covers "permission denied for table", a missing DML
// grant that a migration credential does not fix.
var postgresSchemaDenied = regexp.MustCompile(`(?i)permission denied for schema \S+|must be owner of (table|schema|sequence|view|materialized view|index|type|function) \S+`)

// mapFailureMessage returns the user-facing copy for one of the four
// failure classes UX §2.4 enumerates. Anything else falls back to
// "Deploy failed: <err>" because post-build imaging and snapshot failures
// reach this same renderer.
//
// Error-explanations cluster (spec §6.4 amendment 1): when the
// caller already has a *api.Problem, the whycopy catalog lookup
// wins — the catalog carries the customer-facing hint/why/fix
// prose and is the single source of truth for explanation copy.
// The legacy 4-bucket switch stays as a fallback for when the
// caller only has the raw failure_class string (pre-cluster paths:
// legacy builds that never stamped the RFC 7807 code).
func mapFailureMessage(err string) string {
	switch err {
	case "user_error":
		return "Build failed — see log above for the failing command."
	case "oom":
		return "Build ran out of memory (2 GB limit). Try fewer/smaller dependencies, or upgrade for a larger build. Docs: " + deployFromSourceDocsURL
	case "timeout":
		return "Build exceeded 10 min. Docs: " + deployFromSourceDocsURL
	case "infra":
		return "Our build system hiccuped — we've been alerted and requeued your build automatically."
	}
	return "Deploy failed: " + err
}

// mapFailureProblem maps a deployment's *api.Problem to the
// user-facing copy via the whycopy catalog. When the catalog has
// no row for the code (codes the cluster did not catalog yet), it
// returns "" so the caller falls back to the legacy
// mapFailureMessage. This is the post-cluster entry point —
// detection sites (commits 7-13) emit typed *api.Problem and the
// CLI renderer calls mapFailureProblem to lift the hint/why/fix
// without re-classifying the failure.
//
// Production-us hunt #9 (H9-92): this returned only the hint, so a deploy
// whose app listened on the wrong port printed "your app isn't accepting
// traffic on the port we expect" with neither the cause nor the fix the
// catalog carries.
func mapFailureProblem(p *api.Problem) string {
	if p == nil || p.Code == "" {
		return ""
	}
	// The server explains this failure with what it saw (the variable the app
	// stopped on, the largest parts of an oversized layer); the catalog's
	// general copy only stands in when a row has none.
	if p.Why == "" && p.Fix == "" {
		_ = whycopy.Decorate(p, p.Code, nil)
	}
	if p.Hint == "" {
		if row, ok := whycopy.Lookup(p.Code); ok {
			p.Hint = row.Hint
		}
	}
	if p.Hint == "" {
		// Without a headline the cause is one.
		p.Hint, p.Why = strings.TrimSpace(p.Why), ""
	}
	if p.Hint == "" {
		return ""
	}
	notListeningWithinDeadline(p)
	var b strings.Builder
	b.WriteString(p.Hint)
	if why := strings.TrimSpace(p.Why); why != "" {
		b.WriteString("\n  why: " + why)
	}
	if fix := strings.TrimSpace(p.Fix); fix != "" {
		b.WriteString("\n  fix:")
		for _, line := range strings.Split(fix, "\n") {
			b.WriteString("\n    " + strings.TrimSpace(line))
		}
	}
	return b.String()
}

// cmdUsageDaily: GET /v1/usage/daily?day=YYYY-MM-DD. Per-(app, day)
// rollup (ADR-048 §5). Day is required by the server; we default
// to today UTC when omitted, matching the dashboard panel.
//
// Renders one row per app: <app_id> <day> <requests> <gb-hours>
// <egress GB>. The byte counters (tx_bytes, net_tx_bytes) follow
// ADR-046 — informational, not billed — and are rendered only when
// non-zero (matches cmdUsageList's trailing-column policy).
func cmdUsageDaily(args []string) int {
	fs := newFlagSet("usage-daily", flag.ContinueOnError)
	day := fs.String("day", "", "day (YYYY-MM-DD); default: today UTC")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *day == "" {
		*day = time.Now().UTC().Format("2006-01-02")
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var slugs map[string]string
	if !jsonOutput {
		slugs = appSlugsByID(client)
	}
	resp, err := client.UsageDaily(context.Background(), *day)
	if err != nil {
		return printErr("Could not fetch daily usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if len(resp.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No daily usage recorded for %s.\n", *day)
		return 0
	}
	// Unlabelled, unsorted rows hid that the third column is requests;
	// list the largest consumers first with a total, as `usage` does
	// (Hunt 12 H12-41).
	sort.SliceStable(resp.Items, func(i, j int) bool {
		a, b := resp.Items[i], resp.Items[j]
		if a.MBSeconds != b.MBSeconds {
			return a.MBSeconds > b.MBSeconds
		}
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.AppID < b.AppID
	})
	_, _ = fmt.Fprintf(osStdout, "%-36s %-10s %8s  %12s\n", "APP", "DAY", "REQUESTS", "MEMORY")
	var totalMBSeconds int64
	for _, u := range resp.Items {
		totalMBSeconds += u.MBSeconds
		gbh := api.GBHoursFromMBSeconds(u.MBSeconds)
		if u.TXBytes > 0 || u.NetTxBytes > 0 {
			_, _ = fmt.Fprintf(osStdout, "%-36s %s %8d  %7.3f GB-h  %s\n",
				appLabel(slugs, u.AppID), u.Day, u.Requests, gbh, usageTrafficCell(u.TXBytes, u.NetTxBytes))
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "%-36s %s %8d  %7.3f GB-h\n", appLabel(slugs, u.AppID), u.Day, u.Requests, gbh)
	}
	_, _ = fmt.Fprintf(osStdout, "Total: %.3f GB-hours across %d apps\n", api.GBHoursFromMBSeconds(totalMBSeconds), len(resp.Items))
	return 0
}

// cmdUsageStorage: GET /v1/usage/storage?day=YYYY-MM-DD. Per-(app,
// day) snapshot+layer byte rollup (ADR-049 §B.3). Informational
// only — not billed today. Renders one row per app: <app_id> <day>
// <snapshot MB> <layer MB> <total MB>.
func cmdUsageStorage(args []string) int {
	fs := newFlagSet("usage-storage", flag.ContinueOnError)
	day := fs.String("day", "", "day (YYYY-MM-DD); default: today UTC")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *day == "" {
		*day = time.Now().UTC().Format("2006-01-02")
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var slugs map[string]string
	if !jsonOutput {
		slugs = appSlugsByID(client)
	}
	resp, err := client.StorageUsage(context.Background(), *day)
	if err != nil {
		return printErr("Could not fetch storage usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if len(resp.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No storage rollup recorded for %s.\n", *day)
		return 0
	}
	for _, u := range resp.Items {
		_, _ = fmt.Fprintf(osStdout, "%-36s %s snapshot=%6d MB  layer=%6d MB  total=%6d MB\n",
			appLabel(slugs, u.AppID), u.Day,
			u.SnapshotBytes/(1024*1024),
			u.LayerBytes/(1024*1024),
			(u.SnapshotBytes+u.LayerBytes)/(1024*1024))
	}
	return 0
}

// renderSecretScanWarnings prints one two-line stderr block per finding
// emitted by pkg/secretscan, followed by a single summary line.
// Lives here (not in the scan package) because the message format is
// CLI-specific UX and the renderer needs access to the CLI's PrintWarn
// + osStderr. Findings are written to stderr specifically so a customer
// running `gregale deploy --json | jq .build_id` sees no warning noise
// on stdout — the JSON contract is preserved.
//
// Two-line shape per finding:
//
//	! Secret detected in .env.production:12 (STRIPE_SECRET_KEY → stripe_live, high)
//	  ↳ sk_liv…p7dc
//
// Then a single summary line if any findings fired:
//
//	! 1 secret line(s) skipped from the upload. Move to: gregale secrets set
//
// The summary is suppressed when no findings fired, so a clean deploy
// prints nothing from this function.

// renderApplyRescue writes the ADR-124 follow-up #1 post-apply
// rescue signal to w. Fires only when apply.GateRescuedByExclude is
// true; the wire invariant from cmd/apid/scan_service.go:864 is
// `gateRescuedByExclude := !preCanApply && canApply`, so the helper
// reaches the writer only when the post-exclude apply succeeded but
// the pre-exclude gate would have blocked. Reasons come from the
// wire verbatim; an empty reasons slice still renders the header so
// the operator sees the rescue signal even when the server omitted
// the per-reason detail. Extracted from cmdDeployTarball so unit
// tests can pin the wire shape without standing up the full deploy
// command (auth + scan + confirmation prompt + apply).
//
// Code-review fix #7: distinguish per-deploy --exclude from
// persisted carry-forward exclusions in the rendered copy. The
// wire carries both via apply.PersistedExclusions (the slugs
// the server folded in from the deployment_scope_exclusions
// table on this deploy); when the slice is non-empty, the rescue
// signal could equally have come from the operator's --exclude
// OR the persisted set, and the previous render always said "by
// --exclude" — misleading operators who didn't pass --exclude on
// this run. The new copy reads "by excluded workloads" when a
// persisted set carried forward, falling back to "by --exclude"
// for the per-deploy-only case.
func renderApplyRescue(w io.Writer, apply api.ApplyResponse) {
	if !apply.GateRescuedByExclude {
		return
	}
	source := "by --exclude"
	if len(apply.PersistedExclusions) > 0 {
		source = "by excluded workloads (some persisted via --persist-exclude)"
	}
	if len(apply.CanApplyReasons) == 0 {
		_, _ = fmt.Fprintf(w, "  Note: gate was rescued %s (pre-exclude would have blocked).\n", source)
		return
	}
	_, _ = fmt.Fprintf(w, "  Note: gate was rescued %s (pre-exclude would have blocked); reasons: %s\n",
		source, strings.Join(apply.CanApplyReasons, "; "))
}

func renderSecretScanWarnings(findings []secretscan.Finding, w io.Writer) {
	if len(findings) == 0 {
		return
	}
	for _, f := range findings {
		PrintWarn(w, "Secret detected in %s:%d (%s → %s, %s)",
			f.File, f.Line, f.Key, f.Provider, f.Severity)
		// The snippet line uses no glyph — it's a continuation of the
		// warning above, not a new event. Indented two spaces to read as
		// a sub-line in the terminal. Fprintf errors are intentionally
		// discarded (same convention as writeStatus — see output.go).
		_, _ = fmt.Fprintf(w, "  ↳ %s\n", f.Snippet)
	}
	PrintWarn(w, "%d secret line(s) skipped from the upload. Move to: gregale env set",
		len(findings))
}

// warnDeployStreamInterrupted reports a build-log stream that dropped before
// the deployment finished. production-us hunt #8: a 287 s Go image build sent
// no log lines for minutes, the stream was cut, and the CLI exited 3 ("stream
// closed; follow manually") although the deployment went live. The caller now
// falls through to the build/deployment status poll, so the exit code is the
// deployment's own outcome.
func warnDeployStreamInterrupted(quiet bool, err error) {
	if quiet {
		return
	}
	if errors.Is(err, errDeployStreamIdle) {
		// The idle watchdog closed it: say so, so a silent connection is
		// not mistaken for a server error.
		PrintWarn(osStderr, "build log stream interrupted (%v); following deployment status…", err)
		return
	}
	PrintWarn(osStderr, "build log stream interrupted; following deployment status…")
}

// cmdDomainsList lists the account's custom domains, or one app's with --app.
// It ignored every argument, so `domains list --app h14-py` listed the whole
// account, and printed nothing at all when there were none (Hunt 14 H14-50).
func cmdDomainsList(args []string) int {
	fs := newFlagSet("domains list", flag.ContinueOnError)
	appSlug := fs.String("app", "", "only this app's domains")
	selector := addSelectorFlag(fs)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale domain list [--app <slug>] [-l SELECTOR]", "domains")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	appID := ""
	if slug := strings.TrimSpace(*appSlug); slug != "" {
		app, err := client.GetApp(ctx, slug)
		if err != nil {
			return printErr("Could not find app", err)
		}
		appID = app.ID
	}
	var slugs map[string]string
	if !jsonOutput {
		slugs = appSlugsByID(client)
	}
	out, err := client.ListDomains(ctx)
	if err != nil {
		return printErr("Could not list domains", err)
	}
	if appID != "" {
		out = slices.DeleteFunc(out, func(d api.CustomDomainResponse) bool { return d.AppID != appID })
	}
	if *selector != "" {
		// A domain matches through its app (ADR-20261031100025).
		apps, err := selectedApps(ctx, client, *selector)
		if err != nil {
			return printErr("Could not list apps", err)
		}
		matched := make(map[string]bool, len(apps))
		for _, a := range apps {
			matched[a.ID] = true
		}
		out = slices.DeleteFunc(out, func(d api.CustomDomainResponse) bool { return !matched[d.AppID] })
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out))
	}
	if len(out) == 0 {
		scope := "this account"
		if appID != "" {
			scope = "app " + strings.TrimSpace(*appSlug)
		}
		// Prod hunt r40: `domain setup` needs a terminal, so a script or agent
		// following this hint was refused; name the scriptable verb there.
		verb := "setup"
		if !stdinIsTTY() || !stdoutIsTTY() {
			verb = "add"
		}
		_, _ = fmt.Fprintf(osStdout, "No custom domains for %s. Add one with `gregale domain %s <domain> --app <slug>`.\n", scope, verb)
		return 0
	}
	for _, d := range out {
		verified := statusPending
		if d.Verified {
			verified = statusVerified
		}
		marker := ""
		if d.Default {
			marker = " [default]"
		}
		if d.Environment != "" {
			marker += " [" + d.Environment + "]"
		}
		_, _ = fmt.Fprintf(osStdout, "%-40s %-12s %s%s\n", d.Domain, verified, appLabel(slugs, d.AppID), marker)
	}
	return 0
}

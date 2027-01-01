package main

// cli_tree.go — ADR-20261026145832.
//
// The new command tree: singular nouns, standard verbs, at most three words
// before the target. cliTreeAliases maps each path in that tree to the
// command that implements it today, and run() rewrites a new path before
// dispatch, capability gating and help. A path that names one of today's
// commands is never rewritten, so existing scripts, agents and CI keep their
// meaning. The one exception is `app`: the tree puts the verb first
// (`app scale api`), so a tree verb wins over an app slug spelled the same.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
)

// cliTreeNoun is one top-level noun of the new tree.
type cliTreeNoun struct {
	Name   string
	Short  string
	Family string
}

// cliTreeNouns lists the tree's nouns in help order. Shortcuts (deploy, logs,
// run, …) are today's top-level commands and need no entry.
var cliTreeNouns = []cliTreeNoun{
	{"release", "Inspect releases and control rollouts: canary, traffic, approvals", "Ship"},
	{"preview", "Manage pull-request preview environments", "Ship"},
	{"environment", "Manage project environments, promotions and rollbacks", "Ship"},
	{"project", "Inspect and recover repository projects", "Ship"},
	{"build", "Inspect builds, their provenance and SBOMs", "Ship"},
	{"github", "Connect GitHub and bind apps to repositories", "Ship"},
	{"registry", "Manage registry credentials, signing keys and published images", "Ship"},
	{"test", "Run scenario suites, lifecycle checks, load tests and chaos", "Ship"},
	{"app", "Inspect, change, scale and operate apps", "Run"},
	{"sandbox", "Run code in disposable sandboxes and inspect past runs", "Run"},
	{"invocation", "Run apps and functions, inspect calls and wait for results", "Run"},
	{"function", "Generate typed clients for calls between a project's functions", "Run"},
	{"env", "Set, list and sync an app's sealed variables", "Configure"},
	{"secret-group", "Share sealed values across projects and apps", "Configure"},
	{"domain", "Manage custom domains", "Configure"},
	{"edge", "Manage edge rules, rule lists, caching and CORS", "Configure"},
	{"api", "Manage your API: routes, OpenAPI spec, consumers and tenants", "Configure"},
	{"flag", "Roll out feature flags to selected customers", "Configure"},
	{"market", "Find, call and sell services on the marketplace", "Configure"},
	{"postgres", "Create, attach and restore managed PostgreSQL databases", "Data"},
	{"redis", "Create and bind Redis-compatible caches (Valkey)", "Data"},
	{"bucket", "Manage object storage buckets", "Data"},
	{"export", "Verify and compare saved JSON Lines exports offline", "Data"},
	{"pipeline", "Sync PostgreSQL sources into read-only mirrors", "Data"},
	{"data-api", "Generate an API from a PostgreSQL schema", "Data"},
	{"ai", "Configure the AI gateway", "Data"},
	{"realtime", "Manage realtime endpoints, channels and connections", "Data"},
	{"cron", "Schedule requests and commands", "Work"},
	{"email", "Send transactional email from your verified domains", "Work"},
	{"trigger", "Run apps from message brokers", "Work"},
	{"job", "Manage jobs that run to completion", "Work"},
	{"worker", "Inspect and scale background worker pools", "Work"},
	{"workflow", "Manage durable workflows", "Work"},
	{"operation", "Inspect your customers' operations and their deliveries", "Work"},
	{"event", "Publish and send events, manage subscriptions and replays", "Work"},
	{"webhook", "Register webhooks and deliver events to them", "Work"},
	{"queue", "Inspect and feed an app's queues", "Work"},
	{"dlq", "Inspect, replay or purge items that failed delivery", "Work"},
	{"metric", "Show app metrics, request breakdowns and the service map", "Observe"},
	{"debug", "Inspect requests, traces, issues, profiles and regressions", "Observe"},
	{"dashboard", "Save dashboards across apps", "Observe"},
	{"insight", "Count product events, funnels and retention, by flag variant", "Observe"},
	{"audit", "Search your account's audit log", "Observe"},
	{"alert", "Manage alert rules, channels, incidents, SLOs and checks", "Observe"},
	{"mcp", "Connect agents, host MCP servers, or call MCP tools", "Agents"},
	{"agent", "Put an agent on your site, configure hosted MCP and manage missions", "Agents"},
	{"account", "Manage your account, MFA and data exports", "Account"},
	{"org", "Manage orgs, members and invitations", "Account"},
	{"key", "Manage your account's API keys", "Account"},
	{"billing", "Manage plan, payment, usage, invoices and spend cap", "Account"},
	{"feature", "See Gregale features and join early access", "Account"},
	{"config", "Manage local CLI settings, profiles and presets", "Account"},
}

// cliTreeAlias maps a path in the new tree to today's command path. When the
// old path has verbs of its own, the new path is a noun and today's verbs
// follow it, with cliTreeVerbSynonyms filling in standard spellings.
type cliTreeAlias struct {
	New string
	Old string
}

var cliTreeAliases = []cliTreeAlias{
	// Ship.
	{"release list", "deployments"},
	{"release get", "deploys status"},
	{"release stages", "deploys show"},
	{"release summary", "deployment summary"},
	{"release attempt get", "deploy status"},
	{"release attempt cancel", "deploy abort"},
	{"release attempt retry", "deploy retry"},
	{"release logs", "deploys logs"},
	{"release wait", "deployment wait"},
	{"release verify", "deployment verify"},
	{"release status", "deployment status"},
	{"release cancel", "deploys cancel"},
	{"release retry", "deploys retry"},
	{"release resume", "deploy resume"},
	{"release recover", "deploy recover"},
	{"release diff", "deployment diff"},
	{"release notes", "deployment notes"},
	{"release report", "deployment report"},
	{"release visual", "deployment visual"},
	{"release visual-check", "deployment visual-check"},
	{"release notes-delivery", "deployment notes-delivery"},
	{"release migrations", "deployment migrations"},
	{"release timeline", "deployment timeline"},
	{"release diagnose", "deployment diagnose"},
	{"release repair", "deployment repair"},
	{"release fix submit", "deployment submit-fix"},
	{"release fix verify", "deployment verify-fix"},
	{"release event check", "deployment event-check"},
	{"release event-recovery", "deployment event-recovery"},
	{"release event-recovery list", "deployment event-recovery preview"},
	{"release resolve", "deployment resolve"},
	{"release hide", "deploys clear"},
	{"release prune", "deploys clear-obsolete"},
	{"release reorder", "deploys reorder"},
	{"release runtime", "deployment runtime"},
	{"release rollback", "rollback"},
	{"release alias", "deployments alias"},
	{"release contract run", "deploy contract"},
	{"release contract resolve", "deploy resolve-contract"},
	{"release canary", "canary"},
	{"release traffic", "traffic"},
	{"release automation", "release-automation"},
	{"release checks", "release-checks"},
	{"release open", "release-open"},
	{"release stop", "release-stop"},
	{"release rebuild", "release-rebuild"},
	{"release follow", "release-follow"},
	{"release approval", "approvals"},
	{"release approve", "approvals approve"},
	{"release reject", "approvals reject"},
	{"release freeze", "freeze"},
	{"release check", "verify"},
	{"release gate", "release-gates"},
	{"release schedule", "scheduled-releases"},
	{"release mirror", "mirror"},
	{"preview", "preview"},
	{"preview first run", "preview first"},
	{"preview build check", "preview check-build"},
	{"preview route compare", "preview compare-route"},
	{"preview browser require", "preview require-browser-check"},
	{"preview browser retry", "preview retry-browser-check"},
	{"preview fix submit", "preview submit-fix"},
	{"preview fix track", "preview track-fix"},
	{"preview fix verify", "preview verify-fix"},
	{"environment migration recover", "projects environments recover-migration"},
	{"environment", "projects environments"},
	// #6612 added `projects preview-secrets`; the tree takes no hyphenated
	// words, so its verbs sit under `project preview secret`.
	{"project preview secret", "projects preview-secrets"},
	{"project", "projects"},
	{"build", "build"},
	{"github", "github"},
	{"github connect", "connect github"},
	{"github link", "github bind"},
	{"registry", "registry"},
	{"registry key", "trusted-publishers"},
	{"registry deploy", "registry published"},
	{"test", "test"},
	{"test chaos", "chaos inject"},

	// Run. `app` verbs that live in today's `app <slug> <verb>` form are
	// handled by rewriteAppPath.
	{"app list", "apps"},
	{"app delete", "apps rm"},
	{"app restore", "apps restore"},
	{"app purge", "apps purge"},
	{"app move", "apps move"},
	{"app instances", "ps"},
	{"app park", "park"},
	{"app wake", "wake"},
	{"app wake-ahead", "wake-ahead"},
	{"app wake-timeline", "wake-timeline"},
	{"app binding", "bindings"},
	// ADR-20261228093500: the named volumes an app reads.
	{"app volume", "app-volumes"},
	{"app deploy-token", "deploy-tokens"},
	{"app streaming-cap", "apps streaming-cap"},
	// Gregale Run preview commands (#7747) under tree names.
	{"sandbox customer budget", "run controls customer"},
	{"sandbox task budget", "run controls task"},
	{"sandbox binding controls", "run controls binding"},
	{"sandbox delivery sign", "run deliveries download-url"},
	{"sandbox environment publish", "run environments build"},
	{"sandbox task call", "run tasks invoke"},
	{"sandbox workflow retry", "runs workflow rerun"},
	{"sandbox run", "run"},
	{"sandbox template publish", "sandbox-templates build"},
	{"sandbox template", "sandbox-templates"},
	// ADR-20261122132055: sessions sit under `sandbox session`, since
	// `sandbox` alone is the agent runs group (owner's call).
	{"sandbox session repo import", "sandbox-sessions checkout"},
	// ADR-20261210094342: a running session's network policy.
	{"sandbox session network update", "sandbox-sessions network"},
	// ADR-20261228185458: what a session connected to, and rules from it.
	{"sandbox session network suggest", "sandbox-sessions network-suggestion"},
	{"sandbox session traffic list", "sandbox-sessions traffic"},
	// #8981's session stacks and workspace baselines: tree names for verbs
	// outside the rules. The old spellings keep working.
	{"sandbox session stack start", "sandbox-sessions stack up"},
	{"sandbox session stack stop", "sandbox-sessions stack down"},
	{"sandbox session workspace capture", "sandbox-sessions workspace baseline"},
	// ADR-20261223210000: a private port's preview token.
	{"sandbox session token create", "sandbox-sessions preview-token"},
	{"sandbox session", "sandbox-sessions"},
	// ADR-20261209094558: checkpoints and named volumes.
	{"sandbox checkpoint", "sandbox-checkpoints"},
	{"sandbox volume version list", "sandbox-volumes versions"},
	// ADR-20261228053000: a volume's files without a session.
	{"sandbox volume file list", "sandbox-volumes files"},
	{"sandbox volume file download", "sandbox-volumes download"},
	{"sandbox volume file upload", "sandbox-volumes upload"},
	{"sandbox volume file delete", "sandbox-volumes delete-file"},
	{"sandbox volume file move", "sandbox-volumes move-file"},
	{"sandbox volume directory create", "sandbox-volumes mkdir"},
	{"sandbox volume", "sandbox-volumes"},
	// ADR-20261218142233: sandbox tools. Tree names for verbs outside the
	// rules; the old spellings keep working.
	{"sandbox tool grantee list", "sandbox-tools grants"},
	{"sandbox tool granted list", "sandbox-tools granted"},
	{"sandbox tool price set", "sandbox-tools price"},
	{"sandbox tool statement export", "sandbox-tools invoice"},
	{"sandbox tool spend-cap set", "sandbox-tools spend-cap-set"},
	{"sandbox tool spend-cap delete", "sandbox-tools spend-cap-delete"},
	{"sandbox tool billing-policy get", "sandbox-tools billing-policy"},
	{"sandbox tool billing-policy set", "sandbox-tools billing-policy-set"},
	{"sandbox tool billing-policy delete", "sandbox-tools billing-policy-delete"},
	{"sandbox tool", "sandbox-tools"},
	{"sandbox job artifact get", "sandbox-jobs artifact"},
	{"sandbox job debug open", "sandbox-jobs debug"},
	{"sandbox job patch export", "sandbox-jobs patch"},
	{"sandbox job retry", "sandbox-jobs rerun"},
	{"sandbox job", "sandbox-jobs"},
	// ADR-20261206194509: logins in and out as Playwright storageState.
	{"sandbox browser state import", "sandbox-browser load-state"},
	{"sandbox browser state export", "sandbox-browser save-state"},
	{"sandbox browser pdf generate", "sandbox-browser pdf"},
	{"sandbox browser screenshot capture", "sandbox-browser screenshot"},
	{"sandbox browser data extract", "sandbox-browser extract"},
	// ADR-20261211201414 §7: any page action.
	{"sandbox browser action run", "sandbox-browser act"},
	{"sandbox browser watch", "sandbox-browser live"},
	{"sandbox browser captcha", "sandbox-browser captcha-channels"},
	// ADR-20261214102716 §6: a session's request rules.
	{"sandbox browser rule", "sandbox-browser rules"},
	// ADR-20261226090000: a recipe is made from a succeeded run.
	{"sandbox browser recipes create", "sandbox-browser recipes save"},
	{"sandbox browser", "sandbox-browser"},
	{"sandbox desktop", "sandbox-desktop"},
	// ADR-20261211105334: the account's default web-mode egress policy.
	{"sandbox egress policy", "sandbox-egress-policy"},
	// ADR-20261230143000: named network policies for web sessions.
	{"sandbox network policy", "sandbox-network-policy"},
	// ADR-20261226073706: connectors to the account's own network.
	{"sandbox connector", "sandbox-connector"},
	// ADR-20261224140700 §2: the account's IP allowlist of sandbox ports.
	{"sandbox preview domain", "sandbox-preview-domains"},
	{"sandbox preview policy", "sandbox-preview-policy"},
	// ADR-20261226103000: OpenTelemetry destinations for sandbox metrics and events.
	{"sandbox telemetry", "sandbox-telemetry"},
	// ADR-20261220090000 §2: the addresses static egress sessions leave from.
	{"sandbox egress address", "sandbox-egress-addresses"},
	// ADR-20261027090013 §12 amendment 2026-12-17: the beta SDK package files.
	{"sandbox sdk", "sandbox-sdk"},
	// ADR-20261218140941 amendment 4: work in a sandbox from a local directory.
	{"sandbox dev", "sandbox-dev"},
	// ADR-20261227143703: go on with a local Claude Code task in a sandbox.
	{"sandbox handoff", "sandbox-handoff"},
	{"sandbox", "runs"},
	{"invocation run", "invoke"},
	{"invocation watch", "tail"},
	{"invocation", "invocations"},
	{"function", "functions"},

	// Configure.
	{"env set", "secrets set"},
	{"env unset", "secrets unset"},
	{"env list", "secrets list"},
	{"env rotate", "secrets rotate"},
	{"env version purge", "secrets purge-history"},
	{"env audit", "secrets audit"},
	{"env check", "secrets check"},
	{"env ref", "secrets refs"},
	{"env requirement", "secrets requirements"},
	// Today's env verbs that sync variables; `env create` and
	// `env clone-status` clone project environments and are not listed here.
	{"env pull", "env pull"},
	{"env push", "env push"},
	{"env import", "env import"},
	{"env diff", "env diff"},
	{"env history", "env history"},
	{"env rollback", "env rollback"},
	{"env exec", "env exec"},
	{"environment env list", "projects environments env list"},
	{"environment env set", "projects environments env set"},
	{"environment env push", "projects environments env push"},
	{"environment env unset", "projects environments env unset"},
	{"environment env history", "projects environments env history"},
	{"environment env version purge", "projects environments env purge-history"},
	{"domain default set", "domains set-default"},
	{"domain", "domains"},
	{"edge rule", "edge-rules"},
	{"edge rule-list", "edge-rule-lists"},
	{"edge cache", "cache"},
	{"edge cors", "cors"},
	{"api route", "routes"},
	{"api spec", "openapi"},
	{"api consumer", "consumers"},
	{"api tenant", "platform-tenants"},
	// ADR 20261114150000: tree names for the short flag commands.
	{"flag init", "flags init"},
	{"flag enable", "flags on"},
	{"flag disable", "flags off"},
	{"flag rollout set", "flags percent"},
	{"flag rule create", "flags rule-add"},
	{"flag rule delete", "flags rule-rm"},
	{"flag kill set", "flags kill"},
	{"flag kill unset", "flags unkill"},
	// ADR-20261124212701: edge routing.
	{"flag edge set", "flags edge-set"},
	{"flag edge delete", "flags edge-rm"},
	{"flag edge list", "flags edge-list"},
	{"flag stale list", "flags stale"},
	// ADR-20261125085913: flag notifications.
	{"flag notify get", "flags notifications get"},
	{"flag notify set", "flags notifications set"},
	{"flag notify clear", "flags notifications clear"},
	{"flag experiment list", "flags experiments list"},
	{"flag experiment create", "flags experiments create"},
	{"flag experiment get", "flags experiments get"},
	{"flag experiment start", "flags experiments start"},
	{"flag experiment stop", "flags experiments stop"},
	{"flag experiment promote", "flags experiments ship"},
	{"flag experiment delete", "flags experiments delete"},
	{"flag experiment result get", "flags experiments results"},
	{"flag experiment layer list", "flags experiments layers list"},
	{"flag experiment layer create", "flags experiments layers create"},
	{"flag experiment layer delete", "flags experiments layers delete"},
	{"flag experiment holdout get", "flags experiments holdout get"},
	{"flag experiment holdout set", "flags experiments holdout set"},
	{"flag experiment holdout report", "flags experiments holdout report"},
	{"flag", "flags"},
	// ADR 20261117084505: product analytics; `analytics` is request analytics.
	{"insight event list", "insights events"},
	{"insight funnel get", "insights funnel"},
	{"insight retention get", "insights retention"},
	{"insight request list", "insights requests"},
	{"insight cohort list", "insights cohorts list"},
	{"insight cohort create", "insights cohorts create"},
	{"insight cohort get", "insights cohorts get"},
	{"insight cohort update", "insights cohorts update"},
	{"insight cohort delete", "insights cohorts delete"},
	{"insight cohort refresh", "insights cohorts refresh"},
	{"insight saved list", "insights saved list"},
	{"insight saved create", "insights saved save"},
	{"insight saved get", "insights saved get"},
	{"insight saved run", "insights saved run"},
	{"insight saved compare", "insights saved compare"},
	{"insight saved delete", "insights saved delete"},
	{"insight key list", "insights keys list"},
	{"insight key create", "insights keys create"},
	{"insight key delete", "insights keys delete"},
	{"insight setting get", "insights settings get"},
	{"insight setting set", "insights settings set"},
	{"insight destination list", "insights destinations list"},
	{"insight destination create", "insights destinations create"},
	{"insight destination delete", "insights destinations delete"},
	{"insight", "insights"},

	// Data.
	{"postgres", "postgres"},
	{"redis", "redis"},
	{"email", "email"},
	{"bucket multipart get", "bucket uploads status"},
	{"bucket multipart cancel", "bucket uploads abort"},
	{"bucket multipart", "bucket uploads"},
	{"bucket version delete", "bucket version-delete"},
	{"bucket version", "bucket versions"},
	{"bucket deletion create", "bucket deletions start"},
	{"bucket deletion get", "bucket deletions status"},
	{"bucket deletion", "bucket deletions"},
	{"bucket encryption set", "bucket encryption"},
	{"bucket object-lock set", "bucket object-lock"},
	{"bucket inventory get", "bucket reconcile status"},
	{"bucket inventory", "bucket reconcile"},
	{"bucket sync check", "bucket sync preflight"},
	{"bucket sync recovery review", "bucket sync review-candidates"},
	{"bucket sync recovery apply", "bucket sync apply-review"},
	{"bucket sync recovery rollback", "bucket sync rollback-review"},
	{"bucket sync recovery status", "bucket sync recovery-status"},
	{"bucket sync recovery prune", "bucket sync recovery-cleanup"},
	{"bucket backup drill run", "bucket backup restore-drill"},
	{"bucket backup recovery apply", "bucket backup restore-to-bucket-apply"},
	{"bucket backup recovery plan", "bucket backup restore-to-bucket-plan"},
	{"bucket backup retention apply", "bucket backup retention-apply"},
	{"bucket backup retention plan", "bucket backup retention-plan"},
	{"bucket backup retention review", "bucket backup retention-preview"},
	{"bucket backup guard clear", "bucket backup retention-unlock"},
	{"bucket", "bucket"},
	{"pipeline connection explain", "pipeline connection guide"},
	{"pipeline index review", "pipeline indexes"},
	{"pipeline access review", "pipeline access"},
	{"pipeline evolution review", "pipeline evolve"},
	{"pipeline work update", "pipeline operations"},
	{"export", "export"},
	{"pipeline", "pipeline"},
	{"data-api", "data-api"},
	{"secret-group version purge", "secret-group purge-history"},
	{"secret-group", "secret-group"},
	{"ai", "ai"},
	{"realtime", "realtime"},

	// Work.
	{"cron", "crons"},
	{"trigger", "triggers"},
	// Exclusive keyed work is --lock on job runs, crons and triggers; its
	// policies live under job until a broader home is needed.
	{"job lock-policy list", "operations policy list"},
	{"job lock-policy set", "operations policy upsert"},
	{"job lock-policy delete", "operations policy retire"},
	{"job artifact download", "jobs artifact-download"},
	{"job", "jobs"},
	{"worker", "workers"},
	{"workflow", "workflows"},
	{"operation delivery get", "customer-operations delivery"},
	{"operation delivery attempts", "customer-operations delivery-attempts"},
	{"operation delivery retry", "customer-operations retry-delivery"},
	{"operation attention list", "customer-operations attention"},
	{"operation attention summary", "customer-operations attention-summary"},
	{"operation outcome summary", "customer-operations outcome-summary"},
	{"operation binding generate", "customer-operations bindings"},
	{"operation", "customer-operations"},
	{"workflow stored recovery health", "stored-workflows recovery-health"},
	{"workflow stored recovery suppress", "stored-workflows recovery-suppress"},
	{"workflow stored recovery create", "stored-workflows recovery-start"},
	{"workflow stored recovery cancel", "stored-workflows recovery-cancel"},
	{"workflow stored recovery run", "stored-workflows recovery-plan"},
	{"workflow stored failure list", "stored-workflows failures"},
	{"workflow stored failure policy", "stored-workflows failure-policy"},
	{"workflow stored failure resume", "stored-workflows failure-resume"},
	{"workflow stored policy publish", "stored-workflows publish-policy"},
	{"workflow stored", "stored-workflows"},
	{"event send", "send"},
	{"event subscription list", "events subscriptions"},
	{"event subscription get", "events subscription-status"},
	{"event subscription pause", "events subscription-pause"},
	{"event subscription resume", "events subscription-resume"},
	{"event subscription health", "events subscription-health"},
	{"event subscription-version get", "events subscription-versions-status"},
	{"event subscription-version set", "events subscription-versions-set"},
	{"event subscription-version reset", "events subscription-versions-reset"},
	{"event subscription-retry get", "events subscription-retry-status"},
	{"event subscription-retry set", "events subscription-retry-set"},
	{"event subscription-retry reset", "events subscription-retry-reset"},
	{"event subscription-circuit get", "events subscription-circuit-status"},
	{"event subscription-circuit set", "events subscription-circuit-set"},
	{"event subscription-circuit disable", "events subscription-circuit-disable"},
	{"event subscription-circuit reset", "events subscription-circuit-reset"},
	{"event subscription-capacity set", "events subscription-capacity"},
	{"event subscription-capacity list", "events subscription-capacity-commands"},
	{"event subscription-capacity get", "events subscription-capacity-command"},
	{"event backfill create", "events backfill"},
	{"event backfill get", "events backfill-status"},
	{"event backfill items", "events backfill-items"},
	{"event backfill retry", "events backfill-retry"},
	{"event backfill cancel", "events backfill-cancel"},
	{"event recovery list", "events recovery-list"},
	{"event recovery get", "events recovery-status"},
	{"event recovery create", "events recovery-create"},
	{"event recovery health", "events recovery-health"},
	{"event recovery history", "events recovery-history"},
	{"event recovery items", "events recovery-items"},
	{"event recovery pause", "events recovery-pause"},
	{"event recovery resume", "events recovery-resume"},
	{"event recovery update", "events recovery-rate"},
	{"event recovery cancel", "events recovery-cancel"},
	{"event delivery retry", "events delivery-retry"},
	{"event", "events"},
	{"webhook secret rotate", "webhooks rotate-secret"},
	{"webhook deliver", "deliver"},
	{"webhook", "webhooks"},
	{"queue watch", "queue tail"},
	{"queue", "queue"},
	{"dlq", "dlq"},

	// Observe.
	{"metric requests", "analytics"},
	{"metric resources", "route-resources"},
	{"metric", "metrics"},
	{"debug trace", "trace"},
	{"debug issue", "issues"},
	{"debug explain", "debug rollout"},
	{"debug incident advance", "debug continue"},
	{"debug incident note create", "debug incidents note"},
	{"debug", "debug"},
	{"dashboard", "dashboards"},
	{"market", "market"},
	{"open dashboard", "dashboard"},
	{"audit", "audit-events"},
	{"logs drain", "log-drains"},
	// MCP readiness alerting folds into the alert family on the CLI; its
	// backend stays separate (ADR-20261026145832).
	{"alert maintenance list", "mcp readiness maintenance list"},
	{"alert maintenance create", "mcp readiness maintenance create"},
	{"alert maintenance cancel", "mcp readiness maintenance cancel"},
	{"alert pagerduty get", "mcp readiness pagerduty get"},
	{"alert pagerduty set", "mcp readiness pagerduty set"},
	{"alert pagerduty disable", "mcp readiness pagerduty disable"},
	{"alert secret rotate", "alerts rotate-secret"},
	{"alert channel", "channels"},
	{"alert incident", "incidents"},
	{"alert slo", "slos"},
	{"alert check", "synthetics"},
	{"alert", "alerts"},

	// Agents. Hosting verbs and client verbs sit directly under `mcp` today.
	{"mcp serve", "mcp serve"},
	{"mcp connect", "mcp connect"},
	{"mcp connection", "mcp connections"},
	{"mcp server invocation run", "mcp invocation-run"},
	{"mcp server uptime get", "mcp uptime"},
	{"mcp server", "mcp"},
	{"mcp client tools", "mcp tools"},
	{"mcp client call", "mcp call"},
	{"mcp client complete", "mcp complete"},
	{"mcp client prompts", "mcp prompts"},
	{"mcp client render", "mcp prompt-get"},
	{"mcp client resources", "mcp resources"},
	{"mcp client read", "mcp resource-read"},
	{"mcp client watch", "mcp resource-watch"},
	{"mcp client status", "mcp task-get"},
	{"mcp client inbox", "mcp task-inbox"},
	{"mcp client group status", "mcp task-group-status"},
	{"mcp client group stop", "mcp task-group-stop"},
	{"mcp client group watch", "mcp task-group-watch"},
	{"mcp client group ack", "mcp task-group-ack"},
	{"mcp client group submit", "mcp task-group-submit"},
	{"mcp client group review", "mcp task-group-review"},
	{"mcp client group respond", "mcp task-group-respond"},
	{"mcp client wait", "mcp task-wait"},
	{"mcp client respond", "mcp task-respond"},
	{"mcp client cancel", "mcp task-cancel"},
	{"agent create", "web-agents create"}, // ADR-20261223163000
	{"agent update", "web-agents update"},
	{"agent knowledge", "web-agents knowledge"},
	{"agent connect", "web-agents connect"},
	{"agent questions", "web-agents questions"},
	{"agent settings", "web-agents settings"},
	{"agent checks", "web-agents tests"},
	// Hosted agent approvals and questions (ADR-20261027090016 and ADR-20261214104700).
	// ADR-20261218233807: agent context packages.
	// Package commands sit under `agent package`, so every path keeps to
	// four words; `agent context package …` still works.
	{"agent package proposals reject", "agent-contexts package proposals discard"},
	{"agent package proposals create", "agent-contexts package propose"},
	{"agent package proposals submit", "agent-contexts package proposals open-pr"},
	{"agent package checks disable", "agent-contexts package git checks off"},
	{"agent package checks", "agent-contexts package git checks"},
	{"agent package", "agent-contexts package"},
	{"agent context version list", "agent-contexts versions"},
	{"agent context outcome set", "agent-contexts runs outcome"},
	{"agent context refresh", "agent-contexts build"},
	{"agent context build list", "agent-contexts builds"},
	{"agent context binding list", "agent-contexts bindings"},
	{"agent context needs respond", "agent-contexts needs answer"},
	{"agent context", "agent-contexts"},
	{"agent run start", "agents runs start"},
	{"agent run list", "agents runs list"},
	{"agent run get", "agents runs get"},
	{"agent run compare", "agents runs compare"}, // ADR-20261224162000
	{"agent run choose", "agents runs choose"},
	{"agent run trace", "agents runs trace"}, // ADR-20261222121500
	{"agent run approval list", "agents runs approvals"},
	{"agent run approve", "agents runs approve"},
	{"agent run deny", "agents runs deny"},
	{"agent run steps", "agents runs steps"}, // ADR-20261224211500
	{"agent run rewind", "agents runs rewind"},
	{"agent input list", "agents inputs list"},
	{"agent input respond", "agents inputs respond"},
	{"agent mission list", "agents missions list"}, // ADR-20261218143724
	{"agent mission get", "agents missions get"},
	{"agent mission events", "agents missions events"},
	{"agent mission read", "agents missions read"},
	{"agent mission cancel", "agents missions cancel"},
	{"agent mission budget", "agents missions budget"},
	{"agent mission start", "agents missions start"},
	{"agent mission finish", "agents missions finish"},
	{"agent mission participants", "agents missions participants"},
	{"agent mission join", "agents missions join"},
	{"agent mission invite", "agents missions invite"},
	{"agent mission worker create", "agents missions worker create"},
	{"agent mission revoke", "agents missions revoke"},
	{"agent mission feed", "agents missions feed"},
	{"agent mission watch", "agents missions watch"},
	{"agent mission task create", "agents missions task create"},
	{"agent mission task list", "agents missions task list"},
	{"agent mission task get", "agents missions task get"},
	{"agent mission task claim", "agents missions task claim"},
	{"agent mission task renew", "agents missions task renew"},
	{"agent mission task comment", "agents missions task comment"},
	{"agent mission task block", "agents missions task block"},
	{"agent mission task answer", "agents missions task answer"},
	{"agent mission task complete", "agents missions task complete"},
	{"agent mission task fail", "agents missions task fail"},
	{"agent mission task release", "agents missions task release"},
	{"agent mission task reopen", "agents missions task reopen"},
	{"agent mission task cancel", "agents missions task cancel"},
	{"agent mission task accept", "agents missions task accept"},
	{"agent mission task attach", "agents missions task attach"},
	{"agent mission task download", "agents missions task download"},
	{"agent mission task detach", "agents missions task detach"},
	{"agent mission task redact", "agents missions task redact"},
	{"agent mission task run", "agents missions task run"},
	{"agent conversation start", "agents conversations start"}, // ADR-20261224213000
	{"agent conversation list", "agents conversations list"},
	{"agent conversation get", "agents conversations get"},
	{"agent conversation message list", "agents conversations messages"},
	{"agent conversation send", "agents conversations send"},
	{"agent conversation file get", "agents conversations file-get"},
	{"agent conversation budget", "agents conversations budget"},
	{"agent conversation watch", "agents conversations watch"},
	{"agent conversation stop", "agents conversations stop"},
	{"agent conversation delete", "agents conversations delete"},
	{"agent conversation token create", "agents conversations token-create"},
	{"agent conversation token revoke", "agents conversations token-revoke"},
	{"agent directory list", "agents directory list"},
	{"agent directory get", "agents directory get"},
	{"agent listing create", "agents listings create"},
	{"agent listing list", "agents listings list"},
	{"agent listing revoke", "agents listings revoke"},
	{"agent listing pending", "agents listings pending"},
	{"agent listing accept", "agents listings accept"},
	{"agent listing reject", "agents listings reject"},
	{"agent offer list", "agents offers list"}, // ADR-20261222164500
	{"agent offer get", "agents offers get"},
	{"agent offer set", "agents offers set"},
	{"agent offer delete", "agents offers delete"},
	{"agent offer plan list", "agents offers plans"},
	{"agent offer plan set", "agents offers plan-set"},
	{"agent offer plan delete", "agents offers plan-delete"},
	{"agent offer limits get", "agents offers limits"},
	{"agent offer limits set", "agents offers limits-set"},
	{"agent offer link create", "agents offers link-create"},
	{"agent offer link revoke", "agents offers link-revoke"},
	{"agent offer charge list", "agents offers charges"},
	{"agent offer charge waive", "agents offers charge-waive"},
	{"agent offer dispute list", "agents offers disputes"}, // ADR-20261230092924
	{"agent offer dispute accept", "agents offers dispute-accept"},
	{"agent offer dispute reject", "agents offers dispute-reject"},
	{"agent offer key list", "agents offers keys"},
	{"agent offer key delete", "agents offers key-delete"},
	{"agent offer page get", "agents offers page"},
	{"agent offer page set", "agents offers page-set"},
	{"agent offer widget get", "agents offers widget"}, // ADR-20261231165000
	{"agent offer widget set", "agents offers widget-set"},
	{"agent offer widget delete", "agents offers widget-delete"},
	{"agent offer rating list", "agents offers ratings"}, // ADR-20261228160000
	{"agent offer signup list", "agents offers signups"}, // ADR-20261227203000
	{"agent offer signup approve", "agents offers signup-approve"},
	{"agent offer signup hold", "agents offers signup-hold"},
	{"agent offer schedule list", "agents offers schedules"},
	{"agent offer schedule delete", "agents offers schedule-delete"},
	{"agent purchase list", "agents purchases list"}, // ADR-20261231203032
	{"agent purchase get", "agents purchases get"},
	{"agent purchase wallet list", "agents purchases wallets"},
	{"agent purchase wallet create", "agents purchases wallet-create"},
	{"agent purchase wallet pause", "agents purchases wallet-pause"},
	{"agent purchase wallet resume", "agents purchases wallet-resume"},
	{"agent purchase wallet delete", "agents purchases wallet-delete"},
	{"agent purchase policy list", "agents purchases policies"},
	{"agent purchase policy set", "agents purchases policy-set"},
	{"agent purchase policy clear", "agents purchases policy-clear"},
	{"agent allowance create", "agents allowances create"},
	{"agent allowance list", "agents allowances list"},
	{"agent allowance update", "agents allowances update"},
	{"agent allowance revoke", "agents allowances revoke"},
	{"agent remote create", "agents remotes create"},
	{"agent remote list", "agents remotes list"},
	{"agent remote update", "agents remotes update"},
	{"agent remote revoke", "agents remotes revoke"},
	{"agent approval list", "agents approvals list"},
	{"agent approval approve", "agents approvals approve"},
	{"agent approval deny", "agents approvals deny"},
	{"agent mcp generate", "agents mcp-generate"},
	{"agent validate", "agents validate"},
	{"agent dev", "agents dev"},
	{"agent test", "agents test"},
	{"agent tests", "agents tests"},
	{"agent replay", "agents replay"},
	{"agent capture", "agents capture"},
	{"agent stats", "agents stats"},
	{"agent score list", "agents score list"},
	{"agent score set", "agents score set"},
	{"agent score delete", "agents score delete"},
	{"agent telemetry list", "agents telemetry list"},
	{"agent telemetry create", "agents telemetry create"},
	{"agent telemetry update", "agents telemetry update"},
	{"agent telemetry delete", "agents telemetry delete"},
	{"agent trace list", "agents trace list"},
	{"agent trace get", "agents trace get"},
	{"agent trace delete", "agents trace delete"},
	{"agent trace stats", "agents trace stats"},
	{"agent trace settings", "agents trace settings"},
	{"agent export", "agents export"},
	{"agent scoring get", "agents scoring get"}, // ADR-20261222121500 amendment 8
	{"agent rollout get", "agents rollout get"},
	{"agent rollout promote", "agents rollout promote"},
	{"agent rollout rollback", "agents rollout rollback"},
	{"agent pull", "agents pull"},
	{"agent team list", "agents team list"}, // ADR-20261229103500
	{"agent team run", "agents team run"},
	{"agent adopt", "agents adopt"},
	{"agent failure list", "agents failures"}, // ADR-20261224201600
	{"agent failure explain", "agents failures-explain"},
	{"agent failure explanation list", "agents failures-explanations"},
	{"agent failure fix create", "agents failures-fix"}, // ADR-20261227160000
	{"agent failure fix list", "agents failures-fixes"},
	{"agent failure fix apply", "agents failures-fix-apply"},
	{"agent memory list", "agents memories list"}, // ADR-20261224201500
	{"agent memory accept", "agents memories accept"},
	{"agent memory update", "agents memories update"},
	{"agent memory delete", "agents memories delete"},
	{"agent memory clear", "agents memories clear"},
	{"agent rule check", "agents rules-check"}, // ADR-20261228090000
	// What a seller's customers connected (ADR-20261027090017).
	{"agent oauth client list", "agents oauth-clients list"},
	{"agent oauth client create", "agents oauth-clients create"},
	{"agent oauth client delete", "agents oauth-clients delete"},
	{"agent connection list", "agents connections list"},
	{"agent connection get", "agents connections get"},
	{"agent connection start", "agents connections start"},
	{"agent connection revoke", "agents connections revoke"},

	// Account.
	{"account mfa", "mfa"},
	{"account claim create", "claim"}, // claimable deploys (ADR-20261124080000)
	{"account", "account"},
	{"org agent policy", "orgs agent-policy"},
	{"org support", "orgs support-access"},
	{"org invitation accept", "invitations accept"},
	{"org invitation peek", "invitations peek"},
	{"org invitation", "orgs invitations"},
	{"org key", "orgs keys"},
	{"org", "orgs"},
	{"key", "keys"},
	{"billing plan", "plan"},
	{"billing usage", "usage"},
	{"billing invoices", "invoices"},
	{"billing spend-cap", "overage-cap"},
	{"billing", "billing"},
	{"feature list", "capabilities"},
	{"feature join", "previews join"},
	{"feature leave", "previews leave"},
	{"config profile", "profile"},
	{"config preset", "context presets"},
	{"config upload-cache", "upload-cache"},
	{"config", "config"},

	// Verb renames decided 2026-10-28: a hyphenated verb chain becomes a
	// subnoun and a standard verb (rule 6).
	{"account billing-run schedule delete", "account billing-run schedule-delete"},
	{"account billing-run schedule set", "account billing-run schedule-set"},
	{"api consumer billing-policy get", "consumers billing-policy"},
	{"api consumer billing-policy delete", "consumers billing-policy-delete"},
	{"api consumer billing-policy set", "consumers billing-policy-set"},
	{"api consumer credit grant", "consumers credit-grant"},
	{"api consumer credit void", "consumers credit-void"},
	{"api consumer key create", "consumers key-create"},
	{"api consumer key revoke", "consumers key-revoke"},
	{"api consumer overdue-hold list", "consumers overdue-holds"},
	{"api consumer plan create", "consumers plan-create"},
	{"api consumer plan update", "consumers plan-update"},
	{"api consumer plan list", "consumers plans"},
	{"api consumer rate-card create", "consumers rate-card-create"},
	{"api consumer rate-card list", "consumers rate-cards"},
	{"api consumer plan set", "consumers set-plan"},
	{"api consumer identity list", "consumers identities"},
	{"api consumer identity delete", "consumers identity-delete"},
	{"api consumer signup get", "consumers signup"},
	{"api consumer signup delete", "consumers signup-delete"},
	{"api consumer signup set", "consumers signup-set"},
	{"api consumer spend-cap delete", "consumers spend-cap-delete"},
	{"api consumer spend-cap set", "consumers spend-cap-set"},
	{"api consumer statement draft", "consumers statement-draft"},
	{"api consumer statement export", "consumers statement-export"},
	{"api consumer statement finalize", "consumers statement-finalize"},
	{"api consumer statement handoff", "consumers statement-handoff"},
	{"api consumer statement get", "consumers statement-show"},
	{"api consumer trial get", "consumers trial"},
	{"api consumer trial end", "consumers trial-end"},
	{"api consumer trial set", "consumers trial-set"},
	{"api tenant billing-policy get", "platform-tenants billing-policy"},
	{"api tenant billing-policy delete", "platform-tenants billing-policy-delete"},
	{"api tenant billing-policy set", "platform-tenants billing-policy-set"},
	{"api tenant credentials apply", "platform-tenants credentials-apply"},
	{"api tenant credentials list", "platform-tenants credentials-list"},
	{"api tenant credit grant", "platform-tenants credit-grant"},
	{"api tenant credit void", "platform-tenants credit-void"},
	{"api tenant consumer link", "platform-tenants link-consumer"},
	{"api tenant surface link", "platform-tenants link-surface"},
	{"api tenant feature list", "platform-tenants features"},
	{"api tenant feature create", "platform-tenants feature-create"},
	{"api tenant feature rename", "platform-tenants feature-rename"},
	{"api tenant feature delete", "platform-tenants feature-delete"},
	{"api tenant feature get", "platform-tenants feature-show"},
	{"api tenant feature grant", "platform-tenants feature-grant"},
	{"api tenant feature revoke", "platform-tenants feature-revoke"},
	{"api tenant route list", "platform-tenants feature-routes"},
	{"api tenant route create", "platform-tenants feature-route-create"},
	{"api tenant route delete", "platform-tenants feature-route-delete"},
	{"api tenant overdue-hold list", "platform-tenants overdue-holds"},
	{"api tenant plan create", "platform-tenants plan-create"},
	{"api tenant plan update", "platform-tenants plan-update"},
	{"api tenant plan list", "platform-tenants plans"},
	{"api tenant rate-card create", "platform-tenants rate-card-create"},
	{"api tenant rate-card list", "platform-tenants rate-cards"},
	{"api tenant plan set", "platform-tenants set-plan"},
	{"api tenant plan link", "platform-tenants upgrade-link"},
	{"api tenant spend-cap delete", "platform-tenants spend-cap-delete"},
	{"api tenant spend-cap set", "platform-tenants spend-cap-set"},
	{"api tenant statement draft", "platform-tenants statement-draft"},
	{"api tenant statement export", "platform-tenants statement-export"},
	{"api tenant statement finalize", "platform-tenants statement-finalize"},
	{"api tenant statement handoff", "platform-tenants statement-handoff"},
	{"api tenant statement get", "platform-tenants statement-show"},
	{"api tenant trial get", "platform-tenants trial"},
	{"api tenant trial end", "platform-tenants trial-end"},
	{"api tenant trial set", "platform-tenants trial-set"},
	{"workflow stored event recover", "stored-workflows event-recover"},
	{"workflow stored event-recovery start", "stored-workflows event-recovery-start"},
	{"workflow stored failure-recovery review", "stored-workflows failure-recovery-review"},
	{"workflow stored recovery-policy evaluate", "stored-workflows recovery-policy-evaluate"},
	{"workflow stored recovery-response apply", "stored-workflows recovery-response-apply"},
	{"workflow stored recovery-response status", "stored-workflows recovery-response-status"},
	{"debug issue releases compare", "issues compare-releases"},
	{"debug issue token create", "issues create-token"},
	{"debug issue token revoke", "issues revoke-token"},
	{"debug issue token list", "issues tokens"},
	{"debug issue explanation list", "issues explanations"},
	{"debug issue fix start", "issues fix"},
	{"debug issue fix list", "issues fixes"},
	{"debug issue fix get", "issues fix-show"},
	{"debug issue fix open-pr", "issues fix-open-pr"},
	{"edge rule waf review", "edge-rules waf-review"},
	{"environment release-sets stage cancel", "projects environments release-sets cancel-stage"},
	{"environment release-sets deactivation prepare", "projects environments release-sets prepare-deactivation"},
	{"environment release-sets stage status", "projects environments release-sets stage-status"},
	{"event deadline-alert investigate", "events deadline-alert-investigate"},
	{"event notification-retry apply", "events notification-retry-apply"},
	{"event notification-retry reconcile", "events notification-retry-reconcile"},
	{"event recovery-notification retry", "events recovery-notification-retry"},
	{"webhook account secret rotate", "webhooks account rotate-secret"},

	// Decided 2026-10-29 (rounds 8 and 9): event lineage repair is a customer
	// subnoun, publication checks and execution reconciliation get subnouns,
	// MCP readiness sits directly under mcp, and a preflight is `check`.
	// Dry runs, views and alternative inputs are flag folds
	// (cli_tree_flag_folds.go).
	{"event lineage case list", "events subscription-lineage-cases"},
	{"event lineage case retry", "events subscription-lineage-retry"},
	{"event lineage case export", "events subscription-lineage-retry-export"},
	{"event lineage case check", "events subscription-lineage-retry-preflight"},
	{"event lineage scan get", "events subscription-lineage-case-backfill"},
	{"event lineage scan create", "events subscription-lineage-case-backfill-request"},
	{"event lineage scan pause", "events subscription-lineage-case-backfill-pause"},
	{"event lineage scan resume", "events subscription-lineage-case-backfill-resume"},
	{"event lineage scan cancel", "events subscription-lineage-case-backfill-cancel"},
	{"event lineage job list", "events subscription-lineage-retry-jobs"},
	{"event lineage job get", "events subscription-lineage-retry-job"},
	{"event lineage job create", "events subscription-lineage-retry-job-create"},
	{"event lineage job pause", "events subscription-lineage-retry-job-pause"},
	{"event lineage job resume", "events subscription-lineage-retry-job-resume"},
	{"event lineage job cancel", "events subscription-lineage-retry-job-cancel"},
	{"event lineage job watch", "events subscription-lineage-retry-job-watch"},
	{"event lineage job export", "events subscription-lineage-retry-job-export"},
	{"event lineage receipt list", "events subscription-lineage-retry-job-controls"},
	{"event lineage receipt get", "events subscription-lineage-retry-job-controls-inspect"},
	{"event lineage receipt export", "events subscription-lineage-retry-job-controls-export"},
	{"event lineage control export", "events subscription-lineage-retry-control-plan-export"},
	{"event lineage control apply", "events subscription-lineage-retry-control-plan-apply"},
	{"event lineage control check", "events subscription-lineage-retry-control-plan-preflight"},
	{"event lineage control reconcile", "events subscription-lineage-retry-control-plan-reconcile"},
	{"event publication get", "events publish-app-status"},
	{"event publication verify", "events publish-app-verify"},
	{"event subscription reconciliation get", "events subscription-execution-reconciliation"},
	{"event subscription reconciliation create", "events subscription-reconcile-execution"},
	{"event recovery check", "events recovery-preflight"},
	{"event fanout history", "events fanout-history"},
	{"event notification-retry list", "events notification-retry-backlog"},
	{"event recovery-notification list", "events recovery-notifications"},
	{"event recovery-notification history", "events recovery-notification-retry-history"},
	{"event schema check", "events schema-rollout-preview"},
	{"mcp readiness", "mcp readiness"},
	{"mcp readiness notification", "mcp readiness notifications"},
	{"mcp readiness reminder", "mcp readiness reminder-defaults"},
	{"mcp server export", "mcp config"},
	{"mcp server approval channels", "mcp approval-channels"},
	{"mcp approval get", "mcp approval-defaults"},
	{"mcp approval set", "mcp approval-defaults"},
	{"mcp connection approval get", "mcp connections approvals"},
	{"mcp connection approval set", "mcp connections approvals"},
	{"mcp connection limit get", "mcp connections limits"},
	{"mcp connection limit set", "mcp connections limits"},
	{"mcp connection mandate get", "mcp connections plan-mandate"},
	{"mcp connection mandate set", "mcp connections plan-mandate"},
	{"mcp server monitor check", "mcp monitor provider-check"},
	{"mcp server retirements ack", "mcp retirements acknowledge-manual"},
	{"mcp server tasks deploy", "mcp tasks release"},
	// #7335's Task release intent (prepare/get/approve/reject/revoke a
	// pinned review) and guarded execution take their action as an argument.
	// Consumer teams (ADR-20261209184216): handing the owner role over.
	{"mcp server team handoff", "mcp team transfer"},
	{"mcp server tasks review", "mcp tasks intent"},
	{"mcp server tasks run", "mcp tasks execution"},
	// Retained hosted Task source review takes its action as an argument too.
	{"mcp server tasks audit", "mcp tasks source-review"},
	{"mcp server tasks bind", "mcp tasks bindings"},
	{"mcp server tasks rehearse", "mcp tasks rehearsal"},
	{"mcp server approvals get", "mcp approval-channels"},
	{"mcp server approvals set", "mcp approval-channels"},
	{"mcp observer", "mcp tasks observer"},
	{"environment check", "projects environments preflight"},
	{"environment writer evidence", "projects environments writer-evidence"},
	{"environment cancel", "projects environments abort"},
	{"environment gitops promotion create", "projects environments gitops promotion-pr"},
	{"environment gitops recovery create", "projects environments gitops rollback-pr"},
	{"environment gitops override delete", "projects environments gitops remove-override"},
	{"environment release-sets stage create", "projects environments release-sets stage"},
	{"environment release-sets verification", "projects environments release-sets verification-runs"},
	{"data-api advanced rotation check", "data-api advanced rotation preflight"},
	{"data-api advanced write readiness", "data-api advanced write-readiness"},
	{"data-api advanced write check", "data-api advanced write-check"},
	{"data-api advanced migration check", "data-api advanced migration preview"},
	{"data-api advanced migration explain", "data-api advanced migration guide"},
	{"data-api serve", "data-api dev"},
	{"data-api agents mode set", "data-api agents mode"},
	{"data-api advanced fixture export", "data-api advanced fixture build"},
	{"data-api storage export", "data-api storage sql"},
	{"data-api hooks export", "data-api hooks sql"},
	{"data-api advanced release verify", "data-api advanced verify release"},

	// Proposed 2026-10-29 for review (round 9: one-off verbs).
	{"account dpa get", "account dpa"},
	{"account health get", "account health"},
	{"account billing-run schedule get", "account billing-run schedule"},
	{"ai quality-alert list", "ai quality-alerts"},
	{"api consumer plan history", "consumers plan-history"},
	{"api tenant plan history", "platform-tenants plan-history"},
	{"api consumer quote get", "consumers quote"},
	{"api consumer alerts", "consumers usage-alerts"},
	{"api route health profiles", "routes health profile-history"},
	{"api route lifecycle prepare", "routes lifecycle prepare-approval"},
	{"api route migration check", "routes migration gate"},
	{"api route migration verify", "routes migration server-check"},
	{"app binding call", "bindings smoke"},
	{"app binding object-storage convert", "bindings object-storage keyless"},
	{"app binding probe-policy set", "bindings probe-policy"},
	{"app binding verification", "bindings verification-runs"},
	{"workflow stored failure-recovery evidence", "stored-workflows failure-recovery-evidence"},
	{"workflow stored failure-recovery list", "stored-workflows failure-recovery-reviews"},
	{"workflow stored recovery evidence", "stored-workflows recovery-retry-evidence"},
	{"workflow stored recovery-policy history", "stored-workflows recovery-policy-reviews"},
	{"workflow stored recovery-response check", "stored-workflows recovery-response-preview"},
	{"workflow stored live check", "stored-workflows live gate"},
	{"workflow stored live run", "stored-workflows live suite"},
	// `live baseline <verb>` would be five words under `workflow stored`.
	{"workflow stored baseline", "stored-workflows live baseline"},
	{"billing egress-overage get", "billing egress-overage"},
	{"billing egress-overage set", "billing egress-overage"},
	{"billing payment-method get", "billing payment-method"},
	{"bucket copy-source", "bucket copy-sources"},
	{"bucket encryption keys", "bucket encryption-keys"},
	{"bucket object-lock clear", "bucket object-lock clear-default"},
	{"config upload-cache prune", "upload-cache cleanup"},
	{"debug capture diff", "debug capture-diff"},
	{"edge rule attack-mode set", "edge-rules attack-mode"},
	{"edge rule recipe apply", "edge-rules recipe"},
	{"job artifact get", "jobs artifact-url"},
	{"job replay", "jobs replay-failed"},
	{"key grace-window set", "keys grace-window"},
	{"org members update", "orgs members change-role"},
	{"org owner set", "orgs transfer-ownership"},
	{"org owner grant", "orgs owner-add"},
	{"org owner revoke", "orgs owner-remove"},
	{"org usage", "orgs seat-usage"},
	{"org standards operation cancel", "orgs standards operation abort"},
	{"realtime drain status", "realtime drain-status"},
	{"release approval disable", "approvals off"},
	{"release canary evidence", "canary gate"},
	{"release rollback status", "rollback switch"},
	{"release rollback target list", "rollback targets"},
	{"test coverage report", "test coverage-trend"},
	{"test recovery report", "test recovery-trend"},
	{"trigger dlq list", "triggers dlq"},
	{"workflow recover", "workflows resume-wait"},
	{"workflow schedule history", "workflows schedule-history"},
	{"workflow schedule replay", "workflows schedule-history replay"},
	{"workflow schedule simulate", "workflows schedules preview"},
	{"config context get", "context"},
	{"config context set", "context set"},
	{"config preset create", "context save"},
	{"config preset apply", "context use"},

	// Decided 2026-10-29 (round 10, review of the remaining baseline).
	{"api route activity", "routes awake"},
	{"billing portal open", "billing portal"},
	{"bucket usage", "usage object-storage"},
	{"cron run get", "crons fire-now"},
	{"queue dlq list", "queue dead-letter"},
	{"queue dlq replay", "queue dead-letter-replay"},
	{"event delivery fail", "events delivery-dead-letter"},
	{"event delivery alerts", "events delivery-health-alerts"},
	{"mcp readiness attention reopen", "mcp readiness attention release"},
	{"alert pagerduty ack-sync", "mcp readiness pagerduty acknowledgements"},
	{"org standards adoption get", "orgs standards application"},
	{"org standards local set", "orgs standards local-intent"},
	// A command that shows a setting without flags and changes it with
	// them gets both verbs; each runs today's command.
	{"ai content-policy get", "ai content-policy"},
	{"ai content-policy set", "ai content-policy"},
	{"ai tag-limit get", "ai tag-limits"},
	{"ai tag-limit set", "ai tag-limits"},
	{"ai customer-limit get", "ai customer-limits"},
	{"ai customer-limit set", "ai customer-limits"},
	{"ai app-limit get", "ai app-limit"},
	{"ai app-limit set", "ai app-limit"},
	{"redis exec", "redis cli"},
	{"ai model list", "ai models"},
	{"ai credit get", "ai credit"},
	{"ai credit buy", "ai credit"},
	{"ai integration", "ai integrations"},
	{"ai request-policy get", "ai request-policy"},
	{"ai request-policy set", "ai request-policy"},
	{"api tenant activation get", "platform-tenants activation"},
	{"api tenant ranking list", "platform-tenants ranking"},
	{"api tenant outreach get", "platform-tenants outreach"},
	{"api tenant outreach set", "platform-tenants outreach-set"},
	{"api tenant outreach connect", "platform-tenants outreach-connect"},
	{"api tenant outreach disconnect", "platform-tenants outreach-disconnect"},
	{"api tenant outreach list", "platform-tenants outreach-messages"},
	{"api tenant outreach read", "platform-tenants outreach-message"},
	{"api tenant outreach approve", "platform-tenants outreach-approve"},
	{"api tenant outreach dismiss", "platform-tenants outreach-dismiss"},
	{"api tenant outreach stop", "platform-tenants outreach-stop"},
	{"api tenant outreach allow", "platform-tenants outreach-allow"},
	{"api tenant activation wait", "platform-tenants activation"},
	{"workflow stored recovery-policy get", "stored-workflows recovery-policy"},
	{"workflow stored recovery-policy set", "stored-workflows recovery-policy"},
	// Pipeline verbs from #7219 and #7239: freshness shows or sets the
	// target; indexes and access preview a change, then approve it.
	{"pipeline freshness get", "pipeline freshness"},
	{"pipeline freshness set", "pipeline freshness"},
	{"pipeline index check", "pipeline indexes"},
	{"pipeline index approve", "pipeline indexes"},
	{"pipeline access check", "pipeline access"},
	{"pipeline access approve", "pipeline access"},
	{"pipeline connection guide get", "pipeline connection guide"},
	{"bucket protection legal-hold get", "bucket protection legal-hold"},
	{"bucket protection legal-hold set", "bucket protection legal-hold"},
	{"bucket protection event-hold set", "bucket protection event-hold"},
	{"debug issue impact-alert get", "issues impact-alert"},
	{"debug issue impact-alert set", "issues impact-alert"},
	{"debug issue ownership-rule get", "issues ownership-rules"},
	{"debug issue ownership-rule set", "issues ownership-rules"},
	{"debug issue frequency get", "issues frequency-alerts"},
	{"debug issue frequency set", "issues frequency-alerts"},
	// These three take their mode as their first word; each tree verb runs
	// one mode (CLI audit 2026-10-31: `lifecycle-alert get save` saved).
	{"debug issue lifecycle-alert", "issues lifecycle-alerts"},
	{"debug issue lifecycle-alert get", "issues lifecycle-alerts get"},
	{"debug issue lifecycle-alert set", "issues lifecycle-alerts save"},
	{"debug issue compound-alert", "issues compound-alerts"},
	{"debug issue compound-alert get", "issues compound-alerts get"},
	{"debug issue compound-alert set", "issues compound-alerts save"},
	{"debug issue compound-alert delete", "issues compound-alerts remove"},
	{"debug issue source-map", "issues source-maps"},
	{"debug issue source-map get", "issues source-maps status"},
	{"debug issue source-map publish", "issues source-maps publish"},
	{"debug issue source-map retire", "issues source-maps retire"},
	{"edge rule attack-mode get", "edge-rules attack-mode"},
	// Round 11 (2026-10-31): the last customer paths in the baseline. A
	// WAF exclusion change updates the rule's WAF beside `waf review`;
	// billing-connection's modes are manifest verbs, and status reads a
	// stored record.
	{"edge rule waf update", "edge-rules waf-exclude"},
	// ADR-20261202210153: Gregale WAF emergency rules an app can exclude.
	{"edge rule emergency list", "edge-rules waf-emergency"},
	{"edge rule emergency disable", "edge-rules waf-emergency-exclude"},
	{"edge rule emergency enable", "edge-rules waf-emergency-include"},
	{"account billing-connection get", "account billing-connection status"},
	// Round 12 (2026-10-31): the postgres verbs. Overage shows or sets a
	// setting, so it gets both verbs; a compute policy is set, and the
	// progress of a policy change or a resize is read with status.
	{"postgres overage get", "postgres overage"},
	{"postgres overage set", "postgres overage"},
	{"postgres compute-policy set", "postgres compute-policy"},
	{"postgres compute-policy status", "postgres compute-policy-status"},
	{"postgres suspend-timeout set", "postgres suspend-timeout"},
	{"postgres app-wake set", "postgres app-wake"},
	{"postgres resize status", "postgres resize-status"},
	// ADR-20261102123523: what a database gives PR previews is a setting.
	{"postgres previews set", "postgres previews"},
	// A saved route regression is read with get.
	{"api route regression get", "routes monitor regression"},
	// #8278's diagnosis and restore drill commands: drills are a group, an
	// incident report is read with get, and a preflight is `check`.
	{"postgres drill run", "postgres restore-drill-run"},
	{"postgres drill status", "postgres restore-drill-status"},
	{"postgres drill list", "postgres restore-drill-list"},
	{"postgres drill check", "postgres restore-drill-check"},
	{"postgres drill policy", "postgres restore-drill-policy"},
	{"postgres drill plan", "postgres restore-drill-plan"},
	{"postgres incident get", "postgres incident"},
	{"postgres migration check", "postgres migration preflight"},

	// Managed PostgreSQL workflows. Earlier spellings remain accepted.
	{"environment backup alerts", "projects environments backup-alerts"},
	{"environment backup check", "projects environments backup-check"},
	{"environment backup coverage", "projects environments backup-coverage"},
	{"environment backup policy", "projects environments backup-policy"},
	{"environment backup refresh", "projects environments backup-refresh"},
	{"postgres backup get", "postgres backup refresh-status"},
	{"postgres backup schedule issues", "postgres backup-schedule-issues"},
	{"postgres backup schedule recover", "postgres backup-schedule-recovery"},
	{"postgres promotion capture", "postgres promotion-capture"},
	{"postgres promotion capture plan", "postgres promotion-capture preview"},
	{"postgres recovery ci", "postgres recovery-ci"},
	{"postgres recovery ci plan", "postgres recovery-ci preflight"},
	{"postgres recovery ci create", "postgres recovery-ci issue-credential"},
	{"postgres recovery ci run", "postgres recovery-ci dispatch"},
	{"postgres recovery export", "postgres recovery-record"},
	{"postgres drill schedule", "postgres restore-drill-schedule"},
	{"postgres drill schedule run", "postgres restore-drill-schedule run-now"},
	{"postgres rehearsal switch plan", "postgres rehearsal preview-switch"},
	{"postgres rehearsal probe verify", "postgres rehearsal verify-probe"},
	{"postgres switch", "postgres restore-switch"},
	{"postgres schema capture", "postgres schema snapshot"},
	{"postgres schema generate", "postgres schema manifest"},

	// Operator tools live under the hidden admin command (rule 7) and keep
	// their names; the naming rules cover the customer tree.
	{"admin sites", "sites"},
	{"admin data-repair", "data-repair"},
	{"admin commit", "commit"},
	{"admin entities", "entities"},
	{"admin product", "product"},
	{"admin tenant-surfaces", "tenant-surfaces"},
	{"admin rollouts", "rollouts"},
	{"admin mail", "mail"},
	// Sealed live queries stay an operator preview (ADR-20261016151947);
	// customers read live through `data-api live`.
	{"admin postgres live", "postgres live"},
	{"admin billing refresh-invoice", "billing refresh-invoice"},
	{"admin billing backfill-invoices", "billing backfill-invoices"},
}

// cliTreeShorts summarize tree paths whose command today does more than
// the path names.
var cliTreeShorts = map[string]string{
	"mcp server":                  "Scaffold, deploy and check the MCP servers you host",
	"queue dlq":                   "List a queue's dead-lettered messages and send them again",
	"event backfill":              "Deliver retained events to a subscription again, and track the jobs",
	"event subscription-capacity": "Set, list and read a subscription's live-delivery limit commands",
	// Both verbs printed the parent's "Show or change …" (prod hunt r28).
	"postgres overage get": "Show whether databases keep running past the monthly compute allowance",
	"postgres overage set": "Turn compute overage on or off (on: databases run up to twice the allowance)",
}

// cliTreeVerbSynonyms gives, for a standard verb, today's spellings that a
// command may use instead (ADR-20261026145832 rule 3).
var cliTreeVerbSynonyms = map[string][]string{
	"list":   {"ls"},
	"get":    {"info", "show", "inspect"},
	"create": {"add"},
	"update": {"replace"},
	"delete": {"rm", "remove", "destroy"},
	"ack":    {"acknowledge"},
}

// cliTreeStandardVerb is the reverse of cliTreeVerbSynonyms, for help.
func cliTreeStandardVerb(verb string) string {
	for standard, spellings := range cliTreeVerbSynonyms {
		if slices.Contains(spellings, verb) {
			return standard
		}
	}
	return verb
}

// cliTreeVerbFor spells a verb of siblings in its standard form. A synonym
// whose standard verb is also a sibling alias of it (`rm` beside `delete`)
// is not listed: the standard verb runs the sibling. A synonym that is a
// command of its own (`flags inspect` beside `flags get`) keeps its name;
// folding it hid the command from help (Hunt 32 H32-72).
func cliTreeVerbFor(verb string, siblings []cliSub) (string, bool) {
	standard := cliTreeStandardVerb(verb)
	if standard == verb {
		return verb, true
	}
	i := slices.IndexFunc(siblings, func(sub cliSub) bool { return sub.Name == standard })
	if i < 0 {
		return standard, true
	}
	j := slices.IndexFunc(siblings, func(sub cliSub) bool { return sub.Name == verb })
	if j < 0 || cliSubsAreOneCommand(siblings[j], siblings[i]) {
		return "", false
	}
	return verb, true
}

// cliSubsAreOneCommand reports whether two sibling verbs run one command:
// one names the other as an alias, or both carry the same description.
func cliSubsAreOneCommand(a, b cliSub) bool {
	return a.Short == b.Short || a.Short == "Alias for "+b.Name || b.Short == "Alias for "+a.Name ||
		slices.Contains(a.Aliases, b.Name) || slices.Contains(b.Aliases, a.Name)
}

func lookupCliTreeNoun(name string) (cliTreeNoun, bool) {
	for _, noun := range cliTreeNouns {
		if noun.Name == name {
			return noun, true
		}
	}
	return cliTreeNoun{}, false
}

// cliTreeNode is a manifest command or verb reached by a path of words.
type cliTreeNode struct {
	Short string
	Subs  []cliSub
	Flags []cliFlag
	// AfterPositionals marks `app <slug> <verb>`-shaped families, whose next
	// word is data rather than a verb.
	AfterPositionals bool
}

// lookupCliPath walks the manifest along words. Aliases count as their verb.
func lookupCliPath(words []string) (cliTreeNode, bool) {
	if len(words) == 0 {
		return cliTreeNode{}, false
	}
	command, ok := lookupCliCommand(words[0])
	if !ok {
		return cliTreeNode{}, false
	}
	return walkCliTreeNode(command, words[1:])
}

// walkCliTreeNode follows words from command through its verbs.
func walkCliTreeNode(command cliCommand, words []string) (cliTreeNode, bool) {
	node := cliTreeNode{Short: command.Short, Subs: command.Subcommands, Flags: command.Flags, AfterPositionals: command.SubcommandsAfterPositionals}
	for _, word := range words {
		sub, ok := findCliSubcommand(node.Subs, word)
		if !ok {
			return cliTreeNode{}, false
		}
		node = cliTreeNode{Short: sub.Short, Subs: sub.Subcommands, Flags: sub.Flags, AfterPositionals: sub.SubcommandsAfterPositionals}
	}
	return node, true
}

// leadingTreeWords returns up to four words before the first flag: a tree
// path is at most four words long (ADR-20261026145832 rule 1).
func leadingTreeWords(args []string) []string {
	var words []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") || len(words) == 4 {
			break
		}
		words = append(words, arg)
	}
	return words
}

// oldPathDepth counts the leading words of args that name one of today's
// commands and verbs. It stops at a flag, at an unknown word, and before the
// data word of a slug-first family.
func oldPathDepth(args []string) int {
	if len(args) == 0 {
		return 0
	}
	command, ok := lookupCliCommand(args[0])
	if !ok {
		return 0
	}
	subs, afterPositionals := command.Subcommands, command.SubcommandsAfterPositionals
	depth := 1
	for depth < len(args) && !afterPositionals && !strings.HasPrefix(args[depth], "-") {
		sub, ok := findCliSubcommand(subs, args[depth])
		if !ok {
			break
		}
		subs, afterPositionals = sub.Subcommands, sub.SubcommandsAfterPositionals
		depth++
	}
	return depth
}

// matchCliTreeAlias finds the longest tree path that prefixes args.
func matchCliTreeAlias(args []string) (cliTreeAlias, int, bool) {
	words := leadingTreeWords(args)
	for n := len(words); n > 0; n-- {
		if alias, ok := cliTreeAliasIndex()[strings.Join(words[:n], " ")]; ok {
			return alias, n, true
		}
	}
	return cliTreeAlias{}, 0, false
}

// cliTreeAliasIndex maps each tree path to its first alias; help and the
// reference look paths up thousands of times.
var cliTreeAliasIndex = sync.OnceValue(func() map[string]cliTreeAlias {
	index := make(map[string]cliTreeAlias, len(cliTreeAliases))
	for _, alias := range cliTreeAliases {
		if _, seen := index[alias.New]; !seen {
			index[alias.New] = alias
		}
	}
	// Keep the original release shortcuts runnable. The command tree and
	// help use the canonical fix subcommands.
	index["release submit-fix"] = index["release fix submit"]
	index["release verify-fix"] = index["release fix verify"]
	// `queue dlq <app>` lists, as it did before the group-verb check.
	index["queue dlq"] = index["queue dlq list"]
	return index
})

// rewriteTreePath replaces a new-tree path at the start of args with the
// path of the command that implements it today. It returns args unchanged
// when they name today's command or no tree path.
func rewriteTreePath(args []string) ([]string, error) {
	if len(args) == 0 {
		return args, nil
	}
	if args[0] == appSlugFallback {
		return rewriteAppPath(args)
	}
	if folded, ok := rewriteFlagFold(args); ok {
		return folded, nil
	}
	if path, flags, ok := onlyFoldPath(args); ok {
		// Help for the path comes from the tree manifest (treeHelpWords).
		if hasHelpFlag(args) {
			return args, nil
		}
		if folded, ok := foldValueAsFlag(args, path); ok {
			return folded, nil
		}
		return nil, errFoldFlagRequired{fmt.Errorf("gregale %s needs %s; run 'gregale %s --help' for usage", path, strings.Join(flags, " or "), path)}
	}
	alias, used, ok := matchCliTreeAlias(args)
	if err := treeGroupVerbMissing(args, alias, used, ok); err != nil {
		return nil, err
	}
	if !ok {
		return args, nil
	}
	// Today's path wins wherever it reaches at least as far as the tree path;
	// a word after it that today's command does not know still goes to the
	// tree (`bucket get` → `bucket info`, `dashboard list` → `dashboards`).
	depth := oldPathDepth(args)
	if used > depth || (used == depth && len(args) > depth && !strings.HasPrefix(args[depth], "-")) {
		return joinTreeRewrite(alias, args[used:]), nil
	}
	return spellTodayVerbs(args), nil
}

// errTreeVerbMissing names a tree group typed without one of its verbs.
type errTreeVerbMissing struct{ error }

// treeGroupVerbMissing answers a tree group (`flag rollout`) followed by a
// word that is none of its verbs. Prod hunt r114: `flag rollout NAME 50`
// reached today's `flags` dispatcher and answered `unknown subcommand
// "rollout"`, though `rollout` is a real group whose verb is `set`.
func treeGroupVerbMissing(args []string, alias cliTreeAlias, used int, matched bool) error {
	words := leadingTreeWords(args)
	if used >= len(words) || oldPathDepth(args) > used {
		return nil
	}
	if matched {
		// Today's command may still take the word after the alias
		// (`cron run ID` runs `crons run ID`).
		today := strings.Fields(alias.Old)
		if oldPathDepth(spellTodayVerbs(append(slices.Clone(today), args[used:]...))) > len(today) {
			return nil
		}
	}
	group := strings.Join(words[:used+1], " ")
	if _, ok := cliTreeAliasIndex()[group]; ok {
		return nil
	}
	var verbs []string
	for _, alias := range cliTreeAliases {
		if rest, ok := strings.CutPrefix(alias.New, group+" "); ok {
			if verb, _, _ := strings.Cut(rest, " "); !slices.Contains(verbs, verb) {
				verbs = append(verbs, verb)
			}
		}
	}
	if len(verbs) == 0 {
		return nil
	}
	got := "nothing"
	if len(args) > used+1 {
		got = fmt.Sprintf("%q", args[used+1])
	}
	example := "gregale " + group + " " + verbs[0]
	for _, arg := range args[used+1:] {
		if strings.HasPrefix(arg, "-") {
			break
		}
		example += " " + arg
	}
	return errTreeVerbMissing{fmt.Errorf("gregale %s needs a subcommand (%s), got %s; did you mean '%s'? run 'gregale %s --help' for usage", group, strings.Join(verbs, ", "), got, example, group)}
}

// joinTreeRewrite builds today's argv for alias, with each standard verb
// spelled the way today's command takes it.
func joinTreeRewrite(alias cliTreeAlias, rest []string) []string {
	return spellTodayVerbs(append(strings.Fields(alias.Old), rest...))
}

// spellTodayVerbs walks argv through today's manifest and replaces a
// standard verb today's command does not know with the synonym it takes
// (`account billing-run get` runs `account billing-run show`). The tree
// lists verbs in their standard form at every depth (treeSubs), so dispatch
// maps them back at every depth. It stops at a flag, at a word that is
// neither a verb nor a synonym of one, and before the data word of a
// slug-first family.
func spellTodayVerbs(argv []string) []string {
	if len(argv) == 0 {
		return argv
	}
	command, ok := lookupCliCommand(argv[0])
	if !ok {
		return argv
	}
	subs, afterPositionals := command.Subcommands, command.SubcommandsAfterPositionals
	out := argv
	for i := 1; i < len(out) && len(subs) > 0 && !afterPositionals && !strings.HasPrefix(out[i], "-"); i++ {
		sub, known := findCliSubcommand(subs, out[i])
		for _, spelling := range cliTreeVerbSynonyms[out[i]] {
			if known {
				break
			}
			if sub, known = findCliSubcommand(subs, spelling); known {
				out = slices.Clone(out)
				out[i] = spelling
			}
		}
		if !known {
			break
		}
		subs, afterPositionals = sub.Subcommands, sub.SubcommandsAfterPositionals
	}
	return out
}

var errAppTarget = errors.New("name the app: gregale app <verb> <app>, --app <app>, or run it in a linked checkout")

// rewriteAppPath maps the tree's verb-first `app <verb> [<app>]` to today's
// `app <app> <verb>` or to the command that owns the verb today. Today's
// slug-first form keeps working when its first word is not a tree verb.
func rewriteAppPath(args []string) ([]string, error) {
	if len(args) < 2 || strings.HasPrefix(args[1], "-") {
		return args, nil
	}
	if isAppProjectCommand(args[1:]) {
		// `app restart|health|update|wake --project P` runs per project
		// app; checked before the aliases, which send `app wake` to `wake`.
		return args, nil
	}
	if alias, used, ok := matchCliTreeAlias(args); ok {
		return joinTreeRewrite(alias, args[used:]), nil
	}
	verb := args[1]
	// `app show APP` is the spelling most nouns use for reading one thing;
	// it answered "unexpected positional argument" (prod hunt r26). Only
	// with an explicit target, so a bare `app show` still reads an app
	// named "show".
	if verb == "show" && len(args) > 2 && !strings.HasPrefix(args[2], "-") {
		verb = "get"
	}
	// Apps are created by deploying. `app create NAME` answered "unexpected
	// positional argument" (prod hunt r28); a bare `app create` still reads
	// an app named "create".
	if verb == "create" && len(args) > 2 && !strings.HasPrefix(args[2], "-") {
		name := recoveryArgument(args[2])
		return nil, fmt.Errorf("apps are created by deploying: run %s deploy --name %s from its source directory, or %s deploy --create-only --name %s to reserve the name without a build", recoveryCLI(), name, recoveryCLI(), name)
	}
	if verb == "listener" {
		return rewriteAppListener(args)
	}
	if verb == "get" || verb == "update" {
		app, rest, err := takeAppTarget(args[2:])
		if err != nil && hasHelpFlag(args) {
			return []string{appSlugFallback, "--help"}, nil
		}
		if err != nil {
			return nil, err
		}
		return append([]string{appSlugFallback, app}, rest...), nil
	}
	if verb == subWait && hasSelectorFlag(args[2:]) {
		// `app wait -l SELECTOR` names its apps by label (ADR-20261031100025).
		return args, nil
	}
	command, ok := lookupCliCommand(appSlugFallback)
	if !ok {
		return args, nil
	}
	sub, ok := findCliSubcommand(command.Subcommands, verb)
	if !ok {
		return args, nil
	}
	chain := []string{verb}
	rest := args[2:]
	if len(rest) > 0 && len(sub.Subcommands) > 0 {
		if _, nested := findCliSubcommand(sub.Subcommands, rest[0]); nested {
			chain, rest = append(chain, rest[0]), rest[1:]
		}
	}
	app, rest, err := takeAppTarget(rest)
	if err != nil {
		// Help needs no app; without one it stays today's `app` help.
		if hasHelpFlag(args) {
			return args, nil
		}
		return nil, err
	}
	out := append([]string{appSlugFallback, app}, chain...)
	return append(out, rest...), nil
}

// rewriteAppListener maps `app listener <verb> [<app>] [--protocol tcp|udp]`
// to today's `app <app> tcp|udp <verb>`; TCP is the default.
func rewriteAppListener(args []string) ([]string, error) {
	protocol := "tcp"
	rest := make([]string, 0, len(args))
	for i := 2; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		if name != "--protocol" {
			rest = append(rest, args[i])
			continue
		}
		if !hasValue && i+1 < len(args) {
			i++
			value = args[i]
		}
		protocol = strings.ToLower(value)
	}
	if protocol != "tcp" && protocol != "udp" {
		return nil, fmt.Errorf("--protocol must be tcp or udp; got %q", protocol)
	}
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		if hasHelpFlag(args) {
			return []string{appSlugFallback, "--help"}, nil
		}
		return nil, fmt.Errorf("name a listener verb: gregale app listener <list|create|delete|enable|disable> <app> [--protocol tcp|udp]")
	}
	verb := rest[0]
	if command, ok := lookupCliCommand(appSlugFallback); ok {
		if family, ok := findCliSubcommand(command.Subcommands, protocol); ok {
			if _, known := findCliSubcommand(family.Subcommands, verb); !known {
				for _, spelling := range cliTreeVerbSynonyms[verb] {
					if _, found := findCliSubcommand(family.Subcommands, spelling); found {
						verb = spelling
						break
					}
				}
			}
		}
	}
	app, tail, err := takeAppTarget(rest[1:])
	if err != nil {
		if hasHelpFlag(args) {
			return args, nil
		}
		return nil, err
	}
	return append([]string{appSlugFallback, app, protocol, verb}, tail...), nil
}

// treeSpellingWithoutContext is set while cliTreeSpelling runs; one CLI
// invocation runs at a time, like the other per-run globals.
var treeSpellingWithoutContext bool

// takeAppTarget returns the app a tree `app` verb addresses: the first
// argument when it is slug-shaped, else --app, else the linked app.
func takeAppTarget(args []string) (string, []string, error) {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		value, isApp := appFlagValue(args, i)
		if !isApp {
			continue
		}
		if value == "" {
			return "", nil, errAppTarget
		}
		rest := append(append([]string{}, args[:i]...), args[i+1:]...)
		if !strings.Contains(args[i], "=") {
			rest = append(append([]string{}, args[:i]...), args[i+2:]...)
		}
		if len(rest) > 0 && rest[0] == value {
			rest = rest[1:]
		}
		return value, rest, nil
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && api.ValidAppSlug(args[0]) {
		return args[0], args[1:], nil
	}
	if treeSpellingWithoutContext {
		return "", nil, errAppTarget
	}
	app, err := resolveAppFlagOrContext("")
	if err != nil || app == "" {
		return "", nil, errAppTarget
	}
	return app, args, nil
}

// rewriteCliTree applies rewriteTreePath to a command, or to the topic of
// `gregale help <path>`. A request for tree help is left for
// cliTreeHelpTopic, so `gregale cron` lists the tree's verbs.
func rewriteCliTree(args []string) ([]string, error) {
	if _, ok := cliTreeHelpTopic(args); ok {
		return args, nil
	}
	if len(args) > 1 && args[0] == "help" {
		if topic, err := rewriteTreePath(args[1:]); err == nil {
			return append([]string{"help"}, topic...), nil
		}
		// Help needs no app (`help app scale`): a path that cannot rewrite
		// without one is answered by the tree's own help.
		return args, nil
	}
	return rewriteTreePath(args)
}

// cliTreeTopic is a path whose help lists the tree's verbs and subnouns: a
// noun, or a subnoun only the tree has (`mcp client`).
type cliTreeTopic struct {
	Path  []string
	Short string
}

// cliTreeHelpTopic reports a request for tree help: `help <topic>`,
// `<topic> --help`, or a bare topic that is not also one of today's
// commands, whose bare run keeps its meaning. `--help --all` asks for
// every option, which today's command help lists.
func cliTreeHelpTopic(args []string) (cliTreeTopic, bool) {
	if len(args) > 1 && args[0] == "help" {
		words := leadingTreeWords(args[1:])
		if len(words) != len(args)-1 {
			return cliTreeTopic{}, false
		}
		return lookupCliTreeTopic(words, true)
	}
	words := leadingTreeWords(args)
	rest := args[len(words):]
	for _, arg := range rest {
		if arg != "--help" && arg != "-h" {
			return cliTreeTopic{}, false
		}
	}
	return lookupCliTreeTopic(words, len(rest) > 0)
}

// lookupCliTreeTopic returns the tree topic words name. A noun that only
// passes today's command through (`preview`) keeps today's fuller help, and
// a subnoun the tree maps to one of today's commands gets that command's.
func lookupCliTreeTopic(words []string, help bool) (cliTreeTopic, bool) {
	if len(words) == 0 {
		return cliTreeTopic{}, false
	}
	noun, ok := lookupCliTreeNoun(words[0])
	if !ok {
		return cliTreeTopic{}, false
	}
	if !cliCommandAvailable(cliTreeNounCommand(noun.Name)) {
		return cliTreeTopic{}, false
	}
	// A bare path that runs one of today's commands (`mcp server tasks`)
	// keeps running it; only --help lists the tree's verbs.
	if !help && len(words) > 1 {
		if today, err := rewriteTreePath(words); err == nil && !slices.Equal(today, words) && oldPathDepth(today) == len(today) {
			return cliTreeTopic{}, false
		}
	}
	today := oldPathDepth(words) == len(words)
	if today && !help {
		return cliTreeTopic{}, false
	}
	if len(words) == 1 {
		if today && (!cliTreeReshapes(noun.Name) || !cliTreeListsNoun(noun.Name)) {
			return cliTreeTopic{}, false
		}
		return cliTreeTopic{Path: words, Short: noun.Short}, true
	}
	path := strings.Join(words, " ")
	if today || !cliTreeHasPathUnder(path) {
		return cliTreeTopic{}, false
	}
	for _, alias := range cliTreeAliases {
		if alias.New == path {
			return cliTreeTopic{}, false
		}
	}
	return cliTreeTopic{Path: words, Short: "Commands under gregale " + path}, true
}

// cliTreeListsNoun reports whether the tree can list the noun's command. An
// operator command (postgres) stays out of the tree (cliTreeDiscovery.node),
// so it keeps today's help rather than a topic that lists nothing.
func cliTreeListsNoun(noun string) bool {
	command, ok := lookupCliCommand(cliTreeNounCommand(noun))
	return ok && command.Audience == cliAudienceCustomer
}

// cliTreeReshapes reports a noun whose tree verbs differ from today's
// command of the same name: it adds or renames verbs, or reorders `app`.
func cliTreeReshapes(noun string) bool {
	if noun == appSlugFallback {
		return true
	}
	for _, alias := range cliTreeAliases {
		if alias.New != alias.Old && strings.Fields(alias.New)[0] == noun {
			return true
		}
	}
	return false
}

func cliTreeHasPathUnder(path string) bool {
	for _, alias := range cliTreeAliases {
		if strings.HasPrefix(alias.New, path+" ") {
			return true
		}
	}
	return false
}

// cliTreeEntry is one verb or subnoun listed in a topic's help.
type cliTreeEntry struct {
	Name  string
	Short string
	Runs  string
}

// cliTreeDiscovery is the discoverable manifest, read once per help screen.
type cliTreeDiscovery struct {
	commands map[string]cliCommand
	// named answers help for a path the user typed when a logged-in CLI
	// could not read its account view and the hidden set is only the
	// tier-default guess: listings stay filtered, but `gregale app exec
	// --help` shows exec's page rather than the parent's (retail-store
	// GREG-06).
	named map[string]cliCommand
}

func newCliTreeDiscovery() cliTreeDiscovery {
	d := cliTreeDiscoveryOf(discoverableCliCommands())
	if discoveryCapabilityView().unconfirmed {
		d.named = cliTreeDiscoveryOf(visibleCliCommands()).commands
	}
	return d
}

// cliTreeDiscoveryOf indexes manifest, for a surface that documents more
// than this account can see.
func cliTreeDiscoveryOf(manifest []cliCommand) cliTreeDiscovery {
	commands := map[string]cliCommand{}
	for _, command := range manifest {
		if cliCommandAvailable(command.Name) {
			commands[command.Name] = command
		}
	}
	return cliTreeDiscovery{commands: commands}
}

// node walks the discoverable customer manifest; a verb whose capability is
// hidden for the account is not found, as in today's help
// (ADR-20261023115741), and an operator command stays out of the tree.
func (d cliTreeDiscovery) node(path string) (cliTreeNode, bool) {
	words := strings.Fields(path)
	if len(words) == 0 {
		return cliTreeNode{}, false
	}
	command, ok := d.commands[words[0]]
	if ok && command.Audience == cliAudienceCustomer {
		if node, found := walkCliTreeNode(command, words[1:]); found {
			return node, true
		}
	}
	command, ok = d.named[words[0]]
	if !ok || command.Audience != cliAudienceCustomer {
		return cliTreeNode{}, false
	}
	return walkCliTreeNode(command, words[1:])
}

// entries lists the verbs and subnouns under prefix that this account can
// see, with the command each one runs today.
func (d cliTreeDiscovery) entries(prefix []string) []cliTreeEntry {
	var entries []cliTreeEntry
	seen := map[string]bool{}
	add := func(name, short, runs string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		entries = append(entries, cliTreeEntry{Name: name, Short: short, Runs: runs})
	}
	// A verb with a tree name of its own is listed under that name only.
	renamed := map[string]bool{}
	for _, alias := range cliTreeAliases {
		if alias.New != alias.Old {
			renamed[alias.Old] = true
		}
	}
	for _, alias := range cliTreeAliases {
		path := strings.Fields(alias.New)
		if len(path) < len(prefix) || !slices.Equal(path[:len(prefix)], prefix) {
			continue
		}
		node, ok := d.node(alias.Old)
		if !ok {
			continue
		}
		if len(path) > len(prefix) {
			short := node.Short
			if tree, ok := cliTreeShorts[alias.New]; ok {
				short = tree
			}
			add(strings.Join(path[len(prefix):], " "), short, alias.Old)
			continue
		}
		if node.AfterPositionals {
			continue
		}
		for _, sub := range node.Subs {
			verb, ok := cliTreeVerbFor(sub.Name, node.Subs)
			if old := alias.Old + " " + sub.Name; ok && !renamed[old] {
				add(verb, sub.Short, old)
			}
		}
	}
	if slices.Equal(prefix, []string{appSlugFallback}) {
		d.appEntries(add)
	}
	return groupCliTreeEntries(entries)
}

// appEntries lists today's `app <app> <verb>` verbs in the tree's
// verb-first form (rewriteAppPath).
func (d cliTreeDiscovery) appEntries(add func(name, short, runs string)) {
	command, ok := d.commands[appSlugFallback]
	if !ok {
		return
	}
	add("get", "Show an app's settings and status", appSlugFallback)
	add("update", "Change an app's settings", appSlugFallback)
	for _, sub := range command.Subcommands {
		runs := appSlugFallback + " " + sub.Name
		if sub.Name == "tcp" || sub.Name == "udp" {
			add("listener", "Manage TCP and UDP listeners (--protocol tcp|udp)", runs)
			continue
		}
		// rewriteAppPath dispatches today's spelling of an app verb.
		add(sub.Name, sub.Short, runs)
	}
}

// groupCliTreeEntries folds multi-word entries into their subnoun, so a noun
// lists `client` once instead of every `client <verb>`.
func groupCliTreeEntries(entries []cliTreeEntry) []cliTreeEntry {
	single := map[string]bool{}
	for _, entry := range entries {
		if !strings.Contains(entry.Name, " ") {
			single[entry.Name] = true
		}
	}
	grouped := make([]cliTreeEntry, 0, len(entries))
	at := map[string]int{}
	for _, entry := range entries {
		head, rest, multi := strings.Cut(entry.Name, " ")
		switch {
		case !multi:
			grouped = append(grouped, entry)
		case single[head]:
		case at[head] > 0:
			grouped[at[head]-1].Short += " · " + rest
		default:
			grouped = append(grouped, cliTreeEntry{Name: head, Short: rest, Runs: entry.Runs})
			at[head] = len(grouped)
		}
	}
	return grouped
}

// treeHelpWords returns the path words of a help request (`<path> --help`,
// `help <path>`) whose first word is a tree noun or a shortcut.
func treeHelpWords(typed []string) ([]string, bool) {
	words := typed
	switch {
	case len(words) > 1 && words[0] == "help":
		words = words[1:]
	case !hasHelpFlag(words):
		return nil, false
	}
	if len(words) == 0 {
		return nil, false
	}
	// A fold flag names another command (`realtime send --principal P`
	// runs `realtime send-principal`); its help is that command's, which
	// lists the flags the fold adds. The tree's help for the path has only
	// the path's own flags.
	if _, folded := rewriteFlagFold(words); folded {
		return nil, false
	}
	// `--help --all` on one of today's commands (`github`, `deploy`, `app`)
	// asks for that command's full manifest help, every option grouped; a
	// tree-only noun (`release`) has no such help, so the tree's answers.
	if path := leadingTreeWords(words); slices.Contains(words, "--all") && (words[0] == appSlugFallback || oldPathDepth(path) == len(path)) &&
		!appTreeOnlyVerb(path) {
		return nil, false
	}
	if _, ok := lookupCliTreeNoun(words[0]); ok || slices.Contains(cliTreeShortcutCommands, words[0]) {
		return words, true
	}
	return nil, false
}

// printTreeManifestHelp prints help for a path under a tree noun or a
// shortcut from the tree manifest the reference renders (cliTreeManifest),
// so help lists exactly the verbs, subnouns, folds and flags the reference
// documents, at every depth. It reports false when words name no path of
// the tree, or a command that renders its own help (cliHelpRenderedByCommand);
// run() then prints today's help under the typed name.
func printTreeManifestHelp(w io.Writer, words []string) bool {
	d := newCliTreeDiscovery()
	if len(leadingTreeWords(words)) > 1 && d.named != nil {
		// Help for a verb the user named; see cliTreeDiscovery.named.
		d.commands = d.named
	}
	var command cliCommand
	if noun, ok := lookupCliTreeNoun(words[0]); ok {
		// An operator command (postgres) stays out of the tree.
		if !cliTreeListsNoun(noun.Name) {
			// A path that exists only through its folds (`edge cache set`)
			// has no command of today's to print help for.
			return printOnlyFoldHelp(w, words)
		}
		tree, ok := d.treeCommand(noun)
		if !ok {
			return false
		}
		command = tree
	} else {
		today, ok := d.commands[words[0]]
		if !ok || today.Audience != cliAudienceCustomer || cliHelpRenderedByCommand(today.Name) {
			return false
		}
		command = d.shortcutCommand(today)
	}
	if old, ok := d.runsToday(leadingTreeWords(words)); ok && cliHelpRenderedByCommand(old) {
		return false
	}
	// printLocalHelpFlags spells flags for display (cliTreeFlagsForDisplay).
	return printManifestHelp(w, command, words[1:])
}

// printOnlyFoldHelp prints help for a path that exists only through its
// flag folds, or for its parent (`edge cache`, whose command of today's
// lists the folded verbs GET and HEAD), from the tree manifest the reference
// renders. It reports false for any other path.
func printOnlyFoldHelp(w io.Writer, words []string) bool {
	path := leadingTreeWords(words)
	if !slices.ContainsFunc(cliTreeFlagFolds, func(fold cliTreeFlagFold) bool {
		fields := strings.Fields(fold.New)
		return fold.Only && len(path) > 1 && len(path) <= len(fields) && slices.Equal(fields[:len(path)], path)
	}) {
		return false
	}
	for _, command := range cliTreeManifest(discoverableCliCommands()) {
		if command.Name == words[0] {
			return printManifestHelp(w, command, words[1:])
		}
	}
	return false
}

// cliHelpRenderedByCommand reports today's paths whose help is written by
// hand because the manifest cannot express their shape (rollback, rollouts,
// deploys retry; printManifestHelp).
func cliHelpRenderedByCommand(old string) bool {
	first := strings.Fields(old)[0]
	return first == "rollback" || first == "rollouts" || old == "deploys retry"
}

// printCliTreeHelp writes help for a tree topic from the tree manifest, as
// `<topic> --help` does. A topic the manifest cannot walk falls back to the
// verbs the alias table lists under it.
func printCliTreeHelp(w io.Writer, topic cliTreeTopic) {
	if printTreeManifestHelp(w, topic.Path) {
		return
	}
	name := strings.Join(topic.Path, " ")
	discovery := newCliTreeDiscovery()
	_, _ = fmt.Fprintf(w, "%s\n\nUsage:\n  gregale %s <command> [flags]\n\nCommands:\n", topic.Short, name)
	for _, entry := range discovery.entries(topic.Path) {
		printHelpEntry(w, entry.Name, entry.Short)
	}
	for _, alias := range cliTreeAliases {
		if alias.New != name {
			continue
		}
		if node, ok := discovery.node(alias.Old); ok && len(node.Flags) > 0 {
			printLocalHelpFlags(w, node.Flags, false)
		}
		break
	}
	_, _ = fmt.Fprintf(w, "\nRun 'gregale %s <command> --help' for command details.\nDocs: %s\n", name, docsURL)
}

// cliTreeSpelling returns args in the tree's names: the tree path whose
// rewrite runs exactly args today. It reports false when args already use
// the tree's names or have no tree spelling.
func cliTreeSpelling(args []string) ([]string, bool) {
	// Spelling a command path never reads the linked checkout: an app the
	// path does not name stays unnamed. Prod hunt r102: a flag error's help
	// hint read `app scale <linked app>` for `app other-app scale --bogus`.
	previous := treeSpellingWithoutContext
	treeSpellingWithoutContext = true
	defer func() { treeSpellingWithoutContext = previous }()
	// A tree path rewrites to today's path; it is spelled as that path's
	// tree spelling when the tree has since named it differently.
	rewritten, err := rewriteCliTree(args)
	if err != nil {
		return nil, false
	}
	if slices.Equal(rewritten, args) {
		return cliTreeSpellToday(args)
	}
	if again, err := rewriteCliTree(rewritten); err != nil || !slices.Equal(again, rewritten) {
		return nil, false
	}
	canonical, ok := cliTreeSpellToday(rewritten)
	if !ok && cliTreeKeepsPath(rewritten) {
		// `mcp server readiness` runs `mcp readiness`, which the table
		// names where it is.
		canonical, ok = rewritten, true
	}
	if !ok || slices.Equal(canonical, args) {
		return nil, false
	}
	return canonical, true
}

// cliTreeNounCommand is today's command a noun runs.
func cliTreeNounCommand(noun string) string {
	if old, ok := cliTreeOldPath(noun); ok {
		return strings.Fields(old)[0]
	}
	return noun
}

// cliTreeTopicHidden reports a topic whose commands are hidden for the
// account (ADR-20261023115741): `realtime --help` is unknown while realtime
// is. Only run() asks, so the capability read takes no context.
func cliTreeTopicHidden(topic cliTreeTopic) bool {
	return cliTreePathHidden(topic.Path)
}

// cliTreePathHidden reports whether the tree path names only hidden
// commands. A path below a noun answers for the command it runs. A noun
// answers for everything under it: `sandbox` runs `runs` on its own, and
// holds sessions, templates and jobs of other capabilities, so an account
// with sessions and without code runs (the Free plan) still gets its help.
// Judging the noun by `runs` alone answered "unknown command" for
// `sandbox --help` and `sandbox session create --help` on such an account.
func cliTreePathHidden(path []string) bool {
	hidden := func(old string) bool { return capabilityHiddenForRun(cliPathCapability(old), true) }
	for n := len(path); n > 1; n-- {
		if old, ok := cliTreeOldPath(strings.Join(path[:n], " ")); ok {
			return hidden(old)
		}
	}
	// A verb of the noun's own command (`sandbox list` runs `runs list`) has
	// no table entry: it answers for that verb.
	if own := append([]string{cliTreeNounCommand(path[0])}, path[1:]...); len(own) > 1 {
		if depth := oldPathDepth(own); depth > 1 {
			return hidden(strings.Join(own[:depth], " "))
		}
	}
	if !hidden(cliTreeNounCommand(path[0])) {
		return false
	}
	for _, alias := range cliTreeAliases {
		if strings.HasPrefix(alias.New, path[0]+" ") && !hidden(alias.Old) {
			return false
		}
	}
	return true
}

// cliTreeKeepsPath reports a path of today's under a multi-word identity
// alias (`mcp readiness`): the tree names it as it is.
func cliTreeKeepsPath(path []string) bool {
	for _, alias := range cliTreeAliases {
		words := strings.Fields(alias.New)
		if alias.New == alias.Old && len(words) > 1 && len(words) <= len(path) && slices.Equal(words, path[:len(words)]) {
			return true
		}
	}
	return false
}

// cliTreeSpellPath spells a command path a message names in the tree's
// names, or returns it as it is when the tree has no spelling for it.
func cliTreeSpellPath(path string) string {
	if spelled, ok := cliTreeSpelling(strings.Fields(path)); ok {
		return strings.Join(spelled, " ")
	}
	return path
}

// cliTreeSpellToday spells today's path args in the tree's names.
func cliTreeSpellToday(args []string) ([]string, bool) {
	var candidate []string
	appSlug := len(args) > 1 && args[0] == appSlugFallback && !cliTreeAppVerb(args[1]) && api.ValidAppSlug(args[1])
	switch {
	case appSlug && len(args) == 2:
		candidate = []string{appSlugFallback, "get", args[1]}
	case appSlug && !strings.HasPrefix(args[2], "-"):
		candidate = cliTreeAppSpelling(args[1], args[2:])
	case appSlug:
		return nil, false
	default:
		alias, ok := cliTreeAliasFrom(args)
		if !ok {
			return nil, false
		}
		old := strings.Fields(alias.Old)
		candidate = append(strings.Fields(alias.New), args[len(old):]...)
		if rest := args[len(old):]; len(rest) > 0 {
			if node, ok := lookupCliPath(old); ok && !node.AfterPositionals {
				if verb, ok := cliTreeVerbFor(rest[0], node.Subs); ok && verb != rest[0] {
					candidate[len(strings.Fields(alias.New))] = verb
				}
			}
		}
	}
	if slices.Equal(candidate, args) {
		return nil, false
	}
	if rewritten, err := rewriteCliTree(candidate); err != nil || !slices.Equal(rewritten, args) {
		return nil, false
	}
	return candidate, true
}

// cliTreeHintTerminal reports whether stderr, where the hint goes, is a
// terminal. Tests swap it.
var cliTreeHintTerminal = func() bool { return term.IsTerminal(int(os.Stderr.Fd())) }

// printCliTreeHint names the tree path of a command run by its earlier
// name, on stderr in a terminal; help, --json and --non-interactive runs
// print nothing extra (ADR-20261026145832 step 5).
func printCliTreeHint(w io.Writer, typed []string) {
	if jsonOutput || nonInteractive || !cliTreeHintTerminal() || len(typed) == 0 || typed[0] == "help" || hasHelpFlag(typed) {
		return
	}
	if path, fold, ok := cliTreeFold(typed); ok {
		_, _ = fmt.Fprintf(w, "Tip: 'gregale %s' is now 'gregale %s'; the earlier name keeps working.\n", path, fold)
		return
	}
	spelled, ok := cliTreeSpelling(typed)
	if !ok {
		return
	}
	_, _ = fmt.Fprintf(w, "Tip: 'gregale %s' is now 'gregale %s'; the earlier name keeps working.\n", leadingWords(typed), leadingWords(spelled))
}

// cliTreeAppSpelling spells today's `app <slug> <verb> [<verb>]` as the
// tree's `app <verb> [<verb>] <slug>`, with tcp and udp listeners under
// `app listener`.
func cliTreeAppSpelling(slug string, words []string) []string {
	chain, rest := words[:1], words[1:]
	var family []cliSub
	if command, ok := lookupCliCommand(appSlugFallback); ok {
		if sub, ok := findCliSubcommand(command.Subcommands, words[0]); ok && len(sub.Subcommands) > 0 && len(rest) > 0 {
			if _, nested := findCliSubcommand(sub.Subcommands, rest[0]); nested {
				chain, rest, family = words[:2], words[2:], sub.Subcommands
			}
		}
	}
	tail := append([]string{slug}, rest...)
	if protocol := chain[0]; (protocol == "tcp" || protocol == "udp") && len(chain) == 2 {
		verb := chain[1]
		if standard, ok := cliTreeVerbFor(verb, family); ok {
			verb = standard
		}
		spelled := append([]string{appSlugFallback, "listener", verb}, tail...)
		if protocol == "udp" {
			spelled = append(spelled, "--protocol", "udp")
		}
		return spelled
	}
	return append(append([]string{appSlugFallback}, chain...), tail...)
}

// cliTreeAliasFrom returns the customer alias whose today's path is the
// longest prefix of args. A path the tree keeps (`mcp serve`) matches its
// own alias, and a shortcut keeps its name (`run` is also `sandbox run`).
func cliTreeAliasFrom(args []string) (cliTreeAlias, bool) {
	var best cliTreeAlias
	bestLen := 0
	for _, alias := range cliTreeAliases {
		old := strings.Fields(alias.Old)
		if strings.HasPrefix(alias.New, "admin ") || slices.Contains(cliTreeShortcutCommands, alias.Old) {
			continue
		}
		if len(old) > len(args) || len(old) <= bestLen || !slices.Equal(old, args[:len(old)]) {
			continue
		}
		best, bestLen = alias, len(old)
	}
	// A command two tree verbs run (`ai content-policy get|set`) has no
	// single tree spelling.
	if bestLen > 0 && cliTreeVerbsSharing(best.Old) > 1 {
		return cliTreeAlias{}, false
	}
	return best, bestLen > 0
}

// cliTreeVerbsSharing counts the tree paths that run today's path old.
func cliTreeVerbsSharing(old string) int {
	n := 0
	for _, alias := range cliTreeAliases {
		if alias.Old == old {
			n++
		}
	}
	return n
}

// cliTreeAppVerb reports a word the tree's `app` takes as its verb.
// appTreeOnlyVerb reports `app <verb>` where the verb exists only in the
// tree (`app listener`): today's `app` help would read the verb as a slug and
// its words as positionals, so `--help --all` must take the tree's help
// (agent eval 2026-11-13, ADR-20261112223000).
func appTreeOnlyVerb(path []string) bool {
	if len(path) < 2 || path[0] != appSlugFallback || !cliTreeAppVerb(path[1]) {
		return false
	}
	command, ok := lookupCliCommand(appSlugFallback)
	if !ok {
		return false
	}
	_, today := findCliSubcommand(command.Subcommands, path[1])
	return !today && path[1] != "get" && path[1] != "update"
}

func cliTreeAppVerb(word string) bool {
	if _, _, ok := matchCliTreeAlias([]string{appSlugFallback, word}); ok {
		return true
	}
	if word == "get" || word == "update" || word == "listener" {
		return true
	}
	command, ok := lookupCliCommand(appSlugFallback)
	if !ok {
		return false
	}
	_, ok = findCliSubcommand(command.Subcommands, word)
	return ok
}

// cliTreeHelpRename returns the path help shows in place of today's when
// run() rewrote typed to args: today's path, with the verb it reached, and
// the tree path typed in its place.
func cliTreeHelpRename(typed, args []string) (from, to string, ok bool) {
	if len(typed) > 0 && typed[0] == "help" && len(args) > 0 && args[0] == "help" {
		typed, args = typed[1:], args[1:]
	}
	if slices.Equal(typed, args) {
		// Help reached by an earlier name is spelled in the tree too.
		words := manifestVerbNames(typed[:oldPathDepth(typed)])
		spelled, ok := cliTreeSpelling(words)
		if !ok {
			return "", "", false
		}
		return strings.Join(words, " "), strings.Join(spelled, " "), true
	}
	alias, used, ok := matchCliTreeAlias(typed)
	if !ok {
		return "", "", false
	}
	old := strings.Fields(alias.Old)
	if len(args) < len(old) || !slices.Equal(args[:len(old)], old) {
		return "", "", false
	}
	from, to = alias.Old, alias.New
	if used < len(typed) && len(old) < len(args) && !strings.HasPrefix(typed[used], "-") && typed[used] != args[len(old)] {
		from += " " + args[len(old)]
		to += " " + typed[used]
	}
	return from, to, true
}

// manifestVerbNames spells each verb of today's path by its manifest name,
// as help prints it: `cors ls` reads `cors list` once list takes ls as an
// alias.
func manifestVerbNames(path []string) []string {
	if len(path) == 0 {
		return path
	}
	command, ok := lookupCliCommand(path[0])
	if !ok {
		return path
	}
	out, subs := slices.Clone(path), command.Subcommands
	for i := 1; i < len(out); i++ {
		sub, ok := findCliSubcommand(subs, out[i])
		if !ok {
			break
		}
		out[i], subs = sub.Name, sub.Subcommands
	}
	return out
}

// renameHelpPath spells `gregale <from>` as `gregale <to>` in help text. Its
// "See also" line goes: it points at today's names the tree replaces.
func renameHelpPath(text, from, to string) string {
	lines := strings.SplitAfter(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(line, "See also: ") {
			kept = append(kept, line)
		}
	}
	text = strings.Join(kept, "")
	// A tree path that extends today's (`mcp` → `mcp server`) leaves text
	// already spelled in the tree alone, or it would read `mcp server server`.
	const spelled = "\x00tree\x00"
	extends := regexp.MustCompile(regexp.QuoteMeta("gregale "+to) + `([^a-z0-9-]|$)`)
	if strings.HasPrefix(to, from+" ") {
		text = extends.ReplaceAllStringFunc(text, func(match string) string {
			return spelled + strings.TrimPrefix(match, "gregale "+to)
		})
	}
	pattern := regexp.MustCompile(regexp.QuoteMeta("gregale "+from) + `([^a-z0-9-]|$)`)
	text = pattern.ReplaceAllStringFunc(text, func(match string) string {
		return "gregale " + to + strings.TrimPrefix(match, "gregale "+from)
	})
	return strings.ReplaceAll(text, spelled, "gregale "+to)
}

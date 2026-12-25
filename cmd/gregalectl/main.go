// Command gregalectl is the operator-only companion CLI to gregale
// (issue #911 / ADR-110 PR-6.5).
//
// gregalectl ships the cluster-install surface that operators run by
// hand or wire into bootstrap/ansible:
//
//   - manifest validate|render       — split-box deployment manifest
//   - release bundle|install|reconcile — cluster-shipped release bundle
//   - host-age init|rotate|status    — operator host.age rotation
//   - pki init|status|rotate         — local-dev PKI bootstrap
//   - sign-keys init|rotate|status   — cosign sign keypair (local fs)
//   - node-key init|rotate|status    — per-node CapacityReport keypair
//   - workload-identity init|rotate|status — cluster workload-identity key + JWKS
//   - backup init|unseal-archive-creds|unseal-rclone — backup creds
//   - secrets init|rotate|status|stamp               — post-bootstrap secrets
//   - trusted-publishers stays in `gregale` (account-admin API surface;
//     see PR-6.5 deviation note) — NOT shipped here.
//   - billing credit|refund|consume-credits|postgres, accounts
//     abuse-hold|egress-flows and github webhook-secret moved here from
//     `gregale`: their routes accept only an operator session.
//   - version, completion, man        — internal surface
//
// gregale (the customer-facing CLI) and gregalectl are separate
// binaries built from `cmd/gregale/` and `cmd/gregalectl/` respectively.
// No shared internal package at this PR — duplication is intentional
// (PR-7 may extract cmd/internal/cliutil/).
//
// Exit codes follow docs/faas_ux_spec.md §3.2: 0 ok, 1 user error, 2
// auth, 3 platform/infra.
package main

import (
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/wire"
)

// docsURL is the canonical link printed at the bottom of the usage
// string. Mirrors cmd/gregale/main.go:23 — operator topics land at
// gregale.dev/docs/cli/<topic> until the site splits /cli/ from /operator/.
var docsURL = wire.DocsBaseURL

var usage = `gregalectl — operator companion CLI for cluster install + lifecycle.

Usage:
  gregalectl <command> [flags]

Commands:
  auth         Authenticated operator session (auth login|step-up|status|logout)
  manifest     Validate/render a split-box deployment manifest (manifest validate|render; issue #911 / ADR-110)
  release      Materialise, install, rotate, or reconcile a release bundle (release bundle|install|kgv|reconcile)
  doctor       Read-only diagnostic for the cluster-shipped release bundle (doctor [--node NAME] [--release SHA] [--deep]; PR-4 / ADR-110)
  host-age     Operator host.age rotation (host-age init|rotate|status|prune-previous)
  fleet-seal   Fleet-wide unseal identity (fleet-seal init|migrate|verify)
  break-glass  Incident containment: pause releases, revoke every credential (break-glass pause|resume|status|revoke-credentials)
  seal-domain  Per-reader seal domains (seal-domain init|verify|migrate; ADR 20261022111812)
  pki          Operator local-dev PKI bootstrap (pki init|status|rotate)
  sign-keys    Provision the cosign sign keypair (sign-keys init|rotate|status; --sign-key / --verify-key)
  node-key     Provision the per-node CapacityReport signing keypair (node-key init|rotate|status)
  workload-identity  Provision the cluster workload-identity signing key and JWKS (workload-identity init|rotate|status)
  backup       Operator rclone / archive credentials (backup init|unseal-archive-creds|unseal-rclone)
  secrets      Post-bootstrap secrets init (secrets init|rotate|status|stamp|rekey-progress; PR-X / issue #911 / ADR-110)
  artifact     Publish or verify release-pinned shared artifacts (artifact publish|verify)
  compute-nodes  Compute-node state and release readiness (add|list|show|release-status|drain|activate|retire)
  instances    Authenticated instance recovery (force-park|force-cold-boot|force-restart|wait)
  accounts     Authenticated tenant support and lifecycle controls (list|find|attention|show|360|activity|suspend|restore|revoke-sessions|reset-mfa|revert-email|make-org-owner|object-storage-ceiling|complimentary|abuse-hold|close-sandboxes|egress-flows)
  support-access  Customer-granted support access (request|grants|status|deploy|retry|cancel|rollback|restart)
  billing      Operator billing catalog, credits, refunds, Postgres accounting, reconciliation, and webhook diagnostics
  config       Inspect and safely change hot runtime configuration (list|show|history|set|rollback)
  ai-models    AI models Gregale supplies: suppliers, models, plan allowances and account credit (list|supplier|model|allowances|grant)
  static-egress-ips  Static egress address inventory: node routing and account assignment (list|set|move|remove)
  audit        Correlate operator intents and events by trace ID (audit trace)
  builds       Authenticated recovery for stuck builds (builds sweep-stuck)
  ci           Internal CI planning and metadata (compute disabled)
  jobs         Cross-account job-run diagnosis and guarded cancellation (active|inspect|cancel)
  deployments  Cross-account deployment diagnosis and guarded retry/cancellation (active|inspect|cancel|retry)
  deploy        Provider-neutral node adoption + fleet topology tools (deploy claim|fleet-bundle|prepare-node|join-node|join-fleet|rollback-node|add-node)
  obs           Operator incidents, evidence, context, health, fleet overview, and capacity (obs incidents|evidence|context|health|overview|capacity)
  debug         Operator-side smoke harness for the OTel spans writer (debug otel-smoke; ADR-127 PR-D)
  github        GitHub delivery + Check Run recovery and legacy webhook secrets (status|retry-delivery|retry-check|webhook-secret)
  object-storage  Bucket catalog tools and multipart recovery (headroom|reconcile|hold|accept|multipart-recovery|retry-multipart)
  status        Publish incidents and maintenance (status incident|maintenance ...)
  release-acceptance  Mint and revoke short-lived production acceptance credentials
  journey-fixture  Mint and revoke short-lived keys of the Free/Hobby journey fixture accounts
  promotion-rollout  Inspect readiness and manage signed promotion rollout approvals
  version      Print the CLI version
  completion   Print a shell completion script (bash|zsh|fish|powershell)
  man          Print the gregalectl(1) man page (or gregalectl-<command>(1) with one arg)
  help         Print this usage block

Run 'gregalectl <command> --help' for command details.

Global flags:
  --json         Machine-readable output on every command. Equivalent
                 env: FAAS_JSON=1. Negate with --json=false.
Docs: ` + docsURL + `
`

func main() {
	// Keep the kernel-provided argument vector intact. The global --json
	// parser removes its flag from the slice it receives; release CLI
	// bootstrapping needs the original vector when it re-execs the verified
	// child so that global flags are not lost across the process boundary.
	os.Exit(run(append([]string(nil), os.Args[1:]...)))
}

func init() {
	// Mirror cmd/gregale/main.go:114 — wire.Version into the man-page
	// `.TH GREGALECTL 1 "date" "gregale" "version"` header at process boot.
	gregalectlVersion = wire.Version
}

func run(args []string) int {
	args = applyJSONFlag(args)
	if len(args) == 0 {
		fmt.Print(usage)
		return 0
	}
	if code, handled := maybeBootstrapReleaseCLI(args); handled {
		return code
	}
	switch args[0] {
	case "promotion-rollout":
		return cmdPromotionRollout(args[1:])
	case "version", "--version", "-v":
		if len(args) > 1 && (args[1] == "--help" || args[1] == "-h") {
			PrintUsage(os.Stderr, "usage: gregalectl version", "version")
			return 0
		}
		fmt.Printf("gregalectl %s\n", wire.Version)
		return 0
	case "help", "--help", "-h":
		fmt.Print(usage)
		return 0
	case "completion":
		// Tier A8 / ADR-083. Routes to one of bash|zsh|fish|powershell
		// via cmdCompletion; the dispatcher is in completion.go.
		return cmdCompletion(args[1:])
	case "man":
		// Tier A8 / ADR-083. No arg → gregalectl(1); one arg →
		// gregalectl-<command>(1). Dispatcher is in man.go.
		return cmdMan(args[1:])
	case "manifest":
		// Issue #911 / ADR-110: operator-side manifest loader.
		// `gregalectl manifest validate --file=PATH` runs the
		// canonical validator (pkg/manifest.Validate);
		// `gregalectl manifest render --manifest-file=PATH` runs
		// pkg/renderer.Render (PR-2). The dispatcher is
		// cmdManifestDispatch in commands_manifest.go.
		return cmdManifestDispatch(args[1:])
	case "release":
		// Issue #911 / ADR-110: cluster-shipped release bundle
		// (PR-3). `gregalectl release bundle` materialises the
		// daemon-binary bundle and INSERTs into release_bundles;
		// `gregalectl release install` flips the local
		// /opt/faas/current symlink + stamps applied_at. The
		// dispatcher is cmdReleaseDispatch in commands_release.go.
		return cmdReleaseDispatch(args[1:])
	case dispatchDoctor:
		// PR-4 (issue #911 / ADR-110): read-only cluster diagnostic.
		// Walks the on-disk release tree + the release_bundles +
		// compute_nodes tables and reports drift. Exit 0 healthy,
		// exit 3 drift. NEVER writes. The dispatcher is
		// cmdDoctorDispatch in commands_doctor.go.
		return cmdDoctorDispatch(args[1:])
	case dispatchHostAge:
		// Operator-side host.age rotation (issue #316 / ADR-057).
		// Local fs only — never hits apid.
		return cmdHostAge(args[1:])
	case dispatchFleetSeal:
		return cmdFleetSeal(args[1:])
	case dispatchBreakGlass:
		return cmdBreakGlass(args[1:])
	case dispatchHoneytoken:
		return cmdHoneytoken(args[1:])
	case dispatchObjectStorage:
		return cmdObjectStorage(args[1:])
	case dispatchSealDomain:
		return cmdSealDomain(args[1:])
	case dispatchLiveQuery:
		return cmdLiveQuery(args[1:])
	case dispatchRuntimeSecret:
		return cmdRuntimeSecret(args[1:])
	case dispatchCredentials:
		return cmdCredentials(args[1:])
	case dispatchPKI:
		// Operator-side local-dev PKI bootstrap (ADR-052). Issues
		// /etc/faas/tls/{ca,<daemon>/} material for multi-box mTLS.
		return cmdPKI(args[1:])
	case dispatchSignKeys:
		// Operator-side cosign sign keypair. Writes
		// /etc/faas/secrets/{sign.key, sign-pub.pem}; never hits apid.
		return cmdSignKeys(args[1:])
	case dispatchNodeKey:
		// ADR-053 — operator-side provisioning for the per-node
		// CapacityReport signing keypair. Writes
		// /etc/faas/secrets/vmmd/{node.key (0400), node.pub (0444)}
		// and prints the key_id at init time.
		return cmdNodeKey(args[1:])
	case dispatchWorkloadIdentity:
		// ADR-1141 — cluster workload-identity key, key id and JWKS,
		// written to a local directory Ansible distributes.
		return cmdWorkloadIdentity(args[1:])
	case dispatchBackup:
		// Operator rclone config + log-archive credentials. cmdBackup
		// fans to init / unseal-rclone / unseal-archive-creds. Local
		// fs only — never hits apid.
		return cmdBackup(args[1:])
	case dispatchSecrets:
		// Post-bootstrap secrets init (issue #911 / ADR-110 PR-X).
		// Replaces v1 bootstrap.sh step 11d. cmdSecretsDispatch
		// fans to init / rotate / status. Local fs + optional
		// compute_nodes write — never hits apid.
		return cmdSecretsDispatch(args[1:])
	case dispatchArtifact:
		// Provider-neutral release artifact publication. The release workflow
		// publishes kernel/<firecracker-version> through the exact same OCI
		// storage backend that vmmd reads; node_join verifies it before the
		// compute node is allowed to start.
		return cmdArtifactDispatch(args[1:])
	case dispatchComputeNodes:
		// Node registration/read tools plus authenticated, durable-intent
		// lifecycle mutations. Direct DB writes require --break-glass-db.
		return cmdComputeNodesDispatch(args[1:])
	case dispatchDatabaseNodes:
		// ADR-1027: an authenticated, durable-intent move of a native
		// database between database nodes.
		return cmdDatabaseNodes(args[1:])
	case "release-acceptance":
		return cmdReleaseAcceptanceDispatch(args[1:])
	case "journey-fixture":
		// Plan-specific journey fixture accounts (tests/journeys).
		return cmdJourneyFixtureDispatch(args[1:])
	case "unit-smoke":
		// The unit lane's smoke account and key (ADR-20261122170000).
		return cmdUnitSmokeDispatch(args[1:])
	case dispatchOperatorAuth:
		// Password + TOTP session used by strict provider mutations.
		return cmdOperatorAuthDispatch(args[1:])
	case dispatchInstances:
		// Authenticated, audited recovery through apid's durable
		// operator intents. Direct database/schedd access is available
		// only through the explicit break-glass flag.
		return cmdInstancesDispatch(args[1:])
	case dispatchAccounts:
		// Account support reads use bounded observability projections;
		// mutations require a recent MFA step-up, confirmation, reason,
		// idempotency key, and trace ID through apid.
		return cmdAccountsDispatch(args[1:])
	case dispatchSupportAccess:
		// Customer-granted support access (ADR-20261116163508): requests,
		// grants, and app operations under a grant from the operator session.
		return cmdSupportAccessDispatch(args[1:])
	case dispatchBilling:
		return cmdBillingDispatch(args[1:])
	case dispatchConfig:
		// Runtime configuration reads and hot-only mutations through
		// apid. The CLI refuses apply modes that require a rollout.
		return cmdConfigDispatch(args[1:])
	case dispatchAIModels:
		return cmdAIModels(args[1:])
	case dispatchStaticEgress:
		// ADR-20261128090000: the static egress address inventory.
		return cmdStaticEgressIPs(args[1:])
	case dispatchWAFEmergency:
		// ADR-20261202210153: platform WAF emergency rules, compiled here
		// and written through the hot runtime-configuration path.
		return cmdWAFEmergencyDispatch(args[1:])
	case dispatchFlags:
		// ADR-1700 platform flags: per-account release gates, written
		// through the hot runtime-configuration path with a version check.
		return cmdFlagsDispatch(args[1:])
	case dispatchDocsFeedback:
		// ADR-20261223190000: reports about customer docs pages, read-only.
		return cmdDocsFeedback(args[1:])
	case dispatchAudit:
		// Exact, indexed trace correlation through the read-only operator API.
		return cmdAuditDispatch(args[1:])
	case dispatchBuilds:
		// Authenticated build recovery through apid; direct database
		// mutation is reserved for the reviewed break-glass runbook.
		return cmdBuildsDispatch(args[1:])
	case dispatchJobs:
		// Cross-account job-run incident control through apid. No database
		// connection or customer credential is accepted by this command.
		return cmdJobsDispatch(args[1:])
	case dispatchDeployments:
		// Cross-account deployment incident control through apid. No database
		// connection or customer credential is accepted by this command.
		return cmdDeploymentsDispatch(args[1:])
	case dispatchDeploy:
		// Provider-neutral join-node is the production path. The legacy
		// add-node coordinator remains available for migration and local
		// repository workflows.
		return cmdDeployDispatch(args[1:])
	case dispatchObs:
		// Obs-Meta + Trace-IDs Mega-PR / C8 — operator-side
		// meta-obs and fleet snapshots. All `obs` subcommands dial
		// apid's read-only /v1/admin/obs/* surface (admin scope + MFA +
		// FAAS_ADMIN_EMAILS allowlist), and support human or JSON output.
		return cmdObsDispatch(args[1:])
	case dispatchDebug:
		// ADR-127 PR-D — operator-side smoke harness for the
		// OTel spans writer. `gregalectl debug otel-smoke`
		// POSTs a hand-crafted 3-span ExportTraceServiceRequest
		// to the local gatewayd-public's /v1/otel/v1/traces
		// endpoint and asserts 200 + accepted_spans==3. Future
		// subcommands (capture | decode) reserve the `debug`
		// dispatcher for PR-C follow-ons.
		return cmdDebugDispatch(args[1:])
	case dispatchGithub:
		// Authenticated queue inspection and recovery through apid → githubd.
		// The CLI never receives webhook payloads or opens PostgreSQL.
		return cmdGithubDispatch(args[1:])
	case "status":
		return cmdStatusDispatch(args[1:])
	case "ci":
		return cmdCIDispatch(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "gregalectl: unknown command %q\nRun 'gregalectl help' for usage.\n", args[0])
		return 1
	}
}

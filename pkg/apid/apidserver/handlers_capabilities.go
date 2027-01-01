package apidserver

import (
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
)

const disposableRunsCapabilityKey = "disposable-runs"

// monetizationCapability is the registry entry for API monetization.
const monetizationCapability = "api-monetization"

// mcpGatewayAuthCapability is the registry entry the mcp_gateway_auth flag
// releases.
const mcpGatewayAuthCapability = "mcp-gateway-auth"

// getCapabilities returns the canonical customer capability registry with
// plan entitlement resolved for the authenticated account. It is read-only
// and intentionally does not require MFA so API keys can use it during setup.
func (s *server) getCapabilities(w http.ResponseWriter, r *http.Request, acct state.Account) {
	capabilities, err := api.CapabilitiesForPlan(acct.Plan)
	if err != nil {
		logCustomerFailure(s.log, "resolve customer capabilities", err)
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Available features temporarily unavailable",
			"Gregale could not load the available features for this account.").
			WithHeader("Retry-After", "5").
			WithHint("Retry in a moment; if it continues, contact support."))
		return
	}
	_, capabilities.ConditionalParking = s.store.(state.ConditionalAppParkTransitionStore)
	// Entitlement is only one half of availability. A capability must also be
	// backed by a runtime that is enabled and configured on this control plane;
	// otherwise clients would advertise a feature whose first request returns
	// 501/503.
	for i := range capabilities.Capabilities {
		available := true
		switch capabilities.Capabilities[i].Key {
		case "openapi-contract-preview":
			available = api.ApiContractDiffEnabled()
		case disposableRunsCapabilityKey:
			available = s.executionAPIEnabled && s.executionsEntitled(acct.Plan)
		case "object-storage":
			available = s.object.ObjectStorageProvisioningReady()
		case "github-deploys", "pr-previews":
			// PR previews are built from the same GitHub push/PR pipeline.
			available = s.githubDeploysAvailable != nil && s.githubDeploysAvailable(r.Context())
		case "image-runs":
			// POST /v1/image-runs answers 501 while FAAS_IMAGE_RUNS is off.
			available = s.imageRunsEnabled
		case "crash-snapshots":
			// Hunt 34 H34-16b: listed as available while FAAS_CRASH_SNAPSHOTS
			// was unset and every request answered 501.
			available = s.crashSnapshotsEnabled
		case "production-forks":
			available = s.appForksEnabled
		case "profile-captures":
			// Hunt 34 H34-16: `debug capture` answered "on-demand profiling
			// is not enabled on this installation" while the list said
			// available.
			available = s.profileCaptures.Enabled
		case "release-commands":
			// imaged fails a release command while FAAS_RELEASE_PHASE_ENABLED
			// is off, so it is advertised only when apid says it is on.
			available = !s.releasePhaseOff
		case "outbound-integrations", "workload-identity":
			// The outbound relay authenticates the instance with a
			// vmmd-signed workload-identity token. ADR-1141 provisioning
			// installs apid's cluster JWKS with vmmd's key; without it every
			// relay call is answered 503, so the feature is not advertised
			// (found in production 2026-11-09). Pull leases are not gated
			// here: they also accept API keys with queues:consume, which work
			// without workload identity (ADR-20261110120000).
			available = s.workloadVerifier != nil
			if flagKey, ok := platformflags.FlagForCapability(capabilities.Capabilities[i].Key); ok {
				available = available && s.platformFlagFor(flagKey, flagSubject(r, acct))
			}
		case "app-tasks", "interactive-app-sessions", "tcp-listeners", "udp-listeners", dataAPICapability, api.ManagedValkeyCapability, "ai-access-tokens":
			// Prod findings 2026-11-15 #25: these were listed as available
			// while their runtime was off and every request was refused.
			available = s.capabilityRuntimeReady(capabilities.Capabilities[i].Key)
			if flagKey, ok := platformflags.FlagForCapability(capabilities.Capabilities[i].Key); ok {
				available = available && s.platformFlagFor(flagKey, flagSubject(r, acct))
			}
		case "realtime", "realtime-access", "realtime-channels", "realtime-connections", "realtime-occupancy",
			"realtime-publishers", "realtime-push", "realtime-tickets", "realtime-workers":
			// The realtime routes decide by realtime node, preview rollout,
			// daemon switch and per-feature flag; the registry used to check
			// only the capability flag, so gregale_context and the CLI
			// offered features whose routes answered 404 (2026-11-22).
			available, _ = s.realtime.CapabilityAvailable(r, acct, capabilities.Capabilities[i].Key)
		case "custom-domains":
			// production-us hunt #8: with ADR-520 on-demand TLS off, a
			// customer hostname can never obtain a certificate or reach
			// the Cloudflare-fronted edge, yet the feature was advertised.
			available = api.CustomDomainTLSOnDemand()
		case desktopRunsCapability:
			// A beta, so it is listed, unlike the internal sandbox
			// switches: the list has to say what the routes do.
			available = s.sandboxAPI != nil && (s.sandboxAPI.DesktopRuns || s.sandboxAPI.BrowserRuns)
			if flagKey, ok := platformflags.FlagForCapability(capabilities.Capabilities[i].Key); ok {
				available = available && s.platformFlagFor(flagKey, flagSubject(r, acct))
			}
		default:
			// ADR-998, ADR-1700: a capability released by a platform flag
			// is available only to the accounts the flag includes.
			if flagKey, ok := platformflags.FlagForCapability(capabilities.Capabilities[i].Key); ok {
				available = s.platformFlagFor(flagKey, flagSubject(r, acct))
			}
		}
		// ADR-20261023115741: with the capability gate installed, every
		// capability's flag also decides availability for this account.
		if s.capGate != nil && !s.capGate.Enabled(capabilities.Capabilities[i].Key, flagSubject(r, acct)) {
			available = false
		}
		applyCapabilityRuntimeAvailability(&capabilities.Capabilities[i], available)
		// Name the host only when it is what is missing; a preview flag that
		// is off keeps the generic detail.
		if c := &capabilities.Capabilities[i]; c.Key == "ai-access-tokens" && c.UnavailableReason == api.CapabilityUnavailableRuntime && !s.aiAccessTokenHostEnabled {
			c.UnavailableDetail = aiAccessTokenHostOffDetail
		}
	}
	applyParentRuntimeAvailability(capabilities.Capabilities)
	capabilities.HiddenCapabilities = s.accountHiddenCapabilities(r, acct)
	writeJSON(w, http.StatusOK, capabilities)
}

// accountHiddenCapabilities is the hidden list of an account's capability
// view: the capability gate's, the realtime preview's, API monetization's and
// the MCP gateway commands'.
func (s *server) accountHiddenCapabilities(r *http.Request, acct state.Account) []string {
	subject := flagSubject(r, acct)
	hidden := withMonetizationVisibility(mergeHiddenCapabilities(s.hiddenCapabilities(subject),
		s.realtime.PreviewHiddenCapabilities(acct.ID)), s.apiMonetizationFor(acct.ID))
	// The CLI shows `mcp auth`, `keys`, `insights` and `replay` from this
	// (ADR-20261122194324). apid refuses their policies when the flag is off,
	// so the view hides them then, with or without the capability gate; with
	// the gate, its parent (mcp-hosting) and plan rules can hide them too.
	if !s.platformFlagFor(platformflags.MCPGatewayAuth, subject) {
		hidden = mergeHiddenCapabilities(hidden, []string{mcpGatewayAuthCapability})
	}
	// The CLI shows `environment branch` from this. apid refuses branches
	// while environment_branches_enabled is off, whatever the flag says.
	if !s.environmentBranchesEnabled() {
		hidden = mergeHiddenCapabilities(hidden, []string{environmentBranchesCapability})
	}
	return mergeHiddenCapabilities(hidden, s.sandboxSwitchesHidden())
}

// Sandbox checkpoints and named volumes (ADR-20261209094558) are internal
// capabilities with flags of their own, and their routes also answer
// sandbox_unsupported while apid's switch is off. Desktop runs
// (ADR-20261215080439 amendment 4) answer sandbox_desktop_run_unavailable
// while FAAS_SANDBOX_DESKTOP_RUNS is off, and one-call browser runs
// (ADR-20261223230500 §6) while FAAS_SANDBOX_BROWSER_RUNS is. The view hides them then too, so
// the CLI and the MCP server drop their commands and tools.
const (
	sandboxCheckpointsCapability     = "sandbox-checkpoints"
	sandboxNamedVolumesCapability    = "sandbox-named-volumes"
	sandboxCodeInterpreterCapability = "sandbox-code-interpreter"
	sandboxUbuntuCapability          = "sandbox-ubuntu"
	desktopRunsCapability            = "desktop-runs"
	browserRunsCapability            = "browser-runs"
	sandboxToolsCapability           = "sandbox-tools"

	sandboxPrivateNetworkingCapability = "sandbox-private-networking"
)

func (s *server) sandboxSwitchesHidden() []string {
	h := s.sandboxAPI
	var hidden []string
	if h == nil || !h.Persistent || !h.Checkpoints {
		hidden = append(hidden, sandboxCheckpointsCapability)
	}
	if h == nil || !h.Persistent || !h.NamedVolumes {
		hidden = append(hidden, sandboxNamedVolumesCapability)
	}
	if !s.appVolumesOn() {
		hidden = append(hidden, appVolumesCapability)
	}
	// ADR-20261027090013 step 14: the preset needs its published image.
	if h == nil || h.CodeInterpreterImage == "" {
		hidden = append(hidden, sandboxCodeInterpreterCapability)
	}
	// ADR-20261128180407 amendment 8: so does Ubuntu, unless it is a platform base.
	if h == nil || !h.UbuntuBase && h.UbuntuImage == "" {
		hidden = append(hidden, sandboxUbuntuCapability)
	}
	// ADR-20261225075804 amendment 2: one flag for the three kinds of access,
	// each with its own switch.
	if h == nil || !h.PrivateApps && !h.PrivateCallers && !h.PrivateGroups {
		hidden = append(hidden, sandboxPrivateNetworkingCapability)
	}
	if h == nil || !h.DesktopRuns && !h.BrowserRuns {
		hidden = append(hidden, desktopRunsCapability)
	}
	if h == nil || !h.BrowserRuns {
		hidden = append(hidden, browserRunsCapability)
	}
	// ADR-20261218142233: tools ride on checkpoints.
	if h == nil || !h.Persistent || !h.Checkpoints || !h.Tools {
		hidden = append(hidden, sandboxToolsCapability)
	}
	return hidden
}

// withMonetizationVisibility makes the view say what the routes do. A
// monetization route needs both the capability gate (capabilityAllowed,
// which hides api-monetization through hiddenCapabilities when its flag is
// off) and apiMonetizationFor (runtime switch or api_monetization flag), so
// the capability is hidden when either refuses, with or without the gate.
// The CLI shows the selling commands from this (ADR-20261020170649).
func withMonetizationVisibility(hidden []string, released bool) []string {
	if released {
		return hidden
	}
	return mergeHiddenCapabilities(hidden, []string{monetizationCapability})
}

// openAPIHidden leaves the operator routes and the capabilities off by
// default (off for an account no rule names) out of the anonymous spec and
// /docs, so they document what every account gets (ADR-20261023115741).
func (s *server) openAPIHidden() (string, func(path string) bool) {
	if s.capGate == nil {
		return "", nil
	}
	catalog, err := productcap.Load()
	if err != nil {
		return "", nil
	}
	var hidden []string
	set := map[string]bool{}
	for _, capability := range catalog.Capabilities {
		if !s.capGate.ReleasedByDefault(capability.ID) {
			hidden = append(hidden, capability.ID)
			set[capability.ID] = true
		}
	}
	gate := s.capGate
	return strings.Join(hidden, ","), func(path string) bool { return gate.SpecHidden(path, set) }
}

// hiddenCapabilities lists every catalog capability whose flag, or an
// ancestor's, is off for the subject, so clients can hide what apid hides.
func (s *server) hiddenCapabilities(subject platformflags.Subject) []string {
	if s.capGate == nil {
		return nil
	}
	catalog, err := productcap.Load()
	if err != nil {
		return nil
	}
	var hidden []string
	for _, capability := range catalog.Capabilities {
		if !s.capGate.Enabled(capability.ID, subject) {
			hidden = append(hidden, capability.ID)
		}
	}
	return hidden
}

// mergeHiddenCapabilities appends extra to hidden, skipping duplicates, so
// capabilities hidden by a rollout outside the flag gate are hidden too.
func mergeHiddenCapabilities(hidden, extra []string) []string {
	for _, id := range extra {
		if !slices.Contains(hidden, id) {
			hidden = append(hidden, id)
		}
	}
	return hidden
}

// capabilityRuntimeReady reports whether this control plane runs what a
// capability's requests need: the app-task API gate, tcpd/udpd at the edge,
// or the managed PostgreSQL bindings the Data API is set up from
// (configurePipelineDataAPI).
func (s *server) capabilityRuntimeReady(key string) bool {
	switch key {
	case "app-tasks":
		return s.appTaskAPIEnabled
	case "interactive-app-sessions":
		// `app exec -it`, cp, port-forward and postgres connect need
		// FAAS_INTERACTIVE_APP_TASKS on top of the app-task API; they were
		// listed under app-tasks while every session was refused with 501.
		return s.appTaskAPIEnabled && s.interactiveAppTasksEnabled
	case "tcp-listeners":
		return s.tcpListenersEnabled
	case "udp-listeners":
		return s.udpListenersEnabled
	case "ai-access-tokens":
		return s.aiAccessTokenHostEnabled
	case dataAPICapability:
		return s.managedPostgres != nil && s.managedPostgresBindings != nil && s.notif != nil
	case api.ManagedValkeyCapability:
		// Agent eval 2026-11-23: a release converge dropped the private TCP
		// listener, yet managed Redis stayed listed and redis create kept
		// making caches no app could reach.
		return s.privateServiceTCPEnabled()
	}
	return true
}

// applyParentRuntimeAvailability marks a capability unavailable when an
// ancestor in the catalog is unavailable on this installation: bucket CORS,
// versioning, lifecycle and the rest were listed as available while
// object-storage itself was not, and every one of their requests failed
// (prod hunt 2026-11-21). Only the runtime reason is inherited; a child's
// own plan list still decides plan access.
func applyParentRuntimeAvailability(capabilities []api.CapabilityStatus) {
	catalog, err := productcap.Load()
	if err != nil {
		return
	}
	parent := make(map[string]string, len(catalog.Capabilities))
	for _, c := range catalog.Capabilities {
		parent[c.ID] = c.Parent
	}
	runtimeOff := map[string]bool{}
	for _, c := range capabilities {
		if !c.Enabled && c.UnavailableReason == api.CapabilityUnavailableRuntime {
			runtimeOff[c.Key] = true
		}
	}
	for i := range capabilities {
		for id, depth := parent[capabilities[i].Key], 0; id != "" && depth < 8; id, depth = parent[id], depth+1 {
			if runtimeOff[id] {
				applyCapabilityRuntimeAvailability(&capabilities[i], false)
				break
			}
		}
	}
}

// Plan restrictions take precedence when both gates deny access. Runtime
// readiness describes the existing installation gate, not a health guarantee.
func applyCapabilityRuntimeAvailability(capability *api.CapabilityStatus, available bool) {
	if !capability.Enabled || available {
		return
	}
	capability.Enabled = false
	capability.UnavailableReason = api.CapabilityUnavailableRuntime
	capability.UnavailableDetail = runtimeUnavailableDetail(capability.Key)
}

// aiAccessTokenHostOffDetail explains AI access tokens on an installation
// whose edge does not serve the AI gateway's public host (prod hunt
// 2026-11-28: ai.gregale.dev answered "No such app").
const aiAccessTokenHostOffDetail = "The AI gateway's public host is not enabled on this Gregale installation, so an AI access token cannot be used from outside it. " +
	"Apps on Gregale reach the AI gateway without one. Contact support if you need access from elsewhere."

// runtimeUnavailableDetail explains a capability this installation does not
// run. Public TCP and UDP listeners are easy to confuse with private TCP
// between a customer's own apps: an agent read "tcp-listeners unavailable"
// as "private TCP is off", told the user managed Redis could not work and to
// contact support, while managed Redis was available (agent eval 2026-11-24).
func runtimeUnavailableDetail(key string) string {
	switch key {
	case "tcp-listeners":
		return "Public TCP ports at the edge are not enabled on this Gregale installation. " +
			"This is not about private TCP between your own apps (managed Redis, <name>.svc.gregale addresses), which has its own availability: check managed-redis and internal-services. " +
			"Contact support if you need a public port."
	case "udp-listeners":
		return "Public UDP ports at the edge are not enabled on this Gregale installation. " +
			"This is not about traffic between your own apps. Contact support if you need a public port."
	}
	return "This feature is not available on this Gregale installation right now. Contact support for availability."
}

// publicListenerUnavailableProblem refuses a new public TCP or UDP listener on
// an installation whose edge does not run them. Existing listeners can still
// be read, disabled and removed.
func publicListenerUnavailableProblem(capability string) *api.Problem {
	return api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented, "Public listeners are not available", runtimeUnavailableDetail(capability))
}

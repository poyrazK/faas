package sandboxes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/labels"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// createBody is a create request plus the fields later rollout steps add
// (ADR-20261027090013 §3), so a client that sends one learns which, instead
// of an unknown-field error.
type createBody struct {
	api.CreateSandboxRequest
	Manifest json.RawMessage `json:"manifest"`
	Env      json.RawMessage `json:"env"`
	// desktop marks a create that named preset desktop: a preset session on
	// the shared desktop base (ADR-20261124075005 amendment 2).
	desktop bool
	// platform marks a session the platform starts for itself (a promotion
	// repair): it records no creator key and is not held to the caller's
	// agent budget (ADR-20261209153953 §1, §4).
	platform bool
	// Only job admission pins a build. Ordinary sessions follow the live template.
}

// notYet names each field sessions do not take yet, and what to use.
var notYet = []struct {
	field  string
	get    func(createBody) json.RawMessage
	detail string
}{
	{"manifest", func(b createBody) json.RawMessage { return b.Manifest }, "manifests are not available yet; write files once the session is ready"},
	{"env", func(b createBody) json.RawMessage { return b.Env }, "session environment is not available yet"},
}

// admission checks a create request against the plan and returns the
// session to admit.
func (h *Handler) admission(ctx context.Context, acct state.Account, body createBody) (agentstore.SandboxAdmission, *api.Problem) {
	idx := acct.Plan.PlanIndex()
	if api.SandboxMaxLifetimeSec[idx] == 0 {
		return agentstore.SandboxAdmission{}, api.ErrAgentLimit(acct.Plan, "SandboxMaxLifetimeSec", 0, 1)
	}
	for _, f := range notYet {
		if raw := f.get(body); len(raw) > 0 && string(raw) != "null" {
			return agentstore.SandboxAdmission{}, api.ErrSandboxUnsupported(f.field, f.detail)
		}
	}
	in := body.CreateSandboxRequest
	if prob := planFeatureLimit(acct.Plan, in); prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	if _, reserved := in.Labels[repairSession]; reserved {
		return agentstore.SandboxAdmission{}, api.ErrValidation("the label is reserved for Gregale")
	}
	a := agentstore.SandboxAdmission{AccountID: acct.ID, Kind: in.Kind, Preset: in.Preset, Labels: in.Labels,
		QueuedMax: api.AgentRunQueuedPerAccount[idx]}
	if !body.platform {
		a.CreatedByKeyID = creatorKeyID(ctx)
	}
	if in.SnapshotID != "" {
		id, err := uuid.Parse(in.SnapshotID)
		if err != nil {
			return a, api.ErrValidation("snapshot_id must be a sandbox snapshot ID")
		}
		a.WorkspaceSnapshotID = id.String()
	}
	// proxyCountry is the named egress proxy's country, whose locale and
	// timezone are the session's defaults (ADR-20261204171327 §2).
	var proxyCountry string
	checks := []func() *api.Problem{
		func() *api.Problem { return h.validKind(acct.Plan, &a) },
		func() *api.Problem {
			return validPreset(acct.Plan, h.ephemeralShape(acct.Plan), &a, in.Image, in.Template, in.RAMMB)
		},
		func() *api.Problem { return validShape(acct.Plan, h.ephemeralShape(acct.Plan), &a, in) },
		func() *api.Problem { return validImageSource(in) },
		func() *api.Problem { return validTenant(&a, in.Tenant) },
		func() *api.Problem { return validNetwork(&a, in.Network, h.WebNetwork) },
		func() *api.Problem { return h.applyEgress(ctx, acct, &a, in.Network, egressFrom{}) },
		func() *api.Problem { return h.applyEgressProxy(ctx, acct, &a, in.Network, &proxyCountry) },
		func() *api.Problem { return h.applyStaticEgress(ctx, acct, &a, in.Network) },
		func() *api.Problem { return h.validPorts(acct, &a, in.Ports) },
		func() *api.Problem { return h.validBrowser(acct, &a, in) },
		func() *api.Problem {
			return validDesktop(acct, h.ephemeralShape(acct.Plan), &a, in, body.desktop, h.PreviewDomain != "")
		},
		func() *api.Problem { return h.validBrowserProfile(ctx, acct, &a, in.BrowserProfile) },
		func() *api.Problem { return h.validDesktopProfile(acct, &a, in.DesktopProfile, body.desktop) },
		func() *api.Problem { return h.validRecord(acct, &a, in.Record) },
		func() *api.Problem { return validMaxActions(acct.Plan, &a, in.MaxActions) },
		func() *api.Problem {
			return validLocale(&a, sessionLocaleInput{Locale: in.Locale, Timezone: in.Timezone, Geolocation: in.Geolocation}, proxyCountry)
		},
		func() *api.Problem {
			return validDevice(&a, sessionDeviceInput{Device: in.Device, Viewport: in.Viewport, UserAgent: in.UserAgent})
		},
		func() *api.Problem { return validCaptureBodies(acct.Plan, &a, in.CaptureBodies) },
		func() *api.Problem { return validPaymentFrames(&a, in.AllowPaymentFrames) },
		func() *api.Problem { return h.validSignedRequests(acct.Plan, &a, in.SignedRequests) },
		func() *api.Problem { return validDialogs(&a, in.Dialogs) },
		func() *api.Problem {
			return h.validRequestRules(&a, api.SandboxBrowserRequestRules{RequestRules: in.RequestRules, BlockResourceTypes: in.BlockResourceTypes})
		},
		func() *api.Problem { return h.validDocker(acct.Plan, h.ephemeralShape(acct.Plan), &a, in) },
		func() *api.Problem {
			if body.platform {
				return nil // The platform's own sessions run its own code.
			}
			return h.applyPackages(ctx, acct, &a, in.Packages)
		},
		func() *api.Problem { return h.validVolumes(acct, &a, in.Volumes) },
		func() *api.Problem { return h.validPausedRetention(&a, in.PausedRetentionS) },
		func() *api.Problem { return resourcelabels.Problem(labels.Change{Set: in.Labels}.Validate()) },
	}
	for _, check := range checks {
		if prob := check(); prob != nil {
			return a, prob
		}
	}
	if !body.platform {
		if prob := h.budgetGate(ctx, acct); prob != nil {
			return a, prob
		}
		caps, prob := h.creatorCaps(ctx, acct)
		if prob != nil {
			return a, prob
		}
		a.Caps = caps
	}
	if a.Kind == api.SandboxKindPersistent {
		// A persistent session has no lifetime (ADR-20261122132055 §1): its
		// expires_at is when it next pauses, which agentd moves on resume.
		if in.LifetimeS != 0 {
			return a, api.ErrValidation("a persistent session has no lifetime_s; it pauses after SandboxPersistentRunMaxSec of running")
		}
		// Nor an idle timeout: it pauses after the plan's
		// SandboxPersistentIdlePauseSec without calls.
		if in.IdleTimeoutS != 0 {
			return a, api.ErrValidation("a persistent session has no idle_timeout_s; it pauses after SandboxPersistentIdlePauseSec without calls")
		}
		in.LifetimeS = api.SandboxPersistentRunMaxSec[idx]
	}
	idle, lifetime, prob := bounds(acct.Plan, in.IdleTimeoutS, in.LifetimeS, a.Kind == api.SandboxKindPersistent)
	if prob != nil {
		return a, prob
	}
	// The lifetime counts from the claim that starts the session; until
	// then ExpiresAt is how long it may wait in the queue.
	a.IdleTimeoutSec, a.LifetimeSec, a.ExpiresAt = idle, lifetime, h.now().UTC().Add(time.Duration(lifetime)*time.Second)
	return a, nil
}

// validMaxActions admits a session's own action cap (ADR-20261203195815
// §4): 1 to the plan's SandboxBrowserActionsMax, on a session that runs
// actions.
func validMaxActions(plan api.Plan, a *agentstore.SandboxAdmission, n int) *api.Problem {
	limit := api.SandboxBrowserActionsMax[plan.PlanIndex()]
	switch {
	case n == 0:
		return nil
	case !a.Browser && a.Preset != api.SandboxPresetDesktop:
		return api.ErrValidation("max_actions goes with browser: true or preset desktop")
	case n < 1:
		return api.ErrValidation(fmt.Sprintf("max_actions must be at least 1; got %d", n))
	case n > limit:
		return api.ErrAgentLimit(plan, "SandboxBrowserActionsMax", limit, n)
	}
	a.MaxActions = n
	return nil
}

// validPorts checks the ports exposed at create as the ports route does,
// each once and at most the plan's SandboxExposedPortsMax.
func (h *Handler) validPorts(acct state.Account, a *agentstore.SandboxAdmission, ports []api.ExposeSandboxPortRequest) *api.Problem {
	if len(ports) == 0 {
		return nil
	}
	if h.PreviewDomain == "" {
		return api.ErrSandboxPreviewsOff()
	}
	max := api.SandboxExposedPortsMax[acct.Plan.PlanIndex()]
	if len(ports) > max {
		return api.ErrAgentLimit(acct.Plan, "SandboxExposedPortsMax", max, len(ports))
	}
	seen := make(map[int]bool, len(ports))
	for _, p := range ports {
		if p.Visibility == "" {
			p.Visibility = api.SandboxPortPrivate
		}
		if prob := portRequestProblem(acct, p); prob != nil {
			return prob
		}
		if p.WantsTCP() {
			return api.ErrSandboxUnsupported("ports[].tcp", "expose a public TCP port once the session is up, with POST /v1/sandboxes/{id}/ports")
		}
		if p.Hostname != nil {
			return api.ErrSandboxUnsupported("ports[].hostname", "choose a port's hostname once the session is up, with POST /v1/sandboxes/{id}/ports")
		}
		if seen[p.Port] {
			return api.ErrValidation(fmt.Sprintf("port %d is listed twice", p.Port))
		}
		seen[p.Port] = true
		port := agentstore.SandboxPort{Port: p.Port, Visibility: p.Visibility}
		list, prob := h.allowedIPs(acct, p.AllowedIPs)
		if prob != nil {
			return prob
		}
		if list != nil {
			port.AllowedIPs = *list
		}
		a.Ports = append(a.Ports, port)
	}
	return nil
}

// validBrowser admits browser: true (ADR-20261116182615 §1) for a preset
// session with SandboxBrowserRAMMBMin, where the operator turned it on, and
// exposes the browser's DevTools port privately with the session when
// previews are on. It runs after validPreset and validPorts.
func (h *Handler) validBrowser(acct state.Account, a *agentstore.SandboxAdmission, in api.CreateSandboxRequest) *api.Problem {
	switch {
	case !in.Browser:
		return nil
	case !h.Browser:
		return api.ErrSandboxUnsupported("browser", "the sandbox browser is not on for this control plane yet; start it with gregale-browser in the session")
	case in.Image != "" || in.Template != "":
		return api.ErrValidation("browser goes with a preset session, not an image or template")
	case a.RAMMB < api.SandboxBrowserRAMMBMin:
		return api.ErrValidation(fmt.Sprintf("browser needs ram_mb of at least %d; got %d", api.SandboxBrowserRAMMBMin, a.RAMMB))
	}
	a.Browser = true
	if h.PreviewDomain == "" {
		return nil
	}
	for _, p := range a.Ports {
		if api.IsSandboxBrowserControlPort(p.Port) && p.Visibility == api.SandboxPortPublic {
			return privateControlPortProblem()
		}
	}
	if hasPort(a.Ports, api.SandboxBrowserCDPPort) {
		return nil
	}
	if max := api.SandboxExposedPortsMax[acct.Plan.PlanIndex()]; len(a.Ports) >= max {
		return api.ErrAgentLimit(acct.Plan, "SandboxExposedPortsMax", max, len(a.Ports)+1)
	}
	a.Ports = append(a.Ports, agentstore.SandboxPort{Port: api.SandboxBrowserCDPPort, Visibility: api.SandboxPortPrivate})
	return nil
}

// validImageSource checks pull and registry_auth, which only an image
// session takes. imagerun checks the credential's fields.
func validImageSource(in api.CreateSandboxRequest) *api.Problem {
	if in.Image == "" && (in.Pull != "" || in.RegistryAuth != nil) {
		return api.ErrValidation("pull and registry_auth go with image")
	}
	if in.Pull != "" && in.Pull != api.ImageRunPullMissing && in.Pull != api.ImageRunPullAlways {
		return api.ErrValidation(`pull must be "missing" or "always"`)
	}
	return nil
}

func (h *Handler) validKind(plan api.Plan, a *agentstore.SandboxAdmission) *api.Problem {
	switch a.Kind {
	case "", api.SandboxKindEphemeral:
		a.Kind = api.SandboxKindEphemeral
		return nil
	case api.SandboxKindPersistent:
		// ADR-20261122132055: on once agentd, schedd and vmmd serve them.
		if !h.Persistent {
			return api.ErrSandboxUnsupported("kind", "persistent sessions are not available on this platform yet; use ephemeral")
		}
		max := api.SandboxPersistentMax[plan.PlanIndex()]
		if max == 0 {
			return api.ErrAgentLimit(plan, "SandboxPersistentMax", 0, 1)
		}
		a.PersistentMax = max
		return nil
	}
	return api.ErrValidation("kind must be ephemeral or persistent")
}

// ephemeralShape is the operator's ephemeral caps for plan
// (ADR-20261128180407 §3), or the defaults.
func (h *Handler) ephemeralShape(plan api.Plan) api.SandboxEphemeralShape {
	if h.EphemeralShape == nil {
		return api.SandboxEphemeralShapeFor(plan, false, api.SandboxEphemeralShapePlan{})
	}
	return h.EphemeralShape(plan)
}

// validShape checks a persistent session's vCPUs and workspace volume
// (ADR-20261122132055 §4, §5). An ephemeral session takes no volume, and
// takes vcpu only while the operator's ephemeral shape is enabled
// (ADR-20261128180407 §3).
func validShape(plan api.Plan, shape api.SandboxEphemeralShape, a *agentstore.SandboxAdmission, in api.CreateSandboxRequest) *api.Problem {
	idx := plan.PlanIndex()
	if a.Kind != api.SandboxKindPersistent {
		return validEphemeralShape(plan, shape, a, in)
	}
	if in.SnapshotID != "" {
		// Its /workspace is its volume, which a workspace archive does not
		// seed; schedd refuses a start with both.
		return api.ErrValidation("snapshot_id starts ephemeral sessions only; a persistent session keeps its files on its volume")
	}
	volume := in.VolumeGB
	if volume == 0 {
		volume = min(api.SandboxVolumeDefaultGB, api.SandboxVolumeMaxGB[idx])
	}
	switch max := api.SandboxPersistentVCPUMax[idx]; {
	case in.VCPU < 0:
		return api.ErrValidation(fmt.Sprintf("vcpu must be at least 1; got %d", in.VCPU))
	case in.VCPU > max:
		return api.ErrAgentLimit(plan, "SandboxPersistentVCPUMax", max, in.VCPU)
	case volume < 1:
		return api.ErrValidation(fmt.Sprintf("volume_gb must be at least 1; got %d", volume))
	case volume > api.SandboxVolumeMaxGB[idx]:
		return api.ErrAgentLimit(plan, "SandboxVolumeMaxGB", api.SandboxVolumeMaxGB[idx], volume)
	}
	a.VCPU, a.VolumeGB = in.VCPU, volume
	return nil
}

// validEphemeralShape checks an ephemeral session's vcpu: refused while the
// operator's shape is disabled, as before ADR-20261128180407, and within its
// VCPUMax once enabled. 0 takes the plan's default.
func validEphemeralShape(plan api.Plan, shape api.SandboxEphemeralShape, a *agentstore.SandboxAdmission, in api.CreateSandboxRequest) *api.Problem {
	switch {
	case in.VolumeGB != 0 && shape.Enabled:
		return api.ErrValidation("volume_gb sizes persistent sessions only")
	case in.VolumeGB != 0:
		return api.ErrValidation("vcpu and volume_gb size persistent sessions only")
	case in.VCPU == 0:
		if shape.Enabled {
			// The plan's default vCPUs, within the operator's cap.
			a.VCPU = min(api.AgentRunVCPUMax[plan.PlanIndex()], shape.VCPUMax)
		}
		return nil
	case !shape.Enabled:
		return api.ErrValidation("vcpu and volume_gb size persistent sessions only")
	case in.VCPU < 0:
		return api.ErrValidation(fmt.Sprintf("vcpu must be at least 1; got %d", in.VCPU))
	case in.VCPU > shape.VCPUMax:
		return api.ErrAgentLimit(plan, shape.VCPULimitName(), shape.VCPUMax, in.VCPU)
	}
	a.VCPU = in.VCPU
	return nil
}

// validPreset resolves the preset and the session's RAM: the preset's
// default within the ephemeral shape's RAMMBMax (AgentRunRAMMBMax unless the
// operator raised it, ADR-20261128180407 §3) or the plan's
// SandboxPersistentRAMMBMax, or ram_mb in steps of 512 MB. A session from a
// seller image or a template names no preset and defaults to
// SandboxImageDefaultRAMMB.
func validPreset(plan api.Plan, shape api.SandboxEphemeralShape, a *agentstore.SandboxAdmission, image, template string, ramMB int) *api.Problem {
	max := shape.RAMMBMax
	if a.Kind == api.SandboxKindPersistent {
		max = api.SandboxPersistentRAMMBMax[plan.PlanIndex()]
	}
	defaultRAM := api.SandboxImageDefaultRAMMB
	switch {
	case image != "" && template != "":
		return api.ErrValidation("name one of preset, image or template")
	case image != "":
		if a.Preset != "" && a.Preset != api.SandboxPresetImage {
			return api.ErrValidation("name one of preset, image or template")
		}
		a.Preset = api.SandboxPresetImage
	case template != "":
		if a.Preset != "" && a.Preset != api.SandboxPresetTemplate {
			return api.ErrValidation("name one of preset, image or template")
		}
		a.Preset = api.SandboxPresetTemplate
	case a.Preset == api.SandboxPresetUbuntu, a.Preset == api.SandboxPresetDesktop:
		// Only platformImage lets ubuntu through as a preset, with the
		// Ubuntu base on (ADR-20261128180407 amendment 2), and only desktop
		// lets desktop through, with the desktop base on (ADR-20261124075005
		// amendment 2).
	default:
		preset, ok := agentpresets.Lookup(a.Preset)
		if !ok {
			return api.ErrValidation("preset must be one of " + strings.Join(agentpresets.Names(), ", ") + ", or name an image")
		}
		defaultRAM = preset.DefaultRAMMB
	}
	if ramMB == 0 {
		ramMB = min(defaultRAM, max)
	}
	switch {
	case ramMB < api.AgentRunRAMMBMin || ramMB%api.AgentRunRAMMBMin != 0:
		return api.ErrValidation(fmt.Sprintf("ram_mb must be a multiple of %d from %d; got %d", api.AgentRunRAMMBMin, api.AgentRunRAMMBMin, ramMB))
	case ramMB > max:
		limit := shape.RAMLimitName()
		if a.Kind == api.SandboxKindPersistent {
			limit = "SandboxPersistentRAMMBMax"
		}
		return api.ErrAgentLimit(plan, limit, max, ramMB)
	}
	a.RAMMB = ramMB
	return nil
}

func validTenant(a *agentstore.SandboxAdmission, tenant string) *api.Problem {
	if tenant == "" {
		return nil
	}
	id, err := uuid.Parse(tenant)
	if err != nil {
		return api.ErrValidation("tenant must be a platform tenant ID")
	}
	a.TenantID = id.String()
	return nil
}

// validNetwork takes none or registries (the default), and web where the
// operator turned it on: it needs the tenant egress gateway
// (ADR-20261112121456).
func validNetwork(a *agentstore.SandboxAdmission, n *api.SandboxNetwork, web bool) *api.Problem {
	a.NetworkMode = api.SandboxNetworkRegistries
	if n == nil || n.Mode == "" {
		return nil
	}
	switch n.Mode {
	case api.SandboxNetworkNone, api.SandboxNetworkRegistries:
		a.NetworkMode = n.Mode
		return nil
	case api.SandboxNetworkWeb:
		if web {
			a.NetworkMode = n.Mode
			return nil
		}
		return api.ErrSandboxUnsupported("network.mode", "web egress is not on for this control plane yet; use registries or none")
	}
	return api.ErrValidation("network.mode must be none, registries or web")
}

// bounds resolves an idle timeout and a lifetime in seconds: omitted ones
// take SandboxIdleExpirySec and the plan's SandboxMaxLifetimeSec.
func bounds(plan api.Plan, idle, lifetime int, persistent bool) (int, int, *api.Problem) {
	max := api.SandboxMaxLifetimeSec[plan.PlanIndex()]
	if persistent {
		max = api.SandboxPersistentRunMaxSec[plan.PlanIndex()]
	}
	if idle == 0 {
		idle = api.SandboxIdleExpirySec
	}
	if lifetime == 0 {
		lifetime = max
	}
	switch {
	case idle < 1 || idle > api.SandboxIdleExpirySec:
		return 0, 0, api.ErrValidation(fmt.Sprintf("idle_timeout_s must be 1-%d (SandboxIdleExpirySec); got %d", api.SandboxIdleExpirySec, idle))
	case lifetime < 1:
		return 0, 0, api.ErrValidation(fmt.Sprintf("lifetime_s must be at least 1; got %d", lifetime))
	case lifetime > max:
		return 0, 0, api.ErrAgentLimit(plan, "SandboxMaxLifetimeSec", max, lifetime)
	}
	return idle, lifetime, nil
}

// timeouts applies a change request to a session. A lifetime counts from the
// claim that started the session, or from its creation while it is queued
// (ADR-20261027090013 amendment 2026-12-24), and must still end after now.
// The lifetime it returns is 0 when the request leaves it unchanged.
func (h *Handler) timeouts(acct state.Account, sb agentstore.Sandbox, body api.UpdateSandboxRequest) (int, int, time.Time, *api.Problem) {
	if sb.Kind == api.SandboxKindPersistent {
		// Its expires_at is its next pause or the end of its retention, and
		// its idle pause is the plan's (ADR-20261122132055 §1): neither is
		// the session's to change.
		return 0, 0, time.Time{}, api.ErrValidation("a persistent session has no idle_timeout_s or lifetime_s to change; pause or close it instead")
	}
	idle, lifetime, expires := sb.IdleTimeoutSec, 0, sb.ExpiresAt
	if body.IdleTimeoutS != nil {
		idle = *body.IdleTimeoutS
	}
	if body.LifetimeS != nil {
		lifetime = *body.LifetimeS
	}
	// A zero here is a value, not an omission.
	if body.IdleTimeoutS != nil && idle == 0 || body.LifetimeS != nil && lifetime == 0 {
		return 0, 0, time.Time{}, api.ErrValidation("idle_timeout_s and lifetime_s must be at least 1")
	}
	// An unchanged lifetime was within the plan when it was admitted; bounds
	// reads its zero as the plan's maximum.
	idle, bounded, prob := bounds(acct.Plan, idle, lifetime, false)
	if prob != nil {
		return 0, 0, time.Time{}, prob
	}
	if body.LifetimeS == nil {
		return idle, 0, expires, nil
	}
	lifetime = bounded
	if sb.LifetimeSec > 0 {
		expires = sb.ExpiresAt.Add(time.Duration(lifetime-sb.LifetimeSec) * time.Second)
	} else {
		expires = sb.CreatedAt.Add(time.Duration(lifetime) * time.Second)
	}
	if !expires.After(h.now()) {
		return 0, 0, time.Time{}, api.ErrValidation("lifetime_s must end after now")
	}
	return idle, lifetime, expires, nil
}

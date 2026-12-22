package fcvm

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// Sandbox session adoption across a vmmd restart (ADR-20261122132055
// amendment "adoption across a vmmd restart", step 2). A session VM is
// journaled as kind sandbox only while its owner marks it adoptable
// (SetSandboxAdoptable): the owner knows whether a task runs in it, which
// this package does not. Any other session stays kind execution, which a
// restart kills as before.

// resourceAdoptionSandbox is the sandbox block of a kind sandbox record.
type resourceAdoptionSandbox struct {
	SandboxID string `json:"sandbox_id"`
	// Network is the session's network mode: "" (none), registries or web.
	Network string `json:"network,omitempty"`
	// WebAllow and WebDeny are a web-mode session's domain policy, and
	// WebDomains the registrable domains it was granted so far.
	WebAllow   []string `json:"web_allow,omitempty"`
	WebDeny    []string `json:"web_deny,omitempty"`
	WebDomains []string `json:"web_domains,omitempty"`
	// NetworkRevision is the last live network update applied
	// (ADR-20261210094342); each one rewrites the record.
	NetworkRevision int64 `json:"network_revision,omitempty"`
	// AgentEgressIP is the session's address on the agent tunnel
	// (ADR-20261117185346). The successor claims it again and registers it
	// with the gateway's proxy before the session is live. Only a session
	// whose registration carries no customer proxy and no credential broker
	// records one: those hold secrets the journal must not.
	AgentEgressIP string `json:"agent_egress_ip,omitempty"`
	// Session is the owner's state (start parameters, usage baseline),
	// opaque to this package and handed back by AdoptedSandboxes.
	Session json.RawMessage `json:"session,omitempty"`
}

// WithSandboxAdoption journals adoptable sandbox sessions as kind sandbox
// and adopts them at startup (vmmd FAAS_VMMD_ADOPT_SANDBOX_SESSIONS).
// Startup only. Off, sessions are journaled as executions and a kind sandbox
// record left by a vmmd that had it on is killed, which is what rolling back
// to a release without it does. Every release since the step 1 reader
// (#8651) reads the kind.
func (m *Manager) WithSandboxAdoption(on bool) *Manager {
	m.adoptSandboxSessions = on
	return m
}

// SetSandboxAdoptable marks a session VM adoptable with its owner's state,
// or, with session nil, not adoptable, and writes its record before it
// returns. It reports whether the record now says sandbox. A session on the
// agent tunnel is adoptable only while its proxy registration holds no
// secret (agentEgressAdoptableLocked).
func (m *Manager) SetSandboxAdoptable(instance, sandboxID string, session json.RawMessage) (bool, error) {
	if session != nil && !json.Valid(session) {
		return false, errors.New("fcvm: sandbox adoption state is not JSON")
	}
	m.mu.Lock()
	inst, ok := m.live[instance]
	if !ok || inst == nil || inst.SandboxID == "" || inst.SandboxID != sandboxID {
		m.mu.Unlock()
		return false, ErrSandboxNotFound
	}
	if session == nil || !m.adoptSandboxSessions {
		inst.sandboxSession = nil
	} else {
		inst.sandboxSession = bytes.Clone(session)
	}
	adoptable := m.sandboxAdoptableLocked(inst)
	m.mu.Unlock()
	w := m.adoption.Load()
	if w == nil {
		return false, nil
	}
	// Synchronous: a task about to start must not run in a VM whose record
	// still says a successor may adopt it.
	if err := m.commitAdoption(instance, w); err != nil && !errors.Is(err, errAdoptionRecordStale) {
		return false, fmt.Errorf("fcvm: record sandbox %s adoption: %w", instance, err)
	}
	return adoptable, nil
}

// sandboxAdoptableLocked reports whether inst is journaled as kind
// sandbox. The caller holds m.mu.
func (m *Manager) sandboxAdoptableLocked(inst *Instance) bool {
	return m.adoptSandboxSessions && inst.SandboxID != "" && inst.ExecutionOnly && inst.sandboxSession != nil &&
		m.agentEgressAdoptableLocked(inst) && !inst.sandboxNetworkBroken
}

// sandboxAdoptionBlockLocked is inst's sandbox block when it is adoptable.
// The caller holds m.mu.
func (m *Manager) sandboxAdoptionBlockLocked(inst *Instance) (json.RawMessage, bool) {
	if !m.sandboxAdoptableLocked(inst) {
		return nil, false
	}
	b := resourceAdoptionSandbox{
		SandboxID: inst.SandboxID,
		WebAllow:  slices.Clone(inst.webAllow),
		WebDeny:   slices.Clone(inst.webDeny),
		Session:   bytes.Clone(inst.sandboxSession),

		NetworkRevision: inst.sandboxNetworkRevision,
	}
	if inst.agentEgressIP.IsValid() {
		b.AgentEgressIP = inst.agentEgressIP.String()
	}
	switch {
	case inst.Net.SandboxRegistries:
		b.Network = api.SandboxNetworkRegistries
	case inst.Net.SandboxWeb:
		b.Network = api.SandboxNetworkWeb
	}
	for d := range inst.webDomains {
		b.WebDomains = append(b.WebDomains, d)
	}
	slices.Sort(b.WebDomains)
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, false
	}
	return raw, true
}

// decodeSandboxAdoption reads a kind sandbox record's block strictly: a
// field this release does not know is state it would drop.
func decodeSandboxAdoption(a *resourceAdoption) (resourceAdoptionSandbox, error) {
	var b resourceAdoptionSandbox
	dec := json.NewDecoder(bytes.NewReader(a.Sandbox))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("sandbox block: %w", err)
	}
	if b.SandboxID == "" || a.Instance.AccountID == "" {
		return b, errors.New("sandbox block: no session or account")
	}
	// AdoptedSandboxes lists only sessions with the owner's state; one
	// adopted without it would run with nothing to reattach or destroy it.
	if s := bytes.TrimSpace(b.Session); len(s) == 0 || bytes.Equal(s, []byte("null")) {
		return b, errors.New("sandbox block: no owner state")
	}
	switch b.Network {
	case "", api.SandboxNetworkRegistries, api.SandboxNetworkWeb:
	default:
		return b, fmt.Errorf("sandbox block: network mode %q", b.Network)
	}
	if b.AgentEgressIP != "" {
		addr, err := netip.ParseAddr(b.AgentEgressIP)
		if err != nil || !addr.Is4() {
			return b, fmt.Errorf("sandbox block: agent egress address %q", b.AgentEgressIP)
		}
		if b.Network == "" {
			return b, errors.New("sandbox block: agent egress address without network")
		}
	}
	return b, nil
}

// adoptedSandboxInstance applies a sandbox block to an adopted instance
// before its egress is restored.
func adoptedSandboxInstance(inst *Instance, b resourceAdoptionSandbox) {
	inst.ExecutionOnly = true
	inst.SandboxID = b.SandboxID
	// The lease's CLI identity is not recorded; without one the session's
	// guest CLI channel is not re-bound (OpenAdoptedGuestChannels).
	inst.Lease.sandboxCLI = newSandboxCLIIdentity(b.SandboxID)
	inst.webAllow, inst.webDeny = slices.Clone(b.WebAllow), slices.Clone(b.WebDeny)
	if len(b.WebDomains) > 0 {
		inst.webDomains = make(map[string]struct{}, len(b.WebDomains))
		for _, d := range b.WebDomains {
			inst.webDomains[d] = struct{}{}
		}
	}
	inst.sandboxSession = bytes.Clone(b.Session)
	switch b.Network {
	case api.SandboxNetworkRegistries:
		applySandboxRegistriesEgress(&inst.Net, inst.Plan)
	case api.SandboxNetworkWeb:
		applySandboxWebEgress(&inst.Net, inst.Plan)
		// The kernel's range sets survived the restart; the config is what
		// the next live update cuts against (ADR-20261211105334 §3).
		if err := applySandboxRuleSets(&inst.Net, inst.webAllow, inst.webDeny); err != nil {
			inst.Net.SandboxRuleRanges, inst.Net.SandboxRuleDeny = nil, nil
		}
	}
	inst.sandboxNetworkRevision = b.NetworkRevision
	inst.sandboxGrantNamesUnknown = true
}

// recordSandboxNetworkUpdate rewrites an adoptable session's record after a
// live network update, so a successor restores the policy now in force, or,
// after a failed one, the record that no longer says adoptable. It returns
// an error only when the record may still say adoptable with an older
// policy.
func (m *Manager) recordSandboxNetworkUpdate(instance string, inst *Instance) error {
	m.mu.Lock()
	recorded := inst.sandboxSession != nil
	m.mu.Unlock()
	w := m.adoption.Load()
	if !recorded || w == nil {
		return nil
	}
	if err := m.commitAdoption(instance, w); err != nil && !errors.Is(err, errAdoptionRecordStale) {
		return fmt.Errorf("fcvm: record sandbox %s network update: %w", instance, err)
	}
	return nil
}

// AdoptedSandbox is a session VM this vmmd adopted at startup.
type AdoptedSandbox struct {
	Instance, SandboxID, AccountID string
	// Session is the owner's state as SetSandboxAdoptable recorded it.
	Session json.RawMessage
}

// AdoptedSandboxes lists the live session VMs that carry adoption state:
// after AdoptRestartSurvivors, the adopted sessions, for their owner to
// rebuild and hold for reattachment.
func (m *Manager) AdoptedSandboxes() []AdoptedSandbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AdoptedSandbox
	for id, inst := range m.live {
		if inst == nil || inst.SandboxID == "" || inst.sandboxSession == nil {
			continue
		}
		out = append(out, AdoptedSandbox{Instance: id, SandboxID: inst.SandboxID, AccountID: inst.AccountID,
			Session: bytes.Clone(inst.sandboxSession)})
	}
	slices.SortFunc(out, func(a, b AdoptedSandbox) int { return cmp.Compare(a.Instance, b.Instance) })
	return out
}

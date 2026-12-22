package fcvm

import (
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// ADR-20261122132055 amendment "adoption across a vmmd restart", step 2: a
// vmmd that adopts sessions keeps a ready or frozen session and kills one
// whose pause or fork capture was cut short; one that does not kills every
// session, which is what a rollback to it does.
func TestClassifySandboxRecord(t *testing.T) {
	tests := []struct {
		name         string
		adopt        bool
		op           string
		wantResolved string
	}{
		{"switch off kills", false, "", AdoptionResolvedKilled},
		{"switch off kills a frozen op too", false, adoptionOpFreeze, AdoptionResolvedKilled},
		{"ready is adopted", true, "", ""},
		{"interrupted freeze thaws", true, adoptionOpFreeze, AdoptionResolvedThawed},
		{"interrupted thaw thaws", true, adoptionOpThaw, AdoptionResolvedThawed},
		{"interrupted pause kills", true, adoptionOpPark, AdoptionResolvedKilled},
		{"interrupted fork capture kills", true, adoptionOpSnapshot, AdoptionResolvedKilled},
		{"interrupted stop kills", true, adoptionOpStop, AdoptionResolvedKilled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdoptionFixture(t)
			block := f.block()
			block.Kind = adoptionKindSandbox
			block.Sandbox = json.RawMessage(`{"sandbox_id":"sbx-1"}`)
			if tc.op != "" {
				block.Lifecycle.Op = &resourceAdoptionOp{Kind: tc.op, Token: "op-1", Started: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
			}
			f.must(f.journal.recordAdoption(f.lease, f.process, block))
			resolved, refused, ok := classifyRecord(f.record(), tc.adopt)
			if !ok || resolved != tc.wantResolved {
				t.Fatalf("classifyRecord = %q, %+v, %v; want %q", resolved, refused, ok, tc.wantResolved)
			}
		})
	}
}

// A registries or web session's namespace has no egress_db set
// (applySandboxRegistriesEgress declares no database egress); adoption must
// not refuse it for that, while an app's namespace still needs the set.
func TestAdoptedSandboxEgressNeedsNoDatabaseSet(t *testing.T) {
	out, _ := json.Marshal(map[string]any{"nftables": []any{
		map[string]any{"set": map[string]any{"family": "ip", "table": "faas", "name": netns.EgressPortsSet, "elem": []uint16{80, 443}}},
		map[string]any{"set": map[string]any{"family": "ip", "table": "faas", "name": netns.EgressResolvedSet}},
	}})
	snap, err := parseAdoptedEgress(out, "ip", time.Now(), false)
	if err != nil || !snap.gated || !slices.Equal(snap.ports, []uint16{80, 443}) {
		t.Fatalf("sandbox namespace: %+v, %v", snap, err)
	}
	if _, err := parseAdoptedEgress(out, "ip", time.Now(), true); err == nil {
		t.Fatal("an app namespace without egress_db was accepted")
	}
}

// The rollout's adoption check counts the sessions a candidate adopts.
func TestCandidateMarksSandboxVerdicts(t *testing.T) {
	f := newAdoptionFixture(t)
	block := f.block()
	block.Kind = adoptionKindSandbox
	block.Sandbox = json.RawMessage(`{"sandbox_id":"sbx-1"}`)
	f.must(f.journal.recordAdoption(f.lease, f.process, block))
	items, err := f.classifier().inventory(t.Context(), f.journal)
	if err != nil || len(items) != 1 {
		t.Fatalf("inventory = %+v, %v", items, err)
	}
	sameJail := func(string) string { return f.jailRoot }
	for _, adopt := range []bool{true, false} {
		v := CandidateAdoptionVerdicts(items, sameJail, false, adopt)
		if len(v) != 1 || !v[0].Adoptable || !v[0].Sandbox {
			t.Fatalf("adopt=%v: verdicts = %+v", adopt, v)
		}
		if killed := v[0].Resolved == AdoptionResolvedKilled; killed == adopt {
			t.Errorf("adopt=%v: resolved %q", adopt, v[0].Resolved)
		}
	}
}

func sandboxAdoptionInstance() *Instance {
	inst := &Instance{
		Lease: journalTestLease(idLive, 3), Plan: api.PlanPro, AccountID: "acct-1",
		ExecutionOnly: true, SandboxID: "sbx-1",
		webAllow: []string{"example.com"}, webDeny: []string{"evil.example"},
		webDomains:     map[string]struct{}{"b.example": {}, "a.example": {}},
		sandboxSession: json.RawMessage(`{"profile":"default"}`),
	}
	applySandboxWebEgress(&inst.Net, inst.Plan)
	return inst
}

// ADR-20261210094342 live network updates on an adoptable session: each one
// rewrites the record, so a successor restores the policy and revision in
// force; a session whose update failed part way stops being adoptable.
func TestSandboxNetworkUpdateRewritesTheAdoptionRecord(t *testing.T) {
	f := newAdoptionFixture(t)
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	m.resourceJournal = f.journal
	m.adoptSandboxSessions = true
	inst := sandboxAdoptionInstance()
	inst.Lease = f.lease
	inst.Method, inst.adoptionVCPUs, inst.adoptionMemSizeMiB = WakeColdBoot, 1, 512
	inst.resolvedEgress = map[netip.Addr]time.Time{}
	m.mu.Lock()
	m.live[idLive] = inst
	m.mu.Unlock()
	m.adoption.Store(&adoptionWriter{dirty: map[string]struct{}{}, signal: make(chan struct{}, 1), procDir: f.proc, now: time.Now})
	block := func() resourceAdoptionSandbox {
		t.Helper()
		r := f.record()
		if r.Adoption == nil || r.Adoption.Kind != adoptionKindSandbox {
			t.Fatalf("record = %+v; want kind sandbox", r.Adoption)
		}
		b, err := decodeSandboxAdoption(r.Adoption)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := m.UpdateSandboxNetwork(t.Context(), idLive, SandboxNetworkUpdate{Revision: 3, EgressAllow: []string{"github.com"}}); err != nil {
		t.Fatal(err)
	}
	if b := block(); b.NetworkRevision != 3 || !slices.Equal(b.WebAllow, []string{"github.com"}) || len(b.WebDeny) != 0 {
		t.Fatalf("record after the update = %+v", b)
	}
	adopted := &Instance{Plan: inst.Plan}
	adoptedSandboxInstance(adopted, block())
	if adopted.sandboxNetworkRevision != 3 || !adopted.sandboxGrantNamesUnknown {
		t.Fatalf("adopted revision %d, unknown grants %v", adopted.sandboxNetworkRevision, adopted.sandboxGrantNamesUnknown)
	}
	m.mu.Lock()
	inst.sandboxNetworkBroken = true
	adoptable := m.sandboxAdoptableLocked(inst)
	m.mu.Unlock()
	if adoptable {
		t.Fatal("a session whose update failed part way is still adoptable")
	}
	if err := m.recordSandboxNetworkUpdate(idLive, inst); err != nil {
		t.Fatal(err)
	}
	if r := f.record(); r.Adoption != nil && r.Adoption.Kind == adoptionKindSandbox {
		t.Fatal("a broken session's record still says sandbox")
	}
}

// After adoption the grants from before the restart have no names: the
// first policy change revokes them, and a change of nothing else keeps them.
func TestPlanSandboxNetworkRevokesUnnamedGrantsOfAnAdoptedSession(t *testing.T) {
	inst := sbnWebInstance()
	inst.sandboxGrantNamesUnknown = true
	inst.resolvedEgress[netip.MustParseAddr("192.0.2.9")] = time.Now().Add(time.Minute)
	sbnGrant(inst, "github.com", "192.0.2.1")
	if plan := planSandboxNetwork(inst, nil, nil, nil, nil, nil, time.Now()); len(plan.revoke) != 0 || !inst.sandboxGrantNamesUnknown {
		t.Fatalf("unchanged policy revoked %v", plan.revoke)
	}
	plan := planSandboxNetwork(inst, []string{"github.com"}, nil, nil, nil, nil, time.Now())
	if want := sbnAddrs("192.0.2.9"); !slices.Equal(plan.revoke, want) || !slices.Equal(plan.cut, want) {
		t.Fatalf("revoke %v cut %v, want %v", plan.revoke, plan.cut, want)
	}
	if inst.sandboxGrantNamesUnknown {
		t.Fatal("unknown grants still marked after the revoke")
	}
	if !plan.flushPairs {
		t.Fatal("the adopted session's unnamed port pairs were not flushed")
	}
}

// The flush keeps the pairs granted since the restart: they have names.
func TestAdoptedSessionPairFlushKeepsNamedPairs(t *testing.T) {
	inst := sbnWebInstance()
	inst.sandboxGrantNamesUnknown = true
	inst.webAllow = []string{"db.example.com:5432"}
	db := netip.MustParseAddr("192.0.2.10")
	recordSandboxGrantNames(inst, "db.example.com", []netip.Addr{db})
	until := time.Now().Add(time.Minute)
	inst.sandboxRulePairs = map[databaseEgressKey]time.Time{{db, 5432}: until}
	plan := planSandboxNetwork(inst, []string{"db.example.com:5432", "example.org"}, nil, nil, nil, nil, time.Now())
	plan.keepPairs = map[databaseEgressKey]time.Time{{db, 5432}: until}
	var cmds []string
	for _, argv := range plan.commands(inst.Net) {
		cmds = append(cmds, strings.Join(argv, " "))
	}
	joined := strings.Join(cmds, "\n")
	flush := strings.Index(joined, "flush set ip faas egress_rule_pairs")
	readd := strings.Index(joined, "add element ip faas egress_rule_pairs { 192.0.2.10 . 5432")
	if !plan.flushPairs || flush < 0 || readd < flush {
		t.Fatalf("flush %d re-add %d:\n%s", flush, readd, joined)
	}
}

func TestSandboxAdoptionBlockRoundTrip(t *testing.T) {
	m := &Manager{adoptSandboxSessions: true, fcVersion: testFCVersion}
	inst := sandboxAdoptionInstance()
	block := m.adoptionBlockFor(inst, time.Now())
	if block.Kind != adoptionKindSandbox || len(block.Sandbox) == 0 {
		t.Fatalf("block kind %q sandbox %s; want kind sandbox", block.Kind, block.Sandbox)
	}
	got, err := decodeSandboxAdoption(&block)
	if err != nil {
		t.Fatal(err)
	}
	want := resourceAdoptionSandbox{SandboxID: "sbx-1", Network: api.SandboxNetworkWeb, WebAllow: []string{"example.com"},
		WebDeny: []string{"evil.example"}, WebDomains: []string{"a.example", "b.example"}, Session: json.RawMessage(`{"profile":"default"}`)}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("decoded block = %s; want %s", gotJSON, wantJSON)
	}

	adopted := &Instance{Lease: inst.Lease, Plan: inst.Plan, Net: netns.Config{}}
	adoptedSandboxInstance(adopted, got)
	if !adopted.ExecutionOnly || adopted.SandboxID != "sbx-1" || !adopted.Net.SandboxWeb || !adopted.Net.DNSGated ||
		!slices.Equal(adopted.Net.EgressPorts, sandboxWebEgressPorts) || adopted.Net.GuestMAC != netns.SandboxGuestMAC {
		t.Fatalf("adopted sandbox instance = %+v", adopted)
	}
	if _, ok := adopted.webDomains["a.example"]; !ok || len(adopted.webDomains) != 2 ||
		!slices.Equal(adopted.webAllow, inst.webAllow) || !slices.Equal(adopted.webDeny, inst.webDeny) ||
		string(adopted.sandboxSession) != `{"profile":"default"}` {
		t.Fatalf("adopted sandbox state = %+v", adopted)
	}
}

func TestSandboxAdoptionBlockOnlyWhenAdoptable(t *testing.T) {
	tests := []struct {
		name   string
		adopt  bool
		mutate func(*Instance)
	}{
		{"switch off", false, func(*Instance) {}},
		{"owner has not marked it", true, func(i *Instance) { i.sandboxSession = nil }},
		{"agent tunnel with the gateway off", true, func(i *Instance) { i.agentEgressIP = netip.MustParseAddr("100.64.0.9") }},
		{"not a session", true, func(i *Instance) { i.SandboxID = "" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{adoptSandboxSessions: tc.adopt, fcVersion: testFCVersion}
			inst := sandboxAdoptionInstance()
			tc.mutate(inst)
			block := m.adoptionBlockFor(inst, time.Now())
			if block.Kind != adoptionKindExecution || block.Sandbox != nil {
				t.Fatalf("block kind %q sandbox %s; want an execution without a sandbox block", block.Kind, block.Sandbox)
			}
		})
	}
}

func TestDecodeSandboxAdoptionIsStrict(t *testing.T) {
	tests := []struct{ name, block, account string }{
		{"unknown field", `{"sandbox_id":"s1","usage_baseline":{},"session":{}}`, "acct-1"},
		{"no session", `{"network":"web","session":{}}`, "acct-1"},
		{"no account", `{"sandbox_id":"s1","session":{}}`, ""},
		{"bad network", `{"sandbox_id":"s1","network":"open","session":{}}`, "acct-1"},
		{"no owner state", `{"sandbox_id":"s1"}`, "acct-1"},
		{"null owner state", `{"sandbox_id":"s1","session":null}`, "acct-1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := &resourceAdoption{Kind: adoptionKindSandbox, Sandbox: json.RawMessage(tc.block)}
			a.Instance.AccountID = tc.account
			if _, err := decodeSandboxAdoption(a); err == nil {
				t.Fatal("decodeSandboxAdoption accepted the block")
			}
		})
	}
}

func TestSetSandboxAdoptable(t *testing.T) {
	m := &Manager{adoptSandboxSessions: true, live: map[string]*Instance{}}
	inst := sandboxAdoptionInstance()
	inst.sandboxSession = nil
	m.live[idLive] = inst
	if _, err := m.SetSandboxAdoptable(idLive, "other", json.RawMessage(`{}`)); !errors.Is(err, ErrSandboxNotFound) {
		t.Fatalf("wrong session: err = %v; want ErrSandboxNotFound", err)
	}
	if _, err := m.SetSandboxAdoptable(idLive, "sbx-1", json.RawMessage(`{`)); err == nil {
		t.Fatal("accepted state that is not JSON")
	}
	if _, err := m.SetSandboxAdoptable(idLive, "sbx-1", json.RawMessage(`{"v":1}`)); err != nil {
		t.Fatal(err)
	}
	got := m.AdoptedSandboxes()
	if len(got) != 1 || got[0].Instance != idLive || got[0].SandboxID != "sbx-1" || got[0].AccountID != "acct-1" || string(got[0].Session) != `{"v":1}` {
		t.Fatalf("AdoptedSandboxes = %+v", got)
	}
	if _, err := m.SetSandboxAdoptable(idLive, "sbx-1", nil); err != nil {
		t.Fatal(err)
	}
	if got := m.AdoptedSandboxes(); len(got) != 0 {
		t.Fatalf("cleared session still listed: %+v", got)
	}
	m.adoptSandboxSessions = false
	if _, err := m.SetSandboxAdoptable(idLive, "sbx-1", json.RawMessage(`{"v":1}`)); err != nil {
		t.Fatal(err)
	}
	if got := m.AdoptedSandboxes(); len(got) != 0 {
		t.Fatalf("switch off still records state: %+v", got)
	}
}

// The guest CLI's port is bound only for a lease that names its session.
func TestAdoptedSandboxKeepsItsCLIChannel(t *testing.T) {
	inst := &Instance{}
	adoptedSandboxInstance(inst, resourceAdoptionSandbox{SandboxID: "sandbox-1"})
	if cli := inst.Lease.sandboxCLI; cli == nil || cli.sessionID != "sandbox-1" {
		t.Fatalf("adopted session's CLI identity = %+v", cli)
	}
	// The journal's lease has none, and teardown compares the two.
	if !resourceLeaseMatches(Lease{}, inst.Lease) || !resourceLeaseMatches(inst.Lease, Lease{}) {
		t.Fatal("the adopted session's lease no longer matches its record, so its teardown fails")
	}
}

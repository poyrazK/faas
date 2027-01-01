package sealdomain_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func TestRegistry_EveryColumnHasOneDomain(t *testing.T) {
	seen := map[string]sealdomain.Domain{}
	for _, s := range sealdomain.All() {
		if len(s.Readers) == 0 || len(s.Roles) == 0 || len(s.Columns) == 0 {
			t.Errorf("%s: readers, roles and columns are required", s.Domain)
		}
		if _, err := sealdomain.Parse(string(s.Domain)); err != nil {
			t.Errorf("Parse(%q): %v", s.Domain, err)
		}
		for _, c := range s.Columns {
			if prev, dup := seen[c.String()]; dup {
				t.Errorf("%s is registered to %s and %s", c, prev, s.Domain)
			}
			seen[c.String()] = s.Domain
			if got, ok := sealdomain.ColumnDomain(c.Table, c.Name); !ok || got != s.Domain {
				t.Errorf("ColumnDomain(%s) = %q, %v; want %q", c, got, ok, s.Domain)
			}
		}
	}
	for _, c := range sealdomain.ProbeColumns {
		if d, ok := seen[c.String()]; ok {
			t.Errorf("probe column %s is also registered to %s", c, d)
		}
	}
}

func TestRegistry_OutboundIsWiredToOutbounddAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Outbound)
	if !ok || !s.Wired {
		t.Fatalf("outbound domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Readers) != 1 || s.Readers[0] != "outboundd" {
		t.Fatalf("outbound readers = %v, want [outboundd]", s.Readers)
	}
	if got := sealdomain.ReaderDomains("apid"); containsDomain(got, sealdomain.Outbound) {
		t.Fatalf("apid reads %v; it must only seal outbound credentials", got)
	}
}

func TestRegistry_SourceIsWiredToGithubdAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Source)
	if !ok || !s.Wired {
		t.Fatalf("source domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Readers) != 1 || s.Readers[0] != "githubd" {
		t.Fatalf("source readers = %v, want [githubd]", s.Readers)
	}
	if got := sealdomain.ReaderDomains("apid"); containsDomain(got, sealdomain.Source) {
		t.Fatalf("apid reads %v; it must only seal webhook secrets", got)
	}
}

// ADR-20261110210000 slice 3k: secretd also opens the cluster key, to mint
// internal-service tokens for compute schedds.
func TestRegistry_ControlIsWiredToScheddAndSecretd(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Control)
	if !ok || !s.Wired {
		t.Fatalf("control domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Readers) != 2 || s.Readers[0] != "schedd" || s.Readers[1] != "secretd" {
		t.Fatalf("control readers = %v, want [schedd secretd]", s.Readers)
	}
	if len(s.Roles) != 2 {
		t.Fatalf("control roles = %v; schedd runs on both node roles", s.Roles)
	}
}

func TestRegistry_DeliveryIsWiredToScheddAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Delivery)
	if !ok || !s.Wired {
		t.Fatalf("delivery domain = %+v, %v; want wired", s, ok)
	}
	// ADR-20261110210000 slice 3g: the control plane's secretd opens broker
	// trigger credentials for compute schedds.
	if len(s.Readers) != 2 || s.Readers[0] != "schedd" || s.Readers[1] != "secretd" {
		t.Fatalf("delivery readers = %v, want [schedd secretd]", s.Readers)
	}
	if len(s.Roles) != 2 {
		t.Fatalf("delivery roles = %v; schedd runs on both node roles", s.Roles)
	}
	// apid both seals and opens a managed workflow's plan, so the plan
	// belongs to apid's domain, not to schedd's.
	for _, c := range s.Columns {
		if c.Table == "agent_execution_workflows" {
			t.Fatalf("delivery owns %s, which only apid opens", c)
		}
	}
	if got := sealdomain.ReaderDomains("apid"); containsDomain(got, sealdomain.Delivery) {
		t.Fatalf("apid reads %v; it must only seal delivery values", got)
	}
}

func TestRegistry_AccountIsWiredToApidOnTheControlPlane(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Account)
	if !ok || !s.Wired {
		t.Fatalf("account domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Roles) != 1 || s.Roles[0] != sealdomain.RoleControlPlane {
		t.Fatalf("account roles = %v; a compute node never holds account material", s.Roles)
	}
	if got := sealdomain.ReaderDomains("apid"); !containsDomain(got, sealdomain.Account) {
		t.Fatalf("apid reads %v; it opens account values", got)
	}
	if got := sealdomain.ReaderDomains("schedd"); containsDomain(got, sealdomain.Account) {
		t.Fatalf("schedd reads %v; it must not open account values", got)
	}
}

// TestRegistry_PipelineKeepsItsDedicatedIdentity pins data pipeline values
// to the pipeline workers' own identity (ADR-1591): apid and the account
// domain never open them.
func TestRegistry_PipelineKeepsItsDedicatedIdentity(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Pipeline)
	if !ok || !s.Dedicated {
		t.Fatalf("pipeline domain = %+v, %v; want a dedicated identity", s, ok)
	}
	for _, c := range s.Columns {
		if c.Table != "data_pipeline_alerts" && c.Table != "data_pipeline_connections" {
			t.Fatalf("pipeline owns %s", c)
		}
	}
	if got := sealdomain.ReaderDomains("apid"); containsDomain(got, sealdomain.Pipeline) {
		t.Fatalf("apid reads %v; it only seals pipeline values", got)
	}
	account, _ := sealdomain.Lookup(sealdomain.Account)
	for _, c := range account.Columns {
		if c.Table == "data_pipeline_alerts" || c.Table == "data_pipeline_connections" {
			t.Fatalf("account still owns %s", c)
		}
	}
}

func TestRegistry_StorageIsWiredToS3GatewaydAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Storage)
	if !ok || !s.Wired {
		t.Fatalf("storage domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Readers) != 1 || s.Readers[0] != "s3-gatewayd" {
		t.Fatalf("storage readers = %v, want [s3-gatewayd]", s.Readers)
	}
	if containsDomain(sealdomain.ReaderDomains("apid"), sealdomain.Storage) {
		t.Fatal("apid reads the storage domain; it must only seal S3 credentials")
	}
}

func TestKeyID(t *testing.T) {
	newRecipient := func() *agekey.Recipient {
		id, err := agekey.GenerateClassicIdentity()
		if err != nil {
			t.Fatal(err)
		}
		return id.Recipient()
	}
	domain, fleet := newRecipient(), newRecipient()
	for name, tc := range map[string]struct {
		recipients []*agekey.Recipient
		want       string
	}{
		"fleet alone":        {[]*agekey.Recipient{fleet}, fleet.String()},
		"dual keeps fleet":   {[]*agekey.Recipient{domain, fleet}, fleet.String()},
		"domain alone":       {[]*agekey.Recipient{domain}, domain.String()},
		"nothing to seal to": {nil, ""},
	} {
		if got := sealdomain.KeyID(tc.recipients, fleet); got != tc.want {
			t.Errorf("%s: KeyID = %q, want %q", name, got, tc.want)
		}
	}
}

func TestRegistry_AlertingIsWiredToMeterdAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Alerting)
	if !ok || !s.Wired {
		t.Fatalf("alerting domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Readers) != 1 || s.Readers[0] != "meterd" {
		t.Fatalf("alerting readers = %v, want [meterd]", s.Readers)
	}
	// apid seals alerting values and sends the tests it cannot open
	// through meterd (ADR 20261022111812, section 3).
	if containsDomain(sealdomain.ReaderDomains("apid"), sealdomain.Alerting) {
		t.Fatal("apid reads the alerting domain; it must only seal alerting values")
	}
}

func TestRegistry_EdgeIsWiredToGatewaydInternalAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Edge)
	if !ok || !s.Wired {
		t.Fatalf("edge domain = %+v, %v; want wired", s, ok)
	}
	// ADR-20261110210000 slice 3f: the control plane's secretd opens log
	// drain headers for the owner node.
	if len(s.Readers) != 2 || s.Readers[0] != "gatewayd-internal" || s.Readers[1] != "secretd" {
		t.Fatalf("edge readers = %v, want [gatewayd-internal secretd]", s.Readers)
	}
	for _, d := range []string{"apid", "gatewayd-public"} {
		if containsDomain(sealdomain.ReaderDomains(d), sealdomain.Edge) {
			t.Fatalf("%s reads the edge domain; only gatewayd-internal opens its columns", d)
		}
	}
}

// The apps domains' certificate key opens only in the compute edges'
// gatewayd-public (ADR-20261103163954 §3): edgednsd seals it and the
// gateway that talks to guests never holds it.
func TestRegistry_EdgeTLSIsWiredToGatewaydPublicAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.EdgeTLS)
	if !ok || !s.Wired || s.Dedicated {
		t.Fatalf("edge-tls domain = %+v, %v; want wired and managed", s, ok)
	}
	if len(s.Readers) != 1 || s.Readers[0] != "gatewayd-public" || len(s.Roles) != 1 || s.Roles[0] != sealdomain.RoleCompute {
		t.Fatalf("edge-tls readers = %v on %v, want [gatewayd-public] on compute", s.Readers, s.Roles)
	}
	for _, d := range []string{"edgednsd", "gatewayd-internal", "apid"} {
		if containsDomain(sealdomain.ReaderDomains(d), sealdomain.EdgeTLS) {
			t.Fatalf("%s reads the edge-tls domain; only gatewayd-public opens the certificate key", d)
		}
	}
}

// imaged opens registry passwords to pull images; vmmd opens them into a
// builder VM's Docker config for its base-image pulls (ADR-20261026091500).
// Both run on compute nodes, where root already holds the build identity.
func TestRegistry_BuildIsWiredToImagedAndVmmd(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Build)
	if !ok || !s.Wired {
		t.Fatalf("build domain = %+v, %v; want wired", s, ok)
	}
	if len(s.Readers) != 3 || s.Readers[0] != "imaged" || s.Readers[1] != "vmmd" || s.Readers[2] != "secretd" {
		t.Fatalf("build readers = %v, want [imaged vmmd secretd]", s.Readers)
	}
	if got := sealdomain.ReaderDomains("apid"); containsDomain(got, sealdomain.Build) {
		t.Fatalf("apid reads %v; it must only seal registry passwords", got)
	}
}

func TestParse_RejectsUnknownDomain(t *testing.T) {
	if _, err := sealdomain.Parse("fleet"); err == nil {
		t.Fatal("Parse accepted a name outside the registry")
	}
}

func TestRecipients(t *testing.T) {
	domain := mustIdentity(t).Recipient()
	fleet := mustIdentity(t).Recipient()
	for _, tc := range []struct {
		name    string
		mode    sealdomain.WriteMode
		domain  *agekey.Recipient
		fleet   *agekey.Recipient
		want    []*agekey.Recipient
		wantErr bool
	}{
		{"auto without the domain seals to fleet", sealdomain.WriteAuto, nil, fleet, []*agekey.Recipient{fleet}, false},
		{"auto with the domain seals to both", sealdomain.WriteAuto, domain, fleet, []*agekey.Recipient{domain, fleet}, false},
		{"auto with nothing staged fails", sealdomain.WriteAuto, nil, nil, nil, true},
		{"fleet ignores a staged domain", sealdomain.WriteFleet, domain, fleet, []*agekey.Recipient{fleet}, false},
		{"dual seals to both", sealdomain.WriteDual, domain, fleet, []*agekey.Recipient{domain, fleet}, false},
		{"dual without the domain fails", sealdomain.WriteDual, nil, fleet, nil, true},
		{"domain seals to the domain alone", sealdomain.WriteDomain, domain, fleet, []*agekey.Recipient{domain}, false},
		{"domain without the domain fails", sealdomain.WriteDomain, nil, fleet, nil, true},
		{"domain needs no fleet", sealdomain.WriteDomain, domain, nil, []*agekey.Recipient{domain}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sealdomain.Recipients(tc.mode, tc.domain, tc.fleet)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Recipients = %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("Recipients = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i].String() != tc.want[i].String() {
					t.Fatalf("Recipients[%d] = %s, want %s", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseWriteMode(t *testing.T) {
	for in, want := range map[string]sealdomain.WriteMode{"": sealdomain.WriteAuto, "fleet": sealdomain.WriteFleet, " dual ": sealdomain.WriteDual, "domain": sealdomain.WriteDomain} {
		got, err := sealdomain.ParseWriteMode(in)
		if err != nil || got != want {
			t.Errorf("ParseWriteMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := sealdomain.ParseWriteMode("both"); err == nil {
		t.Error("ParseWriteMode accepted an unknown mode")
	}
}

func TestLoadReaderIdentities(t *testing.T) {
	dir := t.TempDir()
	domain := writeIdentity(t, filepath.Join(dir, "faas_seal_domain_outbound"))
	domainPrev := writeIdentity(t, filepath.Join(dir, "faas_seal_domain_outbound_previous"))
	fleet := writeIdentity(t, filepath.Join(dir, "fleet.age"))
	fleetPrev := writeIdentity(t, filepath.Join(dir, "fleet.age.previous"))

	got, err := sealdomain.LoadReaderIdentities(filepath.Join(dir, "faas_seal_domain_outbound"), filepath.Join(dir, "fleet.age"), "", filepath.Join(dir, "fleet.age"))
	if err != nil {
		t.Fatal(err)
	}
	want := []*agekey.Identity{domain, domainPrev, fleet, fleetPrev}
	if len(got) != len(want) {
		t.Fatalf("loaded %d identities, want %d (domain, its previous, fleet, its previous; duplicates dropped)", len(got), len(want))
	}
	for i := range want {
		if got[i].Recipient().String() != want[i].Recipient().String() {
			t.Fatalf("identity %d out of order", i)
		}
	}

	if _, err := sealdomain.LoadReaderIdentities(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("LoadReaderIdentities succeeded with no identity on disk")
	}
	loose := filepath.Join(dir, "loose")
	if err := os.WriteFile(loose, []byte(mustIdentity(t).String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sealdomain.LoadReaderIdentities(loose); err == nil {
		t.Fatal("LoadReaderIdentities loaded a world-readable identity")
	}
}

func TestProbe(t *testing.T) {
	domain := mustIdentity(t)
	fleet := mustIdentity(t)
	blob, err := sealdomain.SealProbe(sealdomain.Outbound, domain.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if err := sealdomain.OpenProbe(sealdomain.Outbound, []*agekey.Identity{domain}, blob); err != nil {
		t.Fatalf("domain identity: %v", err)
	}
	if err := sealdomain.OpenProbe(sealdomain.Outbound, []*agekey.Identity{fleet}, blob); err == nil {
		t.Fatal("the fleet identity opened a domain probe")
	}
	if err := sealdomain.OpenProbe(sealdomain.Runtime, []*agekey.Identity{domain}, blob); err == nil {
		t.Fatal("the outbound probe verified as the runtime probe")
	}
}

// Each domain keeps one probe row per key kind, and both keys must satisfy
// seal_domain_probe's CHECK on domain (ADR-20261203090749 §2).
func TestProbeKeyPerKind(t *testing.T) {
	keyCheck := regexp.MustCompile(`^[a-z][a-z-]{0,31}$`)
	for _, spec := range sealdomain.All() {
		classic := sealdomain.ProbeKey(spec.Domain, agekey.Classic)
		hybrid := sealdomain.ProbeKey(spec.Domain, agekey.Hybrid)
		if classic != string(spec.Domain) {
			t.Errorf("classic probe key of %s = %q; existing rows are keyed by the domain", spec.Domain, classic)
		}
		if hybrid == classic {
			t.Errorf("%s: both kinds share probe key %q", spec.Domain, hybrid)
		}
		for _, k := range []string{classic, hybrid} {
			if !keyCheck.MatchString(k) {
				t.Errorf("probe key %q fails seal_domain_probe_domain_check", k)
			}
		}
	}
	id, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := sealdomain.SealProbe(sealdomain.Outbound, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) > 4096 {
		t.Fatalf("hybrid probe is %d bytes; seal_domain_probe caps it at 4096", len(blob))
	}
	if c, pq := agekey.SealedKinds(blob); c || !pq {
		t.Fatalf("hybrid probe header: classic=%v hybrid=%v", c, pq)
	}
	if err := sealdomain.OpenProbe(sealdomain.Outbound, []*agekey.Identity{id}, blob); err != nil {
		t.Fatalf("hybrid identity: %v", err)
	}
}

func TestGithubWebhookSecretRoundTrip(t *testing.T) {
	source := mustIdentity(t)
	fleet := mustIdentity(t)
	secret := []byte("0123456789abcdef0123456789abcdef")
	sealed, err := sealdomain.SealGithubWebhookSecret([]*agekey.Recipient{fleet.Recipient()}, secret)
	if err != nil {
		t.Fatal(err)
	}
	got, err := sealdomain.OpenGithubWebhookSecret([]*agekey.Identity{source, fleet}, sealed)
	if err != nil || string(got) != string(secret) {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	other, err := secretbox.SealBytes(fleet.Recipient(), "outbound_authorization", secret, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sealdomain.OpenGithubWebhookSecret([]*agekey.Identity{fleet}, other); err == nil {
		t.Fatal("an envelope of another namespace opened as a webhook secret")
	}
	if _, err := sealdomain.SealGithubWebhookSecret([]*agekey.Recipient{fleet.Recipient()}, make([]byte, sealdomain.GithubWebhookMaxBytes+1)); err == nil {
		t.Fatal("sealed a webhook secret over GitHub's 64-byte key limit")
	}
}

func containsDomain(ds []sealdomain.Domain, want sealdomain.Domain) bool {
	for _, d := range ds {
		if d == want {
			return true
		}
	}
	return false
}

func mustIdentity(t *testing.T) *agekey.Identity {
	t.Helper()
	id, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func writeIdentity(t *testing.T, path string) *agekey.Identity {
	t.Helper()
	id := mustIdentity(t)
	if err := secretbox.WriteHostKeyAtPath(path, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Per-project Neon keys open only in neond (ADR-20261112160000 §3): apid asks
// neond to call Neon and never holds a key or the identity that opens one.
func TestRegistry_NeonIsWiredToNeondAlone(t *testing.T) {
	s, ok := sealdomain.Lookup(sealdomain.Neon)
	if !ok || !s.Wired || s.Dedicated {
		t.Fatalf("neon domain = %+v, %v; want wired and managed", s, ok)
	}
	if len(s.Readers) != 1 || s.Readers[0] != "neond" || len(s.Roles) != 1 || s.Roles[0] != sealdomain.RoleControlPlane {
		t.Fatalf("neon readers = %v on %v, want [neond] on the control plane", s.Readers, s.Roles)
	}
	for _, d := range []string{"apid", "schedd", "meterd"} {
		if containsDomain(sealdomain.ReaderDomains(d), sealdomain.Neon) {
			t.Fatalf("%s reads the neon domain; only neond opens project keys", d)
		}
	}
}

// A key-type change has no dual step: age cannot seal one value to a classic
// and a hybrid recipient (ADR-20261203090749 §2).
func TestRecipientsRefuseMixedKinds(t *testing.T) {
	classic, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []sealdomain.WriteMode{sealdomain.WriteDual, sealdomain.WriteAuto} {
		if _, err := sealdomain.Recipients(mode, hybrid.Recipient(), classic.Recipient()); !errors.Is(err, agekey.ErrMixedKinds) {
			t.Errorf("mode %q: err = %v, want ErrMixedKinds", mode, err)
		}
	}
}

// Since slice 2 widened the storage limits, every mode seals to a
// post-quantum recipient of one kind.
func TestRecipientsSealToHybrid(t *testing.T) {
	classic, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	other, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, o, c := hybrid.Recipient(), other.Recipient(), classic.Recipient()
	cases := []struct {
		mode          sealdomain.WriteMode
		domain, fleet *agekey.Recipient
		want          []*agekey.Recipient
	}{
		{sealdomain.WriteDomain, h, c, []*agekey.Recipient{h}},
		{sealdomain.WriteDual, h, o, []*agekey.Recipient{h, o}},
		{sealdomain.WriteAuto, h, o, []*agekey.Recipient{h, o}},
		{sealdomain.WriteAuto, nil, h, []*agekey.Recipient{h}},
		// fleet mode seals to the fleet alone, whatever kind of domain is staged.
		{sealdomain.WriteFleet, c, h, []*agekey.Recipient{h}},
		{sealdomain.WriteFleet, h, c, []*agekey.Recipient{c}},
	}
	for _, tc := range cases {
		got, err := sealdomain.Recipients(tc.mode, tc.domain, tc.fleet)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("mode %q: Recipients = %v, %v; want %v", tc.mode, got, err, tc.want)
		}
	}
}

// auto and fleet boot before a recipient is staged, but a domain and fleet
// recipient of different kinds fail the boot in every mode, not each write.
func TestBootError(t *testing.T) {
	classic, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name          string
		mode          sealdomain.WriteMode
		domain, fleet *agekey.Recipient
		wantErr       bool
	}{
		{"auto nothing staged", sealdomain.WriteAuto, nil, nil, false},
		{"auto fleet only", sealdomain.WriteAuto, nil, classic.Recipient(), false},
		{"auto mixed kinds", sealdomain.WriteAuto, hybrid.Recipient(), classic.Recipient(), true},
		{"fleet without fleet", sealdomain.WriteFleet, nil, nil, false},
		{"dual mixed kinds", sealdomain.WriteDual, hybrid.Recipient(), classic.Recipient(), true},
		{"dual without domain", sealdomain.WriteDual, nil, classic.Recipient(), true},
		{"domain without domain", sealdomain.WriteDomain, nil, classic.Recipient(), true},
		{"domain hybrid", sealdomain.WriteDomain, hybrid.Recipient(), classic.Recipient(), false},
		{"domain classic", sealdomain.WriteDomain, classic.Recipient(), hybrid.Recipient(), false},
	}
	for _, tc := range cases {
		_, rerr := sealdomain.Recipients(tc.mode, tc.domain, tc.fleet)
		if got := sealdomain.BootError(tc.mode, rerr); (got != nil) != tc.wantErr {
			t.Errorf("%s: BootError = %v, want error %v", tc.name, got, tc.wantErr)
		}
	}
}

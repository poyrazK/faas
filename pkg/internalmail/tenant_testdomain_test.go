package internalmail

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/emersion/go-msgauth/dkim"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209094951

func TestTenantTestZonePolicy(t *testing.T) {
	r := testResolver{}
	for zone, ok := range map[string]bool{
		"":                    true,
		"test.mail.example":   true,
		"dkim.mail.example":   false, // the key zone itself
		"x.dkim.mail.example": false, // inside the key zone
		"mail.example":        false, // contains the key zone
		"not a zone":          false,
	} {
		p := testTenantPolicy(r)
		p.TestZone = zone
		if (p.validate() == nil) != ok {
			t.Fatal("test zone", zone, "valid =", !ok)
		}
	}
	p := testTenantPolicy(r)
	p.TestZone = "test.mail.example"
	for name, reserved := range map[string]bool{
		"dkim.mail.example": true, "a.dkim.mail.example": true, "test.mail.example": true,
		"0a.test.mail.example": true, "shop.example": false, "test.mail.example.org": false,
	} {
		if p.reserved(name) != reserved {
			t.Fatal("reserved", name, !reserved)
		}
	}
	if testDomainName("t-0000000000000000000000000000000a", "test.mail.example") != "0000000000000000000000000000000a.test.mail.example" ||
		testDomainName("platform", "test.mail.example") != "" || testDomainName("t-0000000000000000000000000000000a", "") != "" {
		t.Fatal("test domain name")
	}
	keys := &CloudflareKeys{ZoneID: "z", Token: "t", Suffixes: []string{"dkim.mail.example", "test.mail.example"}}
	if !keys.allows("s._domainkey.0a.test.mail.example") || !keys.allows("s.id.dkim.mail.example") || keys.allows("api.example") || keys.allows("test.mail.example") {
		t.Fatal("publisher suffixes")
	}
}

func TestPGTenantTestDomain(t *testing.T) {
	f := fixture(t)
	f.service.TenantsEnabled = func() bool { return true }
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	f.service.TenantDomains.TestZone = "test.mail.example"
	ns := "t-0000000000000000000000000000000a"
	a, err := f.service.Tenant(t.Context(), ns)
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.EnsureTestDomain(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	name := "0000000000000000000000000000000a.test.mail.example"
	if d.Name != name || d.Status != "verified" || !d.Test || len(d.Records) != 0 {
		t.Fatalf("test domain = %+v", d)
	}
	if got := f.resolver[d.Selector+"._domainkey."+name]; len(got) != 1 || !strings.Contains(got[0], d.PublicKey) {
		t.Fatal("test domain key not published", got)
	}
	if again, err := a.EnsureTestDomain(t.Context()); err != nil || again.ID != d.ID {
		t.Fatal("test domain not reused", again.ID, err)
	}
	// Customers cannot register names in Gregale's zones.
	for _, reserved := range []string{name, "other.test.mail.example", "x.dkim.mail.example"} {
		if _, err := a.RegisterDomain(t.Context(), reserved); !errors.Is(err, ErrInvalid) {
			t.Fatal("registered a reserved name", reserved, err)
		}
	}
	// Another tenant's test domain is its own.
	b, err := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000b")
	if err != nil {
		t.Fatal(err)
	}
	if other, err := b.EnsureTestDomain(t.Context()); err != nil || other.Name == name {
		t.Fatal("tenants share a test domain", other.Name, err)
	}

	own := "owner@example.org"
	send := SendRequest{From: "App <hello@" + name + ">", To: []string{own}, Subject: "Hi", Text: "Test"}
	if _, err := a.Submit(t.Context(), "no-owner", send); !errors.Is(err, ErrTestRecipient) {
		t.Fatal("test send without the owner's address", err)
	}
	ctx := withTestRecipient(t.Context(), own)
	stranger := send
	stranger.To = []string{own, "stranger@example.org"}
	if _, err := a.Submit(ctx, "stranger", stranger); !errors.Is(err, ErrTestRecipient) {
		t.Fatal("test domain mailed a third party", err)
	}
	upper := send
	upper.To = []string{"Owner@Example.org"}
	if _, err := a.Submit(ctx, "own-0", upper); err != nil {
		t.Fatal("test send to the owner", err)
	}
	for i := 1; i < api.CustomerMailTestDomainDailyRecipients; i++ {
		if _, err := a.Submit(ctx, fmt.Sprintf("own-%d", i), send); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := a.Submit(ctx, "own-over", send); !errors.Is(err, ErrTestDomainLimit) {
		t.Fatal("test domain daily cap not enforced", err)
	}

	f.delivery.Store(true)
	if !f.service.workerPass(t.Context(), 0, func(err error) { t.Fatal(err) }) {
		t.Fatal("nothing delivered")
	}
	e := f.transport.envelopes[0]
	if !strings.HasSuffix(e.From, "@bounces.test.mail.example") {
		t.Fatal("test domain bounce address", e.From)
	}
	checks, err := dkim.VerifyWithOptions(bytes.NewReader(e.Data), &dkim.VerifyOptions{LookupTXT: func(n string) ([]string, error) { return f.resolver.LookupTXT(t.Context(), n) }})
	if err != nil || len(checks) != 1 || checks[0].Err != nil || checks[0].Domain != name {
		t.Fatal("test domain DKIM", checks, err)
	}
}

package internalmail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// adr: 20261209094951

func tenantDomainService() (*Service, testResolver, Domain) {
	r := testResolver{}
	p := testTenantPolicy(r)
	s := &Service{Resolver: r, tenantDomains: p}
	d := Domain{ID: "0b6f4c1e-1111-4222-8333-944455556666", Name: "customer.test", Selector: "gregale0b6f4c1e", VerificationToken: "abc", PublicKey: "MIIBkey"}
	return s, r, d
}

func TestTenantDomainRecords(t *testing.T) {
	s, _, d := tenantDomainService()
	got := s.domainResponse(d).Records
	want := []DNSRecord{
		{Name: "_gregale-mail.customer.test", Type: "TXT", Value: "gregale-mail-verification=abc"},
		{Name: "gregale0b6f4c1e._domainkey.customer.test", Type: "CNAME", Value: "gregale0b6f4c1e.0b6f4c1e111142228333944455556666.dkim.mail.example"},
		{Name: "bounces.customer.test", Type: "MX", Value: "10 bounce.mail.example"},
		{Name: "bounces.customer.test", Type: "TXT", Value: "v=spf1 include:_spf.mail.example -all"},
		{Name: "_dmarc.customer.test", Type: "TXT", Value: "v=DMARC1; p=none", Optional: true},
	}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if s.envelopeDomain(d) != "bounces.customer.test" {
		t.Fatal("tenant envelope domain", s.envelopeDomain(d))
	}
	if (&Service{}).envelopeDomain(d) != "customer.test" {
		t.Fatal("platform envelope domain changed")
	}
}

func TestVerifyTenantDomain(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r testResolver, k *resolverKeys)
		ok     bool
	}{
		{"all records", func(testResolver, *resolverKeys) {}, true},
		{"DMARC is optional", func(r testResolver, _ *resolverKeys) { delete(r, "_dmarc.customer.test") }, true},
		{"no verification TXT", func(r testResolver, _ *resolverKeys) { delete(r, "_gregale-mail.customer.test") }, false},
		{"no DKIM CNAME", func(r testResolver, _ *resolverKeys) { delete(r, "CNAME gregale0b6f4c1e._domainkey.customer.test") }, false},
		{"CNAME elsewhere", func(r testResolver, _ *resolverKeys) {
			r["CNAME gregale0b6f4c1e._domainkey.customer.test"] = []string{"evil.example"}
		}, false},
		{"no bounce MX", func(r testResolver, _ *resolverKeys) { delete(r, "MX bounces.customer.test") }, false},
		{"MX elsewhere", func(r testResolver, _ *resolverKeys) { r["MX bounces.customer.test"] = []string{"mx.other.example"} }, false},
		{"no SPF include", func(r testResolver, _ *resolverKeys) { r["bounces.customer.test"] = []string{"v=spf1 -all"} }, false},
		{"two SPF records", func(r testResolver, _ *resolverKeys) {
			r["bounces.customer.test"] = append(r["bounces.customer.test"], "v=spf1 include:other.example -all")
		}, false},
		{"key publish fails", func(_ testResolver, k *resolverKeys) { k.fail = errors.New("cloudflare down") }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, r, d := tenantDomainService()
			r.publish(s.domainResponse(d).Records)
			tc.mutate(r, s.tenantDomains.Keys.(*resolverKeys))
			err := s.verifyTenantDomain(t.Context(), d)
			if tc.ok != (err == nil) {
				t.Fatal(err)
			}
			if !tc.ok && !errors.Is(err, ErrUnverified) {
				t.Fatal("want ErrUnverified", err)
			}
		})
	}
	// A stale key at the key name is replaced on verification.
	s, r, d := tenantDomainService()
	r.publish(s.domainResponse(d).Records)
	r[s.tenantDomains.keyName(d)] = []string{"v=DKIM1; k=rsa; p=old"}
	if err := s.verifyTenantDomain(t.Context(), d); err != nil {
		t.Fatal("stale key not republished", err)
	}
	// A resolver without CNAME/MX support cannot verify tenant domains.
	s.Resolver = resolverFunc(func(ctx context.Context, name string) ([]string, error) { return r.LookupTXT(ctx, name) })
	if err := s.verifyTenantDomain(t.Context(), d); err == nil {
		t.Fatal("verified without CNAME/MX lookups")
	}
}

func TestSPFIncludes(t *testing.T) {
	const inc = "_spf.mail.example"
	cases := map[string]bool{
		"v=spf1 include:_spf.mail.example -all":               true,
		"v=spf1 +include:_SPF.mail.example ~all":              true,
		"v=spf1 ip4:192.0.2.1 include:_spf.mail.example -all": true,
		"v=spf1 -all include:_spf.mail.example":               false,
		"v=spf1 include:_spf.mail.example.evil -all":          false,
		"v=spf1 include:other.example -all":                   false,
		"spf1 include:_spf.mail.example -all":                 false,
		"v=spf10 include:_spf.mail.example -all":              false,
	}
	for value, want := range cases {
		if spfIncludes([]string{value}, inc) != want {
			t.Fatal(value, !want)
		}
	}
	if spfIncludes(nil, inc) {
		t.Fatal("no record accepted")
	}
}

type fakeCloudflare struct {
	mu      sync.Mutex
	records map[string]cfKeyRecord // by name
	calls   []string
	refuse  bool
}

func (f *fakeCloudflare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method)
	reply := func(result any) {
		raw, _ := json.Marshal(result)
		_ = json.NewEncoder(w).Encode(cfKeyEnvelope{Success: true, Result: raw})
	}
	if f.refuse || r.Header.Get("Authorization") != "Bearer cf-token" || !strings.HasPrefix(r.URL.Path, "/zones/zone1/dns_records") {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":10000}]}`)
		return
	}
	switch r.Method {
	case http.MethodGet:
		out := []cfKeyRecord{}
		if rec, ok := f.records[r.URL.Query().Get("name")]; ok {
			out = append(out, rec)
		}
		reply(out)
	case http.MethodPost, http.MethodPut:
		var body struct{ Name, Content, Type string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Type != "TXT" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.records[body.Name] = cfKeyRecord{ID: "id-" + body.Name, Content: `"` + body.Content + `"`}
		reply(f.records[body.Name])
	}
}

func TestCloudflareKeysPublishTXT(t *testing.T) {
	fake := &fakeCloudflare{records: map[string]cfKeyRecord{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	keys := &CloudflareKeys{BaseURL: srv.URL, ZoneID: "zone1", Token: "cf-token", Suffixes: []string{"dkim.mail.example"}}
	name := "sel.abc.dkim.mail.example"
	steps := []struct {
		value string
		calls []string
	}{
		{"v=DKIM1; p=one", []string{"GET", "POST"}},
		{"v=DKIM1; p=one", []string{"GET"}},
		{"v=DKIM1; p=two", []string{"GET", "PUT"}},
	}
	for _, step := range steps {
		fake.calls = nil
		if err := keys.PublishTXT(t.Context(), name, step.value); err != nil {
			t.Fatal(err)
		}
		if strings.Join(fake.calls, ",") != strings.Join(step.calls, ",") {
			t.Fatal(step.value, fake.calls)
		}
	}
	if fake.records[name].Content != `"v=DKIM1; p=two"` {
		t.Fatal(fake.records[name])
	}
	for _, outside := range []string{"dkim.mail.example", "api.gregale.dev", "x.evildkim.mail.example", "x.dkim.mail.example.evil"} {
		fake.calls = nil
		if err := keys.PublishTXT(t.Context(), outside, "v=DKIM1"); !errors.Is(err, ErrInvalid) || len(fake.calls) != 0 {
			t.Fatal("published outside the key zone", outside, err)
		}
	}
	fake.refuse = true
	err := keys.PublishTXT(t.Context(), name, "v=DKIM1; p=three")
	if err == nil || strings.Contains(err.Error(), "cf-token") || !strings.Contains(err.Error(), "10000") {
		t.Fatal("refusal", err)
	}
}

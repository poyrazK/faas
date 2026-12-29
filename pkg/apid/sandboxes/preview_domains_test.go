// adr: 20261225220552
package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type domainStore struct {
	*fakeStore
	d   *agentstore.PreviewDomain
	got agentstore.PreviewDomainCheck
}

func (s *domainStore) CreatePreviewDomain(_ context.Context, acct, domain, token string, _ int) (agentstore.PreviewDomain, error) {
	if s.d != nil {
		return agentstore.PreviewDomain{}, agentstore.ErrPreviewDomainExists
	}
	s.d = &agentstore.PreviewDomain{ID: "7d1b", AccountID: acct, Domain: domain, ChallengeToken: token}
	return *s.d, nil
}

func (s *domainStore) PreviewDomains(context.Context, string) ([]agentstore.PreviewDomain, error) {
	if s.d == nil {
		return nil, nil
	}
	return []agentstore.PreviewDomain{*s.d}, nil
}

func (s *domainStore) PreviewDomain(_ context.Context, _, domain string) (agentstore.PreviewDomain, error) {
	if s.d == nil || s.d.Domain != domain {
		return agentstore.PreviewDomain{}, agentstore.ErrNotFound
	}
	return *s.d, nil
}

func (s *domainStore) PreviewDomainsDue(context.Context, time.Time, time.Duration, time.Duration, time.Duration, int) ([]agentstore.PreviewDomain, error) {
	return nil, nil
}

func (s *domainStore) RecordPreviewDomainCheck(_ context.Context, _ string, c agentstore.PreviewDomainCheck, _ time.Time) error {
	s.got = c
	if now := time.Now(); c.TXT {
		s.d.VerifiedAt = &now
	}
	s.d.RoutingOK, s.d.DelegationOK = c.Routing, c.Delegation
	return nil
}

func (s *domainStore) DeletePreviewDomain(context.Context, string, string) error { return nil }

// fakeDNS answers from maps; a missing name is not found, and a name in
// broken fails.
type fakeDNS struct {
	txt    map[string][]string
	cname  map[string]string
	hosts  map[string][]string
	broken bool
}

func (f fakeDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	if f.broken {
		return nil, errors.New("timeout")
	}
	if v, ok := f.txt[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{Name: name, IsNotFound: true}
}
func (f fakeDNS) LookupCNAME(_ context.Context, name string) (string, error) {
	return f.cname[name], nil
}
func (f fakeDNS) LookupHost(_ context.Context, name string) ([]string, error) {
	return f.hosts[name], nil
}

func TestPreviewDomains(t *testing.T) {
	f := newFixture(t)
	store := &domainStore{fakeStore: f.store}
	f.h.Store, f.h.PreviewDomain = store, previewDomain
	create := func(acct state.Account, domain string) (int, string) {
		w := httptest.NewRecorder()
		f.h.CreatePreviewDomain(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"domain":"`+domain+`"}`)), acct)
		return w.Code, w.Body.String()
	}
	if code, body := create(pro(), "preview.theirs.com"); code != http.StatusUnprocessableEntity || !strings.Contains(body, api.CodeSandboxUnsupported) {
		t.Fatalf("while off = %d %s", code, body)
	}
	dns := fakeDNS{}
	opts := sandboxes.PreviewDomainOptions{On: true, Target: "edge.gregale.dev", ChallengeZone: "acme.gregale.dev",
		Owned: func() []string { return []string{"gregale.dev", "gregale.app"} }, DNS: &dns}
	f.h.PreviewDomains = opts
	for _, bad := range []string{"", "*.theirs.com", "localhost", "co.uk", "10.0.0.1", "x.gregale.app", "a.acme.gregale.dev", previewDomain, "a_b.theirs.com"} {
		if code, body := create(pro(), bad); code != http.StatusBadRequest {
			t.Errorf("%q = %d %s, want 400", bad, code, body)
		}
	}
	hobby := pro()
	hobby.Plan = api.PlanHobby
	if code, body := create(hobby, "preview.theirs.com"); code == http.StatusCreated || !strings.Contains(body, "SandboxPreviewDomainsMax") {
		t.Fatalf("Hobby = %d %s", code, body)
	}
	code, body := create(pro(), "Preview.Theirs.com.")
	var got api.SandboxPreviewDomain
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, body)
	}
	if got.Domain != "preview.theirs.com" || got.State != api.SandboxPreviewDomainPending || len(got.Records) != 3 || !strings.Contains(got.Warning, ".theirs.com") {
		t.Fatalf("created = %+v", got)
	}
	if r := got.Records[2]; r.Name != "_acme-challenge.preview.theirs.com" || r.Value != "7d1b.acme.gregale.dev" {
		t.Fatalf("delegation record = %+v", r)
	}

	verify := func() (int, api.SandboxPreviewDomain) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.SetPathValue("domain", "PREVIEW.theirs.com")
		w := httptest.NewRecorder()
		f.h.VerifyPreviewDomain(w, r, pro())
		var out api.SandboxPreviewDomain
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := verify(); code != http.StatusOK || out.Verified || store.got != (agentstore.PreviewDomainCheck{}) {
		t.Fatalf("no records = %d %+v, stored %+v", code, out, store.got)
	}
	dns.broken = true
	if code, _ := verify(); code != http.StatusServiceUnavailable || !store.got.TXTUnknown {
		t.Fatalf("resolver down = %d, stored %+v", code, store.got)
	}
	dns = fakeDNS{
		txt:   map[string][]string{"_faas-verify.preview.theirs.com": {"other", store.d.ChallengeToken}},
		cname: map[string]string{"_acme-challenge.preview.theirs.com": "7D1B.acme.gregale.dev."},
		hosts: map[string][]string{"gregale-preview-check.preview.theirs.com": {"198.51.100.1", "203.0.113.9"}, "edge.gregale.dev": {"198.51.100.1"}},
	}
	if code, out := verify(); code != http.StatusOK || !out.Verified || out.Records[1].OK || !out.Records[2].OK || out.State != api.SandboxPreviewDomainPending {
		t.Fatalf("one foreign address = %d %+v", code, out)
	}
	dns.hosts["gregale-preview-check.preview.theirs.com"] = []string{"198.51.100.1"}
	if _, out := verify(); out.State != api.SandboxPreviewDomainIssuing {
		t.Fatalf("records right = %+v", out)
	}
	store.d.CertError = "order failed"
	if _, out := verify(); out.State != api.SandboxPreviewDomainFailed || out.CertificateError != "order failed" {
		t.Fatalf("failed order = %+v", out)
	}
	soon := time.Now().Add(1000 * 24 * time.Hour)
	store.d.CertNotAfter = &soon
	if _, out := verify(); out.State != api.SandboxPreviewDomainActive {
		t.Fatalf("a failed renewal with a valid certificate = %+v", out)
	}
}

func TestPortHostname(t *testing.T) {
	f := newFixture(t)
	soon, now := time.Now().Add(1000*24*time.Hour), time.Now()
	store := &domainStore{fakeStore: f.store, d: &agentstore.PreviewDomain{ID: "7d1b", Domain: "preview.theirs.com", VerifiedAt: &now, CertNotAfter: &soon}}
	f.h.PreviewDomain = previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	f.h.Store = store
	var p api.SandboxPort
	expose := func(acct state.Account, body string) (int, api.Problem) {
		return f.port(t, f.h.ExposePort, acct, http.MethodPost, sb.ID, "", body, &p)
	}
	const named = `{"port":3000,"hostname":"Demo.preview.theirs.com"}`
	if code, prob := expose(pro(), named); code != http.StatusUnprocessableEntity || prob.Code != api.CodeSandboxUnsupported {
		t.Fatalf("while off = %d %+v", code, prob)
	}
	f.h.PreviewDomains = sandboxes.PreviewDomainOptions{On: true, Target: "edge.gregale.dev", ChallengeZone: "acme.gregale.dev"}
	hobby := pro()
	hobby.Plan = api.PlanHobby
	if code, _ := expose(hobby, named); code == http.StatusCreated {
		t.Fatal("Hobby chose a name")
	}
	if code, _ := expose(pro(), `{"port":3000,"hostname":"a_b.preview.theirs.com"}`); code != http.StatusBadRequest {
		t.Fatalf("a bad label = %d", code)
	}
	own := "https://3000-" + sb.ID + ".preview.theirs.com"
	if code, prob := expose(pro(), named); code != http.StatusCreated || p.Hostname != "demo.preview.theirs.com" ||
		len(p.CustomURLs) != 2 || p.CustomURLs[0] != "https://demo.preview.theirs.com" || p.CustomURLs[1] != own {
		t.Fatalf("named = %d %+v %+v", code, p, prob)
	}
	if code, prob := expose(pro(), `{"port":8080,"hostname":"demo.preview.theirs.com"}`); code != http.StatusConflict ||
		prob.Code != api.CodeSandboxPreviewHostnameTaken || !strings.Contains(prob.Detail, sb.ID) {
		t.Fatalf("taken = %d %+v", code, prob)
	}
	if code, _ := expose(pro(), `{"port":3000}`); code != http.StatusCreated || p.Hostname == "" {
		t.Fatalf("kept = %d %+v", code, p)
	}
	if code, _ := expose(pro(), `{"port":3000,"hostname":""}`); code != http.StatusCreated || p.Hostname != "" || len(p.CustomURLs) != 1 || p.CustomURLs[0] != own {
		t.Fatalf("released = %d %+v", code, p)
	}
}

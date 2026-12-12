package internalmail

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// The tenant test domain (ADR-20261209094951 §3). Each customer gets
// <namespace hex>.<test zone>, a subdomain of gregale.dev that Gregale owns,
// so it sends without any DNS work. It reaches only the account's own
// verified address, which apid passes on every send, and at most
// api.CustomerMailTestDomainDailyRecipients a day, so it cannot be used to
// mail third parties.

// TenantTestRecipientHeader carries the account's own verified address on a
// tenant send. A test-domain send to any other address is refused.
const TenantTestRecipientHeader = "X-Gregale-Test-Recipient"

type testRecipientKey struct{}

func withTestRecipient(ctx context.Context, address string) context.Context {
	return context.WithValue(ctx, testRecipientKey{}, address)
}

// testRecipientsAllowed reports whether every recipient is the account's
// own address.
func testRecipientsAllowed(ctx context.Context, to []string) bool {
	own, _ := ctx.Value(testRecipientKey{}).(string)
	if own == "" || len(to) == 0 {
		return false
	}
	for _, address := range to {
		if !strings.EqualFold(address, own) {
			return false
		}
	}
	return true
}

func testDomainName(namespace, zone string) string {
	if zone == "" || !validTenantNamespace(namespace) {
		return ""
	}
	return strings.TrimPrefix(namespace, tenantNamespacePrefix) + "." + zone
}

func (s *Service) testDomainName() string {
	if s.tenantDomains == nil {
		return ""
	}
	return testDomainName(s.tenantNamespace, s.tenantDomains.TestZone)
}

func (s *Service) isTestDomain(d Domain) bool {
	name := s.testDomainName()
	return name != "" && strings.EqualFold(d.Name, name)
}

// EnsureTestDomain creates the tenant's test domain if needed, publishes its
// DKIM key and marks it verified. Repeating it changes nothing.
func (s *Service) EnsureTestDomain(ctx context.Context) (DomainResponse, error) {
	if !s.enabled() {
		return DomainResponse{}, ErrDisabled
	}
	name := s.testDomainName()
	if name == "" {
		return DomainResponse{}, ErrNotFound
	}
	d, err := s.Store.DomainByName(ctx, name)
	if errors.Is(err, ErrNotFound) {
		if d, err = s.newDomain(name); err == nil {
			if d, err = s.Store.CreateDomain(ctx, d); err != nil {
				// A concurrent request may have created it first.
				d, err = s.Store.DomainByName(ctx, name)
			}
		}
	}
	if err != nil {
		return DomainResponse{}, err
	}
	if d.Status == "disabled" {
		return DomainResponse{}, ErrConflict
	}
	if err := s.publishTenantKey(ctx, d); err != nil {
		return DomainResponse{}, ErrKeyPublish
	}
	if d.Status != "verified" {
		if err := s.confirmVerifiedDomain(ctx, d); err != nil {
			return DomainResponse{}, err
		}
		if d, err = s.Store.Domain(ctx, d.ID); err != nil {
			return DomainResponse{}, err
		}
	}
	return s.domainResponse(d), nil
}

func (s *Service) postTestDomain(w http.ResponseWriter, r *http.Request) {
	d, err := s.EnsureTestDomain(r.Context())
	respond(w, d, err, http.StatusOK)
}

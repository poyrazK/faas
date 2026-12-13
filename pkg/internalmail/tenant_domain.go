package internalmail

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Customer sending domains (ADR-20261209094951 §3, slice 2).
//
// A customer domain is set up once and never needs another DNS change:
//
//   - _gregale-mail.<domain> TXT proves control of the domain.
//   - <selector>._domainkey.<domain> CNAME points at a key Gregale publishes
//     at <selector>.<domain id>.<key zone>, so Gregale can rotate it.
//   - bounces.<domain> MX and SPF make bounces.<domain> the return path:
//     every envelope sender is bounce+<recipient>@bounces.<domain>, so the
//     customer's root SPF record is never touched. DMARC passes through the
//     aligned DKIM signature and relaxed SPF alignment.
//   - _dmarc.<domain> is recommended, not required.

// TenantDomainPolicy is where Gregale hosts customer DKIM keys and receives
// bounces. Every field is required with tenants on.
type TenantDomainPolicy struct {
	// KeyZone is the Gregale-owned DNS name under which customer DKIM keys
	// are published, e.g. dkim.mail.gregale.dev.
	KeyZone string
	// BounceMX is the host customers point bounces.<domain> MX at.
	BounceMX string
	// SPFInclude is the Gregale SPF record listing every sending IP, which
	// customers include from bounces.<domain>.
	SPFInclude string
	// TestZone, when set, gives each tenant a test domain
	// <namespace hex>.<TestZone> that needs no DNS work (see
	// tenant_testdomain.go). Its bounces go to bounces.<TestZone>, whose MX
	// and SPF records the operator publishes once.
	TestZone string
	// Keys publishes DKIM public keys under KeyZone and TestZone.
	Keys KeyPublisher
}

// KeyPublisher creates or replaces one TXT record. It must refuse names
// outside its zone.
type KeyPublisher interface {
	PublishTXT(ctx context.Context, name, value string) error
}

// cnameMXResolver is the part of net.Resolver tenant verification needs
// beyond TXT lookups.
type cnameMXResolver interface {
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
}

const bounceLabel = "bounces"

func (p *TenantDomainPolicy) validate() error {
	if p == nil || !validDomain(p.KeyZone) || !validDomain(p.BounceMX) || !validDomain(strings.TrimPrefix(p.SPFInclude, "_")) || p.Keys == nil {
		return errors.New("internal mail: tenants require a DKIM key zone, bounce MX host, SPF include and key publisher")
	}
	if p.TestZone != "" && (!validDomain(p.TestZone) || within(p.TestZone, p.KeyZone) || within(p.KeyZone, p.TestZone)) {
		return errors.New("internal mail: the tenant test zone must be a valid DNS name apart from the DKIM key zone")
	}
	return nil
}

// within reports whether name is zone or a name under it.
func within(name, zone string) bool {
	name, zone = strings.ToLower(name), strings.ToLower(zone)
	return name == zone || strings.HasSuffix(name, "."+zone)
}

// reserved reports whether customers may not register name: Gregale's own
// key and test zones.
func (p *TenantDomainPolicy) reserved(name string) bool {
	return within(name, p.KeyZone) || p.TestZone != "" && within(name, p.TestZone)
}

// keyName is where Gregale publishes a customer domain's DKIM key.
func (p *TenantDomainPolicy) keyName(d Domain) string {
	return d.Selector + "." + strings.ReplaceAll(d.ID, "-", "") + "." + p.KeyZone
}

func dkimValue(d Domain) string { return "v=DKIM1; k=rsa; p=" + d.PublicKey }

func (s *Service) tenantDomainResponse(d Domain) DomainResponse {
	p := s.tenantDomains
	if s.isTestDomain(d) {
		return DomainResponse{Domain: d, Records: []DNSRecord{}, Test: true}
	}
	return DomainResponse{Domain: d, Records: []DNSRecord{
		{Name: "_gregale-mail." + d.Name, Type: "TXT", Value: "gregale-mail-verification=" + d.VerificationToken},
		{Name: d.Selector + "._domainkey." + d.Name, Type: "CNAME", Value: p.keyName(d)},
		{Name: bounceLabel + "." + d.Name, Type: "MX", Value: "10 " + p.BounceMX},
		{Name: bounceLabel + "." + d.Name, Type: "TXT", Value: "v=spf1 include:" + p.SPFInclude + " -all"},
		{Name: "_dmarc." + d.Name, Type: "TXT", Value: "v=DMARC1; p=none", Optional: true},
	}}
}

// publishTenantKey publishes the domain's DKIM key in Gregale's key zone.
// It is an idempotent upsert, repeated on registration and verification so
// a failed publish heals on retry.
func (s *Service) publishTenantKey(ctx context.Context, d Domain) error {
	ctx, cancel := context.WithTimeout(ctx, api.InternalMailDNSVerifyTimeout)
	defer cancel()
	name := s.tenantDomains.keyName(d)
	if s.isTestDomain(d) {
		name = d.Selector + "._domainkey." + d.Name
	}
	return s.tenantDomains.Keys.PublishTXT(ctx, name, dkimValue(d))
}

// verifyTenantDomain checks every required customer record, then that the
// DKIM key Gregale published resolves through the customer's CNAME.
func (s *Service) verifyTenantDomain(ctx context.Context, d Domain) error {
	p := s.tenantDomains
	resolver, ok := s.Resolver.(cnameMXResolver)
	if !ok {
		return ErrInvalid
	}
	if err := s.publishTenantKey(ctx, d); err != nil {
		return ErrUnverified
	}
	if s.isTestDomain(d) {
		// Gregale owns the test zone: publishing the key is the whole setup.
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.InternalMailDNSVerifyTimeout)
	defer cancel()
	values, err := s.Resolver.LookupTXT(ctx, "_gregale-mail."+d.Name)
	if err != nil || !contains(values, "gregale-mail-verification="+d.VerificationToken) {
		return ErrUnverified
	}
	target, err := resolver.LookupCNAME(ctx, d.Selector+"._domainkey."+d.Name)
	if err != nil || !sameHost(target, p.keyName(d)) {
		return ErrUnverified
	}
	keys, err := s.Resolver.LookupTXT(ctx, p.keyName(d))
	if err != nil || len(keys) != 1 || dkimPublicValue(keys[0]) != d.PublicKey {
		return ErrUnverified
	}
	mx, err := resolver.LookupMX(ctx, bounceLabel+"."+d.Name)
	if err != nil || !mxIncludes(mx, p.BounceMX) {
		return ErrUnverified
	}
	spf, err := s.Resolver.LookupTXT(ctx, bounceLabel+"."+d.Name)
	if err != nil || !spfIncludes(spf, p.SPFInclude) {
		return ErrUnverified
	}
	return nil
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func sameHost(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func mxIncludes(records []*net.MX, host string) bool {
	for _, r := range records {
		if r != nil && sameHost(r.Host, host) {
			return true
		}
	}
	return false
}

// spfIncludes accepts exactly one SPF record that includes ours before any
// "all" mechanism.
func spfIncludes(values []string, include string) bool {
	count, found := 0, false
	for _, value := range values {
		fields := strings.Fields(value)
		if len(fields) == 0 || fields[0] != "v=spf1" {
			continue
		}
		count++
		for _, f := range fields[1:] {
			if strings.HasSuffix(strings.TrimLeft(f, "+-~?"), "all") {
				break
			}
			if strings.EqualFold(strings.TrimPrefix(f, "+"), "include:"+include) {
				found = true
				break
			}
		}
	}
	return count == 1 && found
}

// envelopeDomain is the domain of a recipient's envelope sender: the
// customer's bounce subdomain for tenants, the domain itself otherwise.
func (s *Service) envelopeDomain(d Domain) string {
	if s.isTestDomain(d) {
		return bounceLabel + "." + s.tenantDomains.TestZone
	}
	if s.tenantDomains != nil {
		return bounceLabel + "." + d.Name
	}
	return d.Name
}

package internalmail

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adr: 20261209094951

const tenantToken = "tenant-token-0123456789abcdef0123456789"

func TestTenantNamespaceShape(t *testing.T) {
	ns, ok := TenantNamespace("6F1C2D3E-4A5B-4C6D-8E9F-0A1B2C3D4E5F")
	if !ok || ns != "t-6f1c2d3e4a5b4c6d8e9f0a1b2c3d4e5f" {
		t.Fatal(ns, ok)
	}
	for _, bad := range []string{"platform", "t-", "t-6f1c", "t-6F1C2D3E4A5B4C6D8E9F0A1B2C3D4E5F", "t-6f1c2d3e4a5b4c6d8e9f0a1b2c3d4e5g", "x-6f1c2d3e4a5b4c6d8e9f0a1b2c3d4e5f"} {
		if validTenantNamespace(bad) {
			t.Fatal("accepted", bad)
		}
	}
	if !validNamespace(ns) {
		t.Fatal("tenant namespace is not a valid store namespace")
	}
}

func TestTenantConfig(t *testing.T) {
	base := map[string]string{EnableEnv: "1", "FAAS_INTERNAL_MAIL_TOKEN": testToken, "FAAS_INTERNAL_MAIL_AGE_IDENTITY_PATH": "/private/mail.age", "FAAS_INTERNAL_MAIL_SENDING_IP": "192.0.2.10"}
	get := func(key string) string { return base[key] }
	cfg, err := LoadConfig(get)
	if err != nil || cfg.Tenants || cfg.DeliveryWorkers != 1 {
		t.Fatal(cfg, err)
	}
	base["FAAS_INTERNAL_MAIL_NAMESPACE"] = "t-0000000000000000000000000000000a"
	if _, err := LoadConfig(get); err == nil {
		t.Fatal("operator namespace may not be a tenant namespace")
	}
	delete(base, "FAAS_INTERNAL_MAIL_NAMESPACE")
	base[TenantsEnableEnv] = "1"
	dkimEnv := map[string]string{
		"FAAS_INTERNAL_MAIL_TENANT_DKIM_ZONE":        "dkim.mail.example",
		"FAAS_INTERNAL_MAIL_TENANT_BOUNCE_MX":        "bounce.mail.example",
		"FAAS_INTERNAL_MAIL_TENANT_SPF_INCLUDE":      "_spf.mail.example",
		"FAAS_INTERNAL_MAIL_DKIM_CLOUDFLARE_ZONE_ID": "zone123",
		"FAAS_INTERNAL_MAIL_DKIM_CLOUDFLARE_TOKEN":   "cloudflare-dns-token-0123456789abcdef",
	}
	for key, value := range dkimEnv {
		base[key] = value
	}
	for _, token := range []string{"", "short", testToken} {
		base["FAAS_INTERNAL_MAIL_TENANT_TOKEN"] = token
		if _, err := LoadConfig(get); err == nil {
			t.Fatal("tenants accepted a missing, short or reused token")
		}
	}
	base["FAAS_INTERNAL_MAIL_TENANT_TOKEN"] = tenantToken
	for key, value := range dkimEnv {
		delete(base, key)
		if _, err := LoadConfig(get); err == nil {
			t.Fatal("tenants accepted a config without", key)
		}
		base[key] = value
	}
	for _, limit := range []string{"0", "-1", "1000001", "x"} {
		base["FAAS_INTERNAL_MAIL_TENANT_DAILY_LIMIT"] = limit
		if _, err := LoadConfig(get); err == nil {
			t.Fatal("accepted tenant daily limit", limit)
		}
	}
	delete(base, "FAAS_INTERNAL_MAIL_TENANT_DAILY_LIMIT")
	for _, workers := range []string{"0", "65", "x"} {
		base["FAAS_INTERNAL_MAIL_DELIVERY_WORKERS"] = workers
		if _, err := LoadConfig(get); err == nil {
			t.Fatal("accepted delivery workers", workers)
		}
	}
	base["FAAS_INTERNAL_MAIL_DELIVERY_WORKERS"] = "8"
	// Tenants on: delivery no longer needs the platform pilot allowlist.
	base[DeliveryEnableEnv] = "1"
	base["FAAS_INTERNAL_MAIL_SMTP_ADDR"] = "127.0.0.1:2525"
	cfg, err = LoadConfig(get)
	if err != nil || !cfg.Tenants || cfg.TenantToken != tenantToken || cfg.TenantDailyLimit != 10_000 || cfg.DeliveryWorkers != 8 || cfg.TenantDomains == nil || cfg.TenantDomains.KeyZone != "dkim.mail.example" {
		t.Fatal(cfg, err)
	}
	if cfg.TenantDomains.TestZone != "" {
		t.Fatal("test zone set without configuration")
	}
	base["FAAS_INTERNAL_MAIL_TENANT_TEST_ZONE"] = "x.dkim.mail.example"
	if _, err := LoadConfig(get); err == nil {
		t.Fatal("accepted a test zone inside the key zone")
	}
	base["FAAS_INTERNAL_MAIL_TENANT_TEST_ZONE"] = "test.mail.example"
	cfg, err = LoadConfig(get)
	if err != nil || cfg.TenantDomains.TestZone != "test.mail.example" ||
		!cfg.TenantDomains.Keys.(*CloudflareKeys).allows("s._domainkey.a.test.mail.example") {
		t.Fatal("test zone", cfg.TenantDomains, err)
	}
	base[TenantsEnableEnv] = "0"
	if _, err := LoadConfig(get); err == nil {
		t.Fatal("platform-only delivery accepted an empty allowlist")
	}
}

func TestPGTenantNamespacesAreIsolatedAndDelivered(t *testing.T) {
	f := fixture(t)
	f.service.TenantDailyLimit = 3
	if _, err := f.service.Tenant(t.Context(), "t-00000000000000000000000000000001"); !errors.Is(err, errTenantsDisabled) {
		t.Fatal("tenant served with tenants off", err)
	}
	f.service.TenantsEnabled = func() bool { return true }
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	// The platform allowlist denies everyone; tenants must not inherit it.
	f.service.RecipientAllowed = func(string) bool { return false }
	if _, err := f.service.Tenant(t.Context(), "platform"); !errors.Is(err, ErrInvalid) {
		t.Fatal("platform namespace reachable as a tenant", err)
	}
	a, err := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000b")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000a"); again != a {
		t.Fatal("tenant service not reused")
	}
	domain, err := a.RegisterDomain(t.Context(), "customer.test")
	if err != nil {
		t.Fatal(err)
	}
	f.resolver.publish(domain.Records)
	if _, err := a.VerifyDomain(t.Context(), domain.ID); err != nil {
		t.Fatal(err)
	}
	send := SendRequest{From: "Shop <orders@customer.test>", To: []string{"buyer@example.org", "second@example.org"}, Subject: "Your order", Text: "Order 42 shipped"}
	m, err := a.Submit(t.Context(), "order-42", send)
	if err != nil {
		t.Fatal(err)
	}
	// Another tenant sees neither the domain nor the message, and cannot
	// send from the domain.
	if _, err := b.Store.DomainByName(t.Context(), "customer.test"); !errors.Is(err, ErrNotFound) {
		t.Fatal("domain visible across tenants", err)
	}
	if _, err := b.Store.Message(t.Context(), m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("message visible across tenants", err)
	}
	if _, err := b.Submit(t.Context(), "order-42", send); err == nil {
		t.Fatal("tenant sent from another tenant's domain")
	}
	if _, err := f.store.Message(t.Context(), m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("tenant message visible in the platform namespace", err)
	}
	// The tenant daily limit (3) applies per namespace.
	if _, err := a.Submit(t.Context(), "order-43", send); !errors.Is(err, ErrQuota) {
		t.Fatal("tenant daily limit not enforced", err)
	}
	// The monthly limit apid passes is checked at admission: 2 used, a
	// limit of 3 refuses another 2.
	one := send
	one.To = []string{"buyer@example.org"}
	if _, err := a.Submit(withMonthlyLimit(t.Context(), 2), "order-44", one); !errors.Is(err, ErrMonthlyLimit) {
		t.Fatal("monthly limit not enforced", err)
	}
	if month, err := a.Store.(*PGStore).monthRecipients(t.Context()); err != nil || month != 2 {
		t.Fatal("month usage", month, err)
	}

	f.delivery.Store(true)
	for range 5 {
		if !f.service.workerPass(t.Context(), 0, func(err error) { t.Fatal(err) }) {
			break
		}
	}
	if len(f.transport.envelopes) != 2 {
		t.Fatalf("delivered %d envelopes, want 2", len(f.transport.envelopes))
	}
	for _, e := range f.transport.envelopes {
		if !strings.HasPrefix(e.From, "bounce+") || !strings.HasSuffix(e.From, "@bounces.customer.test") {
			t.Fatal("bounce address not on the customer domain", e.From)
		}
		if !strings.Contains(string(e.Data), "DKIM-Signature:") || !strings.Contains(string(e.Data), "d=customer.test") {
			t.Fatal("message not DKIM-signed for the customer domain")
		}
	}
	due, err := f.store.dueTenantNamespaces(t.Context(), 10)
	if err != nil || len(due) != 0 {
		t.Fatal("tenant still due after delivery", due, err)
	}
	got, err := a.Store.Message(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got.Recipients {
		if r.Status != "submitted" {
			t.Fatal("recipient not submitted", r.Status, r.Code)
		}
	}
}

func TestPGTenantRoutesUseOnlyTheTenantToken(t *testing.T) {
	f := fixture(t)
	tenants := true
	f.service.TenantsEnabled = func() bool { return tenants }
	f.service.TenantToken = tenantToken
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	h, err := Handler(f.service, testToken)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, token string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"name":"customer.test"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	tenantDomains := TenantPath + "/t-0000000000000000000000000000000a/domains"
	if code := call(http.MethodPost, tenantDomains, testToken); code != http.StatusUnauthorized {
		t.Fatal("service token reached a tenant route", code)
	}
	if code := call(http.MethodPost, APIPath+"/domains", tenantToken); code != http.StatusUnauthorized {
		t.Fatal("tenant token reached a platform route", code)
	}
	if code := call(http.MethodPost, TenantPath+"/platform/domains", tenantToken); code != http.StatusBadRequest {
		t.Fatal("non-tenant namespace accepted", code)
	}
	if code := call(http.MethodPost, tenantDomains, tenantToken); code != http.StatusCreated {
		t.Fatal("tenant domain not created", code)
	}
	if code := call(http.MethodGet, tenantDomains, tenantToken); code != http.StatusOK {
		t.Fatal("tenant domains not listed", code)
	}
	if code := call(http.MethodGet, TenantPath+"/t-0000000000000000000000000000000a/usage", tenantToken); code != http.StatusOK {
		t.Fatal("tenant usage not served", code)
	}
	// Tenants send only through /sends, which requires the monthly limit.
	if code := call(http.MethodPost, TenantPath+"/t-0000000000000000000000000000000a/messages", tenantToken); code != http.StatusMethodNotAllowed && code != http.StatusNotFound {
		t.Fatal("tenant message route bypasses the monthly limit", code)
	}
	if code := call(http.MethodPost, TenantPath+"/t-0000000000000000000000000000000a/sends", tenantToken); code != http.StatusBadRequest {
		t.Fatal("tenant send accepted without a monthly limit", code)
	}
	tenants = false
	if code := call(http.MethodPost, tenantDomains, tenantToken); code != http.StatusNotFound {
		t.Fatal("tenant route served with tenants off", code)
	}
	f.service.TenantToken = testToken
	tenants = true
	if _, err := Handler(f.service, testToken); err == nil {
		t.Fatal("handler accepted a reused tenant token")
	}
}

package internalmail

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

// adr: 20261209094951

// A relay bounce for customer mail arrives on the platform report route
// and is recorded in the customer's namespace: its suppression and events
// belong to that tenant, not to the platform or another tenant.
func TestPGTenantBounceIsRecordedInTheTenant(t *testing.T) {
	f := fixture(t)
	f.service.TenantsEnabled = func() bool { return true }
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	f.service.ReportsEnabled = func() bool { return true }
	f.service.ReportToken = reportToken
	f.service.TenantToken = tenantToken
	a, err := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000b")
	if err != nil {
		t.Fatal(err)
	}
	domain, err := a.RegisterDomain(t.Context(), "customer.test")
	if err != nil {
		t.Fatal(err)
	}
	f.resolver.publish(domain.Records)
	if _, err := a.VerifyDomain(t.Context(), domain.ID); err != nil {
		t.Fatal(err)
	}
	m, err := a.Submit(t.Context(), "order-1", SendRequest{From: "orders@customer.test", To: []string{"one@example.net"}, Subject: "Order", Text: "Shipped"})
	if err != nil {
		t.Fatal(err)
	}
	f.delivery.Store(true)
	if !f.service.workerPass(t.Context(), 0, func(err error) { t.Fatal(err) }) {
		t.Fatal("nothing delivered")
	}

	h, err := Handler(f.service, testToken)
	if err != nil {
		t.Fatal(err)
	}
	id := m.Recipients[0].ID
	req := httptest.NewRequest(http.MethodPost, PostfixReportPath, bytes.NewReader(sampleDSN(id, "failed", "5.1.1")))
	req.Header.Set("Authorization", "Bearer "+reportToken)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set(ReportSenderHeader, "<>")
	req.Header.Set(ReportRecipientHeader, "bounce+"+id+"@bounces.customer.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant bounce: %d %s", w.Code, w.Body.String())
	}

	got, err := a.Store.Message(t.Context(), m.ID)
	if err != nil || got.Recipients[0].Status != "bounced" {
		t.Fatal("tenant recipient not bounced", got.Recipients, err)
	}
	if suppressed, err := a.Store.Suppressed(t.Context(), "one@example.net"); err != nil || !suppressed {
		t.Fatal("hard bounce not suppressed for the tenant", suppressed, err)
	}
	for name, store := range map[string]Store{"platform": f.store, "other tenant": b.Store} {
		if suppressed, err := store.Suppressed(t.Context(), "one@example.net"); err != nil || suppressed {
			t.Fatal("tenant bounce suppressed the address for", name, err)
		}
	}
	// With tenants off, the report is not routed to a tenant.
	f.service.TenantsEnabled = func() bool { return false }
	if target, err := f.service.reportService(t.Context(), id); err != nil || target != f.service {
		t.Fatal("report routed to a tenant with tenants off", err)
	}
}

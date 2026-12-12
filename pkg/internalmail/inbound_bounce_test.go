package internalmail

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	q "github.com/onebox-faas/faas/pkg/internalmail/sqlc"
)

// adr: 20261209094951

const inboundID = "71a25d88-9a8e-425f-9e9b-b28802234faa"

// Only a null-sender delivery status report whose returned headers name the
// recipient its envelope addresses is an inbound bounce.
func TestParseInboundBounceRejectsUncorrelatedMail(t *testing.T) {
	envelope := "bounce+" + inboundID + "@bounces.customer.test"
	dsn := sampleFeedback(inboundID, "customer.test", "one@example.net", "dsn", "5.1.1")
	report, ok := parseInboundBounce("<>", envelope, dsn)
	if !ok || report.RecipientID != inboundID || report.Kind != "bounced" || report.suppressionSource.id != inboundSourceID || !strings.HasPrefix(report.EventID, "inbound-dsn:") {
		t.Fatalf("valid inbound bounce rejected: %+v %v", report, ok)
	}
	again, _ := parseInboundBounce("<>", envelope, dsn)
	if again.EventID != report.EventID {
		t.Fatal("re-delivered bounce got a new event ID")
	}
	other := "0f4d3c8e-1b52-4e0e-9d6c-5c2f1e7a9b10"
	for name, tc := range map[string]struct {
		sender, recipient string
		raw               []byte
	}{
		"non-null sender":      {"someone@example.net", envelope, dsn},
		"not a bounce address": {"<>", "postmaster@bounces.customer.test", dsn},
		"other recipient":      {"<>", "bounce+" + other + "@bounces.customer.test", dsn},
		"complaint":            {"<>", envelope, sampleFeedback(inboundID, "customer.test", "one@example.net", "arf", "")},
		"plain message":        {"<>", envelope, []byte("From: a@example.net\r\nSubject: hi\r\n\r\nbody\r\n")},
		"empty":                {"<>", envelope, nil},
	} {
		if _, ok := parseInboundBounce(tc.sender, tc.recipient, tc.raw); ok {
			t.Error(name, "accepted")
		}
	}
}

// A late bounce for customer mail arriving on the relay's inbound MX is
// recorded in the tenant; anything that does not correlate is discarded
// with 200 so the relay drops it.
func TestPGInboundBounceIsRecordedInTheTenant(t *testing.T) {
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
	domain, err := a.RegisterDomain(t.Context(), "customer.test")
	if err != nil {
		t.Fatal(err)
	}
	f.resolver.publish(domain.Records)
	if _, err := a.VerifyDomain(t.Context(), domain.ID); err != nil {
		t.Fatal(err)
	}
	m, err := a.Submit(t.Context(), "order-1", SendRequest{From: "notify@customer.test", To: []string{"one@example.net"}, Subject: "Order", Text: "Shipped"})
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
	post := func(token, recipient string, raw []byte) (int, string) {
		req := httptest.NewRequest(http.MethodPost, InboundReportPath, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set(ReportSenderHeader, "<>")
		req.Header.Set(ReportRecipientHeader, recipient)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var body struct{ Status string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body.Status
	}
	envelope := "bounce+" + id + "@bounces.customer.test"

	if code, _ := post(testToken, envelope, sampleFeedback(id, "customer.test", "one@example.net", "dsn", "5.1.1")); code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatal("service token accepted on the inbound route", code)
	}
	// Returned headers naming another address or domain are not evidence.
	for name, raw := range map[string][]byte{
		"other address": sampleFeedback(id, "customer.test", "two@example.net", "dsn", "5.1.1"),
		"other domain":  sampleFeedback(id, "other.test", "one@example.net", "dsn", "5.1.1"),
		"unknown id":    sampleFeedback(inboundID, "customer.test", "one@example.net", "dsn", "5.1.1"),
	} {
		recipient := envelope
		if name == "unknown id" {
			recipient = "bounce+" + inboundID + "@bounces.customer.test"
		}
		if code, status := post(reportToken, recipient, raw); code != http.StatusOK || status != "discarded" {
			t.Fatal(name, "not discarded:", code, status)
		}
	}
	if got, err := a.Store.Message(t.Context(), m.ID); err != nil || got.Recipients[0].Status == "bounced" {
		t.Fatal("uncorrelated bounce changed the recipient", err)
	}

	if code, status := post(reportToken, envelope, sampleFeedback(id, "customer.test", "one@example.net", "dsn", "5.1.1")); code != http.StatusOK || status != "recorded" {
		t.Fatal("inbound bounce not recorded:", code, status)
	}
	got, err := a.Store.Message(t.Context(), m.ID)
	if err != nil || got.Recipients[0].Status != "bounced" || got.Recipients[0].Code != "inbound_dsn_5.1.1" {
		t.Fatal("tenant recipient not bounced with an inbound code", got.Recipients, err)
	}
	// A recipient can forge an inbound bounce from its own copy, so it never
	// counts toward the sender's bounce rate.
	window, err := a.Store.(*PGStore).queries.TenantAbuseWindow(t.Context(), a.Store.(*PGStore).pool, q.TenantAbuseWindowParams{
		Namespace: a.Store.(*PGStore).namespace, WindowDays: 30, WindowRecipients: 1000})
	if err != nil || window.Bounces != 0 {
		t.Fatal("inbound bounce counted toward the abuse window", window, err)
	}
	if suppressed, err := a.Store.Suppressed(t.Context(), "one@example.net"); err != nil || !suppressed {
		t.Fatal("inbound hard bounce not suppressed for the tenant", suppressed, err)
	}
	if suppressed, err := f.store.Suppressed(t.Context(), "one@example.net"); err != nil || suppressed {
		t.Fatal("inbound tenant bounce suppressed the platform address", err)
	}
	// The same bounce re-delivered is idempotent.
	if code, status := post(reportToken, envelope, sampleFeedback(id, "customer.test", "one@example.net", "dsn", "5.1.1")); code != http.StatusOK || status != "recorded" {
		t.Fatal("re-delivered inbound bounce:", code, status)
	}
}

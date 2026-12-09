package apidserver

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customeremail"
	"github.com/onebox-faas/faas/pkg/internalmail"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209094951

const fakeMaildTenantToken = "tenant-token-0123456789abcdef0123456789"

type fakeMaild struct {
	mu       sync.Mutex
	paths    []string
	limits   []string
	keys     []string
	refuse   string
	tokenBad bool
	owners   []string
	created  []string
}

// startFakeMaild serves maild's tenant routes on a Unix socket with a short
// path (macOS limits socket paths to 104 bytes).
func startFakeMaild(t *testing.T) (*fakeMaild, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "maild")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "m.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMaild{}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+fakeMaildTenantToken {
			f.tokenBad = true
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/domains"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(internalmail.DomainResponse{Domain: internalmail.Domain{ID: "d1", Name: "shop.test", Status: "pending"},
				Records: []internalmail.DNSRecord{{Name: "_gregale-mail.shop.test", Type: "TXT", Value: "gregale-mail-verification=x"},
					{Name: "_dmarc.shop.test", Type: "TXT", Value: "v=DMARC1; p=none", Optional: true}}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/verify"):
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "dkim_publish_unavailable"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sends"):
			f.limits = append(f.limits, r.Header.Get(internalmail.TenantMonthlyLimitHeader))
			f.keys = append(f.keys, r.Header.Get("Idempotency-Key"))
			f.owners = append(f.owners, r.Header.Get(internalmail.TenantTestRecipientHeader))
			f.created = append(f.created, r.Header.Get(internalmail.TenantAccountCreatedHeader))
			if f.refuse == "test_domain_recipient" || f.refuse == "tenant_paused" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": f.refuse})
				return
			}
			if f.refuse != "" {
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": f.refuse})
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(internalmail.MessageResponse{Message: internalmail.Message{ID: "m1", DomainID: "d1"},
				Recipients: []internalmail.Recipient{{ID: "r1", Address: "buyer@example.org", Status: "queued"}}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/test-domain"):
			_ = json.NewEncoder(w).Encode(internalmail.DomainResponse{Domain: internalmail.Domain{ID: "d2", Name: "abc.test.mail.example", Status: "verified"},
				Records: []internalmail.DNSRecord{}, Test: true})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/usage"):
			_ = json.NewEncoder(w).Encode(internalmail.TenantUsage{Month: 12, Today: 3, Pending: 1, DailyLimit: 400,
				Standing: internalmail.TenantStanding{State: "warned", Reason: "bounce_rate", Samples: 1000, Bounces: 45, Revision: 2}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/hold"):
			_ = json.NewEncoder(w).Encode(internalmail.TenantStanding{State: "held", Reason: "account_abuse", Revision: 1})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "not_found"})
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f, sock
}

func TestCustomerEmailSendAndAllowance(t *testing.T) {
	e := setup(t, api.PlanPro)
	// Without maild's tenant gate the routes answer unavailable.
	if rec := e.do(t, "GET", "/v1/email/usage", nil, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("usage without maild: %d %s", rec.Code, rec.Body.String())
	}
	f, sock := startFakeMaild(t)
	e.s.customerEmailClient = customeremail.New(sock, fakeMaildTenantToken)
	ns, _ := internalmail.TenantNamespace(e.acct.ID)

	rec := e.do(t, "POST", "/v1/email/domains", api.CreateEmailDomainRequest{Name: "shop.test"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body.String())
	}
	var domain api.EmailDomain
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil || domain.ID != "d1" || len(domain.Records) != 2 || domain.Records[0].Optional || !domain.Records[1].Optional {
		t.Fatalf("domain = %+v %v", domain, err)
	}
	// maild's own outages are unavailability, not a refused request.
	if rec := e.do(t, "POST", "/v1/email/domains/d1/verify", nil, nil); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "email_unavailable") {
		t.Fatalf("verify during a DKIM publish outage: %d %s", rec.Code, rec.Body.String())
	}

	send := api.SendEmailRequest{From: "orders@shop.test", To: []string{"buyer@example.org"}, Subject: "Order", Text: "Shipped"}
	rec = e.do(t, "POST", "/v1/email/messages", send, map[string]string{"Idempotency-Key": "order-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	var msg api.EmailMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &msg); err != nil || msg.ID != "m1" || len(msg.Recipients) != 1 || msg.Recipients[0].Status != "queued" {
		t.Fatalf("message = %+v %v", msg, err)
	}

	rec = e.do(t, "POST", "/v1/email/test-domain", nil, nil)
	var test api.EmailDomain
	if err := json.Unmarshal(rec.Body.Bytes(), &test); err != nil || rec.Code != http.StatusOK || !test.Test || test.Status != "verified" {
		t.Fatalf("test domain: %d %s", rec.Code, rec.Body.String())
	}
	f.mu.Lock()
	f.refuse = "test_domain_recipient"
	f.mu.Unlock()
	rec = e.do(t, "POST", "/v1/email/messages", send, nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "email_test_recipient") {
		t.Fatalf("test domain to a stranger: %d %s", rec.Code, rec.Body.String())
	}

	f.mu.Lock()
	f.refuse = "monthly_limit"
	f.mu.Unlock()
	rec = e.do(t, "POST", "/v1/email/messages", send, nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "email_allowance_reached") {
		t.Fatalf("send past allowance: %d %s", rec.Code, rec.Body.String())
	}

	rec = e.do(t, "GET", "/v1/email/usage", nil, nil)
	var usage api.EmailUsage
	if err := json.Unmarshal(rec.Body.Bytes(), &usage); err != nil || rec.Code != http.StatusOK ||
		usage.Allowance != 50_000 || usage.Month != 12 || usage.Plan != api.PlanPro || usage.DailyLimit != 400 ||
		usage.Standing.State != "warned" || usage.Standing.Reason != "bounce_rate" || usage.Standing.Bounces != 45 {
		t.Fatalf("usage: %d %s", rec.Code, rec.Body.String())
	}

	// A paused account's sends are refused with a standing pointer.
	f.mu.Lock()
	f.refuse = "tenant_paused"
	f.mu.Unlock()
	rec = e.do(t, "POST", "/v1/email/messages", send, nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "email_paused") {
		t.Fatalf("send while paused: %d %s", rec.Code, rec.Body.String())
	}
	// An abuse strike in the strike window holds the tenant in maild and
	// refuses the send. (A full abuse hold is refused earlier, as a
	// suspended account.)
	if _, err := e.store.RecordAccountAbuseStrike(t.Context(), e.acct.ID, state.AccountAbuseHoldCPUSustained, "", time.Now(), time.Hour); err != nil {
		t.Fatal(err)
	}
	rec = e.do(t, "POST", "/v1/email/messages", send, nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "email_held") {
		t.Fatalf("send while abuse-held: %d %s", rec.Code, rec.Body.String())
	}
	f.mu.Lock()
	if last := f.paths[len(f.paths)-1]; last != "POST "+internalmail.TenantPath+"/"+ns+"/hold" {
		t.Fatalf("abuse hold did not hold the tenant: %s", last)
	}
	f.mu.Unlock()

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tokenBad {
		t.Fatal("apid called maild without the tenant token")
	}
	for _, p := range f.paths {
		if !strings.HasPrefix(p[strings.Index(p, " ")+1:], internalmail.TenantPath+"/"+ns+"/") {
			t.Fatal("apid called outside the account's tenant namespace:", p)
		}
	}
	for _, owner := range f.owners {
		if owner != e.acct.Email || owner == "" {
			t.Fatalf("sends carried test recipient %q, want the account's own address", owner)
		}
	}
	wantCreated := ""
	if !e.acct.CreatedAt.IsZero() {
		wantCreated = e.acct.CreatedAt.UTC().Format(time.RFC3339)
	}
	for _, created := range f.created {
		if created != wantCreated {
			t.Fatalf("sends carried account created %q, want %q", created, wantCreated)
		}
	}
	if len(f.limits) != 4 || f.limits[0] != "50000" {
		t.Fatalf("monthly limits sent = %v, want the Pro allowance", f.limits)
	}
	if f.keys[0] != "order-1" || f.keys[2] == "" || f.keys[2] == "order-1" || f.keys[1] == f.keys[2] {
		t.Fatalf("idempotency keys = %v", f.keys)
	}
}

func TestCustomerEmailRefusesFreePlan(t *testing.T) {
	e := setup(t, api.PlanFree)
	_, sock := startFakeMaild(t)
	e.s.customerEmailClient = customeremail.New(sock, fakeMaildTenantToken)
	rec := e.do(t, "GET", "/v1/email/usage", nil, nil)
	if rec.Code != http.StatusPaymentRequired || !strings.Contains(rec.Body.String(), "/docs/email") {
		t.Fatalf("free plan reached email: %d %s", rec.Code, rec.Body.String())
	}
}

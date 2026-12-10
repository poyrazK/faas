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
	queries  []string
	senders  []string
	// messageSender is the sender_app of message m1.
	messageSender string

	suppressionRequests []internalmail.TenantSuppressionRequest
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
			f.senders = append(f.senders, r.Header.Get(internalmail.TenantSenderAppHeader))
			if f.refuse == "test_domain_recipient" || f.refuse == "tenant_paused" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": f.refuse})
				return
			}
			if f.refuse != "" || r.Header.Get("Idempotency-Key") == "over-limit" {
				if f.refuse == "" {
					f.refuse = "monthly_limit"
					defer func() { f.refuse = "" }()
				}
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
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages"):
			f.queries = append(f.queries, r.URL.RawQuery)
			_ = json.NewEncoder(w).Encode(internalmail.OperatorPage[internalmail.MessageResponse]{Next: "cursor-2", Items: []internalmail.MessageResponse{
				{Message: internalmail.Message{ID: "m2", DomainID: "d1"}, Recipients: []internalmail.Recipient{{ID: "r2", Address: "a@example.org", Status: "bounced", Code: "dsn_5.1.1"}}}}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages/m1/events"):
			_ = json.NewEncoder(w).Encode(map[string]any{"events": []internalmail.Event{{ID: "e1", RecipientID: "r1", Kind: "accepted"}}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages/m1"):
			_ = json.NewEncoder(w).Encode(internalmail.MessageResponse{Message: internalmail.Message{ID: "m1", DomainID: "d1", SenderApp: f.messageSender},
				Recipients: []internalmail.Recipient{{ID: "r1", Address: "buyer@example.org", Status: "accepted"}}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/suppressions"):
			_ = json.NewEncoder(w).Encode(internalmail.OperatorPage[internalmail.Suppression]{Items: []internalmail.Suppression{{Address: "a@example.org", Reason: "bounced"}}})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/suppressions"):
			var in internalmail.TenantSuppressionRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			f.suppressionRequests = append(f.suppressionRequests, in)
			if in.Address == "complainer@example.org" {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "complaint_suppression_protected"})
				return
			}
			_ = json.NewEncoder(w).Encode(internalmail.SuppressionStatus{Address: in.Address, Blocked: !strings.HasSuffix(r.URL.Path, "/release"), Reason: "manual"})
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

func TestCustomerEmailMessageLogBatchAndSuppressions(t *testing.T) {
	e := setup(t, api.PlanPro)
	f, sock := startFakeMaild(t)
	e.s.customerEmailClient = customeremail.New(sock, fakeMaildTenantToken)

	rec := e.do(t, "GET", "/v1/email/messages?limit=10&status=bounced&after=cursor-1", nil, nil)
	var log api.ListEmailMessagesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &log); err != nil || rec.Code != http.StatusOK || log.Next != "cursor-2" ||
		len(log.Messages) != 1 || log.Messages[0].Recipients[0].Code != "dsn_5.1.1" {
		t.Fatalf("message log: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(t, "GET", "/v1/email/messages?limit=500", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit 500: %d", rec.Code)
	}

	// A batch reports each message in order; a refused one doesn't stop the rest.
	item := func(key string) api.SendEmailBatchItem {
		return api.SendEmailBatchItem{IdempotencyKey: key, SendEmailRequest: api.SendEmailRequest{From: "orders@shop.test", To: []string{"buyer@example.org"}, Subject: "Order", Text: "Shipped"}}
	}
	rec = e.do(t, "POST", "/v1/email/batch", api.SendEmailBatchRequest{Messages: []api.SendEmailBatchItem{item("a"), item("over-limit"), item("c")}}, nil)
	var batch api.SendEmailBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || rec.Code != http.StatusOK || len(batch.Results) != 3 ||
		batch.Results[0].Message == nil || batch.Results[1].Error == nil || batch.Results[1].Error.Code != "email_allowance_reached" || batch.Results[2].Message == nil {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body.String())
	}
	for name, req := range map[string]api.SendEmailBatchRequest{
		"empty":         {},
		"missing key":   {Messages: []api.SendEmailBatchItem{item("")}},
		"duplicate key": {Messages: []api.SendEmailBatchItem{item("a"), item("a")}},
		"too many":      {Messages: make([]api.SendEmailBatchItem, api.CustomerMailBatchMaxMessages+1)},
	} {
		if rec := e.do(t, "POST", "/v1/email/batch", req, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s batch: %d %s", name, rec.Code, rec.Body.String())
		}
	}

	rec = e.do(t, "GET", "/v1/email/suppressions", nil, nil)
	var list api.ListEmailSuppressionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list.Suppressions) != 1 || list.Suppressions[0].Reason != "bounced" {
		t.Fatalf("suppressions: %d %s", rec.Code, rec.Body.String())
	}
	const key = "6f1c2f8e-3b4d-4c55-9a8e-6c1d2e3f4a5b"
	rec = e.do(t, "POST", "/v1/email/suppressions", api.EmailSuppressionRequest{Address: "optout@example.org"}, map[string]string{"Idempotency-Key": key})
	var st api.EmailSuppressionStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || rec.Code != http.StatusOK || !st.Suppressed {
		t.Fatalf("add suppression: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.do(t, "POST", "/v1/email/suppressions/release", api.EmailSuppressionRequest{Address: "complainer@example.org"}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "email_suppression_protected") {
		t.Fatalf("release a complaint: %d %s", rec.Code, rec.Body.String())
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) != 1 || f.queries[0] != "after=cursor-1&limit=10&status=bounced" {
		t.Fatalf("log queries = %v", f.queries)
	}
	if len(f.keys) != 3 || f.keys[0] != "a" || f.keys[2] != "c" {
		t.Fatalf("batch keys = %v", f.keys)
	}
	if len(f.suppressionRequests) != 2 || f.suppressionRequests[0].RequestID != key || f.suppressionRequests[1].RequestID == "" {
		t.Fatalf("suppression requests = %+v", f.suppressionRequests)
	}
	for _, p := range f.paths {
		if strings.Contains(p, "@") {
			t.Fatal("an address reached a maild path:", p)
		}
	}
}

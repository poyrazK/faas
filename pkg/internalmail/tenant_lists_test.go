package internalmail

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

// adr: 20261209094951 — a customer lists its messages newest first with
// per-recipient status, and lists, adds and releases its own suppressions;
// a complaint suppression is never released.
func TestPGTenantMessageLogAndSuppressions(t *testing.T) {
	f := fixture(t)
	f.service.TenantsEnabled = func() bool { return true }
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	f.service.TenantToken = tenantToken
	const ns = "t-0000000000000000000000000000000b"
	a, err := f.service.Tenant(t.Context(), ns)
	if err != nil {
		t.Fatal(err)
	}
	domain, err := a.RegisterDomain(t.Context(), "customer.test")
	if err != nil {
		t.Fatal(err)
	}
	f.resolver.publish(domain.Records)
	if _, err = a.VerifyDomain(t.Context(), domain.ID); err != nil {
		t.Fatal(err)
	}
	var sent []MessageResponse
	// The last message comes from an app's workload token (a keyless email
	// binding); the others from API keys.
	senderApp := uuid.NewString()
	for i, to := range []string{"one@example.net", "two@example.net", "three@example.net"} {
		ctx := t.Context()
		if i == 2 {
			ctx = withSenderApp(ctx, senderApp)
		}
		m, err := a.Submit(ctx, "log-"+to, SendRequest{From: "notify@customer.test", To: []string{to}, Subject: "Order", Text: "Shipped"})
		if err != nil {
			t.Fatal(i, err)
		}
		sent = append(sent, m)
	}
	f.delivery.Store(true)
	for f.service.workerPass(t.Context(), 0, func(err error) { t.Fatal(err) }) {
	}
	bounced, complained := sent[0].Recipients[0], sent[1].Recipients[0]
	for _, r := range []Report{{EventID: "b", RecipientID: bounced.ID, Kind: "bounced", Code: "dsn_5.1.1"},
		{EventID: "c", RecipientID: complained.ID, Kind: "complained", Code: "feedback_loop"}} {
		if err = a.Store.Report(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	h, err := Handler(f.service, testToken)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, body any, out any) int {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, TenantPath+"/"+ns+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tenantToken)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code >= http.StatusBadRequest {
			t.Logf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		if out != nil && w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code
	}

	// The log pages newest first and carries each recipient's status.
	var page OperatorPage[MessageResponse]
	if code := call(http.MethodGet, "/messages?limit=2", nil, &page); code != http.StatusOK || len(page.Items) != 2 || page.Next == "" {
		t.Fatalf("first page = %d %+v", code, page)
	}
	if page.Items[0].ID != sent[2].ID || page.Items[1].ID != sent[1].ID || page.Items[1].Recipients[0].Status != "complained" {
		t.Fatalf("first page order or status = %+v", page.Items)
	}
	var rest OperatorPage[MessageResponse]
	if code := call(http.MethodGet, "/messages?limit=2&after="+page.Next, nil, &rest); code != http.StatusOK || len(rest.Items) != 1 || rest.Items[0].ID != sent[0].ID || rest.Next != "" {
		t.Fatalf("second page = %d %+v", code, rest)
	}
	var filtered OperatorPage[MessageResponse]
	if code := call(http.MethodGet, "/messages?status=bounced", nil, &filtered); code != http.StatusOK || len(filtered.Items) != 1 || filtered.Items[0].ID != sent[0].ID {
		t.Fatalf("bounced filter = %d %+v", code, filtered)
	}
	if code := call(http.MethodGet, "/messages?after=garbage", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("bad cursor = %d", code)
	}
	// A binding's app sees only its own sends.
	if sent[2].SenderApp != senderApp || sent[0].SenderApp != "" {
		t.Fatalf("sender apps = %q %q", sent[2].SenderApp, sent[0].SenderApp)
	}
	var own OperatorPage[MessageResponse]
	if code := call(http.MethodGet, "/messages?limit=10&sender_app="+senderApp, nil, &own); code != http.StatusOK || len(own.Items) != 1 ||
		own.Items[0].ID != sent[2].ID || own.Items[0].SenderApp != senderApp {
		t.Fatalf("own messages = %d %+v", code, own)
	}
	var other OperatorPage[MessageResponse]
	if code := call(http.MethodGet, "/messages?sender_app="+uuid.NewString(), nil, &other); code != http.StatusOK || len(other.Items) != 0 {
		t.Fatalf("another app's messages = %d %+v", code, other)
	}
	if code := call(http.MethodGet, "/messages?sender_app=web", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("bad sender app = %d", code)
	}
	if raw, _ := json.Marshal(page); bytes.Contains(raw, []byte("Shipped")) || bytes.Contains(raw, []byte("sealed")) {
		t.Fatalf("content in the message log: %s", raw)
	}

	// Suppressions: the bounce and the complaint, address-ordered.
	var supp OperatorPage[Suppression]
	if code := call(http.MethodGet, "/suppressions", nil, &supp); code != http.StatusOK || len(supp.Items) != 2 {
		t.Fatalf("suppressions = %d %+v", code, supp)
	}
	release := func(address string) int {
		return call(http.MethodPost, "/suppressions/release", TenantSuppressionRequest{Address: address, RequestID: uuid.NewString()}, nil)
	}
	if code := release("two@example.net"); code != http.StatusConflict {
		t.Fatalf("complaint release = %d, want 409", code)
	}
	if code := release("one@example.net"); code != http.StatusOK {
		t.Fatalf("bounce release = %d", code)
	}
	if suppressed, err := a.Store.Suppressed(t.Context(), "one@example.net"); err != nil || suppressed {
		t.Fatal("released address still suppressed", err)
	}
	if code := release("one@example.net"); code != http.StatusNotFound {
		t.Fatalf("second release = %d, want 404", code)
	}
	add := TenantSuppressionRequest{Address: "Opt Out <opt.out@example.net>", RequestID: uuid.NewString()}
	var status SuppressionStatus
	if code := call(http.MethodPost, "/suppressions", add, &status); code != http.StatusBadRequest {
		t.Fatalf("display-name address = %d, want 400", code)
	}
	add.Address = "Opt.Out@Example.net" // case-insensitive, stored lower-case
	if code := call(http.MethodPost, "/suppressions", add, &status); code != http.StatusOK || !status.Blocked {
		t.Fatalf("add = %d %+v", code, status)
	}
	if code := call(http.MethodPost, "/suppressions", add, &status); code != http.StatusOK || !status.Blocked {
		t.Fatalf("repeated add = %d %+v", code, status)
	}
	if suppressed, err := a.Store.Suppressed(t.Context(), "opt.out@example.net"); err != nil || !suppressed {
		t.Fatal("added address not suppressed", err)
	}
	if suppressed, err := f.store.Suppressed(t.Context(), "opt.out@example.net"); err != nil || suppressed {
		t.Fatal("a customer suppression reached the platform namespace", err)
	}
}

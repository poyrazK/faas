package faas

// ADR-20261212122309: AI gateway calls made while handling a verified
// customer's request name that customer; an explicit header wins, and no
// other destination ever receives it.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testTenant = "3f2b6c1e-8d4a-4b2f-9c7e-1a2b3c4d5e6f"

type customerRecorder struct{ seen []string }

func (r *customerRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.seen = append(r.seen, req.Header.Get(AICustomerHeader))
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: http.Header{}, Request: req}, nil
}

func TestGregaleMiddlewareCapturesOnlyAVerifiedTenantUUID(t *testing.T) {
	var got []string
	handler := GregaleReleaseMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		tenant, _ := GregaleCustomerFromContext(r.Context())
		got = append(got, tenant)
	}))
	for _, value := range []string{strings.ToUpper(testTenant), "not-a-uuid", ""} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if value != "" {
			r.Header.Set(GregalePlatformTenantHeader, value)
		}
		handler.ServeHTTP(httptest.NewRecorder(), r)
	}
	if len(got) != 3 || got[0] != testTenant || got[1] != "" || got[2] != "" {
		t.Fatalf("captured customers = %q", got)
	}
}

func TestGregaleTransportNamesTheCustomerOnlyOnAIGatewayCalls(t *testing.T) {
	t.Setenv("GREGALE_OUTBOUND_URL", "http://127.0.0.1:2774/")
	recorder := &customerRecorder{}
	client := &http.Client{Transport: NewGregaleReleaseTransport(recorder)}
	ctx := WithGregaleCustomer(context.Background(), testTenant)
	call := func(ctx context.Context, url, explicit string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if explicit != "" {
			req.Header.Set(AICustomerHeader, explicit)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if req.Header.Get(AICustomerHeader) != explicit {
			t.Fatal("the transport changed the caller's request")
		}
	}
	call(ctx, "http://127.0.0.1:2774/i/int-1/v1/chat/completions", "")
	call(ctx, "http://127.0.0.1:2774/r/route-1/v1/chat/completions", "")
	call(ctx, "http://127.0.0.1:2774/p/support-reply", "")
	call(ctx, "http://127.0.0.1:2774/p/x", "ref:acme")
	call(ctx, "http://127.0.0.1:2774/healthz", "")
	call(ctx, "https://api.openai.com/v1/chat/completions", "")
	call(ctx, "http://billing.svc.gregale/i/int-1", "")
	call(context.Background(), "http://127.0.0.1:2774/i/int-1/v1/chat/completions", "")
	want := []string{testTenant, testTenant, testTenant, "ref:acme", "", "", "", ""}
	if strings.Join(recorder.seen, ",") != strings.Join(want, ",") {
		t.Fatalf("customer headers = %q, want %q", recorder.seen, want)
	}
}

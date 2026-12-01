package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// A send() is one async hop past the delivery its caller is handling, so a
// function that sends to itself reaches the hop limit and is dead-lettered.
func TestFunctionSendCountsAsyncHops(t *testing.T) {
	f := newFunctionSendFixture(t, api.PlanPro)
	caller := f.deploy(t, "production")[f.caller.ID]
	for _, tc := range []struct{ forwarded, want string }{
		{"", "1"},
		{"5", "6"},
		{"16", "17"},
		{"not-a-hop", "1"},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://shop-users.internal/", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.FunctionCallHeader, "1")
		req.Header.Set(api.FunctionInvokeHeader, api.FunctionInvokeAsync)
		if tc.forwarded != "" {
			req.Header.Set(api.AsyncHopHeader, tc.forwarded)
		}
		w := httptest.NewRecorder()
		if !NewFunctionSendAdmitter(f.store)(w, req, ServiceCaller{AppID: f.caller.ID, AccountID: f.account.ID, DeploymentID: caller.ID},
			ServiceTarget{AppID: f.callee.ID}, "/") || w.Code != http.StatusAccepted {
			t.Fatalf("forwarded %q: send = %d %s", tc.forwarded, w.Code, w.Body)
		}
		var accepted api.AsyncInvokeResponse
		if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
			t.Fatal(err)
		}
		inv, err := f.store.InvocationByID(t.Context(), accepted.ID)
		if err != nil {
			t.Fatal(err)
		}
		var headers map[string]string
		if err := json.Unmarshal(inv.Headers, &headers); err != nil {
			t.Fatal(err)
		}
		if got := headers[api.AsyncHopHeader]; got != tc.want {
			t.Errorf("forwarded %q: stored hop %q, want %q (headers %v)", tc.forwarded, got, tc.want, headers)
		}
	}
}

// adr: 20261224104108

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAccountsMarketCredit(t *testing.T) {
	const grant = "4a6e2f0e-0f53-4a55-9b5c-1d1c6f0d2a11"
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/admin/ops/accounts/"+testAccountID+"/market-credit" ||
			q.Get("confirm") != "true" || q.Get("millicents") != "2500000" || q.Get("grant_id") != grant || q.Get("reason") != "pilot" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		writeTestJSON(w, http.StatusOK, api.ObsMarketCreditResponse{AccountID: testAccountID, GrantID: grant})
	}))
	defer server.Close()
	installTestOperatorSession(t, server.URL, "opaque-session")
	args := []string{"--account-id", testAccountID, "--grant-id", grant, "--reason", "pilot", "--yes"}
	if code := cmdAccountsMarketCredit(append([]string{"--cents", "2500"}, args...)); code != 0 || calls != 1 {
		t.Fatalf("exit %d after %d requests", code, calls)
	}
	for _, cents := range []string{"0", "-1", "1000001"} {
		if code := cmdAccountsMarketCredit(append([]string{"--cents", cents}, args...)); code != 2 || calls != 1 {
			t.Errorf("--cents %s: exit %d after %d requests", cents, code, calls)
		}
	}
}

func TestAccountsMarketSuspend(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("confirm") != "true" || r.URL.Query().Get("reason") != "abuse" {
			t.Errorf("request %s", r.URL)
		}
		got = append(got, r.Method+" "+r.URL.Path)
		writeTestJSON(w, http.StatusOK, api.ObsMarketListingResponse{Address: "acme/doc-summary"})
	}))
	defer server.Close()
	installTestOperatorSession(t, server.URL, "opaque-session")
	args := []string{"--service", "acme/doc-summary", "--reason", "abuse"}
	if code := cmdAccountsMarketSuspend(args); code != 2 || len(got) != 0 {
		t.Fatalf("without --yes: exit %d, %v", code, got)
	}
	if code := cmdAccountsMarketSuspend(append(args, "--yes")); code != 0 {
		t.Fatalf("suspend: exit %d", code)
	}
	if code := cmdAccountsMarketSuspend(append(args, "--yes", "--restore")); code != 0 {
		t.Fatalf("restore: exit %d", code)
	}
	if len(got) != 2 || got[0] != "POST /v1/admin/ops/market/acme/doc-summary/suspend" || got[1] != "POST /v1/admin/ops/market/acme/doc-summary/restore" {
		t.Fatalf("requests %v", got)
	}
}

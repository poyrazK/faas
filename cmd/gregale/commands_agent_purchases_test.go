package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adr: 20261231203032 — each command makes its call; a policy is sent whole,
// in millionths of a dollar, and one that the API would refuse is not sent.
func TestAgentPurchaseCommands(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/agent-purchases" {
			_, _ = w.Write([]byte(`{"items":[{"id":"p1","state":"paid","seller":"api.example.com","price_microusd":1500,"delivered":false,"purpose":"a\u001b[2Jb"}],"next_before":"p1"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	var sink bytes.Buffer
	oldOut := osStdout
	osStdout = &sink
	defer func() { osStdout = oldOut }()
	for _, tc := range []struct{ args, call string }{ // no call: refused before any
		{"get p1", "GET /v1/agent-purchases/p1"},
		{"wallets", "GET /v1/payment-connections"},
		{"wallet-create --provider fake", `POST /v1/payment-connections {"provider":"fake"}`},
		{"wallet-create", ""},
		{"wallet-pause w1", "POST /v1/payment-connections/w1/pause"},
		{"wallet-resume w1", "POST /v1/payment-connections/w1/resume"},
		{"wallet-delete w1", "DELETE /v1/payment-connections/w1"},
		{"policies", "GET /v1/purchase-policies"},
		{"policy-set --max-price 1 --max-per-day 5 --max-per-month 50 --seller a.example.com --seller *.b.example.com --ask-above 0.001",
			`PUT /v1/purchase-policies {"max_per_purchase_microusd":1000000,"max_per_day_microusd":5000000,"max_per_month_microusd":50000000,"ask_above_microusd":1000,"sellers":["a.example.com","*.b.example.com"],"trust_listed_sellers":false}`},
		{"policy-set --max-price 1 --agent buyer --expires-in-days 7",
			`PUT /v1/purchase-policies {"agent":"buyer","max_per_purchase_microusd":1000000,"max_per_day_microusd":0,"max_per_month_microusd":0,"ask_above_microusd":0,"sellers":[],"trust_listed_sellers":false,"expires_in_days":7}`},
		{"policy-set --max-price 1", ""},
		{"policy-set --max-price lots --agent buyer", ""},
		{"policy-clear x", "DELETE /v1/purchase-policies/x"},
		{"list --state paid --limit 5", "GET /v1/agent-purchases?limit=5&state=paid"},
	} {
		calls = nil
		sink.Reset()
		code := cmdAgentPurchases(strings.Fields(tc.args))
		if got := strings.Join(calls, "|"); got != tc.call || (code == 0) != (tc.call != "") {
			t.Errorf("%s: exit %d, calls %q; want %q", tc.args, code, got, tc.call)
		}
	}
	if out := sink.String(); !strings.Contains(out, "paid, not delivered") || !strings.Contains(out, "$0.0015 (test)") || !strings.Contains(out, "--before p1") || strings.Contains(out, "\x1b") {
		t.Errorf("list printed %q", out)
	}
}

// Every command in the dispatch table is in help and in the command tree.
func TestAgentPurchaseCommandsAreListed(t *testing.T) {
	parent := nestedCliCommand("agents", "purchases")
	for verb := range agentPurchaseVerbs {
		found, aliased := false, false
		for _, sub := range parent.Subcommands {
			found = found || sub.Name == verb
		}
		for _, alias := range cliTreeAliases {
			aliased = aliased || alias.Old == "agents purchases "+verb
		}
		if !found || !aliased {
			t.Errorf("%s: in help %v, in the tree %v", verb, found, aliased)
		}
	}
}

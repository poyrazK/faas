package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const testStaticEgressAccount = "11111111-1111-4111-8111-111111111111"

func staticEgressServer(t *testing.T) *httptest.Server {
	t.Helper()
	address := api.ObsStaticEgressAddress{IP: "203.0.113.42", NodeID: "node-1", Node: "bhs-2", AccountID: testStaticEgressAccount, Note: "ovh 1"}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == staticEgressAdminPath:
			writeTestJSON(w, http.StatusOK, api.ObsStaticEgressAddressList{Addresses: []api.ObsStaticEgressAddress{address}})
		case r.Method == http.MethodPut && r.URL.Path == staticEgressAdminPath+"/203.0.113.42":
			var req api.ObsPutStaticEgressAddressRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Node != "bhs-2" || req.AccountID != testStaticEgressAccount {
				t.Errorf("put body = %+v (%v)", req, err)
			}
			if r.Header.Get(operatorTraceIDHeader) == "" {
				t.Error("put carries no trace id")
			}
			writeTestJSON(w, http.StatusCreated, address)
		case r.Method == http.MethodDelete && r.URL.Path == staticEgressAdminPath+"/203.0.113.42":
			if r.URL.Query().Get("confirm") != "true" {
				t.Error("remove did not confirm")
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestStaticEgressIPsCommands(t *testing.T) {
	server := staticEgressServer(t)
	defer server.Close()
	installTestOperatorSession(t, server.URL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()

	set := []string{"set", "--ip", "203.0.113.42", "--node", "bhs-2", "--account-id", testStaticEgressAccount, "--note", "ovh 1"}
	for _, args := range [][]string{{"list"}, set, {"remove", "--ip", "203.0.113.42", "--yes"}} {
		out.Reset()
		if code := cmdStaticEgressIPs(args); code != 0 {
			t.Fatalf("%v exit = %d, stderr=%s", args, code, stderr.String())
		}
		if !strings.Contains(out.String(), "203.0.113.42") {
			t.Fatalf("%v stdout = %q", args, out.String())
		}
	}

	jsonOutput = true
	out.Reset()
	if code := cmdStaticEgressIPs([]string{"list"}); code != 0 {
		t.Fatalf("json list exit = %d, stderr=%s", code, stderr.String())
	}
	var list api.ObsStaticEgressAddressList
	if err := json.Unmarshal(out.Bytes(), &list); err != nil || len(list.Addresses) != 1 || list.Addresses[0].Node != "bhs-2" {
		t.Fatalf("json list = %s (%v)", out.String(), err)
	}
	out.Reset()
	if code := cmdStaticEgressIPs(set); code != 0 {
		t.Fatalf("json set exit = %d, stderr=%s", code, stderr.String())
	}
	var put api.ObsStaticEgressAddress
	if err := json.Unmarshal(out.Bytes(), &put); err != nil || put.AccountID != testStaticEgressAccount {
		t.Fatalf("json set = %s (%v)", out.String(), err)
	}
	out.Reset()
	if code := cmdStaticEgressIPs([]string{"remove", "--ip", "203.0.113.42", "--yes"}); code != 0 {
		t.Fatalf("json remove exit = %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(out.String(), `"removed"`) {
		t.Fatalf("json remove = %s", out.String())
	}
}

func TestStaticEgressIPsRefusesBadInput(t *testing.T) {
	_, _, restore := captureOperatorIO()
	defer restore()
	for _, args := range [][]string{
		{},
		{"bogus"},
		{"set", "--ip", "203.0.113.42"},
		{"set", "--ip", "10.0.0.5", "--node", "bhs-2"},
		{"set", "--ip", "203.0.113.42", "--node", "bhs-2", "--account-id", "x"},
		{"remove", "--ip", "203.0.113.42"},
	} {
		if code := cmdStaticEgressIPs(args); code != 2 {
			t.Errorf("%v exit = %d, want 2", args, code)
		}
	}
}

func TestStaticEgressIPsMoveKeepsAccountAndNote(t *testing.T) {
	current := api.ObsStaticEgressAddress{IP: "203.0.113.42", Node: "bhs-2", AccountID: testStaticEgressAccount, Note: "ovh 1", PinnedAppID: "app-1"}
	var put api.ObsPutStaticEgressAddressRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == staticEgressAdminPath:
			writeTestJSON(w, http.StatusOK, api.ObsStaticEgressAddressList{Addresses: []api.ObsStaticEgressAddress{current}})
		case r.Method == http.MethodPut && r.URL.Path == staticEgressAdminPath+"/203.0.113.42":
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Error(err)
			}
			moved := current
			moved.Node, moved.RestartRequested = put.Node, true
			writeTestJSON(w, http.StatusOK, moved)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	installTestOperatorSession(t, server.URL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()

	if code := cmdStaticEgressIPs([]string{"move", "--ip", "203.0.113.42", "--node", "bhs-3"}); code != 0 {
		t.Fatalf("move exit = %d, stderr=%s", code, stderr.String())
	}
	if put.Node != "bhs-3" || put.AccountID != testStaticEgressAccount || put.Note != "ovh 1" {
		t.Fatalf("move sent %+v; want bhs-3 with the account and note kept", put)
	}
	if !strings.Contains(out.String(), "moved_from=bhs-2 restart_requested=true") {
		t.Fatalf("stdout = %q", out.String())
	}
	for _, args := range [][]string{
		{"move", "--ip", "203.0.113.42", "--node", "bhs-2"},
		{"move", "--ip", "203.0.113.42"},
	} {
		if code := cmdStaticEgressIPs(args); code != 2 {
			t.Errorf("%v exit = %d, want 2", args, code)
		}
	}
	if code := cmdStaticEgressIPs([]string{"move", "--ip", "203.0.113.99", "--node", "bhs-3"}); code != 1 {
		t.Errorf("move of an unknown address exit = %d, want 1", code)
	}
}

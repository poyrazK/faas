package main_test

// adr: 20261220090000 — `sandbox egress address list` prints the addresses
// to allowlist, and `sandbox session create --static-egress shared` asks for
// a session that leaves from one of them.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeStaticEgressAPI struct {
	addresses api.SandboxEgressAddresses
	created   []api.CreateSandboxRequest
}

func (f *fakeStaticEgressAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/sandbox-egress-addresses":
			_ = json.NewEncoder(w).Encode(f.addresses)
		case "POST /v1/sandboxes":
			var req api.CreateSandboxRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.created = append(f.created, req)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: "s1", State: "queued"})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func TestSandboxEgressAddressList(t *testing.T) {
	for _, tc := range []struct {
		name      string
		addresses api.SandboxEgressAddresses
		want      []string
		not       string
	}{
		{"empty pool", api.SandboxEgressAddresses{}, []string{"No static egress addresses"}, "--static-egress"},
		{"shared", api.SandboxEgressAddresses{Shared: []string{"203.0.113.7", "203.0.113.8"}},
			[]string{"203.0.113.7  shared\n", "203.0.113.8  shared\n", "--static-egress shared", "IPv4 only"}, "dedicated"},
		{"shared with IPv6", api.SandboxEgressAddresses{Shared: []string{"203.0.113.7"}, Shared6: []string{"2001:db8::"}},
			[]string{"203.0.113.7  shared\n", "2001:db8::  shared\n", "--static-egress shared"}, "IPv4 only"},
		{"dedicated only", api.SandboxEgressAddresses{Dedicated: []string{"203.0.113.9"}},
			[]string{"203.0.113.9  dedicated\n"}, "--static-egress shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeStaticEgressAPI{addresses: tc.addresses}
			f.serve(t)
			out, restore := main.CaptureStdout(t)
			code := main.Run([]string{"sandbox", "egress", "address", "list"})
			restore()
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out.String(), tc.not) {
				t.Errorf("output holds %q:\n%s", tc.not, out)
			}
		})
	}
}

func TestSandboxEgressAddressListJSON(t *testing.T) {
	f := &fakeStaticEgressAPI{addresses: api.SandboxEgressAddresses{Shared: []string{"203.0.113.7"}, Dedicated: []string{}}}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-egress-addresses", "list", "--json"})
	restore()
	var got api.SandboxEgressAddresses
	if err := json.Unmarshal(out.Bytes(), &got); code != 0 || err != nil || len(got.Shared) != 1 || got.Shared[0] != "203.0.113.7" {
		t.Fatalf("exit %d, %v:\n%s", code, err, out)
	}
}

func TestSandboxSessionCreateStaticEgress(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		mode string // empty: refused before any request
	}{
		{"web by default", nil, "web"},
		{"registries kept", []string{"--network", "registries"}, "registries"},
		{"no network", []string{"--network", "none"}, ""},
		{"with a proxy", []string{"--egress-proxy", "office"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeStaticEgressAPI{}
			f.serve(t)
			code := main.Run(append([]string{"sandbox", "session", "create", "--static-egress", "shared"}, tc.args...))
			if tc.mode == "" {
				if code == 0 || len(f.created) != 0 {
					t.Fatalf("exit %d, requests %+v; want a refusal before any request", code, f.created)
				}
				return
			}
			if code != 0 || len(f.created) != 1 || f.created[0].Network == nil ||
				f.created[0].Network.Mode != tc.mode || f.created[0].Network.StaticEgress != "shared" {
				t.Fatalf("exit %d, requests %+v", code, f.created)
			}
		})
	}
}

package main_test

// adr: 20261211105334 — `gregale sandbox egress policy get|set|clear` reads
// and replaces the account's web-mode egress policy: set sends the rules
// whole, clear sends empty lists, and malformed rules are refused before
// any request.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeEgressPolicyAPI struct {
	mu     sync.Mutex
	policy api.SandboxEgressPolicy
	puts   []string
}

func (f *fakeEgressPolicyAPI) serve(t *testing.T) {
	t.Helper()
	f.policy = api.SandboxEgressPolicy{Allow: []string{}, Deny: []string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path != "/v1/sandbox-egress-policy" {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
		case http.MethodPut:
			var raw json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&raw)
			f.puts = append(f.puts, string(raw))
			_ = json.Unmarshal(raw, &f.policy)
		default:
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(f.policy)
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func runEgressPolicy(t *testing.T, args ...string) (int, string) {
	t.Helper()
	out, restore := main.CaptureStdout(t)
	code := main.Run(append([]string{"sandbox", "egress", "policy"}, args...))
	restore()
	return code, out.String()
}

func TestSandboxEgressPolicyCommands(t *testing.T) {
	f := &fakeEgressPolicyAPI{}
	f.serve(t)

	if code, out := runEgressPolicy(t, "get"); code != 0 || !strings.Contains(out, "No account egress policy") {
		t.Fatalf("get empty: exit %d\n%s", code, out)
	}

	code, out := runEgressPolicy(t, "set", "--allow", "github.com", "--allow", "db.example.com:5432", "--allow", "203.0.113.0/24:22", "--deny", "198.51.100.7")
	if code != 0 || !strings.Contains(out, "allow github.com, db.example.com:5432, 203.0.113.0/24:22") || !strings.Contains(out, "deny  198.51.100.7") {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	if want := `{"allow":["github.com","db.example.com:5432","203.0.113.0/24:22"],"deny":["198.51.100.7"]}`; len(f.puts) != 1 || f.puts[0] != want {
		t.Fatalf("set sent %q, want %s", f.puts, want)
	}

	if code, out := runEgressPolicy(t, "get"); code != 0 || !strings.Contains(out, "db.example.com:5432") {
		t.Fatalf("get: exit %d\n%s", code, out)
	}

	if code, out := runEgressPolicy(t, "clear"); code != 0 || !strings.Contains(out, "No account egress policy") {
		t.Fatalf("clear: exit %d\n%s", code, out)
	}
	if want := `{"allow":[],"deny":[]}`; len(f.puts) != 2 || f.puts[1] != want {
		t.Fatalf("clear sent %q, want %s", f.puts, want)
	}
}

func TestSandboxEgressPolicyRefusesBeforeRequest(t *testing.T) {
	f := &fakeEgressPolicyAPI{}
	f.serve(t)
	for _, args := range [][]string{
		{"set"},
		{"set", "--deny", "example.com:443"},
		{"set", "--allow", "10.0.0.0/8x"},
		{"set", "--allow", "example.com:0"},
		{"get", "extra"},
		{"clear", "extra"},
		{"bogus"},
	} {
		_, restoreErr := main.CaptureStderr(t)
		code, _ := runEgressPolicy(t, args...)
		restoreErr()
		if code == 0 {
			t.Errorf("%v: accepted", args)
		}
	}
	if len(f.puts) != 0 {
		t.Fatalf("refused asks sent %q", f.puts)
	}
}

func TestSandboxEgressPolicyJSON(t *testing.T) {
	f := &fakeEgressPolicyAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "sandbox", "egress", "policy", "set", "--allow", "github.com"})
	restore()
	var got api.SandboxEgressPolicy
	if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || len(got.Allow) != 1 || got.Allow[0] != "github.com" {
		t.Fatalf("json: exit %d\n%s", code, out)
	}
}

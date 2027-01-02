// adr: 20270101090000 §1, §5 — the lower of a session's limit and its named
// policy's is in force; changing a limit keeps the session's rules; a policy's
// edit reaches its sessions; the account sets when refusals send an event.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) SandboxNetworkAlerts(context.Context, string) (int, error) { return f.alerts, nil }

func (f *fakeStore) PutSandboxNetworkAlerts(_ context.Context, _ string, n int) error {
	f.alerts = n
	return nil
}

var _ sandboxes.NetworkAlertStore = (*fakeStore)(nil)

func uploadFixture(t *testing.T) *fixture {
	t.Helper()
	f := policyFixture(t)
	f.h.UploadLimit = true
	return f
}

func TestUploadLimitInForceIsTheLower(t *testing.T) {
	f := uploadFixture(t)
	mustPut(t, f, "ci", `{"upload_limit_mb":100}`)
	for network, want := range map[string]int{
		`{"mode":"web"}`:                                     0,
		`{"mode":"web","upload_limit_mb":50}`:                50,
		`{"mode":"web","policy":"ci"}`:                       100,
		`{"mode":"web","policy":"ci","upload_limit_mb":50}`:  50,
		`{"mode":"web","policy":"ci","upload_limit_mb":500}`: 100,
	} {
		if sb := createOn(t, f, network); sb.Network.UploadLimitMB != want {
			t.Errorf("%s: limit %d, want %d", network, sb.Network.UploadLimitMB, want)
		}
	}
}

func TestUploadLimitRefusals(t *testing.T) {
	f := uploadFixture(t)
	create := func(network string) (int, api.Problem) {
		var p api.Problem
		return f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","network":`+network+`}`, "", &p), p
	}
	for _, network := range []string{`{"mode":"registries","upload_limit_mb":5}`, `{"mode":"web","upload_limit_mb":-1}`,
		`{"mode":"web","upload_limit_mb":99999999}`, `{"mode":"web","upload":{"sent_bytes":1}}`} {
		if code, _ := create(network); code < 400 || code >= 500 {
			t.Errorf("%s = %d, want a 4xx", network, code)
		}
	}
	f.h.UploadLimit = false
	if code, p := create(`{"mode":"web","upload_limit_mb":5}`); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Errorf("with the switch off = %d %+v", code, p)
	}
	if code := putPolicy(t, f, pro(), "ci", `{"upload_limit_mb":5}`, nil); code < 400 {
		t.Errorf("policy with the switch off = %d", code)
	}
}

func TestUpdateUploadLimit(t *testing.T) {
	f := uploadFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"],"upload_limit_mb":100}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci","deny":["pypi.org"],"upload_limit_mb":50}`)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	step := func(what, body string, limit int) {
		t.Helper()
		var out api.UpdateSandboxNetworkResponse
		if code := patchNetwork(t, f, sb.ID, body, &out); code != http.StatusOK || out.Network.UploadLimitMB != limit || out.Network.Policy != "ci" {
			t.Fatalf("%s = %d %+v, want limit %d on ci", what, code, out.Network, limit)
		}
		if got := f.session(t, sb.ID).UploadLimitMB; got != limit {
			t.Fatalf("%s: session limit %d, want %d", what, got, limit)
		}
	}
	step("raised", `{"upload_limit_mb":80}`, 80)
	wantRules(t, "deny after a limit change", f.session(t, sb.ID).EgressDeny, []string{"pypi.org"})
	step("rules changed", `{"network":{"deny":["github.com"]}}`, 80)
	step("lifted", `{"upload_limit_mb":0}`, 100)
	if code := patchNetwork(t, f, sb.ID, `{"network":{"upload_limit_mb":5}}`, nil); code != http.StatusBadRequest {
		t.Errorf("limit inside network = %d, want 400", code)
	}
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"],"upload_limit_mb":30}`)
	f.h.SweepNetworkPolicies(context.Background())
	if got := f.session(t, sb.ID).UploadLimitMB; got != 30 {
		t.Fatalf("after the policy's edit the limit is %d, want 30", got)
	}
}

// A change of the limit alone keeps the hosts the session's credentials need.
func TestUploadLimitChangeKeepsCredentialHosts(t *testing.T) {
	f := uploadFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"]}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci","allow":["pypi.org"]}`)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	f.store.mu.Lock()
	f.store.sessions[0].Credentials = []api.SandboxCredentialView{{Hosts: []string{"github.com"}}}
	f.store.mu.Unlock()
	if code := patchNetwork(t, f, sb.ID, `{"upload_limit_mb":5}`, nil); code != http.StatusOK {
		t.Fatalf("change = %d", code)
	}
	if got := strings.Join(f.session(t, sb.ID).EgressAllow, ","); got != "github.com,pypi.org" {
		t.Fatalf("allow = %s, want the credential's host kept", got)
	}
}

func TestNetworkAlerts(t *testing.T) {
	f := uploadFixture(t)
	call := func(method, body string) (int, string) {
		r := httptest.NewRequest(method, "/v1/sandbox-network-alerts", strings.NewReader(body))
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			f.h.GetNetworkAlerts(w, r, pro())
		} else {
			f.h.PutNetworkAlerts(w, r, pro())
		}
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	for _, body := range []string{`{}`, `{"refusals":-1}`, `{"refusals":1001}`} {
		if code, _ := call(http.MethodPut, body); code != http.StatusBadRequest {
			t.Errorf("put %s = %d, want 400", body, code)
		}
	}
	for _, n := range []string{"50", "0"} {
		if code, _ := call(http.MethodPut, `{"refusals":`+n+`}`); code != http.StatusOK {
			t.Fatalf("put %s = %d", n, code)
		}
		if code, got := call(http.MethodGet, ""); code != http.StatusOK || got != `{"refusals":`+n+`}` {
			t.Fatalf("get = %d %s", code, got)
		}
	}
	f.h.TrafficLog = false
	if code, _ := call(http.MethodGet, ""); code < 400 {
		t.Errorf("without traffic logs = %d", code)
	}
}

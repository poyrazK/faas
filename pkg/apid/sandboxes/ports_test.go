// adr: 20261027090013 §11 — a live session exposes at most its plan's ports
// at https://<port>-<id>.<preview domain>; a private port's view carries a
// preview token for that port alone; public ports need a plan with public
// previews; reserved guest ports are refused; without a preview domain the
// routes answer sandbox_previews_off.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const previewDomain = "preview.example.test"

func (f *fakeStore) ExposeSandboxPort(_ context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max int, releaseTCP bool, opts ...agentstore.PortOption) (agentstore.SandboxPort, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, err := f.find(accountID, sandboxID)
	if err != nil {
		return agentstore.SandboxPort{}, err
	}
	if agentstore.SandboxTerminal(f.sessions[i].State) || f.sessions[i].CloseRequestedAt != nil {
		return agentstore.SandboxPort{}, agentstore.ErrSandboxNotLive
	}
	if f.ports == nil {
		f.ports = map[string][]agentstore.SandboxPort{}
	}
	others, heldTCP := f.ports[sandboxID][:0:0], 0
	var list []string
	hostname := ""
	for _, p := range f.ports[sandboxID] {
		if p.Port != port {
			others = append(others, p)
			continue
		}
		list, hostname = p.AllowedIPs, p.Hostname
		if !releaseTCP {
			heldTCP = p.TCPPublicPort
		}
	}
	if len(others) >= max {
		return agentstore.SandboxPort{}, &agentstore.LimitError{Limit: "SandboxExposedPortsMax", Max: max, Observed: len(others)}
	}
	if allowedIPs != nil {
		list = *allowedIPs
	}
	if name := agentstore.PortHostname(opts...); name != nil {
		for id, ports := range f.ports {
			for _, p := range ports {
				if *name != "" && p.Hostname == *name && (id != sandboxID || p.Port != port) {
					return agentstore.SandboxPort{}, &agentstore.PreviewNameTakenError{Hostname: *name, SandboxID: id, Port: p.Port}
				}
			}
		}
		hostname = *name
	}
	p := agentstore.SandboxPort{Port: port, Visibility: visibility, CreatedAt: f.now(), TCPPublicPort: heldTCP, AllowedIPs: list, Hostname: hostname}
	f.ports[sandboxID] = append(others, p)
	return p, nil
}

func (f *fakeStore) ExposeSandboxTCPPort(ctx context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max, tcpMax int, opts ...agentstore.PortOption) (agentstore.SandboxPort, error) {
	f.mu.Lock()
	held, kept := 0, 0
	for id, ports := range f.ports {
		for _, p := range ports {
			switch {
			case id == sandboxID && p.Port == port:
				kept = p.TCPPublicPort
			case p.TCPPublicPort != 0:
				held++
			}
		}
	}
	f.mu.Unlock()
	if kept == 0 && held >= tcpMax {
		return agentstore.SandboxPort{}, &agentstore.LimitError{Limit: "SandboxTCPPublicPortsMax", Max: tcpMax, Observed: held}
	}
	p, err := f.ExposeSandboxPort(ctx, accountID, sandboxID, port, visibility, allowedIPs, max, false, opts...)
	if err != nil {
		return p, err
	}
	if kept == 0 {
		kept = agentstore.SandboxTCPPublicPortMin + held
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ports := f.ports[sandboxID]
	ports[len(ports)-1].TCPPublicPort = kept
	p.TCPPublicPort = kept
	return p, nil
}

func (f *fakeStore) SandboxPorts(_ context.Context, accountID, sandboxID string) ([]agentstore.SandboxPort, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.find(accountID, sandboxID); err != nil {
		return nil, nil
	}
	return f.ports[sandboxID], nil
}

func (f *fakeStore) UnexposeSandboxPort(_ context.Context, accountID, sandboxID string, port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.find(accountID, sandboxID); err != nil {
		return err
	}
	for i, p := range f.ports[sandboxID] {
		if p.Port == port {
			f.ports[sandboxID] = append(f.ports[sandboxID][:i:i], f.ports[sandboxID][i+1:]...)
			return nil
		}
	}
	return agentstore.ErrNotFound
}

func (f *fixture) port(t *testing.T, h func(http.ResponseWriter, *http.Request, state.Account), acct state.Account,
	method, id, port, body string, out any) (int, api.Problem) {
	t.Helper()
	r := httptest.NewRequest(method, "/v1/sandboxes/"+id+"/ports", strings.NewReader(body))
	r.SetPathValue("id", id)
	if port != "" {
		r.SetPathValue("port", port)
	}
	w := httptest.NewRecorder()
	h(w, r, acct)
	var prob api.Problem
	_ = json.Unmarshal(w.Body.Bytes(), &prob)
	if p, ok := out.(*api.SandboxPort); ok {
		*p = api.SandboxPort{}
	}
	if out != nil {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code, prob
}

func TestPortsExposeWithPreviewTokens(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	var p api.SandboxPort
	if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":3000}`, &p); code != http.StatusCreated {
		t.Fatalf("expose = %d %+v", code, prob)
	}
	if p.Visibility != api.SandboxPortPrivate || p.URL != "https://3000-"+sb.ID+"."+previewDomain || p.PreviewToken == "" {
		t.Fatalf("port %+v", p)
	}
	claims, err := f.signer.VerifyPreview(p.PreviewToken, f.now)
	if err != nil || claims.SandboxID != sb.ID || claims.Port != 3000 || claims.AccountID != account ||
		!claims.ExpiresAt.Equal(f.now.Add(api.SandboxPreviewTokenTTLSec*time.Second)) {
		t.Fatalf("preview claims %+v, %v", claims, err)
	}
	if _, err := f.signer.Verify(p.PreviewToken, f.now); err == nil {
		t.Fatal("a preview token verified as a data token")
	}
	if code, _ := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":8080,"visibility":"public"}`, &p); code != http.StatusCreated || p.PreviewToken != "" {
		t.Fatalf("public = %d %+v", code, p)
	}
	var list api.SandboxPortList
	if code, _ := f.port(t, f.h.ListPorts, pro(), http.MethodGet, sb.ID, "", "", &list); code != http.StatusOK || len(list.Items) != 2 || list.Items[0].PreviewToken != "" {
		t.Fatalf("list = %d %+v", code, list)
	}
	if code, _ := f.port(t, f.h.GetPort, pro(), http.MethodGet, sb.ID, "3000", "", &p); code != http.StatusOK || p.PreviewToken == "" {
		t.Fatalf("get = %d %+v", code, p)
	}
	if code, _ := f.port(t, f.h.UnexposePort, pro(), http.MethodDelete, sb.ID, "3000", "", nil); code != http.StatusNoContent {
		t.Fatalf("unexpose = %d", code)
	}
	if code, _ := f.port(t, f.h.GetPort, pro(), http.MethodGet, sb.ID, "3000", "", nil); code != http.StatusNotFound {
		t.Fatalf("get removed = %d", code)
	}
	if code, _ := f.port(t, f.h.UnexposePort, pro(), http.MethodDelete, sb.ID, "3000", "", nil); code != http.StatusNotFound {
		t.Fatalf("unexpose twice = %d", code)
	}
}

func TestPortRules(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	hobby := state.Account{ID: account, Plan: api.PlanHobby}
	for _, tc := range []struct {
		name string
		acct state.Account
		body string
		want int
		code string
	}{
		{"a reserved guest port", pro(), `{"port":2773}`, http.StatusBadRequest, api.CodeValidation},
		{"port zero", pro(), `{"port":0}`, http.StatusBadRequest, api.CodeValidation},
		{"an unknown visibility", pro(), `{"port":3000,"visibility":"team"}`, http.StatusBadRequest, api.CodeValidation},
		{"public on Hobby", hobby, `{"port":3000,"visibility":"public"}`, http.StatusPaymentRequired, api.CodePlanFeatureGated},
	} {
		if code, prob := f.port(t, f.h.ExposePort, tc.acct, http.MethodPost, sb.ID, "", tc.body, nil); code != tc.want || prob.Code != tc.code {
			t.Errorf("%s = %d %q", tc.name, code, prob.Code)
		}
	}
	for port := range api.SandboxExposedPortsMax[api.PlanPro.PlanIndex()] {
		if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":`+strconv.Itoa(3000+port)+`}`, nil); code != http.StatusCreated {
			t.Fatalf("port %d = %d %+v", port, code, prob)
		}
	}
	if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":9999}`, nil); code != http.StatusForbidden || prob.Code != api.CodeAgentLimit {
		t.Fatalf("over the plan = %d %+v", code, prob)
	}
	f.call(t, f.h.Close, pro(), http.MethodDelete, "", "", sb.ID, nil)
	if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":3000}`, nil); code != http.StatusConflict || prob.Code != api.CodeSandboxEnded {
		t.Fatalf("ended session = %d %+v", code, prob)
	}
	f.h.PreviewDomain = ""
	if code, prob := f.port(t, f.h.ListPorts, pro(), http.MethodGet, sb.ID, "", "", nil); code != http.StatusServiceUnavailable || prob.Code != api.CodeSandboxPreviewsOff {
		t.Fatalf("previews off = %d %+v", code, prob)
	}
}

// Ports at create are checked as the ports route checks them, each once and
// within the plan's SandboxExposedPortsMax, and are exposed with the
// session.
func TestCreateExposesPorts(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	hobby := state.Account{ID: account, Plan: api.PlanHobby}
	for _, tc := range []struct {
		name string
		acct state.Account
		body string
		want int
		code string
	}{
		{"a reserved port", pro(), `{"preset":"codex","ports":[{"port":0}]}`, http.StatusBadRequest, api.CodeValidation},
		{"an unknown visibility", pro(), `{"preset":"codex","ports":[{"port":3000,"visibility":"open"}]}`, http.StatusBadRequest, api.CodeValidation},
		{"a port twice", pro(), `{"preset":"codex","ports":[{"port":3000},{"port":3000,"visibility":"public"}]}`, http.StatusBadRequest, api.CodeValidation},
		{"public on Hobby", hobby, `{"preset":"codex","ports":[{"port":3000,"visibility":"public"}]}`, http.StatusPaymentRequired, ""},
		{"past the plan's ports", hobby, `{"preset":"codex","ports":[{"port":3000},{"port":3001},{"port":3002}]}`, http.StatusForbidden, api.CodeAgentLimit},
	} {
		var p api.Problem
		if code := f.call(t, f.h.Create, tc.acct, http.MethodPost, "/v1/sandboxes", tc.body, "", &p); code != tc.want || (tc.code != "" && p.Code != tc.code) {
			t.Errorf("%s: create = %d %q, want %d %q", tc.name, code, p.Code, tc.want, tc.code)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("a refused request created %d sessions", len(f.store.sessions))
	}
	sb, code := f.create(t, pro(), `{"preset":"codex","ports":[{"port":3000},{"port":8080,"visibility":"public"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	got := f.store.admitted.Ports
	if want := []agentstore.SandboxPort{{Port: 3000, Visibility: api.SandboxPortPrivate},
		{Port: 8080, Visibility: api.SandboxPortPublic}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("admitted ports %+v", got)
	}
	var list api.SandboxPortList
	if code := f.call(t, f.h.ListPorts, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID+"/ports", "", sb.ID, &list); code != http.StatusOK || len(list.Items) != 2 {
		t.Fatalf("ports = %d %+v", code, list)
	}
}

// adr: 20261027090013 item 17 — tcp: true gives an exposed port a public TCP
// port at <TCP host>:<port>, whatever its preview's visibility, within the
// plan's SandboxTCPPublicPortsMax; exposing it again without tcp gives it
// up; without a TCP host it is sandbox_unsupported, and create refuses it.
func TestPortsPublicTCP(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	hobby := state.Account{ID: account, Plan: api.PlanHobby}
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	if code, prob := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":5432,"tcp":true}`, nil); code != http.StatusUnprocessableEntity ||
		prob.Code != api.CodeSandboxUnsupported {
		t.Fatalf("no TCP host = %d %+v", code, prob)
	}
	f.h.TCPHost = "tcp.example.test"
	var p api.SandboxPort
	if code, prob := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":5432,"tcp":true}`, &p); code != http.StatusCreated {
		t.Fatalf("expose = %d %+v", code, prob)
	}
	if p.Visibility != api.SandboxPortPrivate || p.TCPPublicPort < agentstore.SandboxTCPPublicPortMin || p.PreviewToken == "" ||
		p.TCPAddress != "tcp.example.test:"+strconv.Itoa(p.TCPPublicPort) {
		t.Fatalf("port %+v", p)
	}
	if code, _ := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":6379,"tcp":true}`, nil); code != http.StatusCreated {
		t.Fatalf("second = %d", code)
	}
	// Hobby's two are held, but exposing a held one again keeps it.
	if code, prob := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":5432,"tcp":true}`, nil); code != http.StatusCreated {
		t.Fatalf("again = %d %+v", code, prob)
	}
	if code, prob := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":7000,"tcp":true}`, nil); code != http.StatusForbidden ||
		prob.Code != api.CodeAgentLimit {
		t.Fatalf("past the plan = %d %+v", code, prob)
	}
	// Exposed again with tcp left out (as the SDKs' expose helpers do), the
	// port keeps its TCP address; tcp: false gives it up.
	if code, _ := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":6379,"visibility":"private"}`, &p); code != http.StatusCreated ||
		p.TCPPublicPort == 0 || p.TCPAddress == "" {
		t.Fatalf("tcp left out = %d %+v; want the TCP port kept", code, p)
	}
	if code, _ := f.port(t, f.h.ExposePort, hobby, http.MethodPost, sb.ID, "", `{"port":6379,"tcp":false}`, &p); code != http.StatusCreated || p.TCPPublicPort != 0 || p.TCPAddress != "" {
		t.Fatalf("tcp false = %d %+v", code, p)
	}
	free := state.Account{ID: account, Plan: api.PlanFree}
	if code, prob := f.port(t, f.h.ExposePort, free, http.MethodPost, sb.ID, "", `{"port":5432,"tcp":true}`, nil); code != http.StatusForbidden ||
		prob.Code != api.CodeAgentLimit {
		t.Fatalf("Free = %d %+v", code, prob)
	}
	var prob api.Problem
	if code := f.call(t, f.h.Create, hobby, http.MethodPost, "/v1/sandboxes", `{"preset":"codex","ports":[{"port":3000,"tcp":true}]}`, "", &prob); code != http.StatusUnprocessableEntity ||
		prob.Code != api.CodeSandboxUnsupported {
		t.Fatalf("tcp at create = %d %+v", code, prob)
	}
}

func TestDesktopControlPortsStayPrivate(t *testing.T) {
	f := newFixture(t)
	f.h.DesktopBase = true
	f.h.PreviewDomain = previewDomain
	f.h.TCPHost = "tcp.example.test"
	sb, code := f.create(t, pro(), `{"preset":"desktop"}`)
	if code != http.StatusCreated {
		t.Fatalf("create desktop = %d", code)
	}
	for _, body := range []string{
		`{"port":6080,"visibility":"public"}`,
		`{"port":6081,"tcp":true}`,
		`{"port":5901,"visibility":"public"}`,
	} {
		if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", body, nil); code != http.StatusBadRequest {
			t.Errorf("expose desktop control port = %d %+v", code, prob)
		}
	}
	var port api.SandboxPort
	if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":6080}`, &port); code != http.StatusCreated ||
		port.Visibility != api.SandboxPortPrivate || port.PreviewToken == "" {
		t.Fatalf("private desktop preview = %d %+v %+v", code, prob, port)
	}
}

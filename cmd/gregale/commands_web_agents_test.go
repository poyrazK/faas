package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeWebAgentAPI is an in-memory apid for `gregale agent create`
// (ADR-20261223163000 slice 2). It keeps what it is told, so a rerun sees
// what the first run left.
type fakeWebAgentAPI struct {
	mu      sync.Mutex
	plan    string
	apps    map[string]bool
	taken   map[string]bool // held by another account
	offers  []api.OutboundIntegrationOffer
	secrets map[string]string
	policy  *api.PutOutboundAIPolicyRequest
	calls   []string
	fail    string // a call to refuse
	models  []api.GregaleAIModel
	credit  int64
	appCap  *int64
	// canonical is the app's address when it has a custom domain.
	canonical string
	// restart is how a restart ends (default: completed).
	restart string
	// buckets, crons and objects hold the agent's saved questions.
	buckets []api.ObjectBucket
	crons   []api.CreateCronRequest
	objects map[string]string
	noBind  bool // a plan without bucket bindings
	binding *api.ObjectStorageComputeBinding
	domains []api.EmailDomain // one a page
}

func (f *fakeWebAgentAPI) serve(t *testing.T) {
	t.Helper()
	stubWebAgentSite(t, nil)
	if f.plan == "" {
		f.plan = "hobby"
	}
	if f.apps == nil {
		f.apps = map[string]bool{}
	}
	f.secrets = map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Chdir(t.TempDir())
}

func (f *fakeWebAgentAPI) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	call := r.Method + " " + r.URL.Path
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, call)
	}
	problem := func(status int, code string) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(api.Problem{Status: status, Code: code, Title: code})
	}
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	switch {
	case call == f.fail:
		problem(http.StatusInternalServerError, "internal")
	case call == "GET /v1/outbound/ai-price-catalog":
		if f.plan == "none" {
			problem(http.StatusPaymentRequired, api.CodePlanFeatureGated)
			return
		}
		_ = json.NewEncoder(w).Encode(api.OutboundAIPriceCatalogResponse{})
	case call == "GET /v1/account":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "11111111-1111-4111-8111-111111111111", "plan": f.plan, "email": "owner@example.test", "email_verified": true})
	case call == "POST /v1/apps":
		var req api.CreateAppRequest
		_ = json.Unmarshal(raw, &req)
		if f.taken[req.Slug] {
			problem(http.StatusConflict, "slug_taken")
			return
		}
		f.apps[req.Slug] = true
		_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "a", Slug: req.Slug, URL: "https://" + req.Slug + ".example.test"})
	case r.Method == http.MethodGet && len(path) == 2 && path[0] == "apps":
		if !f.apps[path[1]] {
			problem(http.StatusNotFound, "not_found")
			return
		}
		_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "a", Slug: path[1], URL: "https://" + path[1] + ".example.test", CanonicalURL: f.canonical})
	case r.Method == http.MethodPost && path[len(path)-1] == "restart":
		_ = json.NewEncoder(w).Encode(api.AppRestartResponse{WakeID: "w1"})
	case r.Method == http.MethodGet && len(path) == 4 && path[2] == "runtime-config-restarts":
		now := time.Now()
		status := api.RuntimeConfigRestartStatusResponse{WakeID: path[3], Status: "completed", RequestedAt: now, CompletedAt: &now}
		if f.restart != "" {
			status.Status, status.CompletedAt = f.restart, nil
		}
		_ = json.NewEncoder(w).Encode(status)
	case call == "GET /v1/outbound/integrations":
		_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOfferList{Items: f.offers})
	case call == "POST /v1/outbound/integrations":
		var req api.CreateOutboundIntegrationRequest
		_ = json.Unmarshal(raw, &req)
		f.offers = append(f.offers, api.OutboundIntegrationOffer{ID: "int-1", Name: req.Name, AIProvider: req.AIProvider})
		_ = json.NewEncoder(w).Encode(f.offers[len(f.offers)-1])
	case call == "GET /v1/outbound/gregale-models":
		_ = json.NewEncoder(w).Encode(api.GregaleAIModelList{Items: f.models})
	case call == "GET /v1/outbound/gregale-models/credit":
		_ = json.NewEncoder(w).Encode(map[string]int64{"available_millicents": f.credit})
	case call == "POST /v1/outbound/gregale-models/connection":
		if len(f.offers) == 0 {
			f.offers = append(f.offers, api.OutboundIntegrationOffer{ID: "int-g", Name: "gregale", AIProvider: "openai", CredentialSource: "gregale", CredentialConfigured: true})
		}
		_ = json.NewEncoder(w).Encode(api.GregaleAIConnection{IntegrationID: "int-g"})
	case r.Method == http.MethodGet && path[len(path)-1] == "outbound-bindings":
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []api.OutboundAppBinding{{Integration: f.offers[0], AIDailyTokenLimit: f.appCap}}})
	case r.Method == http.MethodPut && path[len(path)-1] == "ai-budget":
		var req api.PutOutboundBindingAIBudgetRequest
		_ = json.Unmarshal(raw, &req)
		f.appCap = req.DailyTokenLimit
		w.WriteHeader(http.StatusNoContent)
	case call == "PUT /v1/outbound/integrations/int-1/credential":
		f.offers[0].CredentialConfigured = true
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(call, "PUT /v1/outbound/integrations/") && path[len(path)-1] == "ai":
		f.policy = &api.PutOutboundAIPolicyRequest{}
		_ = json.Unmarshal(raw, f.policy)
		f.offers[0].AIDailyCostLimitMillicents, f.offers[0].AIUserDailyTokenLimit = f.policy.DailyCostLimitMillicents, f.policy.UserDailyTokenLimit
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && path[len(path)-1] == "secrets":
		var list api.AppSecretListResponse
		for key := range f.secrets {
			list.Secrets = append(list.Secrets, api.AppSecretResponse{Key: key})
		}
		_ = json.NewEncoder(w).Encode(list)
	case r.Method == http.MethodPut && len(path) == 4 && path[2] == "secrets":
		var req api.PutAppSecretRequest
		_ = json.Unmarshal(raw, &req)
		f.secrets[path[3]] = req.Value
		w.WriteHeader(http.StatusNoContent)
	case f.handleInbox(w, r, call, path, raw):
	default:
		_, _ = w.Write([]byte("{}"))
	}
}

// stubWebAgentDeploy replaces the upload and records its arguments.
func stubWebAgentDeploy(t *testing.T, code int) *[]string {
	t.Helper()
	var deploys []string
	old := *main.DeployWebAgent
	*main.DeployWebAgent = func(dir, slug string) int {
		deploys = append(deploys, filepath.Base(dir)+"="+slug)
		return code
	}
	t.Cleanup(func() { *main.DeployWebAgent = old })
	return &deploys
}

func TestCmdWebAgentCreate(t *testing.T) {
	f := &fakeWebAgentAPI{}
	f.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	deploys := stubWebAgentDeploy(t, 0)
	out := captureAddDatadogStdout(t)

	args := []string{"create", "support", "--prompt", "Help shoppers.", "--site", "www.example.com", "--site", "http://127.0.0.1:3000/page", "--daily-cost", "2.50"}
	if code := main.CmdWebAgents(args); code != 0 {
		t.Fatalf("agent create = %d, want 0\n%s", code, out)
	}
	if got := strings.Join(*deploys, ","); got != "support=support" {
		t.Fatalf("deploys = %s", got)
	}
	if f.policy == nil || *f.policy.DailyCostLimitMillicents != 250_000 || *f.policy.UserDailyTokenLimit != 200_000 ||
		!f.policy.RequestLogEnabled || f.policy.RequestLogContent || f.policy.AIProvider != "anthropic" {
		t.Fatalf("policy = %+v; want both caps and the metadata log", f.policy)
	}
	if f.offers[0].Name != "agent-support" {
		t.Fatalf("integration = %q; want one of the agent's own", f.offers[0].Name)
	}
	secret := f.secrets["AGENT_SECRET"]
	if len(secret) != 64 || strings.Contains(out.String(), secret) || strings.Contains(out.String(), "sk-ant-test") {
		t.Fatalf("AGENT_SECRET has %d characters; want 64, and no secret printed:\n%s", len(secret), out)
	}
	if f.secrets["ANTHROPIC_API_KEY"] != "gregale-managed" {
		t.Fatal("the app got something other than the placeholder key")
	}
	prompt, _ := os.ReadFile("support/agent.md")
	var config struct {
		Model   string   `json:"model"`
		Origins []string `json:"allowed_origins"`
	}
	raw, _ := os.ReadFile("support/agent.json")
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if string(prompt) != "Help shoppers.\n" || config.Model == "" || strings.Join(config.Origins, " ") != "https://www.example.com http://127.0.0.1:3000" {
		t.Fatalf("agent.md = %q, agent.json = %s", prompt, raw)
	}
	for _, want := range []string{`<script src="https://support.example.test/agent.js" defer></script>`, "$2.50 a day", "200000 tokens"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}

	// A rerun keeps the secret, the key, the instructions and the caps.
	f.calls, f.policy = nil, nil
	t.Setenv("ANTHROPIC_API_KEY", "")
	if code := main.CmdWebAgents([]string{"create", "support"}); code != 0 {
		t.Fatalf("second agent create = %d, want 0", code)
	}
	calls := strings.Join(f.calls, ",")
	if f.secrets["AGENT_SECRET"] != secret || f.policy != nil || strings.Contains(calls, "POST /v1") || strings.Contains(calls, "credential") {
		t.Fatalf("rerun calls = %s, policy = %+v", calls, f.policy)
	}
	if again, _ := os.ReadFile("support/agent.md"); string(again) != string(prompt) {
		t.Fatalf("rerun changed agent.md to %q", again)
	}
	// Naming one cap leaves the other.
	if code := main.CmdWebAgents([]string{"create", "support", "--visitor-daily-tokens", "1000"}); code != 0 {
		t.Fatalf("agent create with a cap = %d, want 0", code)
	}
	if *f.policy.DailyCostLimitMillicents != 250_000 || *f.policy.UserDailyTokenLimit != 1000 {
		t.Fatalf("policy = %+v; want only the named cap changed", f.policy)
	}
}

// The agent must not go live without its caps, and the same command must
// finish the job.
func TestCmdWebAgentCreateResumesAfterAFailedCap(t *testing.T) {
	f := &fakeWebAgentAPI{fail: "PUT /v1/outbound/integrations/int-1/ai"}
	f.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	deploys := stubWebAgentDeploy(t, 0)
	_ = captureAddDatadogStdout(t)

	args := []string{"create", "support", "--prompt", "Help shoppers."}
	if code := main.CmdWebAgents(args); code == 0 || len(*deploys) != 0 {
		t.Fatalf("agent create = %d with %d deploys; want a failure before the deploy", code, len(*deploys))
	}
	f.fail = ""
	if code := main.CmdWebAgents(args); code != 0 || len(*deploys) != 1 || f.policy == nil {
		t.Fatalf("rerun = %d, deploys = %v, policy = %+v", code, *deploys, f.policy)
	}
	if len(f.offers) != 1 {
		t.Fatalf("the rerun made %d integrations, want 1", len(f.offers))
	}
}

func TestCmdWebAgentCreateUsesTheNameItGets(t *testing.T) {
	f := &fakeWebAgentAPI{taken: map[string]bool{"support": true}}
	f.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	deploys := stubWebAgentDeploy(t, 0)
	_ = captureAddDatadogStdout(t)
	for range 2 {
		if code := main.CmdWebAgents([]string{"create", "support"}); code != 0 {
			t.Fatalf("agent create = %d, want 0", code)
		}
	}
	if len(*deploys) != 2 || (*deploys)[0] != (*deploys)[1] || !strings.HasPrefix((*deploys)[0], "support=support-") || len(f.apps) != 1 {
		t.Fatalf("deploys = %v, apps = %v; want one suffixed app deployed twice", *deploys, f.apps)
	}
}

func TestCmdWebAgentCreateKeepsASharedIntegrationAsItIs(t *testing.T) {
	f := &fakeWebAgentAPI{offers: []api.OutboundIntegrationOffer{{ID: "int-9", Name: "anthropic", AIProvider: "anthropic", CredentialConfigured: true}}}
	f.serve(t)
	stubWebAgentDeploy(t, 0)
	out := captureAddDatadogStdout(t)
	if code := main.CmdWebAgents([]string{"create", "support", "--integration", "int-9"}); code != 0 {
		t.Fatalf("agent create = %d, want 0", code)
	}
	if f.policy != nil || len(f.offers) != 1 || !strings.Contains(out.String(), "no daily cost cap") {
		t.Fatalf("policy = %+v, integrations = %d; want both untouched and a warning:\n%s", f.policy, len(f.offers), out)
	}
}

// A refusal leaves neither files nor anything on the account.
func TestCmdWebAgentCreateRefusesBeforeChangingAnything(t *testing.T) {
	openAI := []api.OutboundIntegrationOffer{{ID: "int-9", Name: "openai", AIProvider: "openai", CredentialConfigured: true}}
	for name, tc := range map[string]struct {
		api  *fakeWebAgentAPI
		key  string
		args []string
	}{
		"no name":             {key: "k"},
		"bad name":            {key: "k", args: []string{"My Agent"}},
		"bad site":            {key: "k", args: []string{"support", "--site", "https://*.example.com"}},
		"zero cost":           {key: "k", args: []string{"support", "--daily-cost", "0"}},
		"no key":              {args: []string{"support"}},
		"no gateway":          {api: &fakeWebAgentAPI{plan: "none"}, key: "k", args: []string{"support"}},
		"another app":         {api: &fakeWebAgentAPI{apps: map[string]bool{"support": true}}, key: "k", args: []string{"support"}},
		"missing integration": {args: []string{"support", "--integration", "int-0"}},
		"no room on Free": {api: &fakeWebAgentAPI{plan: "free", offers: []api.OutboundIntegrationOffer{
			{ID: "int-9", Name: "agent-old", AIProvider: "anthropic", OwnerKind: "customer", Enabled: true, CredentialConfigured: true}}}, key: "k", args: []string{"support"}},
		"wrong provider":        {api: &fakeWebAgentAPI{offers: openAI}, args: []string{"support", "--integration", "int-9"}},
		"cap on an integration": {args: []string{"support", "--integration", "int-9", "--daily-cost", "1"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := tc.api
			if f == nil {
				f = &fakeWebAgentAPI{}
			}
			f.serve(t)
			t.Setenv("ANTHROPIC_API_KEY", tc.key)
			deploys := stubWebAgentDeploy(t, 0)
			if code := main.CmdWebAgents(append([]string{"create"}, tc.args...)); code == 0 {
				t.Fatal("agent create succeeded")
			}
			entries, _ := os.ReadDir(".")
			if len(f.calls) != 0 || len(*deploys) != 0 || len(entries) != 0 {
				t.Fatalf("calls = %v, deploys = %v, files = %v; want none", f.calls, *deploys, entries)
			}
		})
	}
}

func TestCmdWebAgentCreateKeepsOtherDirectories(t *testing.T) {
	f := &fakeWebAgentAPI{}
	f.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "k")
	stubWebAgentDeploy(t, 0)
	_ = captureAddDatadogStdout(t)
	if err := os.WriteFile("notes.txt", []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := main.CmdWebAgents([]string{"create", "support", "--path", "."}); code == 0 || len(f.calls) != 0 {
		t.Fatalf("agent create wrote into a directory with files: %d %v", code, f.calls)
	}
	if code := main.CmdWebAgents([]string{"create", "support"}); code != 0 {
		t.Fatalf("agent create = %d", code)
	}
	if err := os.WriteFile("support/agent.md", []byte("edited by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if code := main.CmdWebAgents([]string{"create", "support", "--prompt", "New text"}); code == 0 || len(f.calls) != 0 {
		t.Fatalf("--prompt replaced edited instructions: %d %v", code, f.calls)
	}
	if code := main.CmdWebAgents([]string{"create", "sales", "--path", "support"}); code == 0 || len(f.calls) != 0 {
		t.Fatalf("a second agent took over the first one's directory: %d %v", code, f.calls)
	}
}

func TestWebAgentSiteOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"example.com": "https://example.com", "https://Example.com:443/a?b": "https://example.com", "http://localhost:3000": "http://localhost:3000",
		"https://münchen.de": "https://xn--mnchen-3ya.de", "https://xn--mnchen-3ya.de": "https://xn--mnchen-3ya.de",
		"https://a.com:": "https://a.com", "https://a.com:08080": "https://a.com:8080", "http://a.com:443": "http://a.com:443",
		"http://[0:0:0::1]:3000": "http://[::1]:3000", "http://127.0.0.1:80": "http://127.0.0.1", "https://my_app.example.com": "https://my_app.example.com",
		"https://a.com:0x50": "", "https://a.com:99999": "", "https://127.1": "", "https://1.2.3.4.5": "", "https://xn--a": "", "https://a%41.com": "", "https://a b.com": "",
		"": "", "ftp://example.com": "", "https://u@example.com": "", "https://a.com;script-src": "", "javascript:alert(1)": "",
	} {
		got, err := main.WebAgentSiteOrigin(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("WebAgentSiteOrigin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// Free has room for one AI integration: --integration shares the one there is,
// and a plan with more room gets one of the agent's own.
func TestCmdWebAgentCreateWithAnotherIntegration(t *testing.T) {
	for name, tc := range map[string]struct {
		plan string
		args []string
		want int
	}{
		"shared on Free": {plan: "free", args: []string{"--integration", "int-9"}, want: 1},
		"own on Hobby":   {plan: "hobby", want: 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeWebAgentAPI{plan: tc.plan, offers: []api.OutboundIntegrationOffer{
				{ID: "int-9", Name: "anthropic", AIProvider: "anthropic", OwnerKind: "customer", Enabled: true, CredentialConfigured: true}}}
			f.serve(t)
			t.Setenv("ANTHROPIC_API_KEY", map[bool]string{true: "k"}[tc.args == nil])
			stubWebAgentDeploy(t, 0)
			_ = captureAddDatadogStdout(t)
			if code := main.CmdWebAgents(append([]string{"create", "support"}, tc.args...)); code != 0 || len(f.offers) != tc.want {
				t.Fatalf("agent create = %d with %d integrations, want 0 with %d", code, len(f.offers), tc.want)
			}
		})
	}
}

// support-eu is an agent of its own, not support under another name.
func TestCmdWebAgentCreateLeavesASimilarNameAlone(t *testing.T) {
	f := &fakeWebAgentAPI{}
	f.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "k")
	stubWebAgentDeploy(t, 0)
	_ = captureAddDatadogStdout(t)
	if code := main.CmdWebAgents([]string{"create", "support-eu"}); code != 0 {
		t.Fatalf("agent create = %d", code)
	}
	before, _ := os.ReadFile("support-eu/agent.json")
	f.calls = nil
	args := []string{"create", "support", "--path", "support-eu", "--site", "https://other.example", "--daily-cost", "50"}
	if code := main.CmdWebAgents(args); code == 0 || len(f.calls) != 0 {
		t.Fatalf("support took over support-eu: %d %v", code, f.calls)
	}
	if after, _ := os.ReadFile("support-eu/agent.json"); string(after) != string(before) {
		t.Fatalf("agent.json changed to %s", after)
	}
}

// Under --json a failed build is explained only in the deploy's receipt.
func TestWebAgentDeployReceipt(t *testing.T) {
	old := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = old })
	for code, want := range map[int]string{0: "", 1: "receipt"} {
		out := captureAddDatadogStdout(t)
		got := main.PrintOneDocument(func() int {
			_, _ = io.WriteString(*main.OsStdout, "receipt")
			return code
		})
		if got != code || out.String() != want {
			t.Errorf("deploy exit %d printed %q and returned %d; want %q", code, out.String(), got, want)
		}
	}
}

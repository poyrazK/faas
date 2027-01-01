package webagents_test

// adr: 20261223163000

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/webagents"
	"github.com/onebox-faas/faas/pkg/sitelearn"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
)

const (
	providerKey = "sk-ant-test-value"
	serviceKey  = "shop-test-value"
)

// memory is a Store for one app.
type memory struct {
	mu       sync.Mutex
	agent    *store.Agent
	versions []store.Version
	pages    []store.Page
	reads    int
	tests    []api.WebAgentTest
	run      *store.Run
	// forgetful makes it fail to record what told the agent about a run.
	forgetful bool
}

func (m *memory) Ensure(_ context.Context, _ string, hosted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agent == nil {
		m.agent = &store.Agent{Hosted: hosted, Revision: 1, Settings: json.RawMessage(`{}`)}
	}
	return nil
}

func (m *memory) Get(context.Context, string) (store.Agent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agent == nil {
		return store.Agent{}, store.ErrNotFound
	}
	out := *m.agent
	out.Pages = len(m.pages)
	return out, nil
}

func (m *memory) Change(ctx context.Context, id string, change func(json.RawMessage) (json.RawMessage, error)) error {
	_ = m.Ensure(ctx, id, false)
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := change(m.agent.Settings)
	if err != nil {
		return err
	}
	m.versions = append([]store.Version{{Revision: m.agent.Revision, Settings: m.agent.Settings}}, m.versions...)
	m.agent.Settings = next
	m.agent.Revision++
	return nil
}

func (m *memory) Versions(context.Context, string) ([]store.Version, error) { return m.versions, nil }

func (m *memory) Restore(ctx context.Context, id string, revision int64) error {
	for _, v := range m.versions {
		if v.Revision == revision {
			return m.Change(ctx, id, func(json.RawMessage) (json.RawMessage, error) { return v.Settings, nil })
		}
	}
	return store.ErrNotFound
}

func (m *memory) Pages(context.Context, string) ([]store.Page, error) { return m.pages, nil }

func (m *memory) SetSite(_ context.Context, _, site string, more bool, pages []store.Page) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agent == nil {
		return store.ErrNotFound
	}
	m.pages, m.agent.SiteURL, m.agent.SiteMore, m.agent.SiteReadAt = pages, site, more, time.Now()
	m.agent.PagesRevision++
	return nil
}

func (m *memory) TakeRead(_ context.Context, _, _ string, _ time.Time, limit int) error {
	if m.reads++; m.reads > limit {
		return store.ErrTooManyReads
	}
	return nil
}

func (m *memory) SetServices(_ context.Context, _ string, change func([]api.WebAgentService) ([]api.WebAgentService, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agent == nil {
		return store.ErrNotFound
	}
	next, err := change(m.agent.Services)
	if err != nil {
		return err
	}
	m.agent.Services = next
	m.agent.PagesRevision++
	return nil
}

func (m *memory) Seen(_ context.Context, _ string, revision int64) error {
	m.agent.SeenRevision, m.agent.SeenAt = revision, time.Now()
	return nil
}

// platform stands in for the rest of the public API.
type platform struct {
	t            *testing.T
	calls        []string
	apps         map[string]bool
	taken        map[string]bool
	integrations []api.OutboundIntegrationOffer
	made         int // integrations
	secrets      map[string]string
	deployments  []api.DeploymentResponse
	policy       api.PutOutboundAIPolicyRequest
	key          string
	refuse       map[string]*api.Problem
	invoked      api.InvokeRequest
	invocation   api.Invocation
}

func newPlatform(t *testing.T) *platform {
	return &platform{t: t, apps: map[string]bool{}, taken: map[string]bool{}, secrets: map[string]string{}, refuse: map[string]*api.Problem{}}
}

func (p *platform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer caller" || r.Header.Get("Idempotency-Key") == "outer" || r.Context().Value(callerValue{}) != nil {
		p.t.Errorf("%s %s does not carry the caller's credentials only: %v", r.Method, r.URL.Path, r.Header)
	}
	call := r.Method + " " + r.URL.Path
	if r.Method != http.MethodGet {
		p.calls = append(p.calls, call)
	}
	if problem := p.refuse[call]; problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	slug := ""
	if len(parts) > 2 {
		slug = parts[2]
	}
	app := api.AppResponse{ID: "id-" + slug, Slug: slug, URL: "https://" + slug + ".gregale.dev"}
	switch {
	case strings.Contains(call, "deployments/source-tarball"):
		p.deploy(w, r, reply)
	case call == "GET /v1/apps/"+slug+"/deployments":
		reply(api.DeploymentListResponse{Items: p.deployments})
	case call == "POST /v1/apps":
		var req api.CreateAppRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if p.taken[req.Slug] {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "taken", "taken"))
			return
		}
		if req.RequireAuthn == nil || *req.RequireAuthn {
			p.t.Error("the app is not public")
		}
		p.apps[req.Slug] = true
		reply(api.AppResponse{ID: "id-" + req.Slug, Slug: req.Slug})
	case strings.HasPrefix(call, "GET /v1/apps/") && len(parts) == 3:
		if !p.apps[slug] {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app"))
			return
		}
		reply(app)
	case strings.HasSuffix(call, "/invoke/async"):
		_ = json.NewDecoder(r.Body).Decode(&p.invoked)
		reply(api.AsyncInvokeResponse{ID: "inv-1"})
	case call == "GET /v1/invocations/inv-1":
		reply(p.invocation)
	case strings.Contains(call, "/secrets"):
		p.secret(r, parts, reply)
	default:
		p.gateway(w, r, call, reply)
	}
}

func (p *platform) deploy(_ http.ResponseWriter, r *http.Request, reply func(any)) {
	var sidecar api.SourceTarballDeployRequest
	_ = json.Unmarshal([]byte(r.FormValue("sidecar")), &sidecar)
	file, _, err := r.FormFile("tarball")
	if err != nil {
		p.t.Errorf("tarball: %v", err)
		return
	}
	raw, _ := io.ReadAll(file)
	if len(raw) < 1000 || sidecar.Canary == nil || sidecar.Canary.Preset != "none" {
		p.t.Errorf("deploy of %d bytes with %+v", len(raw), sidecar)
	}
	d := api.DeploymentResponse{ID: fmt.Sprintf("d%d", len(p.deployments)+1), Status: "building", SourceURL: "local-tar://" + sidecar.Repo}
	p.deployments = append([]api.DeploymentResponse{d}, p.deployments...)
	reply(d)
}

func (p *platform) secret(r *http.Request, parts []string, reply func(any)) {
	if r.Method == http.MethodGet {
		var out api.AppSecretListResponse
		for name := range p.secrets {
			out.Secrets = append(out.Secrets, api.AppSecretResponse{Key: name})
		}
		reply(out)
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.secrets[parts[len(parts)-1]] = body.Value
	reply(struct{}{})
}

func (p *platform) gateway(w http.ResponseWriter, r *http.Request, call string, reply func(any)) {
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == http.MethodGet && strings.Contains(call, "price"):
		reply(struct{}{})
	case r.Method == http.MethodGet:
		reply(api.OutboundIntegrationOfferList{Items: p.integrations})
	case strings.HasSuffix(call, "/ai"):
		if err := json.Unmarshal(body, &p.policy); err != nil {
			p.t.Error(err)
		}
		reply(struct{}{})
	case r.Method == http.MethodDelete && strings.HasPrefix(call, "DELETE /v1/outbound/integrations/"):
		p.integrations = slices.DeleteFunc(p.integrations, func(offer api.OutboundIntegrationOffer) bool { return strings.HasSuffix(call, "/"+offer.ID) })
		w.WriteHeader(http.StatusNoContent)
	case strings.Contains(string(body), "Bearer "+serviceKey):
		p.key = serviceKey
		p.integrations[len(p.integrations)-1].CredentialConfigured = true
		reply(struct{}{})
	case strings.Contains(string(body), providerKey):
		p.key = providerKey
		p.integrations[len(p.integrations)-1].CredentialConfigured = true
		reply(struct{}{})
	case strings.Contains(call, "/apps/"):
		reply(api.OutboundAppBinding{})
	case r.Method == http.MethodPost:
		var req api.CreateOutboundIntegrationRequest
		_ = json.Unmarshal(body, &req)
		offer := api.OutboundIntegrationOffer{ID: fmt.Sprintf("int-%d", p.made+1), Name: req.Name, AIProvider: req.AIProvider, Enabled: true, OwnerKind: "customer",
			Origin: req.Origin, AllowedMethods: req.AllowedMethods, AllowedPathPrefixes: req.AllowedPathPrefixes}
		p.made++
		p.integrations = append(p.integrations, offer)
		reply(offer)
	default:
		p.t.Errorf("unexpected call %s", call)
		w.WriteHeader(http.StatusTeapot)
	}
}

type callerValue struct{}

type bench struct {
	h     *webagents.Handler
	store *memory
	api   *platform
	site  *sitelearn.Site
	opts  sitelearn.Options
	err   error
}

func newBench(t *testing.T) *bench {
	b := &bench{h: webagents.New(), store: &memory{}, api: newPlatform(t), site: &sitelearn.Site{URL: "https://www.acme.com", Name: "Acme", Color: "#112233",
		Pages: []sitelearn.Page{{URL: "https://www.acme.com/", Title: "Home", Text: "We sell boats."}}}}
	b.h.Store, b.h.API = b.store, b.api
	b.h.ReadSite = func(_ context.Context, _ string, opts sitelearn.Options) (*sitelearn.Site, error) {
		b.opts = opts
		return b.site, b.err
	}
	b.h.Offers = func(context.Context, string) ([]state.OutboundIntegrationOffer, error) {
		var out []state.OutboundIntegrationOffer
		for _, offer := range b.api.integrations {
			out = append(out, state.OutboundIntegrationOffer{ID: offer.ID, Name: offer.Name, AIProvider: offer.AIProvider})
		}
		return out, nil
	}
	b.h.Audit = func(_ context.Context, action, _ string, fields map[string]any) {
		if text := fmt.Sprint(action, fields); strings.Contains(text, providerKey) || strings.Contains(text, serviceKey) {
			t.Error("the key is in the audit log")
		}
	}
	b.h.Failed = func(_ context.Context, operation string, err error) *api.Problem {
		t.Logf("%s: %v", operation, err)
		return api.ErrInternal("")
	}
	return b
}

func request(method, body string) *http.Request {
	r := httptest.NewRequest(method, "/v1/web-agents", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer caller")
	r.Header.Set("Idempotency-Key", "outer")
	return r.WithContext(context.WithValue(r.Context(), callerValue{}, true))
}

func (b *bench) create(t *testing.T, plan api.Plan, body string) (int, api.WebAgent, string) {
	t.Helper()
	w := httptest.NewRecorder()
	b.h.Create(w, request(http.MethodPost, body), state.Account{ID: "acct", Plan: plan})
	if strings.Contains(w.Body.String(), providerKey) {
		t.Error("the answer has the key")
	}
	var out api.WebAgent
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

type appRoute func(*webagents.Handler, http.ResponseWriter, *http.Request, state.Account, state.App)

func (b *bench) call(serve appRoute, r *http.Request) *httptest.ResponseRecorder {
	return b.callAs(api.PlanPro, serve, r)
}

func (b *bench) callAs(plan api.Plan, serve appRoute, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	serve(b.h, w, r, state.Account{ID: "acct", Plan: plan}, state.App{ID: "id-acme-agent", Slug: "acme-agent"})
	return w
}

const paste = `{"site":"acme.com/shop","anthropic_key":"` + providerKey + `"}`

func TestCreateFromAnAddressAndAKey(t *testing.T) {
	b := newBench(t)
	code, out, body := b.create(t, api.PlanPro, paste)
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, body)
	}
	if out.App != "acme-agent" || out.ScriptTag != `<script src="https://acme-agent.gregale.dev/agent.js" defer></script>` || out.IntegrationID != "int-1" || out.DeploymentID != "d1" || !out.Hosted {
		t.Errorf("answer = %+v", out)
	}
	if out.Settings.Name != "Acme" || out.Settings.Color != "#112233" || !slices.Equal(out.Settings.AllowedOrigins, []string{"https://acme.com", "https://www.acme.com"}) || out.Site == nil || out.Site.Pages != 1 {
		t.Errorf("learned = %+v %+v", out.Settings, out.Site)
	}
	if b.api.key != providerKey || *b.api.policy.DailyCostLimitMillicents != api.WebAgentDailyCostDefaultMillicents || *b.api.policy.UserDailyTokenLimit != api.WebAgentVisitorDailyTokensDefault {
		t.Errorf("key %q policy %+v", b.api.key, b.api.policy)
	}
	want := []string{"AGENT_SECRET", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "GREGALE_AI_ANTHROPIC_BASE_URL", "GREGALE_AI_BASE_URL"}
	if got := slices.Sorted(maps.Keys(b.api.secrets)); !slices.Equal(got, want) || len(b.api.secrets["AGENT_SECRET"]) != 64 || b.api.secrets["ANTHROPIC_API_KEY"] == providerKey {
		t.Errorf("secrets = %v", got)
	}
	last := b.api.calls[len(b.api.calls)-1]
	if !strings.Contains(last, "source-tarball") {
		t.Errorf("the last call is %s: caps and key must be there before the agent answers", last)
	}

	// A client that did not get the answer asks again.
	calls := len(b.api.calls)
	code, again, body := b.create(t, api.PlanPro, paste)
	if code != http.StatusOK || again.App != out.App || len(b.api.calls) != calls {
		t.Errorf("repeated: %d %s, calls %v", code, body, b.api.calls[calls:])
	}
}

func TestCreateContinuesWhereItStopped(t *testing.T) {
	b := newBench(t)
	b.api.refuse["POST /v1/apps/acme-agent/deployments/source-tarball"] = api.ErrInternal("later")
	if code, _, body := b.create(t, api.PlanPro, paste); code != http.StatusInternalServerError {
		t.Fatalf("%d %s", code, body)
	}
	secret := b.api.secrets["AGENT_SECRET"]
	clear(b.api.refuse)
	code, out, body := b.create(t, api.PlanPro, paste)
	if code != http.StatusCreated || out.DeploymentID != "d1" {
		t.Fatalf("%d %s", code, body)
	}
	if len(b.api.integrations) != 1 || b.api.secrets["AGENT_SECRET"] != secret {
		t.Errorf("made again: %d integrations", len(b.api.integrations))
	}
	b.api.deployments[0].Status = "failed"
	if code, out, _ := b.create(t, api.PlanPro, paste); code != http.StatusCreated || out.DeploymentID != "d2" {
		t.Errorf("after a failed build: %d %+v", code, out)
	}
}

func TestCreateTakesAnotherNameWhenOneIsTaken(t *testing.T) {
	b := newBench(t)
	b.api.taken["acme-agent"] = true
	code, out, body := b.create(t, api.PlanPro, paste)
	if code != http.StatusCreated || !strings.HasPrefix(out.App, "acme-agent-") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestCreateRefusesBeforeItChangesAnything(t *testing.T) {
	own := func(b *bench) {
		b.api.apps["acme-agent"] = true
		b.api.deployments = []api.DeploymentResponse{{ID: "d", Status: "live"}}
	}
	full := func(b *bench) {
		b.api.integrations = []api.OutboundIntegrationOffer{{ID: "int-9", Name: "mine", AIProvider: "anthropic", Enabled: true, OwnerKind: "customer"}}
	}
	for name, tc := range map[string]struct {
		plan  api.Plan
		body  string
		setup func(*bench)
		code  int
		says  string
	}{
		"no site":               {api.PlanPro, `{"anthropic_key":"k"}`, nil, 400, "website"},
		"a port":                {api.PlanPro, `{"site":"acme.com:8080","anthropic_key":"k"}`, nil, 400, "port"},
		"no key":                {api.PlanPro, `{"site":"acme.com"}`, nil, 400, "anthropic_key"},
		"both":                  {api.PlanPro, `{"site":"acme.com","anthropic_key":"k","integration_id":"i"}`, nil, 400, "not both"},
		"caps of another":       {api.PlanPro, `{"site":"acme.com","integration_id":"i","daily_cost_limit_millicents":5}`, nil, 400, "caps"},
		"no such integration":   {api.PlanPro, `{"site":"acme.com","integration_id":"i"}`, nil, 400, "not found"},
		"a model with no price": {api.PlanPro, `{"site":"acme.com","anthropic_key":"k","settings":{"model":"gpt-4o"}}`, nil, 400, "price"},
		"another app":           {api.PlanPro, paste, own, 409, "another name"},
		"a full plan":           {api.PlanFree, paste, full, 409, "int-9"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if tc.setup != nil {
				tc.setup(b)
			}
			code, _, body := b.create(t, tc.plan, tc.body)
			if code != tc.code || !strings.Contains(body, tc.says) || len(b.api.calls) != 0 || b.store.agent != nil {
				t.Errorf("%d %s, calls %v", code, body, b.api.calls)
			}
		})
	}
}

// A site's own name must not stop an agent that is already deployed.
func TestCreateCleansTheNameOfTheSite(t *testing.T) {
	b := newBench(t)
	b.site.Name = "Acme\x07\u0085 " + strings.Repeat("boats ", 20)
	code, out, body := b.create(t, api.PlanPro, paste)
	if code != http.StatusCreated || !strings.HasPrefix(out.Settings.Name, "Acme boats") || len(out.Settings.Name) > api.WebAgentNameMaxChars {
		t.Fatalf("%d %q %s", code, out.Settings.Name, body)
	}
}

func TestCreateWithoutAReadableSite(t *testing.T) {
	b := newBench(t)
	b.err = errors.New("read https://acme.com/: it took too long to answer")
	code, out, body := b.create(t, api.PlanPro, paste)
	if code != http.StatusCreated || !strings.Contains(out.SiteError, "too long") || out.DeploymentID == "" {
		t.Errorf("%d %s", code, body)
	}
}

func TestChangeSettings(t *testing.T) {
	b := newBench(t)
	b.api.apps["acme-agent"] = true
	patch := func(body string) (int, api.WebAgent, string) {
		w := b.call((*webagents.Handler).Change, request(http.MethodPatch, body))
		var out api.WebAgent
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Body.String()
	}
	if code, out, body := patch(`{"name":" Ada ","greeting":"Hi","allowed_origins":["Acme.com","https://acme.com/x"],"answers":[{"question":"Q?","answer":"A"}]}`); code != 200 ||
		out.Settings.Name != "Ada" || !slices.Equal(out.Settings.AllowedOrigins, []string{"https://acme.com"}) || out.Hosted {
		t.Fatalf("%d %s", code, body)
	}
	if code, out, body := patch(`{"greeting":""}`); code != 200 || out.Settings.Greeting != "" || out.Settings.Name != "Ada" || len(out.Settings.Answers) != 1 {
		t.Fatalf("a change keeps the others: %d %s", code, body)
	}
	for _, bad := range []string{`{"color":"red"}`, `{"name":"` + strings.Repeat("x", 61) + `"}`, `{"name":"a\nb"}`, `{"model":"claude-none"}`, `{"allowed_origins":["*"]}`, `{"answers":[{"question":"Q"}]}`,
		`{"instructions":"` + strings.Repeat("x", api.WebAgentInstructionsMaxBytes+1) + `"}`} {
		if code, _, body := patch(bad); code != 400 {
			t.Errorf("%.40s: %d %s", bad, code, body)
		}
	}
	r := request(http.MethodPost, "")
	r.SetPathValue("revision", "2")
	if w := b.call((*webagents.Handler).Restore, r); w.Code != 200 || !strings.Contains(w.Body.String(), `"greeting":"Hi"`) {
		t.Errorf("restore: %d %s", w.Code, w.Body)
	}
	if w := b.call((*webagents.Handler).Versions, request(http.MethodGet, "")); w.Code != 200 || strings.Count(w.Body.String(), `"revision"`) != 3 {
		t.Errorf("versions: %d %s", w.Code, w.Body)
	}
}

func TestReadSiteAgain(t *testing.T) {
	b := newBench(t)
	b.api.apps["acme-agent"] = true
	read := func(body string) *httptest.ResponseRecorder {
		return b.call((*webagents.Handler).ReadAgain, request(http.MethodPost, body))
	}
	if w := read(`{}`); w.Code != 400 {
		t.Errorf("no address: %d %s", w.Code, w.Body)
	}
	if w := read(`{"url":"https://acme.com"}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// The page does not answer this time.
	b.site = &sitelearn.Site{URL: "https://www.acme.com", Pages: []sitelearn.Page{{URL: "https://www.acme.com/new", Title: "N\x00ew", Text: "A\x00 new page"}},
		Failed: []sitelearn.Failure{{URL: "https://www.acme.com/", Reason: "down"}}}
	if w := read(`{}`); w.Code != 200 || len(b.store.pages) != 2 || b.store.pages[1].Text != "We sell boats." || b.store.pages[0].Text != "A new page" {
		t.Errorf("%d %+v", w.Code, b.store.pages)
	}
	if !slices.Equal(b.opts.Known, []string{"https://www.acme.com/"}) || b.opts.MaxPages != api.WebAgentPagesMax || b.opts.Timeout != api.WebAgentSiteReadTimeout {
		t.Errorf("options = %+v", b.opts)
	}
	b.store.reads = api.WebAgentSiteReadsPerHour
	if w := read(`{}`); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("too often: %d %s", w.Code, w.Body)
	}
	if w := b.call((*webagents.Handler).Forget, request(http.MethodDelete, "")); w.Code != 204 || len(b.store.pages) != 0 {
		t.Errorf("forget: %d", w.Code)
	}
}

func TestLive(t *testing.T) {
	b := newBench(t)
	get := func(tag string) *httptest.ResponseRecorder {
		r, w := request(http.MethodGet, ""), httptest.NewRecorder()
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		b.h.Live(w, r, state.App{ID: "a"})
		return w
	}
	if w := get(""); w.Code != 404 {
		t.Fatalf("no settings: %d", w.Code)
	}
	_ = b.store.Ensure(t.Context(), "a", true)
	_ = b.store.SetSite(t.Context(), "a", "https://acme.com", false, []store.Page{{URL: "u", Title: "t", Text: "x"}})
	w := get("")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"text":"x"`) || b.store.agent.SeenRevision != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	tag := w.Header().Get("ETag")
	if w := get(tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Errorf("unchanged: %d %s", w.Code, w.Body)
	}
	_ = b.store.SetSite(t.Context(), "a", "", false, nil)
	if w := get(tag); w.Code != 200 {
		t.Errorf("other pages: %d", w.Code)
	}
}

func TestUpdateKeepsYourOwnFiles(t *testing.T) {
	b := newBench(t)
	if code, _, body := b.create(t, api.PlanPro, paste); code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	update := func() *httptest.ResponseRecorder {
		return b.call((*webagents.Handler).Update, request(http.MethodPost, ""))
	}
	if w := update(); w.Code != 202 || !strings.Contains(w.Body.String(), `"deployment_id":"d2"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	b.api.deployments[0].SourceURL = "local-tar://me/agent"
	if w := update(); w.Code != 409 {
		t.Errorf("own files: %d %s", w.Code, w.Body)
	}
}

package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// previewCommentsTest is a preview behind an API key, with one release.
type previewCommentsTest struct {
	t       *testing.T
	host    string
	handler http.Handler
	store   *state.MemStore
	link    state.PreviewCommentLink
}

func newPreviewCommentsTest(t *testing.T, visibility api.AppVisibility) *previewCommentsTest {
	t.Helper()
	ctx, store := t.Context(), state.NewMemStore()
	account, err := store.CreateAccount(ctx, "ada@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "pr-42-shop", Type: state.AppTypeApp, Status: state.AppActive,
		PreviewOfSlug: "shop", PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	production, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "shop", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview, PRNumber: 42, Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Cookie"), "gregale") {
			t.Errorf("the app got %q", r.Header.Get("Cookie"))
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		http.SetCookie(w, &http.Cookie{Name: previewaccess.CommentCookieName, Value: "from-the-app", Path: "/"})
		_, _ = w.Write([]byte("the app"))
	}))
	t.Cleanup(upstream.Close)
	p := &previewCommentsTest{t: t, store: store, host: hostidentity.BuildDeploymentHost(hostidentity.DeploySuffix(), d.Revision, app.Slug),
		link: state.PreviewCommentLink{AppID: production.ID, AccountID: account.ID, DeploymentID: d.ID, PullRequest: 42, CreatedBy: "ada@example.test", CreatedByAccountID: account.ID, ExpiresAt: time.Now().Add(time.Hour)}}
	backend := &fakeBackend{host: p.host, app: App{ID: app.ID, Slug: app.Slug, AccountID: account.ID, Plan: api.PlanPro, MaxConcurrency: 1, IsPreview: true, Visibility: visibility,
		RequireAuthn: true, PublicAuth: PublicAuthConfig{Mode: api.AppPublicAuthModeOpen}, PinnedDeploymentID: d.ID, PinnedDeploymentScope: api.DefaultEnvScope}}
	backend.AddTarget(Target{AppID: app.ID, DeploymentID: d.ID, InstanceID: "one", NodeID: upstream.Listener.Addr().String()})
	p.handler = NewHandlerWith(backend, NewMetrics(), nil).WithRequireAuthn(&fakeRequireAuthnAuthn{}, nil).
		WithPreviewBrowserAccess(store.AuthorizePreviewBrowserGrant).WithPreviewComments(store)
	return p
}

func (p *previewCommentsTest) newLink(author string) string {
	p.t.Helper()
	token, l := previewaccess.NewToken(), p.link
	l.TokenDigest, l.Author, l.External = previewaccess.TokenDigest(token), author, author == ""
	if _, err := p.store.CreatePreviewCommentLink(p.t.Context(), l, time.Now()); err != nil {
		p.t.Fatal(err)
	}
	return token
}

func (p *previewCommentsTest) do(method, path, body string, cookies []*http.Cookie, header map[string]string, want int) *httptest.ResponseRecorder {
	p.t.Helper()
	req := httptest.NewRequestWithContext(p.t.Context(), method, "https://"+p.host+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	p.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		p.t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	return rec
}

// open trades a link for its cookies.
func (p *previewCommentsTest) open(token string) []*http.Cookie {
	p.t.Helper()
	cookies := p.do(http.MethodPost, previewaccess.CommentsPath+"/session", `{"token":"`+token+`"}`, nil, nil, http.StatusNoContent).Result().Cookies()
	if len(cookies) != 2 {
		p.t.Fatalf("a protected preview gives %d cookies, want the link's and the preview's", len(cookies))
	}
	for _, c := range cookies {
		if !c.Secure || !c.HttpOnly || c.Domain != "" || c.Path != "/" {
			p.t.Errorf("cookie %s is not bound to the host", c.Name)
		}
	}
	return cookies
}

const previewCommentBody = `{"body":"Too red","author":"Grace","page":"/cart?token=x","selector":"#pay","x_percent":12.5,"y_percent":100,"viewport_width":1280}`

// adr: 20270101170000
func TestPreviewCommentsPage(t *testing.T) {
	p := newPreviewCommentsTest(t, api.AppVisibilityPublic)
	page := p.do(http.MethodGet, previewaccess.CommentsPath, "", nil, nil, http.StatusOK)
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'sha256-") || strings.Contains(page.Body.String(), "{{") {
		t.Errorf("policy %q", csp)
	}
	const comments = previewaccess.CommentsPath + "/comments"
	p.do(http.MethodGet, comments, "", nil, nil, http.StatusForbidden)
	p.do(http.MethodPost, previewaccess.CommentsPath+"/session", `{"token":"`+previewaccess.NewToken()+`"}`, nil, nil, http.StatusForbidden)
	p.do(http.MethodGet, "/", "", nil, nil, http.StatusUnauthorized)

	member := p.open(p.newLink("ada"))
	var written previewCommentView
	if err := json.Unmarshal(p.do(http.MethodPost, comments, previewCommentBody, member, nil, http.StatusCreated).Body.Bytes(), &written); err != nil {
		t.Fatal(err)
	}
	if written.Author != "ada" || written.External || written.Page != "/cart" || written.X != 12.5 || written.Y != 100 {
		t.Errorf("a member's comment = %+v; the name comes from the link", written)
	}
	guest := p.open(p.newLink(""))
	p.do(http.MethodPost, comments, strings.Replace(previewCommentBody, "Grace", "", 1), guest, nil, http.StatusBadRequest)
	p.do(http.MethodPost, comments, previewCommentBody, guest, map[string]string{"Origin": "https://example.com"}, http.StatusForbidden)
	p.do(http.MethodPost, comments, previewCommentBody, guest, map[string]string{"Content-Type": "text/plain"}, http.StatusForbidden)
	p.do(http.MethodPost, comments, previewCommentBody, guest, map[string]string{"Origin": "https://" + p.host}, http.StatusCreated)
	var list struct {
		PullRequest int                  `json:"pull_request"`
		External    bool                 `json:"external"`
		Comments    []previewCommentView `json:"comments"`
	}
	if err := json.Unmarshal(p.do(http.MethodGet, comments, "", guest, nil, http.StatusOK).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.PullRequest != 42 || !list.External || len(list.Comments) != 2 {
		t.Errorf("list = %+v", list)
	}

	framed := map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Site": "same-origin"}
	rec := p.do(http.MethodGet, "/", "", guest, framed, http.StatusOK)
	if rec.Body.String() != "the app" || rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" ||
		rec.Header().Get("Content-Security-Policy") != "default-src 'self'; frame-ancestors 'self'" || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("in the comment page's frame: %v %s", rec.Header(), rec.Body)
	}
	for name, header := range map[string]map[string]string{"opened": nil, "another site": {"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Site": "cross-site"}} {
		if rec := p.do(http.MethodGet, "/", "", guest, header, http.StatusOK); rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: the app's own rule is gone", name)
		}
	}
	// The link lets a reviewer look at a protected preview, not change it.
	p.do(http.MethodPost, "/", "", guest, nil, http.StatusForbidden)
	if _, err := p.store.DeletePreviewCommentLinks(t.Context(), p.link.AppID, 42); err != nil {
		t.Fatal(err)
	}
	p.do(http.MethodGet, comments, "", guest, nil, http.StatusForbidden)
	p.do(http.MethodGet, "/", "", guest, nil, http.StatusForbidden)
}

func TestPreviewCommentsNeedAPublicPreview(t *testing.T) {
	p := newPreviewCommentsTest(t, api.AppVisibilityInternal)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+p.host+previewaccess.CommentsPath, nil)
	rec := httptest.NewRecorder()
	p.handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("a private preview serves the comment page: %s", rec.Body)
	}
}

func TestAllowPreviewCommentFrame(t *testing.T) {
	h := http.Header{"Content-Security-Policy": {"default-src 'self', frame-ancestors https://a.example; img-src *", "Frame-Ancestors 'none'"}}
	allowPreviewCommentFrame(h)
	if got := strings.Join(h.Values("Content-Security-Policy"), "|"); got != "default-src 'self', frame-ancestors 'self'; img-src *| frame-ancestors 'self'" {
		t.Errorf("policy = %q", got)
	}
	if h.Get("X-Frame-Options") != "" {
		t.Error("added a header the app did not send")
	}
}

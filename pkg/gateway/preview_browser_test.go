package gateway

import (
	"context"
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

type browserPreviewBackend struct {
	*fakeBackend
	nextHost string
	nextID   string
}

func (b browserPreviewBackend) Lookup(ctx context.Context, host string) (App, bool) {
	if host == b.nextHost {
		app := b.app
		app.PinnedDeploymentID = b.nextID
		return app, true
	}
	return b.fakeBackend.Lookup(ctx, host)
}

func TestPreviewBrowserSessionStaysOnExactDeployment(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "browser-review@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	const slug = "pr-42-fastapi"
	app, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, Status: state.AppActive,
		PreviewOfSlug: "fastapi", PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(head string) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview,
			CommitSHA: head, PRNumber: 42, Status: state.DeployLive})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := deploy(strings.Repeat("a", 40))
	set := state.PRPreviewSet{InstallationID: 42, RepoFullName: "octo/fastapi", PRNumber: 42,
		CommitSHA: first.CommitSHA, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	firstHost := hostidentity.BuildDeploymentHost(hostidentity.DeploySuffix(), first.Revision, slug)
	upstream := func(id string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "customer=present" || r.Header.Get("Authorization") != "" {
				t.Error("incorrect credentials forwarded to preview")
			}
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.Header().Set(api.DeploymentIDHeader, "guest-claimed-release")
			http.SetCookie(w, &http.Cookie{Name: previewaccess.CookieName, Value: "guest-cookie", Path: "/"})
			if r.URL.Path == "/catalog" {
				w.WriteHeader(http.StatusInternalServerError)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"deployment_id": id})
		}))
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	backend := &browserPreviewBackend{fakeBackend: &fakeBackend{host: firstHost,
		app: App{ID: app.ID, Slug: slug, AccountID: account.ID, Plan: api.PlanPro, MaxConcurrency: 1,
			IsPreview: true, RequireAuthn: true, PublicAuth: PublicAuthConfig{Mode: api.AppPublicAuthModeOpen},
			PinnedDeploymentID: first.ID, PinnedDeploymentScope: api.DefaultEnvScope}}}
	backend.AddTarget(Target{AppID: app.ID, DeploymentID: first.ID, InstanceID: "first-instance", NodeID: upstream(first.ID)})
	handler := NewHandlerWith(backend, NewMetrics(), nil).WithRequireAuthn(&fakeRequireAuthnAuthn{}, nil).
		WithPreviewBrowserAccess(store.AuthorizePreviewBrowserGrant)

	token := previewaccess.NewToken()
	grant := state.PreviewBrowserGrant{AppID: app.ID, DeploymentID: first.ID,
		TokenDigest: previewaccess.TokenDigest(token), ExpiresAt: time.Now().Add(time.Minute)}
	if err := store.PutPreviewBrowserGrant(ctx, grant); err != nil {
		t.Fatal(err)
	}
	do := func(method, host, path string, cookie *http.Cookie, body string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "https://"+host+path, strings.NewReader(body))
		if cookie != nil {
			req.AddCookie(cookie)
			req.AddCookie(&http.Cookie{Name: "customer", Value: "present"})
			req.Header.Set("Authorization", "Bearer no-guest-key")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("%s %s%s = %d, want %d. %s", method, host, path, res.Code, expected, res.Body.String())
		}
		return res
	}
	do(http.MethodGet, firstHost, "/healthz", nil, "", http.StatusUnauthorized)
	landing := do(http.MethodGet, firstHost, previewaccess.AccessPath, nil, "", http.StatusOK)
	if strings.Contains(landing.Body.String(), token) || landing.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("preview landing exposed its credential or lacked a script policy")
	}
	body := `{"token":"` + token + `"}`
	exchanged := do(http.MethodPost, firstHost, previewaccess.AccessPath, nil, body, http.StatusNoContent)
	cookies := exchanged.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != previewaccess.CookieName || !cookies[0].Secure || !cookies[0].HttpOnly ||
		cookies[0].Domain != "" || cookies[0].Path != "/" || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("browser access cookie is missing or is not host-bound")
	}
	session := cookies[0]
	checkRelease := func() {
		t.Helper()
		for _, path := range []string{"/docs", "/healthz"} {
			reply := do(http.MethodGet, firstHost, path, session, "", http.StatusOK)
			if reply.Header().Get(api.DeploymentIDHeader) != first.ID || !strings.Contains(reply.Body.String(), first.ID) ||
				reply.Header().Get("Cache-Control") != "no-store" || reply.Header().Get("Set-Cookie") != "" {
				t.Fatalf("unproven, cacheable, or credential-bearing response for %s", path)
			}
		}
	}
	failures := 0
	var lookup api.PreviewRequestURLLookup
	handler.WithPreviewBrowserFailureRecorder(func(_ context.Context, appID, deploymentID, digest string, candidate api.PreviewRequestURLLookup, status int) error {
		failures++
		if appID != app.ID || deploymentID != first.ID || digest != grant.TokenDigest ||
			status != http.StatusInternalServerError || candidate.URL != "https://"+firstHost {
			t.Fatalf("unexpected browser failure capture for %s, %s, %d", appID, deploymentID, status)
		}
		lookup = candidate
		return nil
	})
	failed := do(http.MethodGet, firstHost, "/catalog?fixture=private", session, "", http.StatusInternalServerError)
	if failures != 1 || lookup.RequestID != failed.Header().Get(api.RequestIDHeader) ||
		failed.Header().Get(api.DeploymentIDHeader) != first.ID {
		t.Fatalf("capture did not match the failed response: %+v", lookup)
	}
	checkRelease()
	next := deploy(strings.Repeat("b", 40))
	set.CommitSHA = next.CommitSHA
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	backend.nextID = next.ID
	backend.nextHost = hostidentity.BuildDeploymentHost(hostidentity.DeploySuffix(), next.Revision, slug)
	backend.AddTarget(Target{AppID: app.ID, DeploymentID: next.ID, InstanceID: "next-instance", NodeID: upstream(next.ID)})
	checkRelease()
	do(http.MethodGet, backend.nextHost, "/healthz", session, "", http.StatusForbidden)
	do(http.MethodPost, backend.nextHost, previewaccess.AccessPath, nil, body, http.StatusForbidden)
	do(http.MethodPost, firstHost, "/healthz", session, "", http.StatusForbidden)
	if err := store.RevokePreviewBrowserGrant(ctx, app.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, firstHost, "/healthz", session, "", http.StatusForbidden)
	do(http.MethodPost, firstHost, previewaccess.AccessPath, nil, body, http.StatusForbidden)
	if failures != 1 {
		t.Fatalf("captured a request outside the exact failed GET, count=%d", failures)
	}
}
